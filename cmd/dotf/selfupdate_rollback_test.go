package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/yandy-r/dotfiles/internal/httpx"
	"github.com/yandy-r/dotfiles/internal/platform"
	"github.com/yandy-r/dotfiles/internal/selfupdate"
)

// These tests swap package globals and send real signals: no t.Parallel.

func TestRunSelfUpdate_UsageErrors(t *testing.T) {
	fail := func(what string) (selfupdate.Result, error) {
		t.Errorf("%s ran despite a usage error", what)
		return selfupdate.Result{}, nil
	}
	origRun, origBack := selfUpdateRun, selfUpdateRollback
	selfUpdateRun = func(selfupdate.Options, platform.Info) (selfupdate.Result, error) { return fail("update") }
	selfUpdateRollback = func(bool, platform.Info) (selfupdate.Result, error) { return fail("rollback") }
	t.Cleanup(func() { selfUpdateRun, selfUpdateRollback = origRun, origBack })

	for _, args := range [][]string{
		{"--version", ""},
		{"--version="},
		{"--rollback", "--version", "v1.0.0"},
		{"--rollback", "--check"},
		{"--rollback", "--force"},
	} {
		stdout, stderr, code := captureOutput(t, func() int { return run(append([]string{"self-update"}, args...)) })
		if code != 2 || stdout != "" || stderr == "" {
			t.Errorf("%q: code = %d stdout = %q stderr = %q, want a usage error", args, code, stdout, stderr)
		}
	}
}

func TestRunSelfUpdate_InvalidVersionExit2(t *testing.T) {
	stubSelfUpdate(t, selfupdate.Result{}, fmt.Errorf("x: %w", selfupdate.ErrInvalidVersion))
	if _, _, code := captureOutput(t, func() int { return run([]string{"self-update", "--version", "nope"}) }); code != 2 {
		t.Errorf("code = %d, want 2", code)
	}
}

func TestRunSelfUpdate_Pinned(t *testing.T) {
	var got selfupdate.Options
	orig := selfUpdateRun
	selfUpdateRun = func(o selfupdate.Options, _ platform.Info) (selfupdate.Result, error) {
		got = o
		return selfupdate.Result{Current: "1.0.0", Pinned: "0.3.0", Available: true, Asset: "a",
			Target: "/b/dotf", Previous: "/b/dotf.prev", Updated: true}, nil
	}
	t.Cleanup(func() { selfUpdateRun = orig })

	stdout, stderr, code := captureOutput(t, func() int { return run([]string{"self-update", "--version", "v0.3.0"}) })
	if code != 0 || got.Version != "v0.3.0" {
		t.Fatalf("code = %d, options = %+v", code, got)
	}
	want := "current=1.0.0\npinned=0.3.0\nupdate.available=true\nasset=a\n" +
		"target=/b/dotf\nprevious=/b/dotf.prev\nupdated=true\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if !strings.Contains(stderr, "updated to 0.3.0") || !strings.Contains(stderr, "`/b/dotf.prev self-update --rollback`") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestRunSelfUpdate_Rollback(t *testing.T) {
	orig := selfUpdateRollback
	selfUpdateRollback = func(bool, platform.Info) (selfupdate.Result, error) {
		return selfupdate.Result{Current: "1.1.0", Target: "/b/dotf", Previous: "/b/dotf.prev"}, nil
	}
	t.Cleanup(func() { selfUpdateRollback = orig })

	stdout, stderr, code := captureOutput(t, func() int { return run([]string{"self-update", "--rollback"}) })
	if code != 0 || stdout != "current=1.1.0\ntarget=/b/dotf\nprevious=/b/dotf.prev\nrolled-back=true\n" {
		t.Errorf("code = %d, stdout = %q", code, stdout)
	}
	if !strings.Contains(stderr, "rolled back") {
		t.Errorf("stderr = %q", stderr)
	}

	stdout, stderr, _ = captureOutput(t, func() int { return run([]string{"self-update", "--rollback", "--dry-run", "--json"}) })
	var rep selfUpdateReport
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.RolledBack || !rep.DryRun || rep.Previous != "/b/dotf.prev" || stderr != "" {
		t.Errorf("report = %+v, stderr = %q", rep, stderr)
	}
}

// sigintServer sends a partial body, then a real SIGINT to this process, and
// holds the connection open until the client gives up.
func sigintServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "partial")
		_ = http.NewResponseController(w).Flush()
		_ = syscall.Kill(syscall.Getpid(), syscall.SIGINT)
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	orig := http.DefaultClient
	http.DefaultClient = srv.Client()
	t.Cleanup(func() { http.DefaultClient = orig })
	return srv
}

func TestRunSelfUpdate_SIGINTExits130(t *testing.T) {
	srv := sigintServer(t)
	orig := selfUpdateRun
	selfUpdateRun = func(selfupdate.Options, platform.Info) (selfupdate.Result, error) {
		resp, err := httpx.Get(srv.URL)
		if err != nil {
			return selfupdate.Result{}, err
		}
		defer func() { _ = resp.Body.Close() }()
		_, err = io.ReadAll(resp.Body)
		return selfupdate.Result{}, err
	}
	t.Cleanup(func() { selfUpdateRun = orig })

	stdout, stderr, code := captureOutput(t, func() int { return run([]string{"self-update"}) })
	if code != abortExitCode || stdout != "" || stderr != "dotf: aborted\n" {
		t.Errorf("code = %d, stdout = %q, stderr = %q; want a clean 130", code, stdout, stderr)
	}
}

func TestRunDeb_SIGINTDuringDownloadExits130(t *testing.T) {
	env := newDebEnv(t)
	srv := sigintServer(t)
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	_, stderr, code := captureOutput(t, func() int {
		return runDeb([]string{srv.URL + "/app.deb", "--out-dir", env.outDir}, os.Stdout, os.Stderr, env.runner)
	})
	if code != abortExitCode || !strings.HasSuffix(stderr, "dotf: aborted\n") {
		t.Errorf("code = %d, stderr = %q; want a clean 130", code, stderr)
	}
	if ranAny(env.runner.CallsSnapshot(), "debtap") {
		t.Error("debtap ran after the interrupt")
	}
	left, err := filepath.Glob(filepath.Join(cache, "dotf", "deb", "run-*"))
	if err != nil || len(left) != 0 {
		t.Errorf("staging dirs left behind: %v (err %v)", left, err)
	}
}
