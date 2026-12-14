package fsutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a", "b", "file.txt")

	if err := WriteAtomic(path, []byte("one"), 0o600, 0o700); err != nil {
		t.Fatalf("first write: %v", err)
	}
	if err := WriteAtomic(path, []byte("two"), 0o640, 0o700); err != nil {
		t.Fatalf("replace: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "two" {
		t.Fatalf("content = %q, %v; want %q", got, err, "two")
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want 0640", st.Mode().Perm())
	}
	pst, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if pst.Mode().Perm() != 0o700 {
		t.Errorf("parent mode = %v, want 0700", pst.Mode().Perm())
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("leftover temp files: %v", entries)
	}
}

func TestWriteAtomicLongBasename(t *testing.T) {
	path := filepath.Join(t.TempDir(), strings.Repeat("a", 250))
	if err := WriteAtomic(path, []byte("x"), 0o600, 0); err != nil {
		t.Fatalf("write with a 250-byte basename: %v", err)
	}
}

func TestWriteAtomicNoMkdir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "file")
	if err := WriteAtomic(path, []byte("x"), 0o600, 0); err == nil {
		t.Fatal("want an error when the parent is missing and dirPerm is 0")
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Errorf("parent created despite dirPerm 0: %v", err)
	}
}

func TestWriteAtomicReplacesSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "link")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(link, []byte("new"), 0o600, 0); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink != 0 {
		t.Errorf("link not replaced by a regular file: %v %v", st, err)
	}
	if got, _ := os.ReadFile(target); string(got) != "old" {
		t.Errorf("target changed to %q", got)
	}
}
