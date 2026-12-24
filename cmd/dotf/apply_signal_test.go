//go:build unix

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
)

// These tests deliver a REAL SIGINT to the test process, so they must not run
// concurrently with anything that would be surprised by one: no t.Parallel
// anywhere in this file.

// sigintOnCargo is a Fake that delivers a real SIGINT to the test process the
// first time `cargo` runs — the moment a user presses Ctrl+C mid-package.
type sigintOnCargo struct {
	*exectest.Fake
	sent bool
}

func (s *sigintOnCargo) Run(name string, args ...string) error {
	err := s.Fake.Run(name, args...)
	if name == "cargo" && !s.sent {
		s.sent = true
		_ = syscall.Kill(syscall.Getpid(), syscall.SIGINT)
		// signal.NotifyContext cancels from its own goroutine; give it ample
		// time so the phase gates see a canceled context, as they would in a
		// real run where the in-flight child takes longer than this to unwind.
		time.Sleep(time.Second)
	}
	return err
}

// TestRunApply_SignalDuringPackagesSkipsLaterPhases is the YAN-1297 regression
// pin: a signal during the packages phase must stop the run before symlinks
// (or any later phase) mutate $HOME, and exit 130.
func TestRunApply_SignalDuringPackagesSkipsLaterPhases(t *testing.T) {
	repoRoot := t.TempDir()
	home := t.TempDir()
	t.Setenv("DOTFILES_ROOT", repoRoot)
	t.Setenv("HOME", home)
	writeRepoFile(t, repoRoot, filepath.Join("bash", "bashrc"), "# repo bashrc\n")
	manifestPath := writeTestManifest(t, applyLocalePkgManifest)

	r := &sigintOnCargo{Fake: newApplyFake(t)}
	var stdout, stderr bytes.Buffer
	code := runApply([]string{"--manifest", manifestPath, "--headless"}, &stdout, &stderr, r)

	if !r.sent {
		t.Fatal("cargo never ran; the packages phase did not start")
	}
	if code != abortExitCode {
		t.Errorf("runApply() code = %d, want %d; stderr=%q", code, abortExitCode, stderr.String())
	}
	if _, err := os.Lstat(filepath.Join(home, ".bashrc")); !os.IsNotExist(err) {
		t.Errorf("~/.bashrc exists after the signal (Lstat err = %v); symlinks phase ran", err)
	}
	if strings.Contains(stdout.String(), "link.") {
		t.Errorf("stdout has link results after the signal:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "dotf: aborted") {
		t.Errorf("stderr = %q, want dotf: aborted", stderr.String())
	}
	if !strings.Contains(stderr.String(), "interrupted") {
		t.Errorf("stderr = %q, want a note that later phases were skipped", stderr.String())
	}
}

// The --json document of an interrupted apply lists the phases that ran, leaves
// out the ones it never reached, and names the abort.
func TestApplyJSON_Interrupted(t *testing.T) {
	setRepoAndHome(t)
	path := writeTestManifest(t, applyLocalePkgManifest)
	doc := runJSON(t, runApply, abortExitCode, &sigintOnCargo{Fake: newApplyFake(t)}, "--manifest", path, "--headless")

	if got, want := doc.phaseNames(), []string{"directories", "sysconfig", "packages"}; !slices.Equal(got, want) {
		t.Errorf("phases = %v, want %v", got, want)
	}
	last := doc.Failures[len(doc.Failures)-1]
	if last.Step != "apply" || last.Error != "aborted" {
		t.Errorf("last failure = %+v, want apply: aborted", last)
	}
}
