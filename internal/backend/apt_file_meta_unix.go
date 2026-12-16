//go:build unix

package backend

import (
	"fmt"
	"os"
	"syscall"
)

// statAptFile returns path's permission bits and numeric owner.
func statAptFile(path string) (aptFileMeta, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return aptFileMeta{}, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return aptFileMeta{}, fmt.Errorf("no owner information for %q", path)
	}
	return aptFileMeta{mode: fi.Mode().Perm(), uid: st.Uid, gid: st.Gid}, nil
}
