//go:build unix && !linux

package exec

import (
	"bufio"
	"bytes"
	osexec "os/exec"
	"strconv"
	"strings"
)

// childPIDs maps each parent pid to its children, from `ps` (no procfs here).
// It returns an empty map if ps fails, so only the direct child is killed.
func childPIDs() map[int][]int {
	children := map[int][]int{}
	out, err := osexec.Command("ps", "-A", "-o", "pid=,ppid=").Output()
	if err != nil {
		return children
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 == nil && err2 == nil {
			children[ppid] = append(children[ppid], pid)
		}
	}
	return children
}
