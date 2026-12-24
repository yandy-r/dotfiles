package backend

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

var multiInfo = platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}

// multiFixture is a backend with temp install, receipt and cache dirs, and a
// package whose archive is served locally. Tests using it are not parallel: it
// swaps the package-level httpGet.
type multiFixture struct {
	b         *githubReleaseBackend
	fake      *exectest.Fake
	pkg       manifest.Package
	binDir    string
	downloads int
}

// newMultiFixture serves an archive holding files (path -> payload) for a "uv"
// package that also installs "uvx".
func newMultiFixture(t *testing.T, files map[string]string) *multiFixture {
	t.Helper()
	entries := map[string]tarEntry{}
	for name, body := range files {
		entries[name] = tarEntry{data: []byte(body), mode: 0o755}
	}
	archive := buildTarGz(t, entries)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive) }))
	t.Cleanup(srv.Close)

	f := &multiFixture{fake: exectest.NewFake(), binDir: filepath.Join(t.TempDir(), "bin")}
	orig := httpGet
	httpGet = func(string) (*http.Response, error) {
		f.downloads++
		return http.Get(srv.URL)
	}
	t.Cleanup(func() { httpGet = orig })

	f.b = newGitHubReleaseBackend(f.fake, nil)
	f.b.installDir = func() (string, error) { return f.binDir, nil }
	f.b.receipts = tempReceipts(t)
	f.b.hashCache = tempHashCache(t)
	f.pkg = manifest.Package{
		Name: "uv", Backend: manifest.BackendGitHubRelease, Repo: "owner/uv", Tag: "v1.0.0",
		Asset: "uv.tar.gz", Binary: "uv", ExtraBinaries: []string{"uvx"}, SHA256: sha256Hex(archive),
	}
	return f
}

func (f *multiFixture) write(t *testing.T, name, body string) {
	t.Helper()
	if err := os.MkdirAll(f.binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.binDir, name), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// assertBins checks the install dir holds exactly want, all executable.
func (f *multiFixture) assertBins(t *testing.T, want map[string]string) {
	t.Helper()
	entries, err := os.ReadDir(f.binDir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != len(want) {
		t.Errorf("install dir holds %v, want %d files", entries, len(want))
	}
	for name, body := range want {
		path := filepath.Join(f.binDir, name)
		got, err := os.ReadFile(path)
		if err != nil || string(got) != body {
			t.Errorf("%s = %q, %v; want %q", name, got, err, body)
			continue
		}
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o755 {
			t.Errorf("%s mode = %v, want 0755", name, fi.Mode().Perm())
		}
	}
}

var uvArchive = map[string]string{
	"uv-x86_64/uv":     "#!/bin/sh\necho uv\n",
	"uv-x86_64/uvx":    "#!/bin/sh\necho uvx\n",
	"uv-x86_64/README": "docs",
}

var uvInstalled = map[string]string{"uv": uvArchive["uv-x86_64/uv"], "uvx": uvArchive["uv-x86_64/uvx"]}

func TestGitHubRelease_ExtraBinaries_Install(t *testing.T) {
	f := newMultiFixture(t, uvArchive)
	if err := f.b.Install(f.pkg, multiInfo); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	f.assertBins(t, uvInstalled)
	if f.downloads != 1 {
		t.Errorf("downloads = %d, want 1 archive for both binaries", f.downloads)
	}
}

// TestGitHubRelease_ExtraBinaries_ChecksumCoversAll: a wrong archive checksum,
// from the manifest or the lock, installs neither binary.
func TestGitHubRelease_ExtraBinaries_ChecksumCoversAll(t *testing.T) {
	bad := strings.Repeat("0", 64)
	t.Run("manifest sha256", func(t *testing.T) {
		f := newMultiFixture(t, uvArchive)
		f.pkg.SHA256 = bad
		if err := f.b.Install(f.pkg, multiInfo); err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
			t.Fatalf("Install() error = %v, want SHA256 mismatch", err)
		}
		f.assertBins(t, nil)
	})
	t.Run("lock sha256", func(t *testing.T) {
		f := newMultiFixture(t, uvArchive)
		f.b.lock = &lockfile.Lock{Version: lockfile.Version, Packages: []lockfile.LockedPackage{{
			Name: "uv", Backend: "github-release", Tag: "v1.0.0",
			Artifacts: []lockfile.Artifact{{OS: "arch", Arch: "amd64", Asset: "uv.tar.gz", Binary: "uv", SHA256: bad}},
		}}}
		if err := f.b.Install(f.pkg, multiInfo); err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
			t.Fatalf("Install() error = %v, want SHA256 mismatch", err)
		}
		f.assertBins(t, nil)
	})
}

// TestGitHubRelease_ExtraBinaries_MissingFromArchive: an archive without one of
// the binaries fails before anything is installed. The single-file cases must
// not fall back to installing one file under both names.
func TestGitHubRelease_ExtraBinaries_MissingFromArchive(t *testing.T) {
	for _, tt := range []struct {
		name    string
		files   map[string]string
		missing string
	}{
		{"extra, several files", map[string]string{"uv": "x", "README": "docs"}, `"uvx"`},
		{"extra, single file", map[string]string{"uv": "x"}, `"uvx"`},
		{"primary, single file", map[string]string{"uvx": "x"}, `"uv"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newMultiFixture(t, tt.files)
			if err := f.b.Install(f.pkg, multiInfo); err == nil || !strings.Contains(err.Error(), tt.missing) {
				t.Fatalf("Install() error = %v, want one naming %s", err, tt.missing)
			}
			f.assertBins(t, nil)
		})
	}
}

// TestGitHubRelease_ExtraBinaries_BlockedDestination: a directory in the way of
// either binary fails before the other is placed, so the next run retries.
func TestGitHubRelease_ExtraBinaries_BlockedDestination(t *testing.T) {
	for blocked, other := range map[string]string{"uv": "uvx", "uvx": "uv"} {
		t.Run(blocked, func(t *testing.T) {
			f := newMultiFixture(t, uvArchive)
			if err := os.MkdirAll(filepath.Join(f.binDir, blocked), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := f.b.Install(f.pkg, multiInfo); err == nil || !strings.Contains(err.Error(), "is a directory") {
				t.Fatalf("Install() error = %v, want the blocked destination", err)
			}
			if _, err := os.Stat(filepath.Join(f.binDir, other)); !os.IsNotExist(err) {
				t.Errorf("%s stat err = %v, want not installed", other, err)
			}
		})
	}
}

func TestGitHubRelease_ExtraBinaries_InstalledNeedsAll(t *testing.T) {
	f := newMultiFixture(t, uvArchive)
	f.fake.AddPath("uv", "/usr/bin/uv")
	if ok, err := f.b.Installed(f.pkg, multiInfo); ok || err != nil {
		t.Errorf("Installed(uv only) = %v, %v; want false", ok, err)
	}
	f.fake.AddPath("uvx", "/usr/bin/uvx")
	if ok, err := f.b.Installed(f.pkg, multiInfo); !ok || err != nil {
		t.Errorf("Installed(uv, uvx) = %v, %v; want true", ok, err)
	}
}

// TestGitHubRelease_ExtraBinaries_State covers a host that has uv without dotf's
// uvx, as a dotf from before extra_binaries left it.
func TestGitHubRelease_ExtraBinaries_State(t *testing.T) {
	tests := []struct {
		name     string
		owned    []string // files in dotf's install dir
		pathOnly []string // on PATH elsewhere
		receipt  bool
		want     InstallState
	}{
		{"both owned", []string{"uv", "uvx"}, nil, true, StateCurrent},
		{"no uvx anywhere", []string{"uv"}, nil, true, StateOutdated},
		{"another uvx on PATH", []string{"uv"}, []string{"uvx"}, true, StateOutdated},
		{"no uvx, no receipt", []string{"uv"}, nil, false, StateUnknown},
		{"foreign pair", nil, []string{"uv", "uvx"}, false, StateForeign},
		{"foreign uv alone", nil, []string{"uv"}, false, StateMissing},
		{"uvx alone", []string{"uvx"}, nil, true, StateMissing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newMultiFixture(t, uvArchive)
			for _, name := range tt.owned {
				f.write(t, name, uvInstalled[name])
				f.fake.AddPath(name, filepath.Join(f.binDir, name))
			}
			for _, name := range tt.pathOnly {
				f.fake.AddPath(name, "/usr/bin/"+name)
			}
			if tt.receipt {
				if err := f.b.receipts.write(Receipt{Package: "uv", Backend: f.pkg.Backend, Version: "v1.0.0", SHA256: f.pkg.SHA256, Asset: f.pkg.Asset}); err != nil {
					t.Fatal(err)
				}
			}
			if ps, err := f.b.state(f.pkg, multiInfo); err != nil || ps.State != tt.want {
				t.Errorf("state() = %+v, %v; want %s", ps, err, tt.want)
			}
		})
	}
}

func TestGitHubRelease_ExtraBinaries_Adopt(t *testing.T) {
	t.Run("all match, then from cache", func(t *testing.T) {
		f := newMultiFixture(t, uvArchive)
		for name, body := range uvInstalled {
			f.write(t, name, body)
		}
		for i := range 2 {
			if res, err := f.b.adopt(f.pkg, multiInfo); err != nil || res.Status != AdoptAdopted {
				t.Fatalf("adopt() #%d = %+v, %v; want adopted", i+1, res, err)
			}
		}
		if f.downloads != 1 {
			t.Errorf("downloads = %d, want 1 (second adopt uses the hash cache)", f.downloads)
		}
	})

	t.Run("extra differs", func(t *testing.T) {
		f := newMultiFixture(t, uvArchive)
		f.write(t, "uv", uvInstalled["uv"])
		f.write(t, "uvx", "tampered")
		for i := range 2 { // downloaded, then cached
			res, err := f.b.adopt(f.pkg, multiInfo)
			if err != nil || res.Status != AdoptMismatch || !strings.Contains(res.Reason, `"uvx"`) {
				t.Fatalf("adopt() #%d = %+v, %v; want a uvx mismatch", i+1, res, err)
			}
		}
		if _, ok, _ := f.b.receipts.read("uv"); ok {
			t.Error("mismatch recorded a receipt")
		}
	})

	t.Run("extra missing", func(t *testing.T) {
		f := newMultiFixture(t, uvArchive)
		f.write(t, "uv", uvInstalled["uv"])
		res, err := f.b.adopt(f.pkg, multiInfo)
		if err != nil || res.Status != AdoptMismatch || !strings.Contains(res.Reason, `"uvx" not found`) {
			t.Fatalf("adopt() = %+v, %v; want uvx not found", res, err)
		}
		if f.downloads != 0 {
			t.Errorf("downloads = %d, want 0", f.downloads)
		}
	})

	t.Run("update adds the missing extra", func(t *testing.T) {
		f := newMultiFixture(t, uvArchive)
		f.write(t, "uv", uvInstalled["uv"])
		if adopted, err := f.b.updateOrAdopt(f.pkg, multiInfo); err != nil || adopted {
			t.Fatalf("updateOrAdopt() = %v, %v; want replaced", adopted, err)
		}
		f.assertBins(t, uvInstalled)
	})
}
