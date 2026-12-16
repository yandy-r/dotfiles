package backend

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// tempReceipts is a receipt store rooted in a per-test temp dir.
func tempReceipts(t *testing.T) receiptStore {
	t.Helper()
	dir := t.TempDir()
	return receiptStore{dir: func() (string, error) { return dir, nil }}
}

func TestReceiptStore_RoundTrip(t *testing.T) {
	t.Parallel()

	s := tempReceipts(t)
	if _, ok, err := s.read("tool"); ok || err != nil {
		t.Fatalf("read(missing) = ok %v err %v, want false nil", ok, err)
	}
	want := Receipt{Package: "tool", Backend: manifest.BackendGitHubRelease, Version: "v1.2.3", SHA256: strings.Repeat("a", 64)}
	if err := s.write(want); err != nil {
		t.Fatalf("write() error = %v", err)
	}
	got, ok, err := s.read("tool")
	if err != nil || !ok {
		t.Fatalf("read() = ok %v err %v, want true nil", ok, err)
	}
	if got.Version != want.Version || got.SHA256 != want.SHA256 || got.Backend != want.Backend || got.InstalledAt.IsZero() {
		t.Errorf("read() = %+v, want %+v with a timestamp", got, want)
	}
}

func TestReceiptStore_RejectsEscapingNames(t *testing.T) {
	t.Parallel()

	s := tempReceipts(t)
	for _, name := range []string{"", ".", "..", "../x", "a/b", `a\b`} {
		if err := s.write(Receipt{Package: name}); err == nil {
			t.Errorf("write(%q) error = nil, want invalid name", name)
		}
	}
}

func TestReceiptStore_State(t *testing.T) {
	t.Parallel()

	pkg := manifest.Package{Name: "tool", Backend: manifest.BackendGitHubRelease}
	sha := strings.Repeat("a", 64)
	tests := []struct {
		name    string
		receipt *Receipt
		corrupt bool
		want    string
		wantSHA string
		loc     location
		state   InstallState
	}{
		{name: "matching receipt", receipt: &Receipt{Version: "v2", SHA256: sha}, want: "v2", wantSHA: sha, loc: locOwned, state: StateCurrent},
		{name: "tag bumped", receipt: &Receipt{Version: "v1", SHA256: sha}, want: "v2", loc: locOwned, state: StateOutdated},
		{name: "checksum moved", receipt: &Receipt{Version: "v2", SHA256: sha}, want: "v2", wantSHA: strings.Repeat("b", 64), loc: locOwned, state: StateOutdated},
		{name: "checksum differs only in hex case", receipt: &Receipt{Version: "v2", SHA256: sha}, want: "v2", wantSHA: strings.ToUpper(sha), loc: locOwned, state: StateCurrent},
		{name: "pin added after an unverified install", receipt: &Receipt{Version: "v2"}, want: "v2", wantSHA: sha, loc: locUnknown, state: StateOutdated},
		{name: "receipt, unknowable location", receipt: &Receipt{Version: "v2"}, want: "v2", loc: locUnknown, state: StateCurrent},
		{name: "receipt, but now elsewhere", receipt: &Receipt{Version: "v2"}, want: "v2", loc: locElsewhere, state: StateForeign},
		{name: "no receipt, dotf location", want: "v2", loc: locOwned, state: StateUnknown},
		{name: "no receipt, unknowable location", want: "v2", loc: locUnknown, state: StateUnknown},
		{name: "no receipt, elsewhere", want: "v2", loc: locElsewhere, state: StateForeign},
		{name: "corrupt receipt", corrupt: true, want: "v2", loc: locOwned, state: StateUnknown},
		{name: "other backend's receipt", receipt: &Receipt{Version: "v2", Backend: manifest.BackendScriptURL}, want: "v2", loc: locOwned, state: StateUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := tempReceipts(t)
			if tt.receipt != nil {
				rec := *tt.receipt
				rec.Package = pkg.Name
				if rec.Backend == "" {
					rec.Backend = pkg.Backend
				}
				if err := s.write(rec); err != nil {
					t.Fatal(err)
				}
			}
			if tt.corrupt {
				path, _ := s.path(pkg.Name)
				_ = os.MkdirAll(filepath.Dir(path), 0o755)
				if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := s.state(pkg, receiptPin{Version: tt.want, SHA256: tt.wantSHA}, tt.loc); got.State != tt.state {
				t.Errorf("state() = %+v, want %s", got, tt.state)
			}
		})
	}
}

// ghrFixture serves one tar.gz per tag and records the requested URLs.
type ghrFixture struct {
	archives map[string][]byte // tag -> archive
	urls     []string
}

func newGHRFixture(t *testing.T, tags ...string) *ghrFixture {
	t.Helper()
	f := &ghrFixture{archives: map[string][]byte{}}
	for _, tag := range tags {
		f.archives[tag] = buildTarGz(t, map[string]tarEntry{"tool": {data: []byte("#!/bin/sh\necho " + tag + "\n"), mode: 0o755}})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(f.archives[strings.TrimPrefix(r.URL.Path, "/")])
	}))
	t.Cleanup(srv.Close)

	orig := httpGet
	httpGet = func(url string) (*http.Response, error) {
		f.urls = append(f.urls, url)
		for tag := range f.archives {
			if strings.Contains(url, "/download/"+tag+"/") {
				return http.Get(srv.URL + "/" + tag)
			}
		}
		return http.Get(srv.URL + "/missing")
	}
	t.Cleanup(func() { httpGet = orig })
	return f
}

// TestGitHubRelease_TagBumpIsOutdatedThenUpdated is the YAN-1317 acceptance
// path at the backend level: an install records a receipt, bumping the tag
// makes the package outdated, and Update downloads the new tag and records it.
// Not parallel: it swaps the package-level httpGet.
func TestGitHubRelease_TagBumpIsOutdatedThenUpdated(t *testing.T) {
	fx := newGHRFixture(t, "v1.0.0", "v2.0.0")

	home := t.TempDir()
	binDir := filepath.Join(home, ".local", "bin")
	fake := exectest.NewFake()
	fake.AddPath("tool", filepath.Join(binDir, "tool"))
	b := newGitHubReleaseBackend(fake, nil)
	b.installDir = func() (string, error) { return binDir, nil }
	b.receipts = tempReceipts(t)
	info := platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}

	pkg := manifest.Package{
		Name: "tool", Backend: manifest.BackendGitHubRelease, Repo: "owner/tool", Tag: "v1.0.0",
		Asset: "tool.tar.gz", SHA256: sha256Hex(fx.archives["v1.0.0"]),
	}
	if err := b.Install(pkg, info); err != nil {
		t.Fatalf("Install(v1) error = %v", err)
	}
	if ps, _ := b.state(pkg, info); ps.State != StateCurrent || ps.Have != "v1.0.0" {
		t.Fatalf("state after install = %+v, want current at v1.0.0", ps)
	}

	pkg.Tag, pkg.SHA256 = "v2.0.0", sha256Hex(fx.archives["v2.0.0"])
	ps, err := b.state(pkg, info)
	if err != nil || ps.State != StateOutdated || ps.Have != "v1.0.0" || ps.Want != "v2.0.0" {
		t.Fatalf("state after bump = %+v, %v; want outdated v1.0.0 -> v2.0.0", ps, err)
	}

	if err := b.Update(pkg, info); err != nil {
		t.Fatalf("Update(v2) error = %v", err)
	}
	if got := fx.urls[len(fx.urls)-1]; !strings.Contains(got, "/download/v2.0.0/tool.tar.gz") {
		t.Errorf("Update downloaded %q, want the v2.0.0 asset", got)
	}
	data, err := os.ReadFile(filepath.Join(binDir, "tool"))
	if err != nil || !strings.Contains(string(data), "v2.0.0") {
		t.Errorf("installed binary = %q, %v; want the v2.0.0 payload", data, err)
	}
	if ps, _ := b.state(pkg, info); ps.State != StateCurrent || ps.Have != "v2.0.0" {
		t.Errorf("state after update = %+v, want current at v2.0.0", ps)
	}
}

// TestGitHubRelease_StaleLock: a lock row for an older tag must never win
// over a bumped manifest tag (that silently reinstalls the old release). A
// pinned package fails closed asking for `dotf lock`; an unpinned one follows
// the manifest.
func TestGitHubRelease_StaleLock(t *testing.T) {
	fx := newGHRFixture(t, "v1.0.0", "v2.0.0")

	binDir := filepath.Join(t.TempDir(), "bin")
	lock := &lockfile.Lock{Version: lockfile.Version, Packages: []lockfile.LockedPackage{{
		Name: "tool", Backend: "github-release", Tag: "v1.0.0",
		Artifacts: []lockfile.Artifact{{OS: "arch", Arch: "amd64", Asset: "tool.tar.gz", Binary: "tool", SHA256: sha256Hex(fx.archives["v1.0.0"])}},
	}}}
	fake := exectest.NewFake()
	fake.AddPath("tool", filepath.Join(binDir, "tool"))
	b := newGitHubReleaseBackend(fake, lock)
	b.installDir = func() (string, error) { return binDir, nil }
	b.receipts = tempReceipts(t)

	pkg := manifest.Package{
		Name: "tool", Backend: manifest.BackendGitHubRelease, Repo: "owner/tool", Tag: "v2.0.0",
		Asset: "tool.tar.gz", SHA256: sha256Hex(fx.archives["v2.0.0"]),
	}
	info := platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64}
	err := b.Install(pkg, info)
	if err == nil || !strings.Contains(err.Error(), "run `dotf lock`") {
		t.Fatalf("Install(pinned, stale lock) error = %v, want fail-closed asking for dotf lock", err)
	}
	if len(fx.urls) != 0 {
		t.Errorf("downloaded %v before failing, want no download", fx.urls)
	}
	if ps, _ := b.state(pkg, info); ps.Want != "v2.0.0" {
		t.Errorf("state().Want = %q, want the manifest tag v2.0.0", ps.Want)
	}

	pkg.Class = manifest.ClassRolling
	if err := b.Install(pkg, info); err != nil {
		t.Fatalf("Install(rolling, stale lock) error = %v", err)
	}
	if got := fx.urls[len(fx.urls)-1]; !strings.Contains(got, "/download/v2.0.0/") {
		t.Errorf("Install downloaded %q, want the manifest's v2.0.0", got)
	}
}

// TestGitHubRelease_State_InlineChecksumChange: with no lock, a changed inline
// sha256 at the same tag (a re-published asset) reads as outdated.
func TestGitHubRelease_State_InlineChecksumChange(t *testing.T) {
	t.Parallel()

	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "tool"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	fake := exectest.NewFake()
	fake.AddPath("tool", filepath.Join(binDir, "tool"))
	b := newGitHubReleaseBackend(fake, nil)
	b.installDir = func() (string, error) { return binDir, nil }
	b.receipts = tempReceipts(t)
	if err := b.receipts.write(Receipt{Package: "tool", Backend: manifest.BackendGitHubRelease, Version: "v1", SHA256: strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}

	pkg := manifest.Package{Name: "tool", Backend: manifest.BackendGitHubRelease, Tag: "v1", SHA256: strings.Repeat("a", 64)}
	if ps, _ := b.state(pkg, platform.Info{}); ps.State != StateCurrent {
		t.Fatalf("state(same sha) = %+v, want current", ps)
	}
	pkg.SHA256 = strings.Repeat("b", 64)
	if ps, _ := b.state(pkg, platform.Info{}); ps.State != StateOutdated {
		t.Errorf("state(changed sha) = %+v, want outdated", ps)
	}
}

func TestGitHubRelease_State_ForeignBinary(t *testing.T) {
	t.Parallel()

	fake := exectest.NewFake()
	fake.AddPath("tool", "/usr/bin/tool") // e.g. installed by pacman
	b := newGitHubReleaseBackend(fake, nil)
	b.installDir = func() (string, error) { return t.TempDir(), nil }
	b.receipts = tempReceipts(t)

	pkg := manifest.Package{Name: "tool", Backend: manifest.BackendGitHubRelease, Tag: "v1"}
	if ps, err := b.state(pkg, platform.Info{}); err != nil || ps.State != StateForeign {
		t.Errorf("state() = %+v, %v; want foreign", ps, err)
	}
}

func TestGitClone_Update(t *testing.T) {
	t.Parallel()

	pkg := manifest.Package{Name: "tpm", Backend: manifest.BackendGitClone, URL: "https://github.com/tmux-plugins/tpm", Ref: "v3.1.0", Dest: ".tmux/plugins/tpm"}

	t.Run("clean clone fetches the ref and records it", func(t *testing.T) {
		t.Parallel()
		b, fake, home := newGitCloneTest(t)
		b.receipts = tempReceipts(t)
		dest := filepath.Join(home, ".tmux", "plugins", "tpm")
		ownClone(t, fake, dest)
		fake.AddCommand("git", []string{"-C", dest, "status", "--porcelain", "--untracked-files=no"}, nil, nil)

		if err := b.Update(pkg, platform.Info{}); err != nil {
			t.Fatalf("Update() error = %v", err)
		}
		var argvs [][]string
		for _, c := range fake.CallsSnapshot() {
			if c.Name == "git" {
				argvs = append(argvs, c.Args)
			}
		}
		wantFetch := []string{"-C", dest, "fetch", "--depth", "1", pkg.URL, "v3.1.0"}
		wantReset := []string{"-C", dest, "reset", "--hard", "FETCH_HEAD"}
		if !slices.ContainsFunc(argvs, func(a []string) bool { return slices.Equal(a, wantFetch) }) ||
			!slices.ContainsFunc(argvs, func(a []string) bool { return slices.Equal(a, wantReset) }) {
			t.Errorf("git calls = %v, want fetch %v and reset %v", argvs, wantFetch, wantReset)
		}
		if rec, ok, _ := b.receipts.read("tpm"); !ok || rec.Version != "v3.1.0" || rec.Source != pkg.URL {
			t.Errorf("receipt = %+v (ok %v), want v3.1.0 from %s", rec, ok, pkg.URL)
		}
	})

	t.Run("dirty clone is refused", func(t *testing.T) {
		t.Parallel()
		b, fake, home := newGitCloneTest(t)
		b.receipts = tempReceipts(t)
		dest := filepath.Join(home, ".tmux", "plugins", "tpm")
		ownClone(t, fake, dest)
		fake.AddCommand("git", []string{"-C", dest, "status", "--porcelain", "--untracked-files=no"}, []byte(" M tpm\n"), nil)

		err := b.Update(pkg, platform.Info{})
		if _, ok := err.(*GitCloneDirtyError); !ok {
			t.Fatalf("Update() error = %v, want *GitCloneDirtyError", err)
		}
		for _, c := range fake.CallsSnapshot() {
			if c.Name == "git" && slices.Contains(c.Args, "reset") {
				t.Errorf("dirty clone was reset: %v", c.Args)
			}
		}
	})

	t.Run("dest inside another work tree is refused", func(t *testing.T) {
		t.Parallel()
		b, fake, home := newGitCloneTest(t)
		b.receipts = tempReceipts(t)
		dest := filepath.Join(home, ".tmux", "plugins", "tpm")
		if err := os.MkdirAll(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		// git walks up to the enclosing $HOME repository.
		fake.AddCommand("git", []string{"-C", dest, "rev-parse", "--show-toplevel"}, []byte(home+"\n"), nil)

		err := b.Update(pkg, platform.Info{})
		if err == nil || !strings.Contains(err.Error(), "not its own git clone") {
			t.Fatalf("Update() error = %v, want refusal", err)
		}
		for _, c := range fake.CallsSnapshot() {
			if c.Name == "git" && (slices.Contains(c.Args, "reset") || slices.Contains(c.Args, "fetch")) {
				t.Errorf("enclosing repo was touched: %v", c.Args)
			}
		}
	})

	t.Run("unchanged checkout skips post_install", func(t *testing.T) {
		t.Parallel()
		b, fake, home := newGitCloneTest(t)
		b.receipts = tempReceipts(t)
		dest := filepath.Join(home, ".tmux", "plugins", "tpm")
		ownClone(t, fake, dest)
		fake.AddCommand("git", []string{"-C", dest, "status", "--porcelain", "--untracked-files=no"}, nil, nil)
		fake.AddCommand("git", []string{"-C", dest, "rev-parse", "HEAD"}, []byte("abc123\n"), nil)
		withStep := pkg
		withStep.PostInstall = []manifest.PostInstallStep{{Run: []string{"bin/install_plugins"}}}
		ranPostInstall := func(from int) bool {
			for _, c := range fake.CallsSnapshot()[from:] {
				if strings.HasSuffix(c.Name, "install_plugins") {
					return true
				}
			}
			return false
		}

		// No receipt yet (e.g. the last post_install failed): retried even
		// though HEAD did not move.
		if err := b.Update(withStep, platform.Info{}); err != nil {
			t.Fatalf("Update() error = %v", err)
		}
		if !ranPostInstall(0) {
			t.Fatal("post_install did not run without a current receipt")
		}

		// Receipt now current and HEAD unchanged: skipped.
		mark := len(fake.CallsSnapshot())
		if err := b.Update(withStep, platform.Info{}); err != nil {
			t.Fatalf("Update() error = %v", err)
		}
		if ranPostInstall(mark) {
			t.Error("post_install ran although HEAD did not move and the receipt is current")
		}
	})
}

// ownClone makes dest a real directory that git reports as its own top level.
func ownClone(t *testing.T, fake *exectest.Fake, dest string) {
	t.Helper()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	fake.AddCommand("git", []string{"-C", dest, "rev-parse", "--show-toplevel"}, []byte(dest+"\n"), nil)
}
