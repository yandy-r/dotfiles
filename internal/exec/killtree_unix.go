//go:build unix

package exec

import (
	"errors"
	"os"
	"syscall"
)

// killTree SIGKILLs proc and every descendant it can find. The tree is listed
// before any kill, so descendants re-parented by the first kill are not
// missed; one forked during the walk can escape (best effort). Errors on
// descendants are ignored: one may have exited, or be root-owned behind sudo.
// The direct child goes through os.Process.Kill, so a child that already
// exited yields os.ErrProcessDone, which exec.Cmd ignores.
func killTree(proc *os.Process) error {
	tree := descendants(childPIDs(), proc.Pid)
	err := proc.Kill()
	for _, p := range tree {
		_ = syscall.Kill(p, syscall.SIGKILL)
	}
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

// KillDescendants SIGKILLs every live descendant of this process. It is the
// abort-time sweep: a command whose shell died on a terminal Ctrl+C can leave
// a background job that ignores SIGINT. With EnableSubreaper that job is
// re-parented to this process instead of init, so the sweep still finds it.
// Best effort, like killTree.
func KillDescendants() {
	for _, p := range descendants(childPIDs(), os.Getpid()) {
		_ = syscall.Kill(p, syscall.SIGKILL)
	}
}

// descendants lists every pid below root in the parent→children map,
// breadth first, excluding root.
func descendants(children map[int][]int, root int) []int {
	var tree []int
	for queue := children[root]; len(queue) > 0; queue = queue[1:] {
		tree = append(tree, queue[0])
		queue = append(queue, children[queue[0]]...)
	}
	return tree
}
