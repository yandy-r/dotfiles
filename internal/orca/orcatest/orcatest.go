// Package orcatest builds fixture Orca profile DBs for tests outside
// internal/orca. It holds no user data: every payload comes from the caller.
package orcatest

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/yandy-r/dotfiles/internal/orca"

	_ "modernc.org/sqlite" // pure-Go SQLite driver
)

// NewProfile creates <dataDir>/profiles/local-default/profile-state.db with
// the Orca 1.4 schema (user_version 3, WAL), one row per payload (revision 1)
// and meta revision 1, plus an orca-profile-index.json naming the profile. It
// returns the DB path.
func NewProfile(t *testing.T, dataDir string, payloads map[string]string) string {
	t.Helper()
	db := filepath.Join(dataDir, "profiles", orca.DefaultProfileID, "profile-state.db")
	if err := os.MkdirAll(filepath.Dir(db), 0o700); err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("sqlite", "file:"+db+"?mode=rwc")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	stmts := []string{
		"PRAGMA journal_mode=WAL", "PRAGMA user_version=3",
		`CREATE TABLE profile_state_meta (key TEXT PRIMARY KEY NOT NULL, value TEXT NOT NULL)`,
		`CREATE TABLE profile_state_documents (domain TEXT PRIMARY KEY NOT NULL, payload TEXT NOT NULL,
		   domain_version INTEGER NOT NULL, revision INTEGER NOT NULL, updated_at INTEGER NOT NULL,
		   content_hash TEXT NOT NULL)`,
		`INSERT INTO profile_state_meta VALUES ('profile_id','` + orca.DefaultProfileID + `'),('revision','1')`,
	}
	for _, q := range stmts {
		if _, err := conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for domain, payload := range payloads {
		if _, err := conn.Exec(`INSERT INTO profile_state_documents VALUES (?,?,1,1,1000,?)`,
			domain, payload, orca.Hash(payload)); err != nil {
			t.Fatal(err)
		}
	}
	index := `{"schemaVersion":1,"activeProfileId":"` + orca.DefaultProfileID + `"}`
	if err := os.WriteFile(filepath.Join(dataDir, "orca-profile-index.json"), []byte(index), 0o600); err != nil {
		t.Fatal(err)
	}
	return db
}
