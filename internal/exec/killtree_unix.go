//go:build unix

package exec

import (
	"errors"
	"os"
	"syscall"
)

// killTree SIGKILLs proc and every descendant it can find. The tree is listed
// before any kill, so descendants re-parented to init by the first kill are
// not missed; one forked during the walk can escape (best effort). Errors on
// descendants are ignored: one may have exited, or be root-owned behind sudo.
// The direct child goes through os.Process.Kill, so a child that already
// exited yields os.ErrProcessDone, which exec.Cmd ignores.
func killTree(proc *os.Process) error {
	children := childPIDs()
	var tree []int
	for queue := children[proc.Pid]; len(queue) > 0; queue = queue[1:] {
		tree = append(tree, queue[0])
		queue = append(queue, children[queue[0]]...)
	}
	err := proc.Kill()
	for _, p := range tree {
		_ = syscall.Kill(p, syscall.SIGKILL)
	}
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}
