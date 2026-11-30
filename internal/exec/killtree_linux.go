//go:build linux

package exec

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// killTree SIGKILLs pid and every descendant found in /proc. The tree is
// listed before any kill so orphans re-parented to init are not missed; a
// descendant forked during the walk can escape (best effort). Errors on
// descendants are ignored: one may have exited, or be root-owned behind sudo.
func killTree(pid int) error {
	children := map[int][]int{}
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		p, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if ppid, ok := parentPID(p); ok {
			children[ppid] = append(children[ppid], p)
		}
	}
	var tree []int
	for queue := []int{pid}; len(queue) > 0; queue = queue[1:] {
		tree = append(tree, queue[0])
		queue = append(queue, children[queue[0]]...)
	}
	err := syscall.Kill(pid, syscall.SIGKILL)
	for _, p := range tree[1:] {
		_ = syscall.Kill(p, syscall.SIGKILL)
	}
	return err
}

// parentPID reads the parent pid from /proc/<pid>/stat. The command name in
// field 2 may hold spaces or parentheses, so parsing starts after the last ')'.
func parentPID(pid int) (int, bool) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	s := string(data)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, false
	}
	fields := strings.Fields(s[i+1:])
	if len(fields) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	return ppid, err == nil
}
