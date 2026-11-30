//go:build linux

package exec

import "golang.org/x/sys/unix"

// EnableSubreaper marks this process a child subreaper: orphaned descendants
// are re-parented to it instead of init, so KillDescendants can still reach
// them after their parent exits. Orphans that exit on their own stay zombies
// until this process exits, which is harmless for a CLI run.
func EnableSubreaper() error {
	return unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0)
}
