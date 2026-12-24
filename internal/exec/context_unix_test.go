//go:build unix

package exec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestWithContext_Cancel_KillsProcessGroup spawns a shell that forks `sleep`
// as a child, cancels the context, and asserts both that Run returns promptly
// and that the grandchild sleep process is dead (group kill). It forces the
// no-terminal mode, whatever terminal `go test` runs under.
func TestWithContext_Cancel_KillsProcessGroup(t *testing.T) {
	forceForegroundTTY(t, false)
	testCancelKillsGrandchild(t)
}

// TestWithContext_Cancel_ForegroundTTY_KillsDescendants is the same check in
// the foreground-terminal mode, where the child shares dotf's process group
// and a cancel kills the process tree instead (YAN-1325).
func TestWithContext_Cancel_ForegroundTTY_KillsDescendants(t *testing.T) {
	forceForegroundTTY(t, true)
	testCancelKillsGrandchild(t)
}

func forceForegroundTTY(t *testing.T, owns bool) {
	t.Helper()
	orig := ownsForegroundTTY
	ownsForegroundTTY = func() bool { return owns }
	t.Cleanup(func() { ownsForegroundTTY = orig })
}

func testCancelKillsGrandchild(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	pidfile := filepath.Join(dir, "sleep.pid")
	script := filepath.Join(dir, "spawn.sh")
	// Script is static; the pid file path arrives as $1 (argv, no
	// interpolation). `sleep &` + `wait` keeps sleep as a shell child.
	content := "#!/bin/sh\nsleep 30 &\necho $! > \"$1\"\nwait\n"
	if err := os.WriteFile(script, []byte(content), 0o700); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := WithContext(ctx, New())

	done := make(chan error, 1)
	go func() { done <- r.Run("sh", script, pidfile) }()

	// Wait for the shell to report the sleep child's pid.
	pid := 0
	deadline := time.Now().Add(5 * time.Second)
	for pid == 0 {
		if data, err := os.ReadFile(pidfile); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
				pid = n
			}
		}
		if pid == 0 {
			if time.Now().After(deadline) {
				cancel()
				t.Fatal("sleep child never started")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	// Also kill the child on a failed assertion, including when a regression
	// leaves it outside the canceled process group.
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if processExited(t, pid) {
		t.Fatal("sleep child exited before cancellation")
	}

	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Run() error = nil, want cancellation error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run() did not return within 10s of cancel")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("Run() took %v to return after cancel, want prompt", elapsed)
	}

	// The sleep grandchild must have exited. Container PID 1 may never reap
	// orphans, so a Linux zombie is also proof of exit; kill(pid, 0) alone
	// reports that an unreaped PID exists, not that it is still running.
	deadline = time.Now().Add(2 * time.Second)
	for !processExited(t, pid) {
		if time.Now().After(deadline) {
			t.Errorf("sleep child pid %d still running after cancel", pid)
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestWithContext_Cancel_SudoRelaysSIGTERM is the YAN-2538 regression pin: a
// canceled sudo child gets SIGTERM, which it relays to its root-owned command,
// before any SIGKILL. A fake sudo stands in for the real one, which
// TestWithContext_Cancel_RealSudo covers.
func TestWithContext_Cancel_SudoRelaysSIGTERM(t *testing.T) {
	forEachTTYMode(t, func(t *testing.T) {
		marker := filepath.Join(t.TempDir(), "relayed")
		// Like sudo: pass the SIGTERM on, wait for the command, then exit.
		elapsed := cancelFakeSudo(t, `sleep 30 &
child=$!
trap 'kill -TERM "$child"; wait "$child"; echo TERM > "$2"; exit 143' TERM
echo $$ > "$1"
wait "$child"
`, marker)
		if _, err := os.Stat(marker); err != nil {
			t.Errorf("sudo was killed before it could relay SIGTERM: %v", err)
		}
		if elapsed >= sudoGrace {
			t.Errorf("Run() took %v, want a return as soon as sudo exits", elapsed)
		}
	})
}

// TestWithContext_Cancel_SudoIgnoringSIGTERMIsKilled checks the fallback: a
// sudo that does not stop within the grace period is SIGKILLed.
func TestWithContext_Cancel_SudoIgnoringSIGTERMIsKilled(t *testing.T) {
	orig := sudoGrace
	sudoGrace = 300 * time.Millisecond
	t.Cleanup(func() { sudoGrace = orig })
	forEachTTYMode(t, func(t *testing.T) {
		elapsed := cancelFakeSudo(t, `trap '' TERM
echo $$ > "$1"
sleep 30 &
wait
`)
		if elapsed < sudoGrace {
			t.Errorf("Run() returned after %v, before the %v grace period", elapsed, sudoGrace)
		}
	})
}

func forEachTTYMode(t *testing.T, test func(*testing.T)) {
	for name, owns := range map[string]bool{"foreground tty": true, "own group": false} {
		t.Run(name, func(t *testing.T) {
			forceForegroundTTY(t, owns)
			test(t)
		})
	}
}

// cancelFakeSudo runs body as a script named sudo with a pid file as $1 and
// args after it, cancels the run once the pid file appears, and returns how long
// the run took to return. The run must fail and the script must be gone.
func cancelFakeSudo(t *testing.T, body string, args ...string) time.Duration {
	t.Helper()
	dir := t.TempDir()
	sudo := filepath.Join(dir, "sudo")
	if err := os.WriteFile(sudo, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	pidfile := filepath.Join(dir, "sudo.pid")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- WithContext(ctx, New()).Run(sudo, append([]string{pidfile}, args...)...) }()

	pid := waitForPID(t, pidfile)
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Run() error = nil, want a cancellation error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run() did not return within 10s of cancel")
	}
	elapsed := time.Since(start)
	if !processExited(t, pid) {
		t.Errorf("sudo pid %d still running after cancel", pid)
	}
	return elapsed
}

func waitForPID(t *testing.T, pidfile string) int {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if data, err := os.ReadFile(pidfile); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && n > 0 {
				return n
			}
		}
	}
	t.Fatalf("no pid appeared in %s", pidfile)
	return 0
}

func processExited(t *testing.T, pid int) bool {
	t.Helper()
	err := syscall.Kill(pid, 0)
	if err == syscall.ESRCH {
		return true
	}
	if err != nil {
		t.Fatalf("probe child pid %d: %v", pid, err)
	}
	if runtime.GOOS != "linux" {
		return false
	}

	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
	if os.IsNotExist(err) || errors.Is(err, syscall.ESRCH) {
		return true // Reaped between the signal probe and the procfs read.
	}
	if err != nil {
		t.Fatalf("read child pid %d status: %v", pid, err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.HasPrefix(line, "State:") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				t.Fatalf("malformed child pid %d state: %q", pid, line)
			}
			return fields[1] == "Z"
		}
	}
	t.Fatalf("child pid %d status has no State field", pid)
	return false
}
