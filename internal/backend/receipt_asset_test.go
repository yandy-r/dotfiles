package backend

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/httpx"
	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// stubSidecar replaces checksumFor for one test. It returns the count of
// sidecar lookups; sums maps an asset name to its published sha256, and an
// asset missing from it fails like an unreachable sidecar. Callers must not
// run in parallel: checksumFor is package-level.
func stubSidecar(t *testing.T, sums map[string]string) *int {
	t.Helper()
	calls := 0
	orig := checksumFor
	checksumFor = func(_, _, _, asset string) (string, error) {
		calls++
		sum, ok := sums[asset]
		if !ok {
			return "", errors.New("sidecar unreachable")
		}
		return sum, nil
	}
	t.Cleanup(func() { checksumFor = orig })
	return &calls
}

// newFontTest is a download-route font backend over a temp fonts directory.
// A non-empty family is what fc-list reports; "" means fc-list is absent.
func newFontTest(t *testing.T, family string) (*fontBackend, string) {
	t.Helper()
	fake := exectest.NewFake()
	if family != "" {
		fake.AddPath("fc-list", "/usr/bin/fc-list")
		fake.AddCommand("fc-list", []string{":", "family"}, []byte(family+"\n"), nil)
	}
	dir := t.TempDir()
	b := newFontBackend(fake)
	b.fontsDir = func(platform.Info) (string, error) { return dir, nil }
	b.receipts = tempReceipts(t)
	return b, dir
}

// serveFontArchives makes httpGet serve a one-font zip for every request and
// returns the zip's sha256.
func serveFontArchives(t *testing.T) string {
	t.Helper()
	archive := buildZip(t, map[string]zipEntry{"Font-Regular.ttf": {data: []byte("font"), mode: 0o644}})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(archive)
	}))
	t.Cleanup(srv.Close)
	orig := httpGet
	httpGet = func(string) (*http.Response, error) { return http.Get(srv.URL) }
	t.Cleanup(func() { httpGet = orig })
	return sha256Hex(archive)
}

var fontInfo = platform.Info{OS: platform.OSLinux, PkgMgr: platform.PkgMgrDNF, Arch: platform.ArchX86_64}

func sidecarFont(archive string) manifest.Package {
	return manifest.Package{
		Name: "mono", Backend: manifest.BackendFont, Repo: "owner/fonts", Tag: "v1", ChecksumsAsset: "SHA-256.txt",
		Font: &manifest.Font{Family: "Mono Nerd Font", Archive: archive},
	}
}

// TestFont_ArchiveChangeIsOutdatedThenUpdated is the YAN-2530 acceptance path:
// font.archive changes at the same tag, so the extract directory the new
// archive would use does not exist yet, and the family is still dotf's own.
func TestFont_ArchiveChangeIsOutdatedThenUpdated(t *testing.T) {
	for name, family := range map[string]string{"fontconfig": "Mono Nerd Font", "no fc-list": ""} {
		t.Run(name, func(t *testing.T) {
			sha := serveFontArchives(t)
			sidecar := stubSidecar(t, map[string]string{"Mono.zip": sha, "MonoNL.zip": sha})
			b, dir := newFontTest(t, family)

			if err := b.Install(sidecarFont("Mono"), fontInfo); err != nil {
				t.Fatalf("Install() error = %v", err)
			}
			*sidecar = 0
			if ps, err := b.state(sidecarFont("Mono"), fontInfo); err != nil || ps.State != StateCurrent {
				t.Fatalf("state after install = %+v, %v; want current", ps, err)
			}
			changed := sidecarFont("MonoNL")
			if ps, err := b.state(changed, fontInfo); err != nil || ps.State != StateOutdated {
				t.Fatalf("state after archive change = %+v, %v; want outdated", ps, err)
			}
			if *sidecar != 0 {
				t.Errorf("offline state fetched the sidecar %d times", *sidecar)
			}

			if err := b.Update(changed, fontInfo); err != nil {
				t.Fatalf("Update() error = %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "MonoNL", "Font-Regular.ttf")); err != nil {
				t.Errorf("new archive not extracted: %v", err)
			}
			if ps, _ := b.state(changed, fontInfo); ps.State != StateCurrent {
				t.Errorf("state after update = %+v, want current", ps)
			}
		})
	}
}

// TestFont_ArchiveChange_NotOurs: the receipt only vouches for an extract
// directory that is still there, and never for a family fontconfig lacks.
func TestFont_ArchiveChange_NotOurs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, family string
		extracted    bool
		want         InstallState
	}{
		{"extract directory gone, system copy found", "Mono Nerd Font", false, StateForeign},
		{"extract directory gone, no fc-list", "", false, StateMissing},
		{"fontconfig lacks the family", "Other Font", true, StateMissing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b, dir := newFontTest(t, tt.family)
			if tt.extracted {
				writeFontDir(t, dir, "Mono")
			}
			if err := b.receipts.write(Receipt{Package: "mono", Backend: manifest.BackendFont, Version: "v1", Asset: "Mono.zip"}); err != nil {
				t.Fatal(err)
			}
			if ps, err := b.state(sidecarFont("MonoNL"), fontInfo); err != nil || ps.State != tt.want {
				t.Errorf("state() = %+v, %v; want %s", ps, err, tt.want)
			}
		})
	}
}

func writeFontDir(t *testing.T, dir, archive string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, archive), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, archive, "a.ttf"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newGHRStateTest is a github-release backend whose "tool" binary sits at
// dotf's install location with rec as its receipt.
func newGHRStateTest(t *testing.T, lock *lockfile.Lock, rec Receipt) *githubReleaseBackend {
	t.Helper()
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "tool"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	fake := exectest.NewFake()
	fake.AddPath("tool", filepath.Join(binDir, "tool"))
	b := newGitHubReleaseBackend(fake, lock)
	b.installDir = func() (string, error) { return binDir, nil }
	b.receipts = tempReceipts(t)
	rec.Package, rec.Backend = "tool", manifest.BackendGitHubRelease
	if err := b.receipts.write(rec); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestGitHubRelease_State_Asset(t *testing.T) {
	t.Parallel()

	sha := strings.Repeat("a", 64)
	lock := &lockfile.Lock{Version: lockfile.Version, Packages: []lockfile.LockedPackage{{
		Name: "tool", Backend: "github-release", Tag: "v1",
		Artifacts: []lockfile.Artifact{{OS: "arch", Arch: "amd64", Asset: "locked.tar.gz", SHA256: sha}},
	}}}
	tests := []struct {
		name     string
		lock     *lockfile.Lock
		recorded string
		asset    string
		want     InstallState
	}{
		{"same templated asset", nil, "tool-linux-amd64.tar.gz", "tool-{{.ReleaseOS}}-{{.Arch}}.tar.gz", StateCurrent},
		{"asset changed", nil, "tool-linux-amd64.tar.gz", "tool-full-{{.ReleaseOS}}-{{.Arch}}.tar.gz", StateOutdated},
		{"receipt predates asset names", nil, "", "tool.tar.gz", StateCurrent},
		{"auto-detected asset is unknown offline", nil, "tool.tar.gz", "", StateCurrent},
		{"lock decides the asset, not the manifest", lock, "locked.tar.gz", "other.tar.gz", StateCurrent},
		{"locked asset changed", lock, "old.tar.gz", "old.tar.gz", StateOutdated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b := newGHRStateTest(t, tt.lock, Receipt{Version: "v1", SHA256: sha, Asset: tt.recorded})
			pkg := manifest.Package{Name: "tool", Backend: manifest.BackendGitHubRelease, Repo: "owner/tool", Tag: "v1", Asset: tt.asset, SHA256: sha}
			info := platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}
			if ps, err := b.state(pkg, info); err != nil || ps.State != tt.want {
				t.Errorf("state() = %+v, %v; want %s", ps, err, tt.want)
			}
		})
	}
}

// TestGitHubRelease_InstallRecordsAsset: Install stores the asset it placed.
// Not parallel: the fixture swaps httpGet.
func TestGitHubRelease_InstallRecordsAsset(t *testing.T) {
	fx := newGHRFixture(t, "v1")
	b := newGHRStateTest(t, nil, Receipt{Version: "v0"})
	pkg := manifest.Package{
		Name: "tool", Backend: manifest.BackendGitHubRelease, Repo: "owner/tool", Tag: "v1",
		Asset: "tool-{{.Arch}}.tar.gz", SHA256: sha256Hex(fx.archives["v1"]),
	}
	if err := b.Install(pkg, platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if rec, ok, err := b.receipts.read("tool"); !ok || err != nil || rec.Asset != "tool-amd64.tar.gz" {
		t.Errorf("receipt = %+v (ok %v, %v), want asset tool-amd64.tar.gz", rec, ok, err)
	}
}

// TestEngine_State_OnlineSidecar: only an engine with CheckSidecars on fetches
// a sidecar, and only when the receipt is otherwise current and no local
// checksum decides.
func TestEngine_State_OnlineSidecar(t *testing.T) {
	oldSHA, newSHA := strings.Repeat("a", 64), strings.Repeat("b", 64)
	info := platform.Info{OS: platform.OSLinux, PkgMgr: platform.PkgMgrDNF, Arch: platform.ArchX86_64}
	lock := &lockfile.Lock{Version: lockfile.Version, Packages: []lockfile.LockedPackage{{
		Name: "tool", Backend: "github-release", Tag: "v1",
		Artifacts: []lockfile.Artifact{{OS: "linux", Arch: "amd64", Asset: "tool.tar.gz", SHA256: oldSHA}},
	}}}
	ghr := manifest.Package{Name: "tool", Backend: manifest.BackendGitHubRelease, Repo: "owner/tool", Tag: "v1", Asset: "tool.tar.gz", ChecksumsAsset: "checksums.txt"}
	bumped, inline := ghr, ghr
	bumped.Tag = "v2"
	inline.SHA256 = oldSHA
	inlineFont := sidecarFont("Mono")
	inlineFont.SHA256 = oldSHA

	tests := []struct {
		name    string
		pkg     manifest.Package
		lock    *lockfile.Lock
		offline bool
		sums    map[string]string
		want    InstallState
		fetches int
		wantErr bool
	}{
		{name: "release: same checksum", pkg: ghr, sums: map[string]string{"tool.tar.gz": oldSHA}, want: StateCurrent, fetches: 1},
		{name: "release: re-published", pkg: ghr, sums: map[string]string{"tool.tar.gz": newSHA}, want: StateOutdated, fetches: 1},
		{name: "release: offline engine", pkg: ghr, offline: true, sums: map[string]string{"tool.tar.gz": newSHA}, want: StateCurrent},
		{name: "release: tag already decides", pkg: bumped, want: StateOutdated},
		{name: "release: inline checksum decides", pkg: inline, want: StateCurrent},
		{name: "release: lock decides", pkg: ghr, lock: lock, want: StateCurrent},
		{name: "release: sidecar unreachable", pkg: ghr, fetches: 1, wantErr: true},
		{name: "font: same checksum", pkg: sidecarFont("Mono"), sums: map[string]string{"Mono.zip": oldSHA}, want: StateCurrent, fetches: 1},
		{name: "font: re-published", pkg: sidecarFont("Mono"), sums: map[string]string{"Mono.zip": newSHA}, want: StateOutdated, fetches: 1},
		{name: "font: offline engine", pkg: sidecarFont("Mono"), offline: true, sums: map[string]string{"Mono.zip": newSHA}, want: StateCurrent},
		{name: "font: inline checksum decides", pkg: inlineFont, want: StateCurrent},
		{name: "font: sidecar unreachable", pkg: sidecarFont("Mono"), fetches: 1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fetches := stubSidecar(t, tt.sums)
			release := newGHRStateTest(t, tt.lock, Receipt{Version: "v1", SHA256: oldSHA, Asset: "tool.tar.gz"})
			font, dir := newFontTest(t, "Mono Nerd Font")
			writeFontDir(t, dir, "Mono")
			if err := font.receipts.write(Receipt{Package: "mono", Backend: manifest.BackendFont, Version: "v1", SHA256: oldSHA, Asset: "Mono.zip"}); err != nil {
				t.Fatal(err)
			}
			e := NewEngine(map[manifest.Backend]Backend{manifest.BackendGitHubRelease: release, manifest.BackendFont: font})
			if !tt.offline {
				e.CheckSidecars()
			}

			ps, err := e.State(tt.pkg, info)
			if (err != nil) != tt.wantErr || (!tt.wantErr && ps.State != tt.want) {
				t.Errorf("State() = %+v, %v; want %s (error %v)", ps, err, tt.want, tt.wantErr)
			}
			if *fetches != tt.fetches {
				t.Errorf("sidecar fetches = %d, want %d", *fetches, tt.fetches)
			}
		})
	}
}

// TestListReleaseAssets_HonorsDownloadContext: an auto-detected asset is
// looked up before its sidecar, so the same deadline must bound that request.
// Not parallel: it swaps httpDo and the download context.
func TestListReleaseAssets_HonorsDownloadContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	t.Cleanup(httpx.WithContext(ctx))
	orig := httpDo
	httpDo = func(r *http.Request) (*http.Response, error) {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("request is not bound to the download context")
	}
	t.Cleanup(func() { httpDo = orig })

	if _, err := listReleaseAssets("owner/tool", "v1"); !errors.Is(err, context.Canceled) {
		t.Errorf("listReleaseAssets() error = %v, want context.Canceled", err)
	}
}
