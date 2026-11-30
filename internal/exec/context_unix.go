//go:build unix

package exec

import (
	"context"
	"os"
	osexec "os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// ownsForegroundTTY reports whether dotf has a controlling terminal and its
// process group is that terminal's foreground group. It is a variable so tests
// can force either mode.
var ownsForegroundTTY = func() bool {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return false // No controlling terminal (CI, cron, systemd, a pipe).
	}
	defer func() { _ = tty.Close() }()
	fg, err := unix.IoctlGetInt(int(tty.Fd()), unix.TIOCGPGRP)
	return err == nil && fg == syscall.Getpgrp()
}

// commandContext builds an exec.Cmd bound to ctx. WaitDelay bounds how long
// Wait blocks on pipes still held open by dying descendants before the call
// returns.
//
// When dotf owns the terminal's foreground group, the child stays in that
// group. Moving it to a group of its own would put it in the background: a
// read of the terminal (a sudo re-prompt, a git credential prompt, an
// installer reading /dev/tty) would raise SIGTTIN and stop the child, and Wait
// would block forever. In the same group, a Ctrl+C from the terminal reaches
// dotf and every descendant at once, as it does for a child of a shell. A
// cancel from a signal sent to dotf alone kills the child and, best effort, its
// descendants (see killTree).
//
// Without a foreground terminal nothing can stop the child for reading one, so
// it runs in its own process group and a cancel SIGKILLs the whole group.
func commandContext(ctx context.Context, name string, args ...string) *osexec.Cmd {
	cmd := osexec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 5 * time.Second
	if ownsForegroundTTY() {
		cmd.Cancel = func() error {
			if cmd.Process == nil {
				return nil
			}
			return killTree(cmd.Process.Pid)
		}
		return cmd
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	return cmd
}
