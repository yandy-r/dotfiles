package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/platform"
)

func lockSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// lockTestManifest is a synthetic manifest whose pinnable set is a single
// checksummed script-url (resolved against the test server), alongside a
// rolling script-url and a managed pkg that must be excluded from the lock.
func lockTestManifest(serverURL string) string {
	return fmt.Sprintf(`[[package]]
name = "pinnedtool"
backend = "script-url"
url = "%s/pinned.sh"
sha256 = "%s"

[[package]]
name = "starship"
backend = "script-url"
url = "%s/rolling.sh"

[[package]]
name = "git"
backend = "pkg"
names = { pacman = "git", apt = "git", dnf = "git", zypper = "git", homebrew = "git" }
`, serverURL, strings.Repeat("a", 64), serverURL)
}

// lockTestServer serves the pinned/rolling installer payloads over HTTPS (the
// manifest requires an https script-url); pinnedBody is a pointer so a test can
// mutate it between --check runs to simulate drift. It points http.DefaultClient
// at the server's trusting client for the test's duration so the backend's
// default http.Get accepts the self-signed cert.
func lockTestServer(t *testing.T, pinnedBody *[]byte) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/pinned.sh":
			_, _ = w.Write(*pinnedBody)
		case "/rolling.sh":
			_, _ = w.Write([]byte("#!/bin/sh\necho rolling\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	prev := http.DefaultClient
	http.DefaultClient = srv.Client()
	t.Cleanup(func() { http.DefaultClient = prev })

	return srv
}

func writeLockManifest(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "packages.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	return path
}

func TestRunLock_WritesPinnableOnly(t *testing.T) {
	pinned := []byte("#!/bin/sh\necho pinned\n")
	body := pinned
	srv := lockTestServer(t, &body)
	defer srv.Close()

	repoRoot := t.TempDir()
	t.Setenv("DOTFILES_ROOT", repoRoot)
	manifestPath := writeLockManifest(t, lockTestManifest(srv.URL))

	var out, errb bytes.Buffer
	code := runLock([]string{"--manifest", manifestPath}, &out, &errb, exectest.NewFake())
	if code != 0 {
		t.Fatalf("runLock() code = %d, want 0 (stderr=%q)", code, errb.String())
	}

	// The lock lands next to the --manifest, where install/apply read it, and
	// the repo's committed manifest/dotf.lock is untouched (YAN-1298).
	data, err := os.ReadFile(lockfile.SiblingPath(manifestPath))
	if err != nil {
		t.Fatalf("reading written lock: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "manifest", "dotf.lock")); !os.IsNotExist(err) {
		t.Errorf("repo manifest/dotf.lock stat err = %v, want not-exist (lock --manifest must not write it)", err)
	}
	l, err := lockfile.Parse(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("Parse(written lock) error = %v\n%s", err, data)
	}

	if _, ok := l.Package("pinnedtool"); !ok {
		t.Error("lock missing pinnedtool")
	}
	if _, ok := l.Package("starship"); ok {
		t.Error("lock includes rolling starship, want it excluded")
	}
	if _, ok := l.Package("git"); ok {
		t.Error("lock includes managed git, want it excluded")
	}
	art, ok := l.Artifact("pinnedtool", "", "")
	if !ok {
		t.Fatal("lock missing pinnedtool artifact")
	}
	if art.SHA256 != lockSHA(pinned) {
		t.Errorf("locked sha = %q, want %q", art.SHA256, lockSHA(pinned))
	}
	if !strings.Contains(out.String(), "locked=pinnedtool") {
		t.Errorf("stdout = %q, want it to name the locked package", out.String())
	}
}

func TestRunLock_EmbeddedFontIsManaged(t *testing.T) {
	t.Setenv("DOTF_MANIFEST", "")
	t.Setenv("DOTF_DESKTOP", "0")

	var out, errb bytes.Buffer
	args := []string{"--no-user-config", "--dry-run", "--only", "jetbrains-mono-nerd-font", "--platform", "wsl/amd64"}
	if code := runLock(args, &out, &errb, exectest.NewFake()); code != 0 {
		t.Fatalf("runLock() code = %d, want 0 (stderr=%q)", code, errb.String())
	}
	if got, want := out.String(), "dry-run=true\nlocked=\n"; got != want {
		t.Errorf("runLock() output = %q, want %q for a managed font", got, want)
	}
}

func TestRunLock_CheckDrift(t *testing.T) {
	pinned := []byte("#!/bin/sh\necho v1\n")
	body := pinned
	srv := lockTestServer(t, &body)
	defer srv.Close()

	repoRoot := t.TempDir()
	t.Setenv("DOTFILES_ROOT", repoRoot)
	manifestPath := writeLockManifest(t, lockTestManifest(srv.URL))

	// Seed the committed lock.
	if code := runLock([]string{"--manifest", manifestPath}, &bytes.Buffer{}, &bytes.Buffer{}, exectest.NewFake()); code != 0 {
		t.Fatalf("seeding runLock() code = %d, want 0", code)
	}

	// --check against the current server is clean.
	var out, errb bytes.Buffer
	if code := runLock([]string{"--manifest", manifestPath, "--check"}, &out, &errb, exectest.NewFake()); code != 0 {
		t.Fatalf("check (current) code = %d, want 0 (stderr=%q)", code, errb.String())
	}
	if !strings.Contains(out.String(), "check=current") {
		t.Errorf("check stdout = %q, want check=current", out.String())
	}
	// Nothing was written differently.
	before, _ := os.ReadFile(lockfile.SiblingPath(manifestPath))

	// Mutate the served payload: the resolved sha now drifts from the committed one.
	body = []byte("#!/bin/sh\necho v2-changed\n")

	out.Reset()
	errb.Reset()
	if code := runLock([]string{"--manifest", manifestPath, "--check"}, &out, &errb, exectest.NewFake()); code != 1 {
		t.Fatalf("check (drift) code = %d, want 1 (stderr=%q)", code, errb.String())
	}
	if !strings.Contains(out.String(), "check=drift") {
		t.Errorf("drift stdout = %q, want check=drift", out.String())
	}
	after, _ := os.ReadFile(lockfile.SiblingPath(manifestPath))
	if string(before) != string(after) {
		t.Error("--check wrote to the lock file, want no write")
	}
}

func TestRunLock_JSON(t *testing.T) {
	pinned := []byte("#!/bin/sh\necho json\n")
	body := pinned
	srv := lockTestServer(t, &body)
	defer srv.Close()

	t.Setenv("DOTFILES_ROOT", t.TempDir())
	manifestPath := writeLockManifest(t, lockTestManifest(srv.URL))

	var out, errb bytes.Buffer
	code := runLock([]string{"--manifest", manifestPath, "--json"}, &out, &errb, exectest.NewFake())
	if code != 0 {
		t.Fatalf("runLock(--json) code = %d, want 0 (stderr=%q)", code, errb.String())
	}

	var rep lockReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decoding --json output: %v\n%s", err, out.String())
	}
	if rep.Command != "lock" {
		t.Errorf("report command = %q, want lock", rep.Command)
	}
	if len(rep.Packages) != 1 {
		t.Fatalf("report packages = %d, want 1 (pinnable only)", len(rep.Packages))
	}
	p := rep.Packages[0]
	if p.Name != "pinnedtool" || p.Backend != "script-url" || p.URL != srv.URL+"/pinned.sh" {
		t.Errorf("report package = %+v, want pinnedtool script-url with url", p)
	}
	if len(p.Artifacts) != 1 || p.Artifacts[0].SHA256 != lockSHA(pinned) {
		t.Errorf("report artifacts = %+v, want one with the resolved sha", p.Artifacts)
	}
}

func TestRunLock_OnlyDryRunWritesNothing(t *testing.T) {
	pinned := []byte("#!/bin/sh\necho only\n")
	body := pinned
	srv := lockTestServer(t, &body)
	defer srv.Close()

	repoRoot := t.TempDir()
	t.Setenv("DOTFILES_ROOT", repoRoot)
	manifestPath := writeLockManifest(t, lockTestManifest(srv.URL))

	var out, errb bytes.Buffer
	code := runLock([]string{"--manifest", manifestPath, "--only", "pinnedtool", "--dry-run"}, &out, &errb, exectest.NewFake())
	if code != 0 {
		t.Fatalf("runLock(--only --dry-run) code = %d, want 0 (stderr=%q)", code, errb.String())
	}
	if !strings.Contains(out.String(), "dry-run=true") || !strings.Contains(out.String(), "locked=pinnedtool") {
		t.Errorf("dry-run stdout = %q, want dry-run=true and locked=pinnedtool", out.String())
	}
	if _, err := os.Stat(lockfile.SiblingPath(manifestPath)); !os.IsNotExist(err) {
		t.Errorf("--dry-run wrote a lock file, want none")
	}
}

// lockTestManifestTwoPinned adds a second pinnable script-url pointing at a path
// the test server 404s (/dead.sh), so one package resolves and one fails.
func lockTestManifestTwoPinned(serverURL string) string {
	return fmt.Sprintf(`[[package]]
name = "pinnedtool"
backend = "script-url"
url = "%s/pinned.sh"
sha256 = "%s"

[[package]]
name = "deadtool"
backend = "script-url"
url = "%s/dead.sh"
sha256 = "%s"
`, serverURL, strings.Repeat("a", 64), serverURL, strings.Repeat("b", 64))
}

// TestRunLock_DryRunJSON asserts --dry-run --json emits valid JSON (the --json
// format wins over --dry-run's text) and writes no lock file.
func TestRunLock_DryRunJSON(t *testing.T) {
	body := []byte("#!/bin/sh\necho j\n")
	srv := lockTestServer(t, &body)
	defer srv.Close()

	repoRoot := t.TempDir()
	t.Setenv("DOTFILES_ROOT", repoRoot)
	manifestPath := writeLockManifest(t, lockTestManifest(srv.URL))

	var out, errb bytes.Buffer
	code := runLock([]string{"--manifest", manifestPath, "--dry-run", "--json"}, &out, &errb, exectest.NewFake())
	if code != 0 {
		t.Fatalf("runLock(--dry-run --json) code = %d, want 0 (stderr=%q)", code, errb.String())
	}
	var rep lockReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("--dry-run --json did not emit JSON: %v\n%s", err, out.String())
	}
	if rep.Command != "lock" {
		t.Errorf("report command = %q, want lock", rep.Command)
	}
	if _, err := os.Stat(lockfile.SiblingPath(manifestPath)); !os.IsNotExist(err) {
		t.Errorf("--dry-run --json wrote a lock file, want none")
	}
}

// TestRunLock_CheckRejectsOnlySkip asserts --check with --only/--skip is a usage
// error (a scoped check would false-drift against the full committed lock).
func TestRunLock_CheckRejectsOnlySkip(t *testing.T) {
	manifestPath := writeLockManifest(t, `[[package]]
name = "git"
backend = "pkg"
names = { pacman = "git", apt = "git", dnf = "git", zypper = "git", homebrew = "git" }
`)
	var out, errb bytes.Buffer
	code := runLock([]string{"--manifest", manifestPath, "--check", "--only", "git"}, &out, &errb, exectest.NewFake())
	if code != 2 {
		t.Fatalf("runLock(--check --only) code = %d, want 2", code)
	}
	if !strings.Contains(errb.String(), "--check cannot be combined with --only/--skip") {
		t.Errorf("stderr = %q, want the --check/--only conflict message", errb.String())
	}
}

// TestRunLock_CheckErrorOnResolutionFailure asserts --check reports a distinct
// error verdict (not false drift) when resolution fails for a package.
func TestRunLock_CheckErrorOnResolutionFailure(t *testing.T) {
	body := []byte("#!/bin/sh\necho x\n")
	srv := lockTestServer(t, &body)
	defer srv.Close()

	t.Setenv("DOTFILES_ROOT", t.TempDir())
	// deadtool resolves against /dead.sh (404), so resolution fails.
	manifestPath := writeLockManifest(t, lockTestManifestTwoPinned(srv.URL))

	var out, errb bytes.Buffer
	code := runLock([]string{"--manifest", manifestPath, "--check"}, &out, &errb, exectest.NewFake())
	if code != 1 {
		t.Fatalf("runLock(--check, resolution fails) code = %d, want 1 (stderr=%q)", code, errb.String())
	}
	if !strings.Contains(out.String(), "check=error") {
		t.Errorf("stdout = %q, want check=error (not false drift)", out.String())
	}
	if strings.Contains(out.String(), "check=drift") {
		t.Errorf("stdout = %q, must not report drift on a resolution failure", out.String())
	}
}

// TestRunLock_PartialFailureExits1 asserts the non-fatal per-package failure
// path: a dead pinnable is summarized as failed (exit 1) but the good pinnable
// is still recorded, and the failed one carries no lock entry.
func TestRunLock_PartialFailureExits1(t *testing.T) {
	pinned := []byte("#!/bin/sh\necho ok\n")
	body := pinned
	srv := lockTestServer(t, &body)
	defer srv.Close()

	repoRoot := t.TempDir()
	t.Setenv("DOTFILES_ROOT", repoRoot)
	manifestPath := writeLockManifest(t, lockTestManifestTwoPinned(srv.URL))

	var out, errb bytes.Buffer
	code := runLock([]string{"--manifest", manifestPath}, &out, &errb, exectest.NewFake())
	if code != 1 {
		t.Fatalf("runLock() code = %d, want 1 on a partial failure (stderr=%q)", code, errb.String())
	}
	if !strings.Contains(errb.String(), "failed=1") || !strings.Contains(errb.String(), "deadtool") {
		t.Errorf("stderr = %q, want failed=1 naming deadtool", errb.String())
	}

	data, err := os.ReadFile(lockfile.SiblingPath(manifestPath))
	if err != nil {
		t.Fatalf("reading written lock: %v", err)
	}
	l, err := lockfile.Parse(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("Parse(written lock) error = %v\n%s", err, data)
	}
	if _, ok := l.Package("pinnedtool"); !ok {
		t.Error("lock missing the good pinnedtool despite the partial failure")
	}
	if _, ok := l.Package("deadtool"); ok {
		t.Error("lock includes deadtool, which failed to resolve")
	}
}

// TestRunLock_MultiPlatformDedup asserts multiple --platform targets over a
// platform-agnostic script-url pin collapse to a single "any" artifact.
func TestRunLock_MultiPlatformDedup(t *testing.T) {
	body := []byte("#!/bin/sh\necho m\n")
	srv := lockTestServer(t, &body)
	defer srv.Close()

	t.Setenv("DOTFILES_ROOT", t.TempDir())
	manifestPath := writeLockManifest(t, lockTestManifest(srv.URL))

	var out, errb bytes.Buffer
	code := runLock([]string{"--manifest", manifestPath, "--only", "pinnedtool",
		"--platform", "linux/amd64", "--platform", "macos/arm64", "--dry-run"}, &out, &errb, exectest.NewFake())
	if code != 0 {
		t.Fatalf("runLock(multi --platform) code = %d, want 0 (stderr=%q)", code, errb.String())
	}
	if n := strings.Count(out.String(), "artifact.pinnedtool.any="); n != 1 {
		t.Errorf("artifact.pinnedtool.any lines = %d, want exactly 1 (dedup across targets)\n%s", n, out.String())
	}
}

// TestRunLock_InvalidPlatform asserts a malformed --platform is a usage error.
func TestRunLock_InvalidPlatform(t *testing.T) {
	manifestPath := writeLockManifest(t, `[[package]]
name = "git"
backend = "pkg"
names = { pacman = "git", apt = "git", dnf = "git", zypper = "git", homebrew = "git" }
`)
	var out, errb bytes.Buffer
	code := runLock([]string{"--manifest", manifestPath, "--platform", "notslashed"}, &out, &errb, exectest.NewFake())
	if code != 2 {
		t.Fatalf("runLock(--platform notslashed) code = %d, want 2", code)
	}
	if !strings.Contains(errb.String(), "want os/arch") {
		t.Errorf("stderr = %q, want the os/arch usage hint", errb.String())
	}
}

func TestParsePlatform(t *testing.T) {
	ok, err := parsePlatform("linux/amd64")
	if err != nil {
		t.Fatalf("parsePlatform(linux/amd64) error = %v, want nil", err)
	}
	if string(ok.OS) != "linux" || string(ok.Arch) != "x86_64" {
		t.Errorf("parsePlatform(linux/amd64) = %+v, want os=linux arch=x86_64", ok)
	}
	for _, bad := range []string{"", "linux", "/amd64", "linux/"} {
		if _, err := parsePlatform(bad); err == nil {
			t.Errorf("parsePlatform(%q) error = nil, want an error", bad)
		}
	}
}

// TestRunLock_PinnedCustomScriptNotLockable asserts a pinned custom-script (a
// non-lockable backend) surfaces as a non-fatal resolution failure.
func TestRunLock_PinnedCustomScriptNotLockable(t *testing.T) {
	t.Setenv("DOTFILES_ROOT", t.TempDir())
	manifestPath := writeLockManifest(t, `[[package]]
name = "weird"
backend = "custom-script"
script = "bin/install-weird.sh"
class = "pinned"
justification = "hand-pinned in the script"
`)
	var out, errb bytes.Buffer
	code := runLock([]string{"--manifest", manifestPath}, &out, &errb, exectest.NewFake())
	if code != 1 {
		t.Fatalf("runLock(pinned custom-script) code = %d, want 1 (stderr=%q)", code, errb.String())
	}
	if !strings.Contains(errb.String(), "not lockable") {
		t.Errorf("stderr = %q, want a 'not lockable' failure", errb.String())
	}
}

// TestRunLock_CheckMissingLockIsDrift asserts --check against a repo with no
// committed lock (fresh repo / first CI gate) reports drift and writes nothing.
func TestRunLock_CheckMissingLockIsDrift(t *testing.T) {
	body := []byte("#!/bin/sh\necho fresh\n")
	srv := lockTestServer(t, &body)
	defer srv.Close()

	repoRoot := t.TempDir()
	t.Setenv("DOTFILES_ROOT", repoRoot)
	manifestPath := writeLockManifest(t, lockTestManifest(srv.URL))

	var out, errb bytes.Buffer
	code := runLock([]string{"--manifest", manifestPath, "--check"}, &out, &errb, exectest.NewFake())
	if code != 1 {
		t.Fatalf("runLock(--check, no committed lock) code = %d, want 1 (stderr=%q)", code, errb.String())
	}
	if !strings.Contains(out.String(), "check=drift") {
		t.Errorf("stdout = %q, want check=drift", out.String())
	}
	if _, err := os.Stat(lockfile.SiblingPath(manifestPath)); !os.IsNotExist(err) {
		t.Errorf("--check wrote a lock file, want none")
	}
}

// TestWriteLockText_Tokens asserts the greppable artifact lines: a per-(os,arch)
// github-release token renders as os/arch, a platform-agnostic script-url pin as
// "any".
func TestWriteLockText_Tokens(t *testing.T) {
	lock := &lockfile.Lock{
		Version: lockfile.Version,
		Packages: []lockfile.LockedPackage{
			{Name: "ghtool", Backend: "github-release", Tag: "v1", Artifacts: []lockfile.Artifact{
				{OS: "linux", Arch: "amd64", Asset: "ghtool.tar.gz", Binary: "ghtool", SHA256: strings.Repeat("c", 64)},
			}},
			{Name: "scripttool", Backend: "script-url", URL: "https://x/i.sh", Artifacts: []lockfile.Artifact{
				{SHA256: strings.Repeat("d", 64)},
			}},
		},
	}
	var buf bytes.Buffer
	if err := writeLockText(&buf, lock, false); err != nil {
		t.Fatalf("writeLockText() error = %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"locked=ghtool,scripttool",
		"artifact.ghtool.linux/amd64=" + strings.Repeat("c", 64),
		"artifact.scripttool.any=" + strings.Repeat("d", 64),
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeLockText output missing %q\n%s", want, out)
		}
	}
}

// TestRunInstall_VerifiesLockedChecksum proves install actually consults the
// committed lock: a lock seeded with a wrong sha for a pinnable script-url makes
// Install fail on the checksum mismatch and installs nothing.
func TestRunInstall_VerifiesLockedChecksum(t *testing.T) {
	body := []byte("#!/bin/sh\necho payload\n")
	srv := lockTestServer(t, &body)
	defer srv.Close()

	dir := t.TempDir()
	t.Setenv("DOTFILES_ROOT", dir)
	manifestPath := filepath.Join(dir, "packages.toml")
	if err := os.WriteFile(manifestPath, []byte(lockTestManifest(srv.URL)), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	// Seed the sibling lock with a WRONG sha for pinnedtool.
	seed := fmt.Sprintf(`version = 1

[[package]]
name = "pinnedtool"
backend = "script-url"
url = "%s/pinned.sh"

[[package.artifact]]
sha256 = "%s"
`, srv.URL, strings.Repeat("e", 64))
	if err := os.WriteFile(filepath.Join(dir, "dotf.lock"), []byte(seed), 0o644); err != nil {
		t.Fatalf("write seed lock: %v", err)
	}

	var out, errb bytes.Buffer
	code := runInstall([]string{"--manifest", manifestPath, "--only", "pinnedtool"}, &out, &errb, exectest.NewFake())
	if code != 1 {
		t.Fatalf("runInstall() code = %d, want 1 (locked-sha mismatch); stderr=%q", code, errb.String())
	}
	if !strings.Contains(errb.String(), "failed=1") {
		t.Errorf("stderr = %q, want failed=1 from the locked-sha mismatch", errb.String())
	}
	if !strings.Contains(errb.String(), "SHA256 mismatch") {
		t.Errorf("stderr = %q, want the SHA256 mismatch diagnostic", errb.String())
	}
}

// TestLockOutputPath pins the YAN-1298 precedence: the writer resolves the
// same path lockfile.Resolve reads (--lock, then the --manifest sibling, then
// the $DOTF_MANIFEST sibling), and only the embedded default manifest falls
// back to manifest/dotf.lock under the repo root.
func TestLockOutputPath(t *testing.T) {
	envManifest := filepath.Join("env", "dir", "packages.toml")
	tests := []struct {
		name     string
		opts     lockOpts
		env      string
		repoRoot string
		want     string
		wantErr  string
	}{
		{name: "lock flag wins", opts: lockOpts{lock: "out.lock", manifest: "m/packages.toml"}, env: envManifest, repoRoot: "repo", want: "out.lock"},
		{name: "manifest sibling", opts: lockOpts{manifest: filepath.Join("m", "packages.toml")}, env: envManifest, repoRoot: "repo", want: filepath.Join("m", "dotf.lock")},
		{name: "env manifest sibling", env: envManifest, repoRoot: "repo", want: filepath.Join("env", "dir", "dotf.lock")},
		{name: "embedded default", repoRoot: "repo", want: filepath.Join("repo", "manifest", "dotf.lock")},
		{name: "embedded default without repo root", wantErr: "repo root"},
		{name: "manifest needs no repo root", opts: lockOpts{manifest: filepath.Join("m", "packages.toml")}, want: filepath.Join("m", "dotf.lock")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("DOTF_MANIFEST", tt.env)
			got, err := lockOutputPath(&tt.opts, tt.repoRoot)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("lockOutputPath() err = %v, want it to mention %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("lockOutputPath() err = %v", err)
			}
			if got != tt.want {
				t.Errorf("lockOutputPath() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestRunLock_EnvManifestWritesSiblingThatInstallReads is the YAN-1298 round
// trip: `dotf lock` under $DOTF_MANIFEST writes the manifest's sibling lock, not
// the repo's, and install under the same $DOTF_MANIFEST enforces it.
func TestRunLock_EnvManifestWritesSiblingThatInstallReads(t *testing.T) {
	body := []byte("#!/bin/sh\necho payload\n")
	srv := lockTestServer(t, &body)
	defer srv.Close()

	repoRoot := t.TempDir()
	t.Setenv("DOTFILES_ROOT", repoRoot)
	manifestPath := writeLockManifest(t, lockTestManifest(srv.URL))
	t.Setenv("DOTF_MANIFEST", manifestPath)

	var out, errb bytes.Buffer
	if code := runLock([]string{"--only", "pinnedtool"}, &out, &errb, exectest.NewFake()); code != 0 {
		t.Fatalf("runLock() code = %d, want 0 (stderr=%q)", code, errb.String())
	}
	if _, err := os.Stat(lockfile.SiblingPath(manifestPath)); err != nil {
		t.Fatalf("sibling lock stat err = %v, want it written", err)
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "manifest", "dotf.lock")); !os.IsNotExist(err) {
		t.Errorf("repo manifest/dotf.lock stat err = %v, want not-exist", err)
	}

	// The manifest's inline sha is deliberately WRONG ("a"*64), so install
	// succeeds only when it reads the lock `dotf lock` just wrote, whose sha
	// matches the served payload. Before YAN-1298 the lock went to the repo
	// root, install saw an empty sibling lock and failed on the inline sha.
	out.Reset()
	errb.Reset()
	if code := runInstall([]string{"--only", "pinnedtool"}, &out, &errb, exectest.NewFake()); code != 0 {
		t.Fatalf("runInstall() code = %d, want 0 (locked sha honored); stderr=%q", code, errb.String())
	}
}

// TestRunLock_UncoveredTargetRecordsFailure is the end-to-end YAN-1417 repro:
// a pinned github-release whose checksums table covers only linux/x86_64 locks
// that target, records linux/arm64 as a per-target failure (exit 1), and never
// writes an empty sha256 row.
func TestRunLock_UncoveredTargetRecordsFailure(t *testing.T) {
	repoRoot := t.TempDir()
	t.Setenv("DOTFILES_ROOT", repoRoot)
	covered := strings.Repeat("e", 64)
	manifestPath := writeLockManifest(t, fmt.Sprintf(`[[package]]
name = "ghtool"
backend = "github-release"
repo = "owner/ghtool"
tag = "v1.0.0"
asset = "ghtool-{{.Arch}}.tar.gz"
checksums = { "linux/x86_64" = "%s" }
`, covered))

	var out, errb bytes.Buffer
	code := runLock([]string{"--manifest", manifestPath, "--only", "ghtool",
		"--platform", "linux/x86_64", "--platform", "linux/arm64"}, &out, &errb, exectest.NewFake())
	if code != 1 {
		t.Fatalf("runLock() code = %d, want 1 on the uncovered target (stderr=%q)", code, errb.String())
	}
	if !strings.Contains(errb.String(), "ghtool") || !strings.Contains(errb.String(), "linux/arm64") {
		t.Errorf("stderr = %q, want a failure naming ghtool on linux/arm64", errb.String())
	}

	data, err := os.ReadFile(lockfile.SiblingPath(manifestPath))
	if err != nil {
		t.Fatalf("reading written lock: %v", err)
	}
	l, err := lockfile.Parse(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("Parse(written lock) error = %v\n%s", err, data)
	}
	art, ok := l.Artifact("ghtool", "linux", "amd64")
	if !ok || art.SHA256 != covered {
		t.Errorf("linux/amd64 artifact = %+v (ok=%v), want the covered sha %q", art, ok, covered)
	}
	if art, ok := l.Artifact("ghtool", "linux", "arm64"); ok {
		t.Errorf("lock recorded uncovered linux/arm64 artifact %+v, want no row", art)
	}
	if strings.Contains(string(data), `sha256 = ""`) {
		t.Errorf("written lock carries an empty sha256:\n%s", data)
	}
}

// multiTargetGHManifest is a github-release pin whose checksums cover linux on
// both architectures, so it resolves offline for either target.
func multiTargetGHManifest(t *testing.T, amd, arm string) string {
	t.Helper()
	return writeLockManifest(t, fmt.Sprintf(`[[package]]
name = "ghtool"
backend = "github-release"
repo = "owner/ghtool"
tag = "v1.0.0"
asset = "ghtool-{{.Arch}}.tar.gz"
checksums = { "linux/x86_64" = "%s", "linux/arm64" = "%s" }
`, amd, arm))
}

// TestRunLock_CheckResolvesCommittedTargets asserts --check re-resolves every
// target the committed lock records rather than only the host: a lock written
// for linux/amd64 + linux/arm64 checks current from any host (YAN-3415).
func TestRunLock_CheckResolvesCommittedTargets(t *testing.T) {
	repoRoot := t.TempDir()
	t.Setenv("DOTFILES_ROOT", repoRoot)
	amd, arm := strings.Repeat("a", 64), strings.Repeat("b", 64)
	manifestPath := multiTargetGHManifest(t, amd, arm)

	// Pin the seed host to Linux x86_64 (uname) so it is a Linux-family amd64
	// target the checksums cover on any runner; a macOS host would otherwise
	// fail to resolve and stop the seed.
	seedRunner := newApplyFake(t)
	seed := []string{"--manifest", manifestPath, "--platform", "linux/amd64", "--platform", "linux/arm64"}
	if code := runLock(seed, &bytes.Buffer{}, &bytes.Buffer{}, seedRunner); code != 0 {
		t.Fatalf("seeding runLock() code = %d, want 0", code)
	}

	var out, errb bytes.Buffer
	if code := runLock([]string{"--manifest", manifestPath, "--check"}, &out, &errb, exectest.NewFake()); code != 0 {
		t.Fatalf("check code = %d, want 0 (stdout=%q stderr=%q)", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), "check=current") {
		t.Errorf("check stdout = %q, want check=current", out.String())
	}

	// A changed pin for one committed target is real drift, and the hint names
	// the full target set to refresh with.
	// The drifted manifest replaces the original in place, so --check reads the
	// same sibling lock the seed wrote.
	drifted, err := os.ReadFile(multiTargetGHManifest(t, amd, strings.Repeat("c", 64)))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if err := os.WriteFile(manifestPath, drifted, 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	out.Reset()
	errb.Reset()
	if code := runLock([]string{"--manifest", manifestPath, "--check"}, &out, &errb, exectest.NewFake()); code != 1 {
		t.Fatalf("check (drift) code = %d, want 1 (stderr=%q)", code, errb.String())
	}
	if !strings.Contains(out.String(), "check=drift") {
		t.Errorf("drift stdout = %q, want check=drift", out.String())
	}
	// The distro half of the seed host still comes from the runner's
	// /etc/os-release, so assert each committed target, not one exact line.
	for _, want := range []string{"run `dotf lock --platform ", "--platform linux/amd64", "--platform linux/arm64"} {
		if !strings.Contains(errb.String(), want) {
			t.Errorf("drift stderr = %q, want the refresh hint to contain %q", errb.String(), want)
		}
	}
}

// TestRunLock_InvalidPlatformOS asserts an unknown --platform OS is a usage
// error instead of a target that silently resolves nothing.
func TestRunLock_InvalidPlatformOS(t *testing.T) {
	manifestPath := writeLockManifest(t, `[[package]]
name = "git"
backend = "pkg"
names = { pacman = "git", apt = "git", dnf = "git", zypper = "git", homebrew = "git" }
`)
	var out, errb bytes.Buffer
	code := runLock([]string{"--manifest", manifestPath, "--platform", "debain/amd64"}, &out, &errb, exectest.NewFake())
	if code != 2 {
		t.Fatalf("runLock(--platform debain/amd64) code = %d, want 2", code)
	}
	if !strings.Contains(errb.String(), `invalid --platform os "debain"`) {
		t.Errorf("stderr = %q, want the invalid-os error", errb.String())
	}
}

func TestCommittedTargets(t *testing.T) {
	l := &lockfile.Lock{Version: lockfile.Version, Packages: []lockfile.LockedPackage{
		{Name: "a", Artifacts: []lockfile.Artifact{{OS: "redhat", Arch: "arm64"}, {OS: "debian", Arch: "amd64"}}},
		{Name: "b", Artifacts: []lockfile.Artifact{{OS: "debian", Arch: "amd64"}, {}}},
	}}
	got := strings.Join(committedTargets(l), ",")
	if want := "debian/amd64,redhat/arm64"; got != want {
		t.Errorf("committedTargets() = %q, want %q", got, want)
	}
}

// TestLockTargets_Canonical asserts every lock target, the host included, is
// the canonical os/arch target with the OS's native package manager and no
// host-only facet, so the lock does not depend on the host that resolves it.
func TestLockTargets_Canonical(t *testing.T) {
	committed := &lockfile.Lock{Version: lockfile.Version, Packages: []lockfile.LockedPackage{
		{Name: "a", Artifacts: []lockfile.Artifact{{OS: "debian", Arch: "arm"}, {OS: "redhat", Arch: "amd64"}}},
	}}
	got, err := lockTargets(newApplyFake(t), []string{"arch/amd64"}, committed)
	if err != nil {
		t.Fatalf("lockTargets() error = %v", err)
	}
	want := []platform.Info{
		{OS: platform.OSDebian, Arch: platform.ArchARM, PkgMgr: platform.PkgMgrAPT},
		{OS: platform.OSRedHat, Arch: platform.ArchX86_64, PkgMgr: platform.PkgMgrDNF},
		{OS: platform.OSArch, Arch: platform.ArchX86_64, PkgMgr: platform.PkgMgrPacman},
	}
	if len(got) != len(want) {
		t.Fatalf("lockTargets() = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("lockTargets()[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}

	// No committed per-platform target: the host alone, canonicalized.
	host, err := lockTargets(newApplyFake(t), nil, nil)
	if err != nil {
		t.Fatalf("lockTargets(host) error = %v", err)
	}
	if len(host) != 1 || host[0].Omarchy || host[0].PkgMgr != platform.NativePkgMgr(host[0].OS) {
		t.Errorf("lockTargets(host) = %+v, want one canonical host target", host)
	}
}

// TestRunLock_CheckKeepsGatedAgnosticPin asserts --check still resolves a
// committed platform-agnostic pin whose OS gate matches none of the lock's
// per-platform targets: a macOS-only checksummed script-url beside a
// Debian-only github-release, locked for macos/amd64 + debian/amd64, checks
// current even though only debian/amd64 is recorded as a target.
func TestRunLock_CheckKeepsGatedAgnosticPin(t *testing.T) {
	body := []byte("#!/bin/sh\necho mac\n")
	srv := lockTestServer(t, &body)
	defer srv.Close()

	t.Setenv("DOTFILES_ROOT", t.TempDir())
	manifestPath := writeLockManifest(t, fmt.Sprintf(`[[package]]
name = "macscript"
backend = "script-url"
os = "macos"
url = "%s/pinned.sh"
sha256 = "%s"

[[package]]
name = "ghtool"
backend = "github-release"
os = "debian"
repo = "owner/ghtool"
tag = "v1.0.0"
asset = "ghtool-{{.Arch}}.tar.gz"
checksums = { "linux/x86_64" = "%s" }
`, srv.URL, lockSHA(body), strings.Repeat("d", 64)))

	seed := []string{"--manifest", manifestPath, "--platform", "macos/amd64", "--platform", "debian/amd64"}
	var seedErr bytes.Buffer
	if code := runLock(seed, &bytes.Buffer{}, &seedErr, newApplyFake(t)); code != 0 {
		t.Fatalf("seeding runLock() code = %d, want 0 (stderr=%q)", code, seedErr.String())
	}

	var out, errb bytes.Buffer
	if code := runLock([]string{"--manifest", manifestPath, "--check"}, &out, &errb, exectest.NewFake()); code != 0 {
		t.Fatalf("check code = %d, want 0 (stdout=%q stderr=%q)", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), "check=current") {
		t.Errorf("check stdout = %q, want check=current", out.String())
	}

	// On drift, the refresh hint names the fallback target that kept the
	// macOS-only pin, so following it does not drop that pin.
	drifted, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	drifted = bytes.Replace(drifted, []byte(strings.Repeat("d", 64)), []byte(strings.Repeat("e", 64)), 1)
	if err := os.WriteFile(manifestPath, drifted, 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	out.Reset()
	errb.Reset()
	if code := runLock([]string{"--manifest", manifestPath, "--check"}, &out, &errb, exectest.NewFake()); code != 1 {
		t.Fatalf("check (drift) code = %d, want 1 (stderr=%q)", code, errb.String())
	}
	if want := "run `dotf lock --platform debian/amd64 --platform macos/amd64` to refresh"; !strings.Contains(errb.String(), want) {
		t.Errorf("drift stderr = %q, want the refresh hint %q", errb.String(), want)
	}
}

// TestRunSetup_VerifiesLockedChecksum is the YAN-1368 lock pin: a setup pkg
// step consults the committed lock exactly as install does. The manifest's
// inline sha is CORRECT, so only the lock's wrong sha can fail the step: the
// control run without a lock installs fine, the run with it fails on the
// checksum mismatch.
func TestRunSetup_VerifiesLockedChecksum(t *testing.T) {
	body := []byte("#!/bin/sh\necho payload\n")
	srv := lockTestServer(t, &body)
	defer srv.Close()

	manifestBody := fmt.Sprintf(`[[package]]
name = "pinnedtool"
backend = "script-url"
url = "%s/pinned.sh"
sha256 = "%s"

[[module]]
name = "pinned"
steps = [{ pkg = "pinnedtool" }]
`, srv.URL, lockSHA(body))

	run := func(t *testing.T, withLock bool) (int, string) {
		t.Helper()
		dir := t.TempDir()
		t.Setenv("DOTFILES_ROOT", dir)
		manifestPath := filepath.Join(dir, "packages.toml")
		if err := os.WriteFile(manifestPath, []byte(manifestBody), 0o644); err != nil {
			t.Fatalf("write manifest: %v", err)
		}
		if withLock {
			seed := fmt.Sprintf(`version = 1

[[package]]
name = "pinnedtool"
backend = "script-url"
url = "%s/pinned.sh"

[[package.artifact]]
sha256 = "%s"
`, srv.URL, strings.Repeat("e", 64))
			if err := os.WriteFile(filepath.Join(dir, "dotf.lock"), []byte(seed), 0o644); err != nil {
				t.Fatalf("write seed lock: %v", err)
			}
		}
		var out, errb bytes.Buffer
		code := runSetup([]string{"--manifest", manifestPath, "--no-user-config", "--yes", "pinned"}, &out, &errb, exectest.NewFake())
		return code, errb.String()
	}

	if code, stderr := run(t, false); code != 0 {
		t.Fatalf("control (no lock): runSetup() code = %d, want 0; stderr=%q", code, stderr)
	}

	code, stderr := run(t, true)
	if code != 1 {
		t.Fatalf("runSetup() code = %d, want 1 (locked-sha mismatch); stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, "SHA256 mismatch") {
		t.Errorf("stderr = %q, want the SHA256 mismatch diagnostic", stderr)
	}
}
