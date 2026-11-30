//go:build linux

package exec

import (
	"bytes"
	"context"
	"fmt"
	"os"
	osexec "os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// ttyHelperEnv switches the test binary into helper mode: instead of running
// tests it runs one command through WithContext while owning a pty.
const ttyHelperEnv = "DOTF_EXEC_TTY_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(ttyHelperEnv) == "1" {
		os.Exit(runTTYHelper())
	}
	os.Exit(m.Run())
}

// runTTYHelper runs a child that reads the controlling terminal, the way a
// sudo re-prompt or a git credential prompt does.
func runTTYHelper() int {
	r := WithContext(context.Background(), New())
	if err := r.Run("sh", "-c", "read x </dev/tty; echo got=$x"); err != nil {
		fmt.Fprintln(os.Stderr, "helper:", err)
		return 1
	}
	return 0
}

// openPTY returns a pty master and the path of its slave.
func openPTY(t *testing.T) (*os.File, string) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no /dev/ptmx: %v", err)
	}
	t.Cleanup(func() { _ = master.Close() })
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatalf("unlockpt: %v", err)
	}
	n, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatalf("ptsname: %v", err)
	}
	return master, fmt.Sprintf("/dev/pts/%d", n)
}

// TestWithContext_ChildCanReadControllingTTY is the YAN-1325 regression pin:
// when dotf owns the terminal, a child run through WithContext must stay in the
// terminal's foreground process group. In a background group its read of
// /dev/tty raises SIGTTIN, the child stops, and Wait blocks forever.
func TestWithContext_ChildCanReadControllingTTY(t *testing.T) {
	master, slavePath := openPTY(t)
	slave, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("open pty slave: %v", err)
	}
	defer func() { _ = slave.Close() }()

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	helper := osexec.Command(self, "-test.run=^$")
	helper.Env = append(os.Environ(), ttyHelperEnv+"=1")
	helper.Stdin, helper.Stdout, helper.Stderr = slave, slave, slave
	// A new session whose controlling terminal is the pty: the helper's group
	// becomes the pty's foreground group, like a shell running dotf.
	helper.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := helper.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	t.Cleanup(func() {
		_ = helper.Process.Kill()
		_ = helper.Wait()
	})

	// Collect everything the pty prints.
	var out bytes.Buffer
	outCh := make(chan []byte, 64)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				outCh <- append([]byte(nil), buf[:n]...)
			}
			if err != nil {
				close(outCh)
				return
			}
		}
	}()

	time.Sleep(500 * time.Millisecond)
	if _, err := master.Write([]byte("hello\n")); err != nil {
		t.Fatalf("write to pty: %v", err)
	}

	deadline := time.After(10 * time.Second)
	for !strings.Contains(out.String(), "got=hello") {
		select {
		case b, ok := <-outCh:
			if !ok {
				t.Fatalf("pty closed before the child echoed its input; output=%q", out.String())
			}
			out.Write(b)
		case <-deadline:
			t.Fatalf("child never read the terminal (stopped by SIGTTIN?); output=%q", out.String())
		}
	}
}

// TestKillDescendants_ReapsOrphanedBackgroundJob is the PR #98 review pin: on
// a terminal Ctrl+C the child shell can exit before cancellation walks its
// tree, and its background job (which ignores SIGINT) is re-parented. With the
// subreaper set it is re-parented to dotf, so KillDescendants still finds it.
func TestKillDescendants_ReapsOrphanedBackgroundJob(t *testing.T) {
	if err := EnableSubreaper(); err != nil {
		t.Skipf("PR_SET_CHILD_SUBREAPER unavailable: %v", err)
	}
	forceForegroundTTY(t, true)

	dir := t.TempDir()
	pidfile := dir + "/sleep.pid"
	r := WithContext(context.Background(), New())
	done := make(chan error, 1)
	// A non-interactive shell starts background jobs with SIGINT ignored,
	// exactly the job a terminal Ctrl+C leaves behind.
	go func() { done <- r.Run("sh", "-c", `sleep 60 & echo $! > "$1"; wait`, "sh", pidfile) }()

	pid := 0
	for deadline := time.Now().Add(5 * time.Second); pid == 0; {
		if data, err := os.ReadFile(pidfile); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
				pid = n
			}
		}
		if pid == 0 {
			if time.Now().After(deadline) {
				t.Fatal("background sleep never started")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

	// The terminal's SIGINT: the shell dies, the ignoring job survives.
	shells := childPIDs()[os.Getpid()]
	for _, s := range shells {
		if s != pid {
			_ = syscall.Kill(s, syscall.SIGINT)
		}
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shell did not exit on SIGINT")
	}
	if processExited(t, pid) {
		t.Fatal("background job died with its shell; the test no longer models the orphan")
	}

	KillDescendants()
	for deadline := time.Now().Add(2 * time.Second); !processExited(t, pid); {
		if time.Now().After(deadline) {
			t.Fatalf("orphaned background job %d survived KillDescendants", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
