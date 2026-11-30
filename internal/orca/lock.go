package orca

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// orcadLock is the subset of <userData>/orcad.lock dotf reads. The file also
// carries a nonce and machine identity, which are never read or printed.
type orcadLock struct {
	PID             int    `json:"pid"`
	Role            string `json:"role"`
	BootID          string `json:"bootId"`
	LinuxStartTicks string `json:"linuxStartTicks"`
}

// LockInUse reports the process named by <dataDir>/orcad.lock when it is still
// alive. Orca's GUI and its headless server take this lock (one per data root)
// for their whole lifetime and remove it on a clean exit, so it is the primary
// "Orca is running" signal: the DB handle itself can be closed while idle.
//
// On Linux (procRoot non-empty) a lock is live only when its pid exists, its
// boot id matches this boot, and its start ticks match the pid's, so a stale
// lock whose pid was reused never blocks apply. Elsewhere liveness is kill(pid, 0).
func LockInUse(dataDir, procRoot string) InUseFunc {
	return func(string) ([]Holder, error) {
		data, err := os.ReadFile(filepath.Join(dataDir, "orcad.lock"))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("orca: read orcad.lock: %w", err)
		}
		var l orcadLock
		if err := json.Unmarshal(data, &l); err != nil || l.PID <= 0 {
			// An unreadable lock is treated as held: apply must not guess.
			return []Holder{{PID: l.PID, Name: "orcad.lock (unparseable)"}}, nil
		}
		name := "orca " + l.Role
		if strings.TrimSpace(l.Role) == "" {
			name = "orca"
		}
		if procRoot == "" {
			if err := syscall.Kill(l.PID, 0); err == nil || errors.Is(err, syscall.EPERM) {
				return []Holder{{PID: l.PID, Name: name}}, nil
			}
			return nil, nil
		}
		live, err := lockLiveOnLinux(procRoot, l)
		if err != nil {
			return nil, err
		}
		if !live {
			return nil, nil
		}
		return []Holder{{PID: l.PID, Name: name}}, nil
	}
}

// lockLiveOnLinux fails closed: only a missing pid, another boot's lock, or
// start ticks that prove the pid was reused count as stale.
func lockLiveOnLinux(procRoot string, l orcadLock) (bool, error) {
	stat, err := os.ReadFile(filepath.Join(procRoot, fmt.Sprint(l.PID), "stat"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("orca: check orcad.lock pid %d: %w", l.PID, err)
	}
	if l.BootID != "" {
		if boot, err := os.ReadFile(filepath.Join(procRoot, "sys", "kernel", "random", "boot_id")); err == nil &&
			strings.TrimSpace(string(boot)) != l.BootID {
			return false, nil
		}
	}
	ticks := startTicks(string(stat))
	if l.LinuxStartTicks == "" || ticks == "" {
		return true, nil
	}
	return ticks == l.LinuxStartTicks, nil
}

// startTicks returns field 22 (starttime) of /proc/<pid>/stat. The comm field
// may contain spaces and parentheses, so fields are counted after the last ')'.
func startTicks(stat string) string {
	i := strings.LastIndexByte(stat, ')')
	if i < 0 {
		return ""
	}
	fields := strings.Fields(stat[i+1:])
	// fields[0] is field 3 (state); starttime is field 22.
	if len(fields) < 20 {
		return ""
	}
	return fields[19]
}

// AnyInUse merges several detectors; a detector error fails closed.
func AnyInUse(detectors ...InUseFunc) InUseFunc {
	return func(db string) ([]Holder, error) {
		var out []Holder
		seen := map[int]bool{}
		for _, d := range detectors {
			hs, err := d(db)
			if err != nil {
				return nil, err
			}
			for _, h := range hs {
				if !seen[h.PID] {
					seen[h.PID] = true
					out = append(out, h)
				}
			}
		}
		return out, nil
	}
}
