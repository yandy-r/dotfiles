package backend

import (
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestReplaceFile_RunningBinary: replacing a binary that is executing must
// succeed (YAN-1373). Truncating it in place fails with ETXTBSY on Linux; the
// temp-file-plus-rename path swaps the directory entry instead, and the
// running process keeps its old inode.
func TestReplaceFile_RunningBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("rename over a running executable is not supported on Windows")
	}
	sleepBin, err := osexec.LookPath("sleep")
	if err != nil {
		t.Skip("sleep not found")
	}

	dir := t.TempDir()
	dest := filepath.Join(dir, "tool")
	if err := copyFile(sleepBin, dest, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := osexec.Command(dest, "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", dest, err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	src := filepath.Join(dir, "new-tool")
	want := []byte("#!/bin/sh\necho new\n")
	if err := os.WriteFile(src, want, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := replaceFile(src, dest, 0o755); err != nil {
		t.Fatalf("replaceFile over a running binary: %v", err)
	}

	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("dest content = %q, want %q", got, want)
	}
	fi, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("dest mode = %v, want 0755", fi.Mode().Perm())
	}
	assertOnlyEntries(t, dir, "new-tool", "tool")
}

// TestReplaceFile_FailedCopyKeepsDest: a copy that fails part-way leaves the
// installed binary untouched and no temp file behind.
func TestReplaceFile_FailedCopyKeepsDest(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	dest := filepath.Join(dir, "tool")
	if err := os.WriteFile(dest, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := replaceFile(filepath.Join(dir, "missing"), dest, 0o755); err == nil {
		t.Fatal("replaceFile with a missing source: error = nil")
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old" {
		t.Errorf("dest content = %q, want the old file kept", got)
	}
	assertOnlyEntries(t, dir, "tool")
}

func assertOnlyEntries(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if len(got) != len(want) {
		t.Fatalf("dir entries = %v, want %v (temp file left behind?)", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("dir entries = %v, want %v", got, want)
		}
	}
}
