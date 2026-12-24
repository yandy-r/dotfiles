package symlink

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// BackupLockName is the advisory lock file under BackupRoot. Everything that
// writes or reads back a backup set holds it shared; PruneBackups holds it
// exclusively. The file is never removed: unlinking it would let two holders
// lock different inodes.
const BackupLockName = ".dotf-backup.lock"

// backupLockPoll is how often a contended backup lock is retried.
const backupLockPoll = 50 * time.Millisecond

// backupWriteLockWait bounds how long a backup writer waits for a running
// prune. A var so tests can shorten it.
var backupWriteLockWait = 30 * time.Second

// BackupLockError is returned when the backup lock stayed held by another
// process for the whole wait. Nothing was changed.
type BackupLockError struct {
	// Path is the lock file.
	Path string
	// Wait is how long the caller waited.
	Wait time.Duration
}

// Error implements the error interface.
func (e *BackupLockError) Error() string {
	return fmt.Sprintf("symlink: backups are in use by another dotf run (lock %q still held after %s); retry when it finishes",
		e.Path, e.Wait)
}

// LockBackupWrites takes the shared backup lock, so no PruneBackups can run
// until release is called. Apply, Restore, BackupFiles and a restoring Unlink
// take it themselves; a caller needs it only to keep one backup set safe across
// several of those calls (shared holds nest freely).
func LockBackupWrites(home string) (release func(), err error) {
	return lockBackups(home, syscall.LOCK_SH, backupWriteLockWait, "")
}

// LockBackupWrites is the package-level LockBackupWrites for a caller about to
// Apply: like Apply it refuses, with a *DestInRepoError, to create the lock file
// inside the repo.
func (e *Engine) LockBackupWrites() (release func(), err error) {
	rootReal, err := e.resolveRepoRoot()
	if err != nil {
		return nil, err
	}
	return lockBackups(e.home, syscall.LOCK_SH, backupWriteLockWait, rootReal)
}

// lockBackups flocks the backup lock file in mode how (LOCK_SH or LOCK_EX),
// retrying for up to wait before giving up with a *BackupLockError. The kernel
// drops the lock when the process dies, so it can never go stale. A lock file
// that would lie inside the repo (rootReal; empty disables the check) is refused
// with a *DestInRepoError.
func lockBackups(home string, how int, wait time.Duration, rootReal string) (func(), error) {
	p := filepath.Join(BackupRoot(home), BackupLockName)
	f, err := openBackupLock(p, rootReal)
	if err != nil {
		// Without write access to BackupRoot the lock file may not be
		// creatable. A shared holder goes on unlocked, so a restore still works
		// there; that is safe because PruneBackups fails on the same file.
		if how == syscall.LOCK_SH && (errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS)) {
			return func() {}, nil
		}
		return nil, fmt.Errorf("symlink: open backup lock: %w", err)
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		if err == nil {
			// Closing the only descriptor of this open releases the lock.
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, fmt.Errorf("symlink: lock %q: %w", p, err)
		}
		if !time.Now().Before(deadline) {
			_ = f.Close()
			return nil, &BackupLockError{Path: p, Wait: wait}
		}
		time.Sleep(backupLockPoll)
	}
}

// openBackupLock opens the lock file at p, creating it and its parent dirs as
// needed. Creation is exclusive, so a symlink at p is never created through.
func openBackupLock(p, rootReal string) (*os.File, error) {
	dir, err := openOutsideRepo(p, filepath.Dir(p), rootReal, true)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	f, err := dir.Open(BackupLockName)
	if !errors.Is(err, fs.ErrNotExist) {
		return f, err
	}
	f, err = dir.OpenFile(BackupLockName, os.O_RDONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		// Another dotf created it in between.
		return dir.Open(BackupLockName)
	}
	return f, err
}

// PruneBackups deletes the selected sets while holding the backup lock
// exclusively, so a set that a concurrent link, apply, setup or restore is
// using is never removed. It waits up to wait for the lock, then fails with a
// *BackupLockError having deleted nothing. A set that changed since it was
// selected (a writer finished it meanwhile) is left in place and reported as
// an error. It returns the sets removed; one failure does not stop the rest.
func PruneBackups(home string, sets []BackupSet, wait time.Duration) ([]BackupSet, error) {
	if len(sets) == 0 {
		return nil, nil
	}
	release, err := lockBackups(home, syscall.LOCK_EX, wait, "")
	if err != nil {
		return nil, err
	}
	defer release()

	var removed []BackupSet
	var errs []error
	for _, s := range sets {
		now, err := FindBackup(home, s.ID)
		if err == nil && (len(now.Entries) != len(s.Entries) || !now.CreatedAt.Equal(s.CreatedAt)) {
			err = fmt.Errorf("symlink: backup %q changed since it was listed; not removed", s.ID)
		}
		if err == nil {
			err = removeBackup(home, s)
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		removed = append(removed, s)
	}
	return removed, errors.Join(errs...)
}
