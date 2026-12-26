package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	osexec "os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yandy-r/dotfiles/internal/backend"
	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// overlapBackend records how many Installed probes run at once. The first
// peers probes wait for each other (or a timeout), so overlap is deterministic.
type overlapBackend struct {
	peers int
	full  chan struct{}

	mu                     sync.Mutex
	started, running, peak int
}

func (*overlapBackend) Install(manifest.Package, platform.Info) error { return nil }

func (b *overlapBackend) Installed(pkg manifest.Package, _ platform.Info) (bool, error) {
	b.mu.Lock()
	b.started++
	b.running++
	b.peak = max(b.peak, b.running)
	if b.started == b.peers {
		close(b.full)
	}
	b.mu.Unlock()

	select {
	case <-b.full:
	case <-time.After(5 * time.Second):
	}

	b.mu.Lock()
	b.running--
	b.mu.Unlock()
	if pkg.Name == "p3" {
		return false, errors.New("boom")
	}
	return true, nil
}

func TestProbePackages_BoundedParallelAndOrdered(t *testing.T) {
	const workers = 4
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(workers))

	be := &overlapBackend{peers: workers, full: make(chan struct{})}
	engine := backend.NewEngine(map[manifest.Backend]backend.Backend{"overlap": be})
	pkgs := make([]manifest.Package, 50)
	for i := range pkgs {
		pkgs[i] = manifest.Package{Name: fmt.Sprintf("p%d", i), Backend: "overlap"}
	}
	probes := probePackages(pkgs, engine, archInfo())
	if be.peak != workers {
		t.Errorf("peak concurrent probes = %d, want exactly %d", be.peak, workers)
	}
	if be.started != len(pkgs) {
		t.Errorf("probes run = %d, want %d", be.started, len(pkgs))
	}
	for i, p := range probes {
		if failed := p.err != nil; failed != (i == 3) {
			t.Errorf("probes[%d].err = %v, want an error only for p3", i, p.err)
		}
	}
	if got := probePackages(nil, engine, archInfo()); len(got) != 0 {
		t.Errorf("probePackages(nil) = %v, want none", got)
	}
}

// brokenManifest adds two failing probes (an unregistered backend)
// that sort before and between the healthy packages.
func brokenManifest(t *testing.T) *manifest.Manifest {
	t.Helper()
	m := parseManifest(t)
	m.Packages = append(m.Packages,
		manifest.Package{Name: "aaa", Backend: "bogus"},
		manifest.Package{Name: "fff", Backend: "bogus"})
	return m
}

func TestDriftReport_ProbeErrorKeepsOtherPackages(t *testing.T) {
	const aaaErr = `package "aaa": backend: unknown backend "bogus"`
	tests := []struct {
		name        string
		onlyMissing bool
		want        string
		drift       int
	}{
		{"status", false, `package=aaa backend=bogus state=error
package=eza backend=github-release installed=false
package=fff backend=bogus state=error
package=git backend=pkg installed=true
package=starship backend=script-url installed=false
`, 0},
		{"diff", true, `drift=probe-error package=aaa backend=bogus
drift=declared-not-installed package=eza backend=github-release
drift=probe-error package=fff backend=bogus
drift=declared-not-installed package=starship backend=script-url
`, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			n, err := driftReport(&buf, brokenManifest(t), testDriftEngine(t, archPacmanFake(t)), archInfo(), tt.onlyMissing, false, false)
			if err == nil || !strings.Contains(err.Error(), aaaErr) || !strings.Contains(err.Error(), `package "fff"`) {
				t.Errorf("err = %v, want both probe errors", err)
			}
			if n != tt.drift {
				t.Errorf("driftCount = %d, want %d", n, tt.drift)
			}
			if buf.String() != tt.want {
				t.Errorf("output =\n%swant\n%s", buf.String(), tt.want)
			}

			buf.Reset()
			if _, err := driftReport(&buf, brokenManifest(t), testDriftEngine(t, archPacmanFake(t)), archInfo(), tt.onlyMissing, true, false); err == nil {
				t.Error("--json err = nil, want the probe errors")
			}
			var rep commandReport
			if err := json.Unmarshal(buf.Bytes(), &rep); err != nil {
				t.Fatalf("invalid JSON: %v", err)
			}
			row := findReport(t, rep, "aaa")
			if row.State != "error" || row.Error != aaaErr || row.Installed != nil {
				t.Errorf("aaa row = %+v, want state error with no installed value", row)
			}
			findReport(t, rep, "eza")

			// status counts every declared package, diff only real drift.
			wantTotal := 5
			if tt.onlyMissing {
				wantTotal = tt.drift
			}
			for _, jsonOut := range []bool{false, true} {
				buf.Reset()
				_, _ = driftReport(&buf, brokenManifest(t), testDriftEngine(t, archPacmanFake(t)), archInfo(), tt.onlyMissing, jsonOut, true)
				want := fmt.Sprintf("count.total=%d\n", wantTotal)
				if jsonOut {
					want = fmt.Sprintf(`"total": %d`, wantTotal)
				}
				if !strings.Contains(buf.String(), want) {
					t.Errorf("--counts (json=%t) lacks %q:\n%s", jsonOut, want, buf.String())
				}
			}
		})
	}
}

// A package-level probe failure must reach the exit code and stderr through the
// command itself, one prefixed line per package.
func TestRunStatusDiff_ProbeErrorExit(t *testing.T) {
	fake := archPacmanFake(t)
	path := writeManifestFile(t, `[[package]]
name = "clone-a"
backend = "git-clone"
url = "https://example.com/a.git"
dest = ".a"

[[package]]
name = "clone-b"
backend = "git-clone"
url = "https://example.com/b.git"
dest = ".b"

[[package]]
name = "git"
backend = "pkg"
names = { pacman = "git" }
`)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", "") // git-clone cannot resolve its dest

	var stdout, stderr bytes.Buffer
	if code := runStatus([]string{"--manifest", path}, &stdout, &stderr, fake); code != 1 {
		t.Errorf("runStatus() = %d, want 1", code)
	}
	if !strings.Contains(stdout.String(), "package=git backend=pkg installed=true") {
		t.Errorf("stdout hides git:\n%s", stdout.String())
	}
	if got := strings.Count(stderr.String(), progName+`: package "clone-`); got != 2 {
		t.Errorf("stderr has %d prefixed probe errors, want 2:\n%s", got, stderr.String())
	}

	stdout.Reset()
	if code := runDiff([]string{"--manifest", path}, &stdout, &stderr, fake); code != 1 {
		t.Errorf("runDiff() = %d, want 1", code)
	}
	if !strings.Contains(stdout.String(), "drift=probe-error package=clone-a backend=git-clone") {
		t.Errorf("diff stdout = %q", stdout.String())
	}
}

// A package query that could not run must not read as a missing package: status
// says state=error, and diff does not suggest installing it.
func TestRunStatusDiff_QueryCouldNotRun(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	fake := archPacmanFake(t)
	fake.AddCommand("pacman", []string{"-Q", "zoxide"}, nil, &osexec.Error{Name: "pacman", Err: osexec.ErrNotFound})
	path := writeManifestFile(t, twoPkgManifest)

	for _, tt := range []struct {
		name string
		run  func(args []string, stdout, stderr io.Writer, r exec.Runner) int
		want string
	}{
		{"status", runStatus, "package=git backend=pkg installed=true\npackage=zoxide backend=pkg state=error\n"},
		{"diff", runDiff, "drift=probe-error package=zoxide backend=pkg\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := tt.run([]string{"--manifest", path}, &stdout, &stderr, fake); code != 1 {
				t.Errorf("exit code = %d, want 1", code)
			}
			if stdout.String() != tt.want {
				t.Errorf("stdout = %q, want %q", stdout.String(), tt.want)
			}
			if want := `package "zoxide": query "pacman -Q zoxide": exec: "pacman"`; !strings.Contains(stderr.String(), want) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), want)
			}
		})
	}
}
