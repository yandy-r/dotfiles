package symlink

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

const (
	// dirPerm is the mode for directories the engine creates.
	dirPerm os.FileMode = 0o755
	// zedMode is the mode for the copied Zed settings file.
	zedMode os.FileMode = 0o644
)

// Apply performs the plan's mutations in phase order (Backup, Remove, Link,
// Copy), skipping all writes when opts.DryRun. Before mutating it creates the
// backup dir (only when the plan holds at least one ActionBackup, so a run
// with nothing to back up leaves no empty dir) and the required parent dirs.
// The backup dir is created exclusively: if plan.BackupDir already exists (a
// second run within the same second) a _1, _2, … suffix is chosen instead, so
// an earlier run's copies are never overwritten; plan.BackupDir and
// report.BackupDir record the dir actually used. When opts.BackupDir is set
// (an earlier Apply's report.BackupDir in the same run) that existing dir is
// reused instead, and a dest already recorded in its manifest is an error
// raised before any write.
// A plan with backups runs under the shared backup lock, so a concurrent
// PruneBackups cannot remove the set before its manifest is written; a prune
// that outlasts the wait fails Apply with a *BackupLockError before any write.
// Whenever anything was backed up — including when Apply fails partway — it
// writes (or, for a reused dir, merges into) the dir's BackupManifestName
// atomically, one entry per completed ActionBackup.
// Every mutation goes through a directory handle checked to lie outside the repo
// (see openOutsideRepo), so a parent dir swapped for a symlink into the repo
// while Apply runs cannot redirect a write there; a parent found inside the repo
// fails Apply with a *DestInRepoError.
// Applied records only the mutations actually performed — ActionSkip no-ops
// are excluded, so a converged run reports applied=0; Planned always reflects
// the full plan (skips included). Applied is empty under DryRun.
func (e *Engine) Apply(plan *Plan, opts Options) (report *Report, err error) {
	report = &Report{Planned: plan.Actions, DryRun: opts.DryRun}
	if opts.DryRun {
		return report, nil
	}

	var manifest *BackupManifest
	var backupRoot *os.Root
	fresh := false
	if plan.HasBackups() {
		release, lerr := lockBackups(e.home, syscall.LOCK_SH, backupWriteLockWait, plan.rootReal)
		if lerr != nil {
			return report, lerr
		}
		// Deferred before the manifest write below, so it is released after it.
		defer release()
		dir, m, berr := prepareBackupDir(plan, opts.BackupDir)
		if berr != nil {
			return report, berr
		}
		defer func() { _ = dir.Close() }()
		backupRoot = dir
		plan.BackupDir = filepath.Clean(dir.Name())
		report.BackupDir = plan.BackupDir
		manifest = m
		fresh = opts.BackupDir == ""
	}
	before := 0
	if manifest != nil {
		before = len(manifest.Entries)
		defer func() {
			if len(manifest.Entries) == before {
				// Nothing was backed up (ensureRequiredDirs or the first copy
				// failed): drop a dir this run created rather than leave a
				// manifest-less dir. Removal only succeeds when it is
				// empty, so a partial copy is never discarded.
				if fresh && removeEmptyBackupDir(plan.BackupDir, plan.rootReal) == nil {
					report.BackupDir = ""
				}
				return
			}
			err = errors.Join(err, writeManifest(backupRoot, manifest))
		}()
	}
	if err := e.ensureRequiredDirs(plan.rootReal); err != nil {
		return report, err
	}

	flushed := false
	for _, act := range plan.Actions {
		// Backups come first in the plan. Record them before anything is
		// removed: a dir without a manifest is not listed, so an interrupted
		// run must not leave the only copies in one.
		if act.Kind != ActionBackup && !flushed && manifest != nil && len(manifest.Entries) > before {
			if werr := writeManifest(backupRoot, manifest); werr != nil {
				return report, werr
			}
			flushed = true
		}
		if act.Kind == ActionBackup {
			if berr := e.backupAction(act, backupRoot, plan.rootReal, manifest); berr != nil {
				return report, berr
			}
		} else if err := e.applyAction(act, plan.rootReal); err != nil {
			return report, err
		}
		if act.Kind != ActionSkip {
			report.Applied = append(report.Applied, act)
		}
	}
	return report, nil
}

// prepareBackupDir returns the open backup dir for plan (its Name is the path)
// and the manifest to extend. A dir inside the repo, or containing it, is
// refused.
// With reuse empty it exclusively creates plan.BackupDir (or a _N sibling) and
// starts a fresh manifest. Otherwise reuse must be an existing real dir; its
// manifest (if any) is loaded and every planned backup dest is checked against
// it, so an earlier copy is never overwritten.
func prepareBackupDir(plan *Plan, reuse string) (*os.Root, *BackupManifest, error) {
	if reuse == "" {
		dir, err := createBackupDir(plan.BackupDir, plan.rootReal)
		if err != nil {
			return nil, nil, err
		}
		return dir, &BackupManifest{Version: backupManifestVersion, CreatedAt: time.Now().UTC()}, nil
	}
	fi, err := os.Lstat(reuse)
	if err != nil {
		return nil, nil, fmt.Errorf("symlink: reuse backup dir %q: %w", reuse, err)
	}
	if !fi.IsDir() {
		return nil, nil, fmt.Errorf("symlink: reuse backup dir %q: not a real directory", reuse)
	}
	m, err := readManifest(reuse)
	if err != nil {
		return nil, nil, err
	}
	if m == nil {
		m = &BackupManifest{Version: backupManifestVersion, CreatedAt: time.Now().UTC()}
	}
	seen := make(map[string]bool, len(m.Entries))
	for _, ent := range m.Entries {
		seen[path.Clean(ent.Dest)] = true
	}
	for _, act := range plan.Actions {
		if act.Kind != ActionBackup {
			continue
		}
		dest := path.Clean(act.Spec.Dest)
		if seen[dest] {
			return nil, nil, fmt.Errorf("symlink: backup dir %q already holds a copy of %q", reuse, act.Spec.Dest)
		}
		seen[dest] = true
	}
	dir, err := os.OpenRoot(reuse)
	if err == nil {
		if err = checkBackupRoot(dir, reuse, plan.rootReal); err != nil {
			_ = dir.Close()
		}
	}
	if err != nil {
		return nil, nil, fmt.Errorf("symlink: reuse backup dir %q: %w", reuse, err)
	}
	return dir, m, nil
}

// maxBackupDirSuffix bounds the _N suffixes createBackupDir tries before
// giving up; reaching it means something other than same-second reruns is
// squatting on the names.
const maxBackupDirSuffix = 1000

// createBackupDir creates base, or base_1, base_2, … when it already exists,
// with Mkdir so an existing dir is never reused, and returns it open; its Name
// is the path created. The parent dir is created as needed. A dir that would
// lie inside the repo (rootReal; empty disables the check) is refused with a
// *DestInRepoError before anything is created there.
func createBackupDir(base, rootReal string) (*os.Root, error) {
	parentPath := filepath.Dir(base)
	parent, err := openOutsideRepo(base, parentPath, rootReal, true)
	if err != nil {
		return nil, fmt.Errorf("symlink: create backup dir parent %q: %w", parentPath, err)
	}
	defer func() { _ = parent.Close() }()
	name := filepath.Base(base)
	for i := 1; ; i++ {
		err := parent.Mkdir(name, dirPerm)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) || i > maxBackupDirSuffix {
			return nil, fmt.Errorf("symlink: create backup dir %q: %w", filepath.Join(parentPath, name), err)
		}
		name = filepath.Base(base) + "_" + strconv.Itoa(i)
	}
	dir, err := parent.OpenRoot(name)
	if err == nil {
		// The new dir may have been swapped for a symlink before it was opened.
		if err = checkBackupRoot(dir, filepath.Join(parentPath, name), rootReal); err != nil {
			_ = dir.Close()
		}
	}
	if err != nil {
		return nil, fmt.Errorf("symlink: open backup dir %q: %w", filepath.Join(parentPath, name), err)
	}
	return dir, nil
}

// removeEmptyBackupDir removes the backup dir at p if it is empty, through its
// checked parent like every other mutation.
func removeEmptyBackupDir(p, rootReal string) error {
	parent, err := openOutsideRepo(p, filepath.Dir(p), rootReal, false)
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	return parent.Remove(filepath.Base(p))
}

// HasBackups reports whether the plan contains at least one ActionBackup.
func (p *Plan) HasBackups() bool {
	for _, act := range p.Actions {
		if act.Kind == ActionBackup {
			return true
		}
	}
	return false
}

// applyAction executes a single non-backup planned action against the
// filesystem; Apply routes ActionBackup through backupAction so it can record
// the manifest entry. The mutation runs inside the dest's parent dir, opened
// once and checked to lie outside the repo (rootReal), so neither a parent
// swapped since Plan nor one swapped during the action can redirect it.
func (e *Engine) applyAction(act Action, rootReal string) error {
	if act.Kind == ActionSkip {
		return nil
	}
	if err := guardOutsideRepo(act.Spec.Dest, act.DestAbs, rootReal); err != nil {
		return err
	}
	dir, err := openOutsideRepo(act.Spec.Dest, filepath.Dir(act.DestAbs), rootReal, act.Kind != ActionRemove)
	if err != nil {
		if act.Kind == ActionRemove && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("symlink: open parent dir of %q: %w", act.DestAbs, err)
	}
	defer func() { _ = dir.Close() }()
	switch act.Kind {
	case ActionRemove:
		if err := dir.RemoveAll(filepath.Base(act.DestAbs)); err != nil {
			return fmt.Errorf("symlink: remove %q: %w", act.DestAbs, err)
		}
		return nil
	case ActionLink:
		return doLink(act, dir)
	case ActionCopy:
		return doCopy(act, dir)
	default:
		return fmt.Errorf("symlink: unknown action kind %d", act.Kind)
	}
}

// backupAction copies act's real file or dir tree into the open backup dir via
// backupInto and appends its manifest entry, so every engine backup — link
// blockers and the differing Zed copy dest alike — is restorable. Like
// applyAction it reads the dest through its checked parent dir; the backup dir
// was checked when it was opened.
//
// ActionBackup is planned only for a dest Plan's Lstat saw as neither missing
// nor a symlink: the link default: arm, or a differing regular file at a Copy
// dest. A dest that became a symlink since is an error.
func (e *Engine) backupAction(act Action, backupRoot *os.Root, rootReal string, manifest *BackupManifest) error {
	if err := guardOutsideRepo(act.Spec.Dest, act.DestAbs, rootReal); err != nil {
		return err
	}
	dir, err := openOutsideRepo(act.Spec.Dest, filepath.Dir(act.DestAbs), rootReal, false)
	if err != nil {
		return fmt.Errorf("symlink: open parent dir of %q: %w", act.DestAbs, err)
	}
	defer func() { _ = dir.Close() }()
	kind, err := backupInto(dir, filepath.Base(act.DestAbs), backupRoot, act.Spec.Dest)
	if err != nil {
		return err
	}
	manifest.Entries = append(manifest.Entries, BackupEntry{
		Dest: path.Clean(act.Spec.Dest), Kind: kind, BackedUpAt: time.Now().UTC(),
	})
	return nil
}

// guardOutsideRepo returns a DestInRepoError when path, with its parent dirs
// symlink-resolved, lies inside rootReal. Plan already skips a dest that is its
// own source, so any planned mutation that now lands in the repo is refused.
// An empty rootReal (a Plan not built by Engine.Plan) disables the check. The
// answer can be stale by the time it is used, so it only fails early with the
// exact location (and covers a dest that is the repo root itself); Apply's
// mutations rely on openOutsideRepo.
func guardOutsideRepo(dest, path, rootReal string) error {
	if rootReal == "" {
		return nil
	}
	if loc, ok := resolvedLocation(path); ok && within(rootReal, loc) {
		return &DestInRepoError{Dest: dest, Resolved: loc}
	}
	return nil
}

// doLink creates or repoints a symlink Dest -> Src in dir, the dest's open
// parent. By link time any real file has already been removed (Remove phase),
// so an existing Dest is a symlink that is unlinked before relinking.
func doLink(act Action, dir *os.Root) error {
	name := filepath.Base(act.DestAbs)
	if _, err := dir.Lstat(name); err == nil {
		if err := dir.Remove(name); err != nil {
			return fmt.Errorf("symlink: remove existing link %q: %w", act.DestAbs, err)
		}
	}
	if err := dir.Symlink(act.SrcAbs, name); err != nil {
		return fmt.Errorf("symlink: link %q -> %q: %w", act.DestAbs, act.SrcAbs, err)
	}
	return nil
}

// doCopy implements the Zed exception: unlink a legacy symlink at the dest,
// then copy Src -> Dest (overwrite, 0644) in dir, the dest's open parent. Plan
// schedules it only for a dest that is missing, a symlink, or differing; a
// differing real file has already been saved by the Backup phase when backups
// are on.
func doCopy(act Action, dir *os.Root) error {
	name := filepath.Base(act.DestAbs)
	data, err := os.ReadFile(act.SrcAbs)
	if err != nil {
		return fmt.Errorf("symlink: copy %q -> %q: %w", act.SrcAbs, act.DestAbs, err)
	}
	if fi, err := dir.Lstat(name); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		if err := dir.Remove(name); err != nil {
			return fmt.Errorf("symlink: remove legacy symlink %q: %w", act.DestAbs, err)
		}
	}
	if err := writeFileIn(dir, name, bytes.NewReader(data), zedMode); err != nil {
		return fmt.Errorf("symlink: copy %q -> %q: %w", act.SrcAbs, act.DestAbs, err)
	}
	return nil
}

// ensureRequiredDirs creates the load-bearing parent directories the linker
// depends on. One that would be created inside the repo is refused with a
// *DestInRepoError; one that already exists needs no write, so a supported
// parent-dir link (~/.config/zed -> $REPO/zed) is left alone.
func (e *Engine) ensureRequiredDirs(rootReal string) error {
	for _, dir := range requiredDirs(e.home) {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			continue
		}
		dest, err := filepath.Rel(e.home, dir)
		if err != nil {
			dest = dir
		}
		r, err := openOutsideRepo(filepath.ToSlash(dest), dir, rootReal, true)
		if err != nil {
			return fmt.Errorf("symlink: create required dir %q: %w", dir, err)
		}
		_ = r.Close()
	}
	return nil
}

// requiredDirs returns the fixed list of directories pre-created before
// linking, covering the parent of every managed dest.
func requiredDirs(home string) []string {
	return []string{
		filepath.Join(home, ".ssh"),
		filepath.Join(home, ".zsh", "completions"),
		filepath.Join(home, ".config"),
		filepath.Join(home, ".branchlet"),
		filepath.Join(home, ".config", "atuin"),
		filepath.Join(home, ".config", "lazygit"),
		filepath.Join(home, ".config", "systemd", "user"),
		filepath.Join(home, ".config", "zed"),
		filepath.Join(home, ".local", "share", "applications"),
	}
}

// copyTree recursively copies the directory tree at src to dst for Restore,
// recreating directories, regular files (atomically, with their permission
// bits) and symlinks.
func copyTree(src, dst string) error {
	// Directories are created with dirPerm during the walk (WalkDir visits a
	// parent before its children, so recreating a restrictive mode such as
	// 0500 up front would make copying that dir's children fail) and given
	// their source permission bits afterwards, deepest first.
	type dirMode struct {
		path string
		mode os.FileMode
	}
	var dirs []dirMode
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(src, p)
		if rerr != nil {
			return rerr
		}
		target := filepath.Join(dst, rel)
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		switch {
		case d.IsDir():
			dirs = append(dirs, dirMode{target, info.Mode().Perm()})
			return os.MkdirAll(target, dirPerm)
		case info.Mode()&os.ModeSymlink != 0:
			// Recreate the link rather than follow it, so a plugin-link-heavy
			// config dir cannot fan out into an unbounded copy.
			link, lerr := os.Readlink(p)
			if lerr != nil {
				return lerr
			}
			if merr := os.MkdirAll(filepath.Dir(target), dirPerm); merr != nil {
				return merr
			}
			return os.Symlink(link, target)
		case info.Mode().IsRegular():
			return copyFileAtomic(p, target, info.Mode().Perm())
		default:
			// Sockets, fifos and device nodes carry no configuration state and
			// cannot be meaningfully recreated; skip them.
			return nil
		}
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if cerr := os.Chmod(dirs[i].path, dirs[i].mode); cerr != nil {
			return cerr
		}
	}
	return nil
}
