package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
)

func testSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func makeTestTarGz(t *testing.T, name string, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(payload)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func stampBinary(t *testing.T, path string, payload []byte) os.FileInfo {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, payload, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi
}

func assertUnchangedBinary(t *testing.T, path string, before os.FileInfo) {
	t.Helper()
	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if !os.SameFile(before, after) {
		t.Errorf("%s was replaced (inode changed)", path)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("%s mtime changed from %v to %v", path, before.ModTime(), after.ModTime())
	}
}

// TestRunInstall_Adopt_EndToEnd_SingleCommand is the YAN-2531 acceptance test:
// on a host with pre-receipt installs across multiple intents (bare binary,
// archive binary, exact-version uv and mise toolchain packages, plus an older
// mismatched binary, a foreign binary, a missing package, and a non-receipt
// pkg package), a SINGLE `dotf install --adopt` command turns every unknown
// package already at the pinned version into `current`, without replacing any
// binaries and without invoking sudo.
func TestRunInstall_Adopt_EndToEnd_SingleCommand(t *testing.T) {
	home := t.TempDir()
	stateHome := t.TempDir()
	cacheHome := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv("XDG_CACHE_HOME", cacheHome)

	bareBytes := []byte("#!/bin/sh\necho bare-v1.0.0\n")
	archBinBytes := []byte("#!/bin/sh\necho arch-v2.0.0\n")
	archTarGz := makeTestTarGz(t, "archtool", archBinBytes)
	oldBinBytes := []byte("#!/bin/sh\necho old-v0.9.0\n")
	newBinBytes := []byte("#!/bin/sh\necho new-v1.0.0\n")
	newTarGz := makeTestTarGz(t, "stale", newBinBytes)

	var downloaded []string
	origTransport := http.DefaultClient.Transport
	http.DefaultClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		downloaded = append(downloaded, req.URL.String())
		var body []byte
		switch {
		case strings.Contains(req.URL.Path, "/archtool/"):
			body = archTarGz
		case strings.Contains(req.URL.Path, "/stale/"):
			body = newTarGz
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Status: "404 Not Found", Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Body:       io.NopCloser(bytes.NewReader(body)),
		}, nil
	})
	t.Cleanup(func() { http.DefaultClient.Transport = origTransport })

	binDir := filepath.Join(home, ".local", "bin")
	barePath := filepath.Join(binDir, "baretool")
	archPath := filepath.Join(binDir, "archtool")
	stalePath := filepath.Join(binDir, "stale")
	bareBefore := stampBinary(t, barePath, bareBytes)
	archBefore := stampBinary(t, archPath, archBinBytes)
	staleBefore := stampBinary(t, stalePath, oldBinBytes)

	manifestText := `
[intents.base]
description = "base"
default = true
packages = ["ripgrep", "baretool", "archtool", "stale", "foreign-tool", "absent-tool"]

[intents.cloud]
description = "cloud"
default = false
packages = ["black", "terraform"]

[[package]]
name = "ripgrep"
backend = "pkg"
[package.names]
pacman = "ripgrep"
apt = "ripgrep"
dnf = "ripgrep"
homebrew = "ripgrep"

[[package]]
name = "uv"
backend = "pkg"
[package.names]
pacman = "uv"
apt = "uv"
dnf = "uv"
homebrew = "uv"

[[package]]
name = "mise"
backend = "pkg"
[package.names]
pacman = "mise"
apt = "mise"
dnf = "mise"
homebrew = "mise"

[[package]]
name = "baretool"
backend = "github-release"
repo = "owner/baretool"
tag = "v1.0.0"
asset = "baretool"
sha256 = "` + testSHA256(bareBytes) + `"

[[package]]
name = "archtool"
backend = "github-release"
repo = "owner/archtool"
tag = "v2.0.0"
asset = "archtool.tar.gz"
sha256 = "` + testSHA256(archTarGz) + `"

[[package]]
name = "stale"
backend = "github-release"
repo = "owner/stale"
tag = "v1.0.0"
asset = "stale.tar.gz"
sha256 = "` + testSHA256(newTarGz) + `"

[[package]]
name = "foreign-tool"
backend = "github-release"
repo = "owner/foreign"
tag = "v1.0.0"
asset = "foreign"
sha256 = "` + strings.Repeat("c", 64) + `"

[[package]]
name = "absent-tool"
backend = "github-release"
repo = "owner/absent"
tag = "v1.0.0"
asset = "absent"
sha256 = "` + strings.Repeat("d", 64) + `"

[[package]]
name = "black"
backend = "toolchain"
tool = "uv"
tag = "26.10.1"
requires = ["uv"]

[[package]]
name = "terraform"
backend = "toolchain"
tool = "mise"
tag = "1.17.2"
requires = ["mise"]
[package.names]
mise = "aqua:hashicorp/terraform"
`
	manifestPath := writeTestManifest(t, manifestText)

	fake := exectest.NewFake()
	fake.AddCommand("uname", []string{"-s"}, []byte("Linux\n"), nil)
	fake.AddCommand("uname", []string{"-m"}, []byte("x86_64\n"), nil)
	fake.AddPath("pacman", "/usr/bin/pacman")
	fake.AddCommand("pacman", []string{"-Q", "ripgrep"}, []byte("ripgrep 14.1.0-1\n"), nil)
	fake.AddCommand("pacman", []string{"-Q", "uv"}, []byte("uv 0.13.10-1\n"), nil)
	fake.AddCommand("pacman", []string{"-Q", "mise"}, []byte("mise 2026.11.9-1\n"), nil)
	fake.AddPath("baretool", barePath)
	fake.AddPath("archtool", archPath)
	fake.AddPath("stale", stalePath)
	fake.AddPath("foreign-tool", "/usr/bin/foreign-tool")
	fake.AddPath("uv", "/usr/bin/uv")
	fake.AddPath("black", filepath.Join(binDir, "black"))
	fake.AddCommand("uv", []string{"tool", "list"}, []byte("black v26.10.1\n- black\n"), nil)
	fake.AddPath("mise", "/usr/bin/mise")
	fake.AddPath("terraform", filepath.Join(home, ".local/share/mise/shims/terraform"))
	fake.AddCommand("mise", []string{"-C", home, "ls", "--installed", "--current", "--json", "aqua:hashicorp/terraform"},
		[]byte(`[{"version":"1.17.2","installed":true,"active":true}]`), nil)

	// Before: every pre-receipt install reads as state=unknown.
	var statusOut, statusErr bytes.Buffer
	if code := runStatus([]string{"--manifest", manifestPath, "--no-user-config"}, &statusOut, &statusErr, fake); code != 0 {
		t.Fatalf("pre-adopt status code = %d, stderr = %q", code, statusErr.String())
	}
	for _, want := range []string{
		"package=baretool backend=github-release installed=true state=unknown",
		"package=archtool backend=github-release installed=true state=unknown",
		"package=stale backend=github-release installed=true state=unknown",
		"package=black backend=toolchain installed=true state=unknown",
		"package=terraform backend=toolchain installed=true state=unknown",
		"package=foreign-tool backend=github-release installed=true state=foreign",
	} {
		if !strings.Contains(statusOut.String(), want) {
			t.Errorf("pre-adopt status missing %q;\ngot:\n%s", want, statusOut.String())
		}
	}

	// Single command: dotf install --adopt.
	var stdout, stderr bytes.Buffer
	code := runInstall([]string{"--manifest", manifestPath, "--no-user-config", "--adopt"}, &stdout, &stderr, fake)
	if code != 0 {
		t.Fatalf("runInstall(--adopt) code = %d, want 0; stderr = %q", code, stderr.String())
	}

	// Verify zero sudo calls and zero baretool download.
	for _, c := range fake.CallsSnapshot() {
		if c.Name == "sudo" {
			t.Errorf("--adopt invoked sudo: %v", c.Args)
		}
	}
	for _, u := range downloaded {
		if strings.Contains(u, "baretool") {
			t.Errorf("baretool was downloaded (%s), want offline hash verification", u)
		}
	}

	// Verify stdout result lines: all 4 matching installs adopted, stale is
	// mismatch, foreign is foreign, absent is not-installed, and ripgrep (pkg)
	// is omitted from bare --adopt.
	out := stdout.String()
	for _, want := range []string{
		"absent-tool:not-installed",
		"archtool:adopted",
		"baretool:adopted",
		"foreign-tool:foreign",
		"stale:mismatch",
		"result.toolchain=black:adopted,terraform:adopted",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q;\ngot:\n%s", want, out)
		}
	}
	if strings.Contains(out, "ripgrep") {
		t.Errorf("bare --adopt unexpectedly included non-receipt pkg ripgrep:\n%s", out)
	}
	if !strings.Contains(stderr.String(), "stale: skipped (mismatch)") {
		t.Errorf("stderr = %q, want mismatch diagnostic for stale", stderr.String())
	}

	// Verify NO binary on disk was replaced.
	assertUnchangedBinary(t, barePath, bareBefore)
	assertUnchangedBinary(t, archPath, archBefore)
	assertUnchangedBinary(t, stalePath, staleBefore)

	// After: every package at the pinned version now reads as state=current!
	statusOut.Reset()
	statusErr.Reset()
	if code := runStatus([]string{"--manifest", manifestPath, "--no-user-config"}, &statusOut, &statusErr, fake); code != 0 {
		t.Fatalf("post-adopt status code = %d, stderr = %q", code, statusErr.String())
	}
	for _, want := range []string{
		"package=baretool backend=github-release installed=true state=current",
		"package=archtool backend=github-release installed=true state=current",
		"package=black backend=toolchain installed=true state=current",
		"package=terraform backend=toolchain installed=true state=current",
		"package=stale backend=github-release installed=true state=unknown",
		"package=foreign-tool backend=github-release installed=true state=foreign",
	} {
		if !strings.Contains(statusOut.String(), want) {
			t.Errorf("post-adopt status missing %q;\ngot:\n%s", want, statusOut.String())
		}
	}

	// Re-running --adopt is idempotent: already-adopted packages report up-to-date.
	stdout.Reset()
	stderr.Reset()
	if code := runInstall([]string{"--manifest", manifestPath, "--no-user-config", "--adopt"}, &stdout, &stderr, fake); code != 0 {
		t.Fatalf("second runInstall(--adopt) code = %d, stderr = %q", code, stderr.String())
	}
	for _, want := range []string{
		"baretool:up-to-date",
		"archtool:up-to-date",
		"result.toolchain=black:up-to-date,terraform:up-to-date",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("second --adopt stdout missing %q;\ngot:\n%s", want, stdout.String())
		}
	}
}

// TestRunInstall_Update_SeedsReceiptWithoutReplacingBinary proves `dotf install
// --update <pkg>` on a receipt-less (unknown) install already at the pinned
// version seeds the receipt without replacing the binary, while `--force` still
// replaces it.
func TestRunInstall_Update_SeedsReceiptWithoutReplacingBinary(t *testing.T) {
	home := t.TempDir()
	stateHome := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	bareBytes := []byte("#!/bin/sh\necho bare-v1.0.0\n")
	binPath := filepath.Join(home, ".local", "bin", "baretool")
	before := stampBinary(t, binPath, bareBytes)

	var downloads int
	origTransport := http.DefaultClient.Transport
	http.DefaultClient.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		downloads++
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Body:       io.NopCloser(bytes.NewReader(bareBytes)),
		}, nil
	})
	t.Cleanup(func() { http.DefaultClient.Transport = origTransport })

	manifestPath := writeTestManifest(t, `
[intents.base]
description = "base"
default = true
packages = ["baretool"]

[[package]]
name = "baretool"
backend = "github-release"
repo = "owner/baretool"
tag = "v1.0.0"
asset = "baretool"
sha256 = "`+testSHA256(bareBytes)+`"
`)

	fake := newInstallFake(t)
	fake.AddPath("baretool", binPath)

	var stdout, stderr bytes.Buffer
	code := runInstall([]string{"--manifest", manifestPath, "--no-user-config", "--update", "baretool"}, &stdout, &stderr, fake)
	if code != 0 {
		t.Fatalf("runInstall(--update baretool) code = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "result.github-release=baretool:adopted") {
		t.Errorf("stdout = %q, want baretool:adopted", stdout.String())
	}
	if downloads != 0 {
		t.Errorf("downloads = %d, want 0 for bare binary sha match", downloads)
	}
	assertUnchangedBinary(t, binPath, before)

	// Now --update --force DOES download and replace the binary.
	stdout.Reset()
	stderr.Reset()
	code = runInstall([]string{"--manifest", manifestPath, "--no-user-config", "--update", "--force", "baretool"}, &stdout, &stderr, fake)
	if code != 0 {
		t.Fatalf("runInstall(--update --force baretool) code = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "result.github-release=baretool:updated") {
		t.Errorf("stdout = %q, want baretool:updated", stdout.String())
	}
	if downloads != 1 {
		t.Errorf("downloads after --force = %d, want 1", downloads)
	}
	after, err := os.Stat(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(before, after) {
		t.Error("--update --force did not replace the binary (same inode)")
	}
}

// TestRunInstall_Adopt_FlagsAndEdgeCases covers --dry-run, usage conflicts,
// explicitly naming a non-adoptable package, and skipping outdated receipts.
func TestRunInstall_Adopt_FlagsAndEdgeCases(t *testing.T) {
	home := t.TempDir()
	stateHome := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	manifestPath := writeTestManifest(t, `
[intents.base]
description = "base"
default = true
packages = ["ripgrep", "tool"]

[[package]]
name = "ripgrep"
backend = "pkg"
[package.names]
pacman = "ripgrep"
apt = "ripgrep"
dnf = "ripgrep"
homebrew = "ripgrep"

[[package]]
name = "uv"
backend = "pkg"
[package.names]
pacman = "uv"
apt = "uv"
dnf = "uv"
homebrew = "uv"

[[package]]
name = "mise"
backend = "pkg"
[package.names]
pacman = "mise"
apt = "mise"
dnf = "mise"
homebrew = "mise"

[[package]]
name = "tool"
backend = "github-release"
repo = "owner/tool"
tag = "v2.0.0"
asset = "tool"
sha256 = "`+strings.Repeat("a", 64)+`"
`)

	t.Run("dry-run plans only adoptable packages", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runInstall([]string{"--manifest", manifestPath, "--no-user-config", "--adopt", "--dry-run"}, &stdout, &stderr, newInstallFake(t))
		if code != 0 {
			t.Fatalf("code = %d, stderr = %q", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "action=adopt\n") || !strings.Contains(stdout.String(), "packages=tool\n") {
			t.Errorf("dry-run stdout = %q, want action=adopt and packages=tool only", stdout.String())
		}
	})

	t.Run("flag conflicts exit 2", func(t *testing.T) {
		for _, args := range [][]string{
			{"--adopt", "--force"},
			{"--adopt", "--update", "tool"},
			{"--adopt", "--remove", "tool"},
			{"--adopt", "--all"},
			{"--adopt", "--with", "tool"},
		} {
			var stdout, stderr bytes.Buffer
			code := runInstall(append([]string{"--manifest", manifestPath, "--no-user-config"}, args...), &stdout, &stderr, newInstallFake(t))
			if code != 2 {
				t.Errorf("runInstall(%v) code = %d, want 2 (stderr=%q)", args, code, stderr.String())
			}
		}
	})

	t.Run("explicitly named pkg package reports unsupported", func(t *testing.T) {
		f := exectest.NewFake()
		f.AddCommand("uname", []string{"-s"}, []byte("Linux\n"), nil)
		f.AddCommand("uname", []string{"-m"}, []byte("x86_64\n"), nil)
		f.AddPath("pacman", "/usr/bin/pacman")
		f.AddCommand("pacman", []string{"-Q", "ripgrep"}, []byte("ripgrep 14.1.0-1\n"), nil)
		var stdout, stderr bytes.Buffer
		code := runInstall([]string{"--manifest", manifestPath, "--no-user-config", "--adopt", "ripgrep"}, &stdout, &stderr, f)
		if code != 0 {
			t.Fatalf("code = %d, want 0; stderr = %q", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "result.pkg=ripgrep:unsupported") {
			t.Errorf("stdout = %q, want ripgrep:unsupported", stdout.String())
		}
	})

	t.Run("outdated receipt is skipped untouched", func(t *testing.T) {
		writeTestReceipt(t, stateHome, "tool", "github-release", "v1.0.0")
		bin := writeTestBinary(t, home, "tool")
		f := newInstallFake(t)
		f.AddPath("tool", bin)

		var stdout, stderr bytes.Buffer
		code := runInstall([]string{"--manifest", manifestPath, "--no-user-config", "--adopt", "tool"}, &stdout, &stderr, f)
		if code != 0 {
			t.Fatalf("code = %d, want 0; stderr = %q", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "result.github-release=tool:outdated") {
			t.Errorf("stdout = %q, want tool:outdated", stdout.String())
		}
		if !strings.Contains(stderr.String(), "dotf install --update tool") {
			t.Errorf("stderr = %q, want --update hint", stderr.String())
		}
	})
}
