//go:build unix

package exec

import (
	"context"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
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

// CommandContext builds an exec.Cmd bound to ctx. WaitDelay bounds how long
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
//
// A direct sudo child gets SIGTERM and a grace period before that SIGKILL (see
// relayThenKill).
//
// Callers that need more SysProcAttr fields must set them on the existing value
// when it is non-nil: replacing it would drop Setpgid and break the group kill.
func CommandContext(ctx context.Context, name string, args ...string) *osexec.Cmd {
	cmd := osexec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 5 * time.Second
	kill := func() error { return killTree(cmd.Process) }
	if !ownsForegroundTTY() {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		kill = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if filepath.Base(name) == "sudo" {
			return relayThenKill(cmd.Process, kill)
		}
		return kill()
	}
	return cmd
}

// sudoGrace is how long a canceled sudo child has to stop its command after
// SIGTERM before it is SIGKILLed. It is a variable so tests can shorten it.
var sudoGrace = 5 * time.Second

// relayThenKill cancels a direct sudo child. Its command is root-owned, so an
// unprivileged dotf cannot signal it, and a SIGKILLed sudo cannot pass the
// signal on: the command would keep running. dotf may signal sudo itself (sudo
// keeps the caller's real uid), and sudo relays a SIGTERM to its command.
//
// Only sudo gets the SIGTERM, not its group or tree, so the command receives it
// once. If sudo is still there after sudoGrace, kill ends it; a command that
// ignored SIGTERM then outlives sudo, which an unprivileged dotf cannot prevent.
//
// It blocks until sudo is reaped or killed. That is safe in exec.Cmd.Cancel:
// Wait reaps the process concurrently, and WaitDelay starts afterwards.
func relayThenKill(sudo *os.Process, kill func() error) error {
	if err := sudo.Signal(syscall.SIGTERM); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return err
		}
		return kill()
	}
	for deadline := time.Now().Add(sudoGrace); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if errors.Is(sudo.Signal(syscall.Signal(0)), os.ErrProcessDone) {
			return nil // The cancel stopped it: Wait reports the context's error.
		}
	}
	if err := kill(); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}
