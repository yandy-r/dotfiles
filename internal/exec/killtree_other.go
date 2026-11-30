//go:build unix && !linux

package exec

import "syscall"

// killTree SIGKILLs pid only: there is no procfs to find descendants. A
// terminal Ctrl+C still reaches them, because they share dotf's foreground
// process group.
func killTree(pid int) error {
	return syscall.Kill(pid, syscall.SIGKILL)
}
