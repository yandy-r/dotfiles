package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeExe writes an executable named dotf into dir and returns its path.
func writeExe(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, progName)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func withSelf(t *testing.T, self string) {
	t.Helper()
	prev := doctorSelfExe
	t.Cleanup(func() { doctorSelfExe = prev })
	doctorSelfExe = func() (string, error) { return self, nil }
}

func TestCheckBinaryPath(t *testing.T) {
	root := t.TempDir()
	stale := writeExe(t, filepath.Join(root, "mise-go-bin"))
	fresh := writeExe(t, filepath.Join(root, "gobin"))
	// A non-executable dotf and a directory named dotf are never hits.
	noexec := filepath.Join(root, "noexec")
	_ = os.MkdirAll(noexec, 0o755)
	_ = os.WriteFile(filepath.Join(noexec, progName), []byte("x"), 0o644)
	_ = os.MkdirAll(filepath.Join(root, "dirhit", progName), 0o755)

	withSelf(t, fresh)
	path := strings.Join([]string{noexec, filepath.Join(root, "dirhit"), filepath.Dir(stale), filepath.Dir(fresh)},
		string(os.PathListSeparator))
	got := checkBinaryPath(path)
	if len(got) != 1 || got[0].Status != checkWarn || !strings.Contains(got[0].Detail, stale) {
		t.Fatalf("shadowed: got %+v, want one warn naming %s", got, stale)
	}
	if len(got[0].Items) != 2 || got[0].Items[0].Dest != stale || got[0].Items[0].Action != "runs" ||
		got[0].Items[1].Dest != fresh || got[0].Items[1].Action != "shadowed" {
		t.Errorf("items = %+v, want stale (runs) then fresh (shadowed)", got[0].Items)
	}

	// This binary first on PATH: ok.
	got = checkBinaryPath(filepath.Dir(fresh) + string(os.PathListSeparator) + filepath.Dir(stale))
	if len(got) != 1 || got[0].Status != checkOK {
		t.Errorf("first on PATH: got %+v, want ok", got)
	}

	// A symlink to this binary counts as this binary.
	linkDir := filepath.Join(root, "links")
	_ = os.MkdirAll(linkDir, 0o755)
	if err := os.Symlink(fresh, filepath.Join(linkDir, progName)); err != nil {
		t.Fatal(err)
	}
	if got = checkBinaryPath(linkDir); len(got) != 1 || got[0].Status != checkOK {
		t.Errorf("symlink to self: got %+v, want ok", got)
	}

	// The same file reached twice (a dir symlink, like Arch's /bin) and a
	// relative entry are each listed at most once / never.
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(filepath.Dir(stale), alias); err != nil {
		t.Fatal(err)
	}
	got = checkBinaryPath(strings.Join([]string{".", filepath.Dir(stale), alias, filepath.Dir(fresh)},
		string(os.PathListSeparator)))
	if len(got) != 1 || len(got[0].Items) != 2 {
		t.Errorf("dedupe: got %+v, want stale then fresh only", got)
	}

	// Not on PATH, or running from a go build cache: no row.
	if got = checkBinaryPath(noexec); got != nil {
		t.Errorf("not on PATH: got %+v, want none", got)
	}
	withSelf(t, filepath.Join(root, "go-build123", "b001", "exe", progName))
	if got = checkBinaryPath(filepath.Dir(stale)); got != nil {
		t.Errorf("go run binary: got %+v, want none", got)
	}
}
