package orca

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver ("sqlite"); dotf builds with CGO_ENABLED=0
)

// Row is one profile_state_documents row.
type Row struct {
	Domain        string
	Payload       string
	DomainVersion int
	Revision      int64
	UpdatedAt     int64
	ContentHash   string
}

// Hash is the content_hash Orca stores and verifies: hex sha256 of the exact
// payload string.
func Hash(payload string) string {
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// Snapshot is a consistent read of the managed rows.
type Snapshot struct {
	Rows map[string]Row
	// MetaRevision is profile_state_meta.revision.
	MetaRevision int64
}

// CorruptRowError reports a row whose content_hash does not match its payload:
// a torn read, or a DB Orca itself would reject.
type CorruptRowError struct{ Domain string }

func (e *CorruptRowError) Error() string {
	return fmt.Sprintf("orca: %s row content_hash does not match its payload", e.Domain)
}

// ReadSnapshot reads the named domains without ever opening the live DB: it
// copies the DB and its WAL into a private temp dir and reads the copy, so a
// running Orca's WAL is never checkpointed, locked, or given new sidecar files
// by dotf. A copy is accepted only when neither file changed (size, mtime)
// while it was taken and the copy passes quick_check; any failure retries, and
// content_hash is still verified per row.
func ReadSnapshot(db string, domains []string) (*Snapshot, error) {
	if _, err := os.Stat(db); err != nil {
		return nil, fmt.Errorf("orca: profile DB %s: %w", db, err)
	}
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 100 * time.Millisecond)
		}
		snap, err := readCopy(db, domains)
		if err == nil {
			return snap, nil
		}
		lastErr = err
	}
	return nil, fmt.Errorf("orca: no consistent snapshot of %s after 5 attempts: %w", db, lastErr)
}

// fileStamp identifies a file version cheaply; a missing file stamps empty.
type fileStamp struct {
	size  int64
	mtime time.Time
	ok    bool
}

func stamp(path string) fileStamp {
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{size: fi.Size(), mtime: fi.ModTime(), ok: true}
}

// snapshotTempDir keeps the private copy (which holds the whole profile,
// secrets included) on the per-user tmpfs when there is one.
func snapshotTempDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(d) {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			return d
		}
	}
	return ""
}

// sweepSnapshots removes snapshot dirs an interrupted run (Ctrl+C, SIGKILL)
// left behind; they hold a full copy of the profile.
func sweepSnapshots(dir string) {
	if dir == "" {
		dir = os.TempDir()
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "dotf-orca-*"))
	for _, m := range matches {
		if fi, err := os.Lstat(m); err == nil && fi.IsDir() && time.Since(fi.ModTime()) > 10*time.Minute {
			_ = os.RemoveAll(m)
		}
	}
}

func readCopy(db string, domains []string) (*Snapshot, error) {
	sweepSnapshots(snapshotTempDir())
	tmp, err := os.MkdirTemp(snapshotTempDir(), "dotf-orca-*")
	if err != nil {
		return nil, fmt.Errorf("orca: create snapshot dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	cp := filepath.Join(tmp, "profile-state.db")
	beforeDB, beforeWAL := stamp(db), stamp(db+"-wal")
	if err := copyIfExists(db+"-wal", cp+"-wal"); err != nil {
		return nil, err
	}
	if err := copyIfExists(db, cp); err != nil {
		return nil, err
	}
	if stamp(db) != beforeDB || stamp(db+"-wal") != beforeWAL {
		return nil, errors.New("orca: profile DB changed while it was copied")
	}
	conn, err := open(cp, "rw")
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	ctx := context.Background()
	var qc string
	if err := conn.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&qc); err != nil {
		return nil, fmt.Errorf("orca: quick_check snapshot: %w", err)
	}
	if qc != "ok" {
		return nil, fmt.Errorf("orca: snapshot quick_check returned %q", qc)
	}
	return querySnapshot(ctx, conn, domains)
}

func copyIfExists(src, dst string) error {
	in, err := os.Open(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("orca: read %s: %w", src, err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("orca: write %s: %w", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("orca: copy %s: %w", src, err)
	}
	return out.Close()
}

// open opens a DB through the pure-Go driver with an SQLite open mode: "rw"
// for every real write (a DB that vanished must never be recreated empty, which
// would also block seeding), "rwc" only to create test fixtures.
func open(path, mode string) (*sql.DB, error) {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Set("mode", mode)
	conn, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?"+q.Encode())
	if err != nil {
		return nil, fmt.Errorf("orca: open %s: %w", path, err)
	}
	conn.SetMaxOpenConns(1)
	return conn, nil
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func querySnapshot(ctx context.Context, q querier, domains []string) (*Snapshot, error) {
	snap := &Snapshot{Rows: map[string]Row{}}
	for _, d := range domains {
		var r Row
		err := q.QueryRowContext(ctx,
			`SELECT domain, payload, domain_version, revision, updated_at, content_hash
			   FROM profile_state_documents WHERE domain = ?`, d).
			Scan(&r.Domain, &r.Payload, &r.DomainVersion, &r.Revision, &r.UpdatedAt, &r.ContentHash)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("orca: read %s row: %w", d, err)
		}
		if Hash(r.Payload) != r.ContentHash {
			return nil, &CorruptRowError{Domain: d}
		}
		snap.Rows[d] = r
	}
	var rev string
	err := q.QueryRowContext(ctx, `SELECT value FROM profile_state_meta WHERE key = 'revision'`).Scan(&rev)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("orca: read profile_state_meta revision: %w", err)
	}
	if rev != "" {
		if snap.MetaRevision, err = strconv.ParseInt(rev, 10, 64); err != nil {
			return nil, fmt.Errorf("orca: profile_state_meta revision %q: %w", rev, err)
		}
	}
	return snap, nil
}

// profileStateUserVersion is the PRAGMA user_version of the profile-state
// schema this writer understands (Orca 1.4.x). Orca refuses any other.
const profileStateUserVersion = 3

// SchemaError refuses a DB that is not the schema this writer understands.
type SchemaError struct{ Detail string }

func (e *SchemaError) Error() string {
	return "orca: profile DB check failed: " + e.Detail + "; refusing to write (update dotf, or open Orca to repair)"
}

func checkDB(ctx context.Context, c querier, profileID string) error {
	var qc string
	if err := c.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&qc); err != nil {
		return fmt.Errorf("orca: quick_check: %w", err)
	}
	if qc != "ok" {
		return &SchemaError{Detail: "quick_check returned " + strconv.Quote(qc)}
	}
	var uv int
	if err := c.QueryRowContext(ctx, "PRAGMA user_version").Scan(&uv); err != nil {
		return fmt.Errorf("orca: user_version: %w", err)
	}
	if uv != profileStateUserVersion {
		return &SchemaError{Detail: fmt.Sprintf("user_version is %d, want %d", uv, profileStateUserVersion)}
	}
	var id string
	err := c.QueryRowContext(ctx, `SELECT value FROM profile_state_meta WHERE key = 'profile_id'`).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("orca: read profile_id: %w", err)
	}
	if id != profileID {
		return &SchemaError{Detail: fmt.Sprintf("profile_id is %q, want %q", id, profileID)}
	}
	return nil
}

// Update is one row rewrite for WriteRows.
type Update struct {
	Domain string
	// Payload is the new payload; the hash, revision and updated_at follow.
	Payload string
	// Expect is the row as read when the update was planned. WriteRows refuses
	// to write when the row changed since (optimistic concurrency).
	Expect Row
}

// StaleRowError means a row changed between planning and writing.
type StaleRowError struct{ Domain string }

func (e *StaleRowError) Error() string {
	return fmt.Sprintf("orca: the %s row changed since it was read; re-run apply", e.Domain)
}

// WriteRows rewrites the given rows of the live DB in one IMMEDIATE
// transaction, keeping every invariant Orca checks on load: content_hash is
// sha256(payload), each written row gets revision meta.revision+1 and meta
// moves to the same value (Orca's own writer does exactly this, and rejects a
// row whose revision exceeds meta), updated_at is now in ms, domain_version is
// unchanged. Before writing it re-checks what Orca checks on open: quick_check,
// user_version and the profile_id. It then truncates the WAL so the change is
// in the main DB file.
//
// The caller must have verified no process holds the DB (Orca overwrites an
// external change from memory).
//
// precommit runs inside the transaction, after every check and update and just
// before COMMIT; an error aborts the write. Apply re-runs the in-use check
// there, closing the window in which Orca could start between the first check
// and the write and load the pre-write rows into memory.
func WriteRows(db, profileID string, updates []Update, now time.Time, precommit func() error) error {
	conn, err := open(db, "rw")
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	ctx := context.Background()

	c, err := conn.Conn(ctx)
	if err != nil {
		return fmt.Errorf("orca: connect %s: %w", db, err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("orca: begin write: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = c.ExecContext(ctx, "ROLLBACK")
		}
	}()

	if err := checkDB(ctx, c, profileID); err != nil {
		return err
	}
	domains := make([]string, len(updates))
	for i, u := range updates {
		domains[i] = u.Domain
	}
	cur, err := querySnapshot(ctx, c, domains)
	if err != nil {
		return err
	}
	for _, u := range updates {
		if cur.Rows[u.Domain] != u.Expect {
			return &StaleRowError{Domain: u.Domain}
		}
	}
	rev := cur.MetaRevision + 1
	ms := now.UnixMilli()
	exec1 := func(what, query string, args ...any) error {
		res, err := c.ExecContext(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("orca: write %s: %w", what, err)
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("orca: write %s: updated %d rows, want 1", what, n)
		}
		return nil
	}
	for _, u := range updates {
		if err := exec1(u.Domain+" row",
			`UPDATE profile_state_documents
			    SET payload = ?, content_hash = ?, revision = ?, updated_at = ?
			  WHERE domain = ?`,
			u.Payload, Hash(u.Payload), rev, ms, u.Domain); err != nil {
			return err
		}
	}
	// Exactly one meta row: without it the written rows would outrank meta,
	// which Orca rejects on open.
	if err := exec1("profile_state_meta revision",
		`UPDATE profile_state_meta SET value = ? WHERE key = 'revision'`, strconv.FormatInt(rev, 10)); err != nil {
		return err
	}
	if precommit != nil {
		if err := precommit(); err != nil {
			return err
		}
	}
	if _, err := c.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("orca: commit: %w", err)
	}
	committed = true
	// Best effort: the commit is durable in the WAL either way, and SQLite (or
	// Orca on open) checkpoints it later. Failing here would report a
	// successful write as failed.
	_, _ = c.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return nil
}

// Checkpoint folds the WAL into the main DB file and truncates it, so a
// backup of the DB file alone is complete. The caller must have verified no
// process holds the DB.
func Checkpoint(db string) error {
	conn, err := open(db, "rw")
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	var busy, logFrames, done int
	if err := conn.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &done); err != nil {
		return fmt.Errorf("orca: checkpoint %s: %w", db, err)
	}
	if busy != 0 {
		return fmt.Errorf("orca: checkpoint %s: database busy", db)
	}
	return nil
}
