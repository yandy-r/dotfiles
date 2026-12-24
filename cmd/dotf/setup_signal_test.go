//go:build unix

package main

import (
	"bytes"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
)

// These tests deliver a REAL SIGINT to the test process: no t.Parallel.

// sigintOnFirst is a Fake that delivers a real SIGINT to the test process the
// first time a command matching match runs — a user pressing Ctrl+C mid-step.
type sigintOnFirst struct {
	*exectest.Fake
	match func(name string, args []string) bool
	sent  atomic.Bool // Run is also called from the sudo keep-alive goroutine
}

func (s *sigintOnFirst) Run(name string, args ...string) error {
	err := s.Fake.Run(name, args...)
	if s.match(name, args) && s.sent.CompareAndSwap(false, true) {
		_ = syscall.Kill(syscall.Getpid(), syscall.SIGINT)
		// signal.NotifyContext cancels from its own goroutine; give it time so
		// the step gate sees a canceled context.
		time.Sleep(time.Second)
	}
	return err
}

// TestRunSetup_SignalDuringStepSkipsLaterSteps is the YAN-1368 abort pin: a
// signal while a setup step runs stops the module before its next step and
// exits 130 with the shared "dotf: aborted" line.
func TestRunSetup_SignalDuringStepSkipsLaterSteps(t *testing.T) {
	repoRoot := t.TempDir()
	t.Setenv("DOTFILES_ROOT", repoRoot)
	first := writeScript(t, repoRoot, "bin/first.sh")
	second := writeScript(t, repoRoot, "bin/second.sh")
	path := writeTestManifest(t, `[[module]]
name = "two"
steps = [{ custom-script = "bin/first.sh" }, { custom-script = "bin/second.sh" }]
`)

	r := &sigintOnFirst{Fake: exectest.NewFake(), match: func(name string, _ []string) bool { return name == "env" }}
	var stdout, stderr bytes.Buffer
	code := runSetup([]string{"--manifest", path, "--no-user-config", "--yes", "two"}, &stdout, &stderr, r)

	if !r.sent.Load() {
		t.Fatal("no step ran; the signal was never sent")
	}
	if code != abortExitCode {
		t.Errorf("runSetup() code = %d, want %d; stderr=%q", code, abortExitCode, stderr.String())
	}
	if scripts := ranScripts(t, r.Fake); len(scripts) != 1 || scripts[0] != first {
		t.Errorf("ran %v, want only %s (never %s)", scripts, first, second)
	}
	if !strings.Contains(stderr.String(), "dotf: aborted") {
		t.Errorf("stderr = %q, want dotf: aborted", stderr.String())
	}
}

// TestRunSysconfig_SignalDuringExecuteExits130 pins the sysconfig execute-step
// abort: a signal while the first mutation runs dispatches no further step and
// exits 130.
func TestRunSysconfig_SignalDuringExecuteExits130(t *testing.T) {
	manifestPath := writeSysconfigManifest(t)
	mutation := func(name string, args []string) bool {
		return name == "sudo" && len(args) > 0 && args[0] != "-v" && args[0] != "-n"
	}
	r := &sigintOnFirst{Fake: exectest.NewFake(), match: mutation}

	var stdout, stderr bytes.Buffer
	code := runSysconfig([]string{"--manifest", manifestPath, "--hostname", "web01", "--timezone", "America/New_York", "--yes"}, &stdout, &stderr, r)

	if !r.sent.Load() {
		t.Fatalf("no mutation ran; the signal was never sent (stdout=%q stderr=%q)", stdout.String(), stderr.String())
	}
	if code != abortExitCode {
		t.Errorf("runSysconfig() code = %d, want %d; stderr=%q", code, abortExitCode, stderr.String())
	}
	var mutations int
	for _, c := range r.CallsSnapshot() {
		if mutation(c.Name, c.Args) {
			mutations++
		}
	}
	if mutations != 1 {
		t.Errorf("ran %d mutations, want 1 (no step after the signal); calls=%+v", mutations, r.CallsSnapshot())
	}
	if !strings.Contains(stderr.String(), "dotf: aborted") {
		t.Errorf("stderr = %q, want dotf: aborted", stderr.String())
	}
}

// An interrupted --json run still writes its document, with the steps that ran
// and the abort as a failure.
func TestSetupJSON_Interrupted(t *testing.T) {
	repoRoot := t.TempDir()
	t.Setenv("DOTFILES_ROOT", repoRoot)
	writeScript(t, repoRoot, "bin/first.sh")
	writeScript(t, repoRoot, "bin/second.sh")
	path := writeTestManifest(t, `[[module]]
name = "two"
steps = [{ custom-script = "bin/first.sh" }, { custom-script = "bin/second.sh" }]
`)
	r := &sigintOnFirst{Fake: exectest.NewFake(), match: func(name string, _ []string) bool { return name == "env" }}
	doc := runJSON(t, runSetup, abortExitCode, r, "--manifest", path, "--no-user-config", "--yes", "two")

	if n := len(doc.phase(t, "two").Items); n != 1 {
		t.Errorf("items = %d, want the one step that ran", n)
	}
	last := doc.Failures[len(doc.Failures)-1]
	if last.Step != "setup" || last.Error != "aborted" {
		t.Errorf("last failure = %+v, want setup: aborted", last)
	}
}
