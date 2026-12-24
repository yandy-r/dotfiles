package backend

import (
	"archive/zip"
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

func tempHashCache(t *testing.T) extractHashCache {
	t.Helper()
	dir := t.TempDir()
	return extractHashCache{dir: func() (string, error) { return dir, nil }}
}

// stampOldTime rewinds path's mtime to a fixed historical timestamp and returns
// the FileInfo so callers can prove the file was never replaced (same inode and
// identical mtime).
func stampOldTime(t *testing.T, path string) os.FileInfo {
	t.Helper()
	old := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi
}

func assertNotReplaced(t *testing.T, path string, before os.FileInfo) {
	t.Helper()
	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s after adopt: %v", path, err)
	}
	if !os.SameFile(before, after) {
		t.Errorf("%s was replaced (inode changed)", path)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("%s mtime changed from %v to %v", path, before.ModTime(), after.ModTime())
	}
}

// TestGitHubRelease_AdoptBareBinary_NoDownload proves a receipt-less bare
// binary matching its locked/inline sha256 is adopted offline without any HTTP
// download and without replacing the binary on disk.
func TestGitHubRelease_AdoptBareBinary_NoDownload(t *testing.T) {
	fx := newGHRFixture(t) // serves nothing; any HTTP call is recorded in fx.urls

	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := []byte("#!/bin/sh\necho bare-v1.0.0\n")
	binPath := filepath.Join(binDir, "herdr")
	if err := os.WriteFile(binPath, payload, 0o755); err != nil {
		t.Fatal(err)
	}
	before := stampOldTime(t, binPath)

	wantSHA := sha256Hex(payload)
	lock := &lockfile.Lock{Version: lockfile.Version, Packages: []lockfile.LockedPackage{{
		Name: "herdr", Backend: "github-release", Tag: "v1.0.0",
		Artifacts: []lockfile.Artifact{{OS: "arch", Arch: "amd64", Asset: "herdr-linux-x86_64", Binary: "herdr", SHA256: wantSHA}},
	}}}
	fake := exectest.NewFake()
	fake.AddPath("herdr", binPath)
	b := newGitHubReleaseBackend(fake, lock)
	b.installDir = func() (string, error) { return binDir, nil }
	b.receipts = tempReceipts(t)
	b.hashCache = tempHashCache(t)
	info := platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}
	pkg := manifest.Package{Name: "herdr", Backend: manifest.BackendGitHubRelease, Repo: "owner/herdr", Tag: "v1.0.0", Binary: "herdr"}

	if ps, _ := b.state(pkg, info); ps.State != StateUnknown {
		t.Fatalf("pre-adopt state = %+v, want unknown", ps)
	}

	res, err := b.adopt(pkg, info)
	if err != nil {
		t.Fatalf("adopt() error = %v", err)
	}
	if res.Status != AdoptAdopted {
		t.Fatalf("adopt() status = %v (%q), want AdoptAdopted", res.Status, res.Reason)
	}
	if len(fx.urls) != 0 {
		t.Errorf("downloaded %v, want zero network requests for bare-binary sha match", fx.urls)
	}
	assertNotReplaced(t, binPath, before)

	if ps, _ := b.state(pkg, info); ps.State != StateCurrent || ps.Have != "v1.0.0" {
		t.Errorf("post-adopt state = %+v, want current at v1.0.0", ps)
	}
}

// TestGitHubRelease_AdoptArchivePlacedAtDest_NotBareAdopted proves an archive
// sitting at ~/.local/bin/<target> is NOT accepted by the bare-binary fast path
// even though its sha256 equals wantSHA; it is verified against the extracted
// executable instead and rejected as a mismatch.
func TestGitHubRelease_AdoptArchivePlacedAtDest_NotBareAdopted(t *testing.T) {
	fx := newGHRFixture(t, "v1.0.0")
	archiveBytes := fx.archives["v1.0.0"]

	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(binDir, "tool")
	if err := os.WriteFile(binPath, archiveBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	before := stampOldTime(t, binPath)

	fake := exectest.NewFake()
	fake.AddPath("tool", binPath)
	b := newGitHubReleaseBackend(fake, nil)
	b.installDir = func() (string, error) { return binDir, nil }
	b.receipts = tempReceipts(t)
	b.hashCache = tempHashCache(t)
	info := platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}
	pkg := manifest.Package{
		Name: "tool", Backend: manifest.BackendGitHubRelease, Repo: "owner/tool", Tag: "v1.0.0",
		Asset: "tool.tar.gz", SHA256: sha256Hex(archiveBytes),
	}

	res, err := b.adopt(pkg, info)
	if err != nil {
		t.Fatalf("adopt() error = %v", err)
	}
	if res.Status != AdoptMismatch {
		t.Fatalf("adopt(archive at dest) = %+v, want AdoptMismatch", res)
	}
	assertNotReplaced(t, binPath, before)
	if ps, _ := b.state(pkg, info); ps.State != StateUnknown {
		t.Errorf("state = %+v, want unknown", ps)
	}
}

// TestGitHubRelease_AdoptArchive_RehashesAfterDownload proves a binary swapped
// on disk while the archive is downloading is never adopted from its stale
// pre-download hash.
func TestGitHubRelease_AdoptArchive_RehashesAfterDownload(t *testing.T) {
	v1Archive := buildTarGz(t, map[string]tarEntry{"tool": {data: []byte("#!/bin/sh\necho v1.0.0\n"), mode: 0o755}})

	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(binDir, "tool")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\necho v1.0.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Simulate another process replacing the binary mid-download.
		_ = os.WriteFile(binPath, []byte("#!/bin/sh\necho tampered\n"), 0o755)
		_, _ = w.Write(v1Archive)
	}))
	t.Cleanup(srv.Close)

	orig := httpGet
	httpGet = func(string) (*http.Response, error) { return http.Get(srv.URL) }
	t.Cleanup(func() { httpGet = orig })

	fake := exectest.NewFake()
	fake.AddPath("tool", binPath)
	b := newGitHubReleaseBackend(fake, nil)
	b.installDir = func() (string, error) { return binDir, nil }
	b.receipts = tempReceipts(t)
	b.hashCache = tempHashCache(t)
	info := platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}
	pkg := manifest.Package{
		Name: "tool", Backend: manifest.BackendGitHubRelease, Repo: "owner/tool", Tag: "v1.0.0",
		Asset: "tool.tar.gz", SHA256: sha256Hex(v1Archive),
	}

	res, err := b.adopt(pkg, info)
	if err != nil {
		t.Fatalf("adopt() error = %v", err)
	}
	if res.Status != AdoptMismatch {
		t.Fatalf("adopt(modified mid-download) = %+v, want AdoptMismatch", res)
	}
	if ps, _ := b.state(pkg, info); ps.State != StateUnknown {
		t.Errorf("state = %+v, want unknown (no receipt written)", ps)
	}
}

// TestGitHubRelease_AdoptArchive_MatchesAndCaches verifies archive-backed
// adoption: the first adopt verifies the extracted binary against disk without
// replacing it and caches the extracted binary hash, so a subsequent adopt
// after clearing the receipt needs zero downloads.
func TestGitHubRelease_AdoptArchive_MatchesAndCaches(t *testing.T) {
	fx := newGHRFixture(t, "v1.0.0")

	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(binDir, "tool")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\necho v1.0.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := stampOldTime(t, binPath)

	fake := exectest.NewFake()
	fake.AddPath("tool", binPath)
	b := newGitHubReleaseBackend(fake, nil)
	b.installDir = func() (string, error) { return binDir, nil }
	b.receipts = tempReceipts(t)
	b.hashCache = tempHashCache(t)
	info := platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}
	pkg := manifest.Package{
		Name: "tool", Backend: manifest.BackendGitHubRelease, Repo: "owner/tool", Tag: "v1.0.0",
		Asset: "tool.tar.gz", SHA256: sha256Hex(fx.archives["v1.0.0"]),
	}

	res, err := b.adopt(pkg, info)
	if err != nil {
		t.Fatalf("adopt() error = %v", err)
	}
	if res.Status != AdoptAdopted {
		t.Fatalf("adopt() status = %v (%q), want AdoptAdopted", res.Status, res.Reason)
	}
	if len(fx.urls) != 1 {
		t.Errorf("first adopt downloaded %d times, want 1", len(fx.urls))
	}
	assertNotReplaced(t, binPath, before)
	if ps, _ := b.state(pkg, info); ps.State != StateCurrent {
		t.Fatalf("post-adopt state = %+v, want current", ps)
	}

	// Remove the receipt and adopt again: the extracted-binary hash cache
	// proves the match with zero downloads.
	if err := b.receipts.remove("tool"); err != nil {
		t.Fatal(err)
	}
	res, err = b.adopt(pkg, info)
	if err != nil || res.Status != AdoptAdopted {
		t.Fatalf("cached adopt() = %+v, %v; want AdoptAdopted", res, err)
	}
	if len(fx.urls) != 1 {
		t.Errorf("cached adopt triggered extra downloads: %v", fx.urls)
	}
	assertNotReplaced(t, binPath, before)
}

// TestGitHubRelease_AdoptArchive_MismatchLeavesBinaryUntouched proves a binary
// from an older release is never falsely adopted and never replaced by --adopt.
func TestGitHubRelease_AdoptArchive_MismatchLeavesBinaryUntouched(t *testing.T) {
	fx := newGHRFixture(t, "v2.0.0")

	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(binDir, "tool")
	oldBytes := []byte("#!/bin/sh\necho v1.0.0\n")
	if err := os.WriteFile(binPath, oldBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	before := stampOldTime(t, binPath)

	fake := exectest.NewFake()
	fake.AddPath("tool", binPath)
	b := newGitHubReleaseBackend(fake, nil)
	b.installDir = func() (string, error) { return binDir, nil }
	b.receipts = tempReceipts(t)
	b.hashCache = tempHashCache(t)
	info := platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}
	pkg := manifest.Package{
		Name: "tool", Backend: manifest.BackendGitHubRelease, Repo: "owner/tool", Tag: "v2.0.0",
		Asset: "tool.tar.gz", SHA256: sha256Hex(fx.archives["v2.0.0"]),
	}

	res, err := b.adopt(pkg, info)
	if err != nil {
		t.Fatalf("adopt() error = %v", err)
	}
	if res.Status != AdoptMismatch {
		t.Fatalf("adopt() = %+v, want AdoptMismatch", res)
	}
	assertNotReplaced(t, binPath, before)
	if got, _ := os.ReadFile(binPath); !bytes.Equal(got, oldBytes) {
		t.Errorf("binary modified: got %q, want %q", got, oldBytes)
	}
	if ps, _ := b.state(pkg, info); ps.State != StateUnknown {
		t.Errorf("state after mismatch = %+v, want unknown", ps)
	}

	// Second adopt hits the cache and reports mismatch with zero downloads.
	res, err = b.adopt(pkg, info)
	if err != nil || res.Status != AdoptMismatch {
		t.Fatalf("cached mismatch adopt() = %+v, %v; want AdoptMismatch", res, err)
	}
	if len(fx.urls) != 1 {
		t.Errorf("downloads = %d, want 1 (cached mismatch should not re-download)", len(fx.urls))
	}
}

// TestGitHubRelease_UpdateOrAdopt_SinglePass proves --update on a receipt-less
// install seeds the receipt without replacing when matching, and replaces in a
// SINGLE download (never downloading twice) when outdated.
func TestGitHubRelease_UpdateOrAdopt_SinglePass(t *testing.T) {
	t.Run("matching archive seeds receipt without replacing", func(t *testing.T) {
		fx := newGHRFixture(t, "v1.0.0")
		binDir := filepath.Join(t.TempDir(), "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		binPath := filepath.Join(binDir, "tool")
		if err := os.WriteFile(binPath, []byte("#!/bin/sh\necho v1.0.0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		before := stampOldTime(t, binPath)

		fake := exectest.NewFake()
		fake.AddPath("tool", binPath)
		b := newGitHubReleaseBackend(fake, nil)
		b.installDir = func() (string, error) { return binDir, nil }
		b.receipts = tempReceipts(t)
		b.hashCache = tempHashCache(t)
		info := platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}
		pkg := manifest.Package{
			Name: "tool", Backend: manifest.BackendGitHubRelease, Repo: "owner/tool", Tag: "v1.0.0",
			Asset: "tool.tar.gz", SHA256: sha256Hex(fx.archives["v1.0.0"]),
		}

		adopted, err := b.updateOrAdopt(pkg, info)
		if err != nil || !adopted {
			t.Fatalf("updateOrAdopt() = %v, %v; want true, nil", adopted, err)
		}
		assertNotReplaced(t, binPath, before)
		if ps, _ := b.state(pkg, info); ps.State != StateCurrent {
			t.Errorf("state = %+v, want current", ps)
		}
	})

	t.Run("outdated archive replaces in one download", func(t *testing.T) {
		fx := newGHRFixture(t, "v2.0.0")
		binDir := filepath.Join(t.TempDir(), "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		binPath := filepath.Join(binDir, "tool")
		if err := os.WriteFile(binPath, []byte("#!/bin/sh\necho v1.0.0\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		fake := exectest.NewFake()
		fake.AddPath("tool", binPath)
		b := newGitHubReleaseBackend(fake, nil)
		b.installDir = func() (string, error) { return binDir, nil }
		b.receipts = tempReceipts(t)
		b.hashCache = tempHashCache(t)
		info := platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}
		pkg := manifest.Package{
			Name: "tool", Backend: manifest.BackendGitHubRelease, Repo: "owner/tool", Tag: "v2.0.0",
			Asset: "tool.tar.gz", SHA256: sha256Hex(fx.archives["v2.0.0"]),
		}

		adopted, err := b.updateOrAdopt(pkg, info)
		if err != nil || adopted {
			t.Fatalf("updateOrAdopt() = %v, %v; want false, nil", adopted, err)
		}
		if len(fx.urls) != 1 {
			t.Errorf("downloads = %d, want 1 (single pass)", len(fx.urls))
		}
		if got, _ := os.ReadFile(binPath); !strings.Contains(string(got), "v2.0.0") {
			t.Errorf("binary = %q, want v2.0.0 payload", got)
		}
		if ps, _ := b.state(pkg, info); ps.State != StateCurrent || ps.Have != "v2.0.0" {
			t.Errorf("state = %+v, want current at v2.0.0", ps)
		}
	})
}

// TestGitHubRelease_Adopt_ReceiptWriteFailureErrors proves Adopt does not
// silently succeed when the receipt cannot be persisted.
func TestGitHubRelease_Adopt_ReceiptWriteFailureErrors(t *testing.T) {
	fx := newGHRFixture(t)
	_ = fx

	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := []byte("#!/bin/sh\necho ok\n")
	binPath := filepath.Join(binDir, "herdr")
	if err := os.WriteFile(binPath, payload, 0o755); err != nil {
		t.Fatal(err)
	}
	// Point receipts dir at a regular file so MkdirAll fails.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	fake := exectest.NewFake()
	fake.AddPath("herdr", binPath)
	b := newGitHubReleaseBackend(fake, nil)
	b.installDir = func() (string, error) { return binDir, nil }
	b.receipts = receiptStore{dir: func() (string, error) { return blocker, nil }}
	b.hashCache = tempHashCache(t)

	pkg := manifest.Package{
		Name: "herdr", Backend: manifest.BackendGitHubRelease, Repo: "owner/herdr", Tag: "v1.0.0",
		Asset: "herdr", SHA256: sha256Hex(payload),
	}
	if _, err := b.adopt(pkg, platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}); err == nil {
		t.Fatal("adopt() error = nil, want receipt write error")
	}
}

// TestExtractHashCache_IgnoresCorruptAndSymlink verifies the hash cache fails
// closed when an entry is corrupt or symlinked.
func TestExtractHashCache_IgnoresCorruptAndSymlink(t *testing.T) {
	t.Parallel()

	archiveSHA := strings.Repeat("a", 64)
	goodBinSHA := strings.Repeat("b", 64)

	t.Run("round-trip", func(t *testing.T) {
		t.Parallel()
		c := tempHashCache(t)
		c.put(archiveSHA, "tool", goodBinSHA)
		got, ok := c.get(archiveSHA, "tool")
		if !ok || got != goodBinSHA {
			t.Fatalf("get() = %q, %v; want %q, true", got, ok, goodBinSHA)
		}
	})

	t.Run("corrupt json ignored", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		c := extractHashCache{dir: func() (string, error) { return dir, nil }}
		if err := os.WriteFile(filepath.Join(dir, archiveSHA+".json"), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := c.get(archiveSHA, "tool"); ok {
			t.Error("get() succeeded on corrupt cache file")
		}
	})

	t.Run("null json body does not panic on put", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		c := extractHashCache{dir: func() (string, error) { return dir, nil }}
		if err := os.WriteFile(filepath.Join(dir, archiveSHA+".json"), []byte("null\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := c.get(archiveSHA, "tool"); ok {
			t.Error("get() succeeded on null json cache file")
		}
		c.put(archiveSHA, "tool", goodBinSHA)
		got, ok := c.get(archiveSHA, "tool")
		if !ok || got != goodBinSHA {
			t.Fatalf("get() after put over null = %q, %v; want %q, true", got, ok, goodBinSHA)
		}
	})

	t.Run("symlink cache file ignored", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		target := filepath.Join(t.TempDir(), "elsewhere.json")
		if err := os.WriteFile(target, []byte(`{"tool":"`+goodBinSHA+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, archiveSHA+".json")); err != nil {
			t.Fatal(err)
		}
		c := extractHashCache{dir: func() (string, error) { return dir, nil }}
		if _, ok := c.get(archiveSHA, "tool"); ok {
			t.Error("get() followed symlinked cache file")
		}
	})
}

func buildTestZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestFont_AdoptAndUpdateOrAdopt verifies download-route font adoption: matching
// extracted files seed the receipt without swapping the directory or running
// fc-cache; mismatched files are left untouched by Adopt and replaced in one
// download by UpdateOrAdopt.
func TestFont_AdoptAndUpdateOrAdopt(t *testing.T) {
	v1Zip := buildTestZip(t, map[string][]byte{"Mono-Regular.ttf": []byte("font-v1")})
	v2Zip := buildTestZip(t, map[string][]byte{"Mono-Regular.ttf": []byte("font-v2")})

	var downloads int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads++
		if strings.Contains(r.URL.Path, "v2.0.0") {
			_, _ = w.Write(v2Zip)
			return
		}
		_, _ = w.Write(v1Zip)
	}))
	t.Cleanup(srv.Close)

	orig := httpGet
	httpGet = func(url string) (*http.Response, error) {
		if strings.Contains(url, "/v2.0.0/") {
			return http.Get(srv.URL + "/v2.0.0")
		}
		return http.Get(srv.URL + "/v1.0.0")
	}
	t.Cleanup(func() { httpGet = orig })

	fontsDir := filepath.Join(t.TempDir(), "fonts")
	destDir := filepath.Join(fontsDir, "Mono")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fontFile := filepath.Join(destDir, "Mono-Regular.ttf")
	if err := os.WriteFile(fontFile, []byte("font-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Simulate a fontconfig-generated .uuid file left by fc-cache.
	if err := os.WriteFile(filepath.Join(destDir, ".uuid"), []byte("1234-5678\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := stampOldTime(t, fontFile)

	fake := exectest.NewFake()
	fake.AddPath("fc-cache", "/usr/bin/fc-cache")
	b := newFontBackend(fake)
	b.fontsDir = func(platform.Info) (string, error) { return fontsDir, nil }
	b.receipts = tempReceipts(t)
	info := platform.Info{OS: platform.OSDebian, PkgMgr: platform.PkgMgrAPT}

	pkgV1 := manifest.Package{
		Name: "mono", Backend: manifest.BackendFont, Repo: "owner/fonts", Tag: "v1.0.0",
		Font: &manifest.Font{Family: "Mono", Archive: "Mono"}, SHA256: sha256Hex(v1Zip),
	}

	res, err := b.adopt(pkgV1, info)
	if err != nil || res.Status != AdoptAdopted {
		t.Fatalf("adopt(v1) = %+v, %v; want AdoptAdopted", res, err)
	}
	assertNotReplaced(t, fontFile, before)
	for _, c := range fake.CallsSnapshot() {
		if c.Name == "fc-cache" {
			t.Error("fc-cache ran during adopt, want none")
		}
	}
	if ps, _ := b.state(pkgV1, info); ps.State != StateCurrent {
		t.Fatalf("state after adopt = %+v, want current", ps)
	}

	// Mismatch against v2 leaves v1 files untouched under Adopt.
	if err := b.receipts.remove("mono"); err != nil {
		t.Fatal(err)
	}
	pkgV2 := pkgV1
	pkgV2.Tag, pkgV2.SHA256 = "v2.0.0", sha256Hex(v2Zip)
	res, err = b.adopt(pkgV2, info)
	if err != nil || res.Status != AdoptMismatch {
		t.Fatalf("adopt(v2) = %+v, %v; want AdoptMismatch", res, err)
	}
	assertNotReplaced(t, fontFile, before)

	// UpdateOrAdopt on v2 replaces in one download and refreshes fc-cache.
	downloadsBefore := downloads
	adopted, err := b.updateOrAdopt(pkgV2, info)
	if err != nil || adopted {
		t.Fatalf("updateOrAdopt(v2) = %v, %v; want false, nil", adopted, err)
	}
	if downloads-downloadsBefore != 1 {
		t.Errorf("downloads = %d, want 1", downloads-downloadsBefore)
	}
	if got, _ := os.ReadFile(fontFile); string(got) != "font-v2" {
		t.Errorf("font file = %q, want font-v2", got)
	}
	if ps, _ := b.state(pkgV2, info); ps.State != StateCurrent || ps.Have != "v2.0.0" {
		t.Errorf("state after updateOrAdopt = %+v, want current v2.0.0", ps)
	}

	// Pacman-routed font is not adoptable.
	pacmanPkg := pkgV1
	pacmanPkg.Names = map[string]string{"pacman": "ttf-mono"}
	archHost := platform.Info{OS: platform.OSArch, PkgMgr: platform.PkgMgrPacman}
	if b.canAdopt(pacmanPkg, archHost) {
		t.Error("canAdopt(pacman font) = true, want false")
	}
}

// TestToolchain_AdoptAndUpdateOrAdopt verifies offline version checks for exact
// mise, uv/pipx, and go packages, plus rejection of unpinned/moving selectors.
func TestToolchain_AdoptAndUpdateOrAdopt(t *testing.T) {
	t.Parallel()
	info := platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}

	t.Run("mise match and mismatch", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		fake := exectest.NewFake()
		fake.AddPath("mise", "/usr/bin/mise")
		fake.AddPath("terraform", filepath.Join(home, ".local/share/mise/shims/terraform"))
		fake.AddCommand("mise", []string{"-C", home, "ls", "--installed", "--current", "--json", "aqua:hashicorp/terraform"},
			[]byte(`[{"version":"1.17.2","installed":true,"active":true}]`), nil)

		b := newToolchainBackend(fake, "").(*toolchainBackend)
		b.home = func() (string, error) { return home, nil }
		b.receipts = tempReceipts(t)

		pkg := manifest.Package{
			Name: "terraform", Backend: manifest.BackendToolchain, Tool: "mise", Tag: "1.17.2",
			Names: map[string]string{"mise": "aqua:hashicorp/terraform"},
		}
		res, err := b.adopt(pkg, info)
		if err != nil || res.Status != AdoptAdopted {
			t.Fatalf("adopt(mise match) = %+v, %v; want AdoptAdopted", res, err)
		}
		if ps, _ := b.state(pkg, info); ps.State != StateCurrent {
			t.Errorf("state = %+v, want current", ps)
		}
		for _, c := range fake.CallsSnapshot() {
			if c.Name == "mise" && len(c.Args) > 0 && c.Args[0] == "use" {
				t.Errorf("mise use ran during adopt: %v", c.Args)
			}
		}

		// v-prefixed exact mise tag (valid per IsExactToolchainVersion) matches
		// mise's normalized non-v version output.
		if err := b.receipts.remove("terraform"); err != nil {
			t.Fatal(err)
		}
		pkgV := pkg
		pkgV.Tag = "v1.17.2"
		res, err = b.adopt(pkgV, info)
		if err != nil || res.Status != AdoptAdopted {
			t.Fatalf("adopt(mise v-prefixed match) = %+v, %v; want AdoptAdopted", res, err)
		}

		// Older active version -> mismatch.
		if err := b.receipts.remove("terraform"); err != nil {
			t.Fatal(err)
		}
		pkgBumped := pkg
		pkgBumped.Tag = "1.18.0"
		res, err = b.adopt(pkgBumped, info)
		if err != nil || res.Status != AdoptMismatch {
			t.Fatalf("adopt(mise mismatch) = %+v, %v; want AdoptMismatch", res, err)
		}
	})

	t.Run("uv match and pipx fallback", func(t *testing.T) {
		t.Parallel()
		fake := exectest.NewFake()
		fake.AddPath("uv", "/usr/bin/uv")
		fake.AddPath("black", "/home/u/.local/bin/black")
		fake.AddCommand("uv", []string{"tool", "list"}, []byte("black v26.10.1\n- black\n- blackd\n"), nil)

		b := newToolchainBackend(fake, "").(*toolchainBackend)
		b.receipts = tempReceipts(t)
		pkg := manifest.Package{Name: "black", Backend: manifest.BackendToolchain, Tool: "uv", Tag: "26.10.1"}

		res, err := b.adopt(pkg, info)
		if err != nil || res.Status != AdoptAdopted {
			t.Fatalf("adopt(uv match) = %+v, %v; want AdoptAdopted", res, err)
		}
		if ps, _ := b.state(pkg, info); ps.State != StateCurrent {
			t.Errorf("state = %+v, want current", ps)
		}

		// UpdateOrAdopt also adopts without invoking `uv tool install`.
		if err := b.receipts.remove("black"); err != nil {
			t.Fatal(err)
		}
		adopted, err := b.updateOrAdopt(pkg, info)
		if err != nil || !adopted {
			t.Fatalf("updateOrAdopt(uv match) = %v, %v; want true, nil", adopted, err)
		}
		for _, c := range fake.CallsSnapshot() {
			if c.Name == "uv" && len(c.Args) >= 2 && c.Args[1] == "install" {
				t.Errorf("uv tool install ran during adopt/updateOrAdopt: %v", c.Args)
			}
		}

		// pipx fallback when uv is absent.
		fakePipx := exectest.NewFake()
		fakePipx.AddPath("pipx", "/usr/bin/pipx")
		fakePipx.AddPath("black", "/home/u/.local/bin/black")
		fakePipx.AddCommand("pipx", []string{"list", "--json"},
			[]byte(`{"venvs":{"Black":{"metadata":{"main_package":{"package_version":"26.10.1"}}}}}`), nil)
		bp := newToolchainBackend(fakePipx, "").(*toolchainBackend)
		bp.receipts = tempReceipts(t)
		res, err = bp.adopt(pkg, info)
		if err != nil || res.Status != AdoptAdopted {
			t.Fatalf("adopt(pipx match) = %+v, %v; want AdoptAdopted", res, err)
		}

		// pipx fallback when uv is on PATH but does not own the package.
		fakeBoth := exectest.NewFake()
		fakeBoth.AddPath("uv", "/usr/bin/uv")
		fakeBoth.AddPath("pipx", "/usr/bin/pipx")
		fakeBoth.AddPath("black", "/home/u/.local/bin/black")
		fakeBoth.AddCommand("uv", []string{"tool", "list"}, []byte("ruff v0.17.6\n- ruff\n"), nil)
		fakeBoth.AddCommand("pipx", []string{"list", "--json"},
			[]byte(`{"venvs":{"black":{"metadata":{"main_package":{"package_version":"26.10.1"}}}}}`), nil)
		bb := newToolchainBackend(fakeBoth, "").(*toolchainBackend)
		bb.receipts = tempReceipts(t)
		res, err = bb.adopt(pkg, info)
		if err != nil || res.Status != AdoptAdopted {
			t.Fatalf("adopt(pipx fallback with uv on PATH) = %+v, %v; want AdoptAdopted", res, err)
		}

		// Failed uv tool list must fail closed instead of falling back to pipx.
		fakeUVFail := exectest.NewFake()
		fakeUVFail.AddPath("uv", "/usr/bin/uv")
		fakeUVFail.AddPath("pipx", "/usr/bin/pipx")
		fakeUVFail.AddPath("black", "/home/u/.local/bin/black")
		fakeUVFail.AddCommand("uv", []string{"tool", "list"}, nil, errors.New("uv boom"))
		fakeUVFail.AddCommand("pipx", []string{"list", "--json"},
			[]byte(`{"venvs":{"black":{"metadata":{"main_package":{"package_version":"26.10.1"}}}}}`), nil)
		bf := newToolchainBackend(fakeUVFail, "").(*toolchainBackend)
		bf.receipts = tempReceipts(t)
		res, err = bf.adopt(pkg, info)
		if err != nil || res.Status != AdoptMismatch {
			t.Fatalf("adopt(failed uv tool list) = %+v, %v; want AdoptMismatch (fail closed)", res, err)
		}

		// Neither uv nor pipx on PATH -> mismatch (not a hard error).
		fakeNone := exectest.NewFake()
		fakeNone.AddPath("black", "/usr/bin/black")
		bn := newToolchainBackend(fakeNone, "").(*toolchainBackend)
		bn.receipts = tempReceipts(t)
		res, err = bn.adopt(pkg, info)
		if err != nil || res.Status != AdoptMismatch {
			t.Fatalf("adopt(no uv/pipx) = %+v, %v; want AdoptMismatch", res, err)
		}
	})

	t.Run("go binary buildinfo prefers GOBIN over shim", func(t *testing.T) {
		t.Parallel()
		gobin := t.TempDir()
		realBin := filepath.Join(gobin, "fabric")
		if err := os.WriteFile(realBin, []byte("fake-elf"), 0o755); err != nil {
			t.Fatal(err)
		}
		fake := exectest.NewFake()
		fake.AddPath("go", "/usr/bin/go")
		fake.AddPath("fabric", "/home/u/.local/share/mise/shims/fabric")
		fake.AddCommand("go", []string{"env", "GOBIN", "GOPATH", "GOEXE"}, []byte(gobin+"\n\n\n"), nil)

		b := newToolchainBackend(fake, "").(*toolchainBackend)
		b.receipts = tempReceipts(t)
		var inspectedPath string
		b.readGoBuildInfo = func(path string) (string, string, bool, error) {
			inspectedPath = path
			return "github.com/danielmiessler/fabric/cmd/fabric", "v1.4.585", false, nil
		}

		pkg := manifest.Package{
			Name: "fabric", Backend: manifest.BackendToolchain, Tool: "go", Tag: "v1.4.585",
			Names: map[string]string{"go": "github.com/danielmiessler/fabric/cmd/fabric"},
		}
		res, err := b.adopt(pkg, info)
		if err != nil || res.Status != AdoptAdopted {
			t.Fatalf("adopt(go match) = %+v, %v; want AdoptAdopted", res, err)
		}
		if inspectedPath != realBin {
			t.Errorf("inspectedPath = %q, want GOBIN binary %q (not mise shim)", inspectedPath, realBin)
		}
		if ps, _ := b.state(pkg, info); ps.State != StateCurrent {
			t.Errorf("state = %+v, want current", ps)
		}

		// Different command from the same module must NOT adopt even at the
		// same version.
		if err := b.receipts.remove("fabric"); err != nil {
			t.Fatal(err)
		}
		b.readGoBuildInfo = func(string) (string, string, bool, error) {
			return "github.com/danielmiessler/fabric/cmd/other", "v1.4.585", false, nil
		}
		res, err = b.adopt(pkg, info)
		if err != nil || res.Status != AdoptMismatch {
			t.Fatalf("adopt(different command in same module) = %+v, %v; want AdoptMismatch", res, err)
		}

		// Version mismatch or replaced module is rejected.
		b.readGoBuildInfo = func(string) (string, string, bool, error) {
			return "github.com/danielmiessler/fabric/cmd/fabric", "v1.4.500", false, nil
		}
		res, err = b.adopt(pkg, info)
		if err != nil || res.Status != AdoptMismatch {
			t.Fatalf("adopt(go mismatch) = %+v, %v; want AdoptMismatch", res, err)
		}
	})

	t.Run("unpinned and moving selectors are unsupported", func(t *testing.T) {
		t.Parallel()
		b := newToolchainBackend(exectest.NewFake(), "").(*toolchainBackend)
		for _, pkg := range []manifest.Package{
			{Name: "rg", Backend: manifest.BackendToolchain, Tool: "cargo"},
			{Name: "vercel", Backend: manifest.BackendToolchain, Tool: "npm"},
			{Name: "grok-build", Backend: manifest.BackendToolchain, Tool: "mise", Tag: "latest"},
			{Name: "node", Backend: manifest.BackendToolchain, Tool: "mise", Tag: "20"},
			{Name: "fabric", Backend: manifest.BackendToolchain, Tool: "go"},
		} {
			if b.canAdopt(pkg, info) {
				t.Errorf("canAdopt(%s/%s) = true, want false", pkg.Tool, pkg.Tag)
			}
			_, err := b.adopt(pkg, info)
			var ue *ActionUnsupportedError
			if !errors.As(err, &ue) || ue.Action != ActionAdopt {
				t.Errorf("adopt(%s/%s) err = %v, want *ActionUnsupportedError(adopt)", pkg.Tool, pkg.Tag, err)
			}
		}
	})
}

// TestGitClone_Adopt verifies pinned-tag clone adoption without fetch/reset.
func TestGitClone_Adopt(t *testing.T) {
	t.Parallel()

	pkg := manifest.Package{
		Name: "tpm", Backend: manifest.BackendGitClone,
		URL: "https://github.com/tmux-plugins/tpm", Ref: "v3.1.0", Dest: ".tmux/plugins/tpm",
	}

	t.Run("clean clone at matching tag adopts without fetch or reset", func(t *testing.T) {
		t.Parallel()
		b, fake, home := newGitCloneTest(t)
		b.receipts = tempReceipts(t)
		dest := filepath.Join(home, ".tmux", "plugins", "tpm")
		ownClone(t, fake, dest)
		fake.AddCommand("git", []string{"-C", dest, "status", "--porcelain", "--untracked-files=no"}, nil, nil)
		fake.AddCommand("git", []string{"-C", dest, "remote", "get-url", "origin"}, []byte(pkg.URL+".git\n"), nil)
		fake.AddCommand("git", []string{"-C", dest, "rev-parse", "HEAD"}, []byte("deadbeef\n"), nil)
		fake.AddCommand("git", []string{"-C", dest, "rev-parse", "--verify", "refs/tags/v3.1.0^{commit}"}, []byte("deadbeef\n"), nil)

		res, err := b.adopt(pkg, platform.Info{})
		if err != nil || res.Status != AdoptAdopted {
			t.Fatalf("adopt() = %+v, %v; want AdoptAdopted", res, err)
		}
		if ps, _ := b.state(pkg, platform.Info{}); ps.State != StateCurrent {
			t.Errorf("state = %+v, want current", ps)
		}
		for _, c := range fake.CallsSnapshot() {
			if c.Name == "git" && len(c.Args) >= 3 && (c.Args[2] == "fetch" || c.Args[2] == "reset") {
				t.Errorf("adopt ran mutating git call: %v", c.Args)
			}
		}
	})

	t.Run("dirty or mismatched tag does not adopt", func(t *testing.T) {
		t.Parallel()
		b, fake, home := newGitCloneTest(t)
		b.receipts = tempReceipts(t)
		dest := filepath.Join(home, ".tmux", "plugins", "tpm")
		ownClone(t, fake, dest)
		fake.AddCommand("git", []string{"-C", dest, "status", "--porcelain", "--untracked-files=no"}, []byte(" M tpm\n"), nil)

		res, err := b.adopt(pkg, platform.Info{})
		if err != nil || res.Status != AdoptMismatch {
			t.Fatalf("adopt(dirty) = %+v, %v; want AdoptMismatch", res, err)
		}
	})

	t.Run("unpinned ref or post_install steps are not adoptable", func(t *testing.T) {
		t.Parallel()
		b, _, _ := newGitCloneTest(t)
		unpinned := pkg
		unpinned.Ref = ""
		if b.canAdopt(unpinned, platform.Info{}) {
			t.Error("canAdopt(unpinned git-clone) = true, want false")
		}
		withPost := pkg
		withPost.PostInstall = []manifest.PostInstallStep{{Run: []string{"bin/install_plugins"}}}
		if b.canAdopt(withPost, platform.Info{}) {
			t.Error("canAdopt(git-clone with post_install) = true, want false")
		}
		_, err := b.adopt(withPost, platform.Info{})
		var ue *ActionUnsupportedError
		if !errors.As(err, &ue) || ue.Action != ActionAdopt {
			t.Errorf("adopt(git-clone with post_install) err = %v, want *ActionUnsupportedError(adopt)", err)
		}
	})
}

// TestEngine_AdoptOffPlatformAndPerformFailClosed guards the fail-closed
// invariants on Engine.Adopt (off-platform never returns AdoptAdopted) and
// Engine.Perform (ActionAdopt never silently falls through to Install).
func TestEngine_AdoptOffPlatformAndPerformFailClosed(t *testing.T) {
	t.Parallel()

	engine := Default(exectest.NewFake(), nil, "", nil)
	macOnly := manifest.Package{
		Name: "herdr-macos", Backend: manifest.BackendGitHubRelease, OS: "macos",
		Repo: "owner/herdr", Tag: "v1.0.0", SHA256: strings.Repeat("a", 64),
	}
	linuxHost := platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}

	res, err := engine.Adopt(macOnly, linuxHost)
	if err != nil {
		t.Fatalf("Engine.Adopt(off-platform) err = %v, want nil", err)
	}
	if res.Status != AdoptSkipped {
		t.Errorf("Engine.Adopt(off-platform) status = %v, want AdoptSkipped (never AdoptAdopted)", res.Status)
	}

	if err := engine.Perform(ActionAdopt, macOnly, platform.Info{OS: platform.OSMacOS, Arch: platform.ArchARM64}); err == nil {
		t.Error("Engine.Perform(ActionAdopt) error = nil, want fail-closed error")
	}
}
