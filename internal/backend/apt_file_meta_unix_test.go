//go:build unix

package backend

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestStatAptFile reads a real file's mode and owner, including a mode stricter
// than apt's 0644 convention.
func TestStatAptFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "docker.list")
	if err := os.WriteFile(path, []byte("deb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	got, err := statAptFile(path)
	if err != nil {
		t.Fatalf("statAptFile() error = %v", err)
	}
	if got.mode != 0o640 {
		t.Errorf("mode = %#o, want 0640", got.mode)
	}
	if int(got.uid) != os.Geteuid() {
		t.Errorf("uid = %d, want %d", got.uid, os.Geteuid())
	}

	if _, err := statAptFile(path + ".missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("statAptFile(missing) error = %v, want not-exist", err)
	}
}
