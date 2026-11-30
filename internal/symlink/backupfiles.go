package symlink

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"
)

// BackupFiles copies the existing regular files among dests ($HOME-relative,
// slash form) into a new backup set under BackupRoot(home) and writes its
// manifest, so commands outside the link engine (dotf orca apply) produce sets
// that `dotf backup list|restore|prune` already understand. Missing dests are
// skipped; a symlink or non-regular dest is an error, as is a dest that leaves
// $HOME. It returns the created dir, or "" when no dest existed.
func BackupFiles(home string, dests []string, now time.Time) (string, error) {
	type src struct{ dest, abs string }
	var srcs []src
	for _, d := range dests {
		clean := path.Clean(d)
		if !filepath.IsLocal(filepath.FromSlash(clean)) {
			return "", fmt.Errorf("symlink: backup dest %q is not inside $HOME", d)
		}
		abs := filepath.Join(home, filepath.FromSlash(clean))
		fi, err := os.Lstat(abs)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("symlink: stat backup source %q: %w", abs, err)
		}
		if !fi.Mode().IsRegular() {
			return "", fmt.Errorf("symlink: backup source %q is not a regular file", abs)
		}
		srcs = append(srcs, src{dest: clean, abs: abs})
	}
	if len(srcs) == 0 {
		return "", nil
	}
	dir, err := createBackupDir(newBackupBase(home, now))
	if err != nil {
		return "", err
	}
	m := &BackupManifest{Version: backupManifestVersion, CreatedAt: now.UTC()}
	for _, s := range srcs {
		kind, err := backupInto(s.abs, dir, s.dest)
		if err != nil {
			return dir, err
		}
		m.Entries = append(m.Entries, BackupEntry{Dest: s.dest, Kind: kind, BackedUpAt: time.Now().UTC()})
	}
	return dir, writeManifest(dir, m)
}
