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
// running Orca's WAL is never checkpointed or locked by dotf. A copy torn by a
// concurrent write is caught by the content_hash check and retried.
func ReadSnapshot(db string, domains []string) (*Snapshot, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		snap, err := readCopy(db, domains)
		var corrupt *CorruptRowError
		if err == nil || !errors.As(err, &corrupt) {
			return snap, err
		}
		lastErr = err
		time.Sleep(100 * time.Millisecond)
	}
	return nil, lastErr
}

func readCopy(db string, domains []string) (*Snapshot, error) {
	tmp, err := os.MkdirTemp("", "dotf-orca-*")
	if err != nil {
		return nil, fmt.Errorf("orca: create snapshot dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	cp := filepath.Join(tmp, "profile-state.db")
	// WAL first: frames appended between the two copies then belong to a
	// transaction the DB copy cannot reference yet, which SQLite ignores.
	if err := copyIfExists(db+"-wal", cp+"-wal"); err != nil {
		return nil, err
	}
	if err := copyIfExists(db, cp); err != nil {
		return nil, err
	}
	if _, err := os.Stat(cp); err != nil {
		return nil, fmt.Errorf("orca: profile DB %s: %w", db, err)
	}
	conn, err := open(cp, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	return querySnapshot(context.Background(), conn, domains)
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

// open opens a DB through the pure-Go driver. readOnly opens with mode=ro.
func open(path string, readOnly bool) (*sql.DB, error) {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	if readOnly {
		q.Set("mode", "ro")
	}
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
func WriteRows(db, profileID string, updates []Update, now time.Time) error {
	conn, err := open(db, false)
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
	for _, u := range updates {
		if _, err := c.ExecContext(ctx,
			`UPDATE profile_state_documents
			    SET payload = ?, content_hash = ?, revision = ?, updated_at = ?
			  WHERE domain = ?`,
			u.Payload, Hash(u.Payload), rev, ms, u.Domain); err != nil {
			return fmt.Errorf("orca: write %s row: %w", u.Domain, err)
		}
	}
	if _, err := c.ExecContext(ctx,
		`UPDATE profile_state_meta SET value = ? WHERE key = 'revision'`, strconv.FormatInt(rev, 10)); err != nil {
		return fmt.Errorf("orca: write profile_state_meta revision: %w", err)
	}
	if _, err := c.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("orca: commit: %w", err)
	}
	committed = true
	if _, err := c.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return fmt.Errorf("orca: checkpoint WAL: %w", err)
	}
	return nil
}
