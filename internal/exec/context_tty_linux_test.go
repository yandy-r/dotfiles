//go:build linux

package exec

import (
	"bytes"
	"context"
	"fmt"
	"os"
	osexec "os/exec"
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
