// Package fsutil holds small filesystem helpers shared across dotf's engines.
package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// WriteAtomic replaces path with data via a temp file in the same directory
// and a rename. Same-directory is load-bearing: the rename is then
// same-filesystem and atomic, so a crash leaves either the old file or the new
// one, never a truncated one. The temp file is chmod'ed to perm before any
// rename (so the umask cannot weaken it and there is no looser window) and
// synced before it is renamed.
//
// When dirPerm is non-zero, missing parent directories are created with it;
// when it is zero the parent must already exist.
//
// A rename replaces a symlink at path rather than writing through it; callers
// that must write through a link resolve it first.
func WriteAtomic(path string, data []byte, perm, dirPerm os.FileMode) (err error) {
	dir := filepath.Dir(path)
	if dirPerm != 0 {
		if err := os.MkdirAll(dir, dirPerm); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
	}
	// A short fixed prefix, not one built from the basename: a valid basename
	// near NAME_MAX plus any prefix and the random suffix would not fit.
	tmp, err := os.CreateTemp(dir, ".dotf-*")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	name := tmp.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(name)
		}
	}()
	_, werr := tmp.Write(data)
	if err := errors.Join(werr, tmp.Chmod(perm), tmp.Sync()); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
