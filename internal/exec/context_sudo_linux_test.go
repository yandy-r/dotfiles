//go:build linux

package exec

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// realSudoEnv opts in to the test that runs the host's real sudo. It needs
// passwordless sudo and a non-root user, so run it in a throwaway container.
const realSudoEnv = "DOTF_TEST_REAL_SUDO"

// TestWithContext_Cancel_RealSudo checks the relay against the installed sudo:
// a cancel must stop a root-owned command that this user may not signal.
func TestWithContext_Cancel_RealSudo(t *testing.T) {
	if os.Getenv(realSudoEnv) != "1" {
		t.Skipf("set %s=1 to run against the real sudo", realSudoEnv)
	}
	if os.Geteuid() == 0 {
		t.Fatal("run as a non-root user: root can signal the command directly")
	}
	for _, mode := range []struct {
		name  string
		owns  bool
		piped bool
	}{
		{"foreground tty", true, false},
		{"own group", false, false},
		{"foreground tty, piped output", true, true},
		{"own group, piped output", false, true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			forceForegroundTTY(t, mode.owns)
			pidfile := filepath.Join(t.TempDir(), "root.pid")
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			r := WithContext(ctx, New())
			// exec keeps the pid, so the pid file names the root-owned sleep.
			args := []string{"-n", "sh", "-c", `echo $$ > "$1"; exec sleep 8`, "sh", pidfile}
			done := make(chan error, 1)
			go func() {
				if mode.piped {
					done <- RunWithStdout(r, io.Discard, "sudo", args...)
					return
				}
				done <- r.Run("sudo", args...)
			}()

			pid := waitForPID(t, pidfile)
			start := time.Now()
			cancel()
			select {
			case err := <-done:
				if err == nil {
					t.Error("Run() error = nil, want a cancellation error")
				}
			case <-time.After(3 * time.Second):
				t.Errorf("Run() still blocked %v after cancel", time.Since(start))
				<-done
			}
			// The pid is root-owned, so probe procfs instead of kill(pid, 0).
			for deadline := time.Now().Add(2 * time.Second); rootProcessAlive(pid); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("root-owned command %d still running after cancel", pid)
				}
			}
		})
	}
}

func rootProcessAlive(pid int) bool {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	return err == nil && !strings.Contains(string(stat), ") Z ")
}
