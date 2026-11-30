package symlink

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBackupFiles(t *testing.T) {
	home := t.TempDir()
	db := filepath.Join(home, ".config", "orca", "p", "db")
	if err := os.MkdirAll(filepath.Dir(db), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db, []byte("DATA"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	dir, err := BackupFiles(home, []string{".config/orca/p/db", ".config/orca/p/db-wal"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, ".config", "orca", "p", "db")); string(got) != "DATA" {
		t.Errorf("copy = %q", got)
	}
	sets, err := ListBackups(home)
	if err != nil || len(sets) != 1 || sets[0].Legacy || len(sets[0].Entries) != 1 ||
		sets[0].Entries[0].Dest != ".config/orca/p/db" {
		t.Fatalf("sets = %+v, %v", sets, err)
	}

	if dir, err := BackupFiles(home, []string{"missing"}, now); err != nil || dir != "" {
		t.Errorf("nothing to back up: %q, %v", dir, err)
	}
	if _, err := BackupFiles(home, []string{"../escape"}, now); err == nil {
		t.Error("dest outside $HOME accepted")
	}
	link := filepath.Join(home, "link")
	_ = os.Symlink(db, link)
	if _, err := BackupFiles(home, []string{"link"}, now); err == nil {
		t.Error("symlink source accepted")
	}
}
