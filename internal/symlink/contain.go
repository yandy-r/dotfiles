package symlink

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// maxDirDepth bounds checkOutsideRepo's walk to "/". Deeper dirs are refused.
const maxDirDepth = 1024

// openOutsideRepo opens dir for mutation and proves, on the opened handle, that
// it lies outside the repo (rootReal; empty disables the check). Symlinks on
// the way to dir are followed, since ~/.config may live elsewhere, but only
// once: what is checked is the directory that was opened, and everything done
// through the returned Root stays in it even if the path is swapped for a
// symlink into the repo afterwards. With create, missing dirs are made one at a
// time, each inside an already checked parent. dir must be readable. dest names the target in a
// *DestInRepoError. The caller closes the Root.
func openOutsideRepo(dest, dir, rootReal string, create bool) (*os.Root, error) {
	// The trailing slash makes a FIFO or other non-directory at dir fail with
	// ENOTDIR instead of blocking the open.
	r, err := os.OpenRoot(dir + "/")
	if parent := filepath.Dir(dir); create && errors.Is(err, fs.ErrNotExist) && parent != dir {
		p, perr := openOutsideRepo(dest, parent, rootReal, true)
		if perr != nil {
			return nil, perr
		}
		defer func() { _ = p.Close() }()
		if merr := p.Mkdir(filepath.Base(dir), dirPerm); merr != nil && !errors.Is(merr, fs.ErrExist) {
			return nil, merr
		}
		r, err = p.OpenRoot(filepath.Base(dir))
	}
	if err != nil {
		return nil, err
	}
	if err := checkOutsideRepo(r, dest, dir, rootReal); err != nil {
		_ = r.Close()
		return nil, err
	}
	return r, nil
}

// checkOutsideRepo returns a *DestInRepoError when r's directory is the repo
// root or lies below it. It walks ".." up from the open handle comparing device
// and inode, so neither a swapped path nor a differently spelled one (a
// case-insensitive filesystem, a bind mount of the repo root) can fool it. A
// bind mount of a dir below the repo root is not recognized. dir is only for
// messages.
func checkOutsideRepo(r *os.Root, dest, dir, rootReal string) error {
	if rootReal == "" {
		return nil
	}
	var repo, top unix.Stat_t
	if err := unix.Stat(rootReal, &repo); err != nil {
		return fmt.Errorf("stat repo root %q: %w", rootReal, err)
	}
	if err := unix.Stat("/", &top); err != nil {
		return fmt.Errorf("stat /: %w", err)
	}
	f, err := r.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	for depth := range maxDirDepth {
		var st unix.Stat_t
		up := "." + strings.Repeat("/..", depth)
		if err := unix.Fstatat(int(f.Fd()), up, &st, 0); err != nil {
			return fmt.Errorf("stat ancestor of %q: %w", dir, err)
		}
		if st.Dev == repo.Dev && st.Ino == repo.Ino {
			resolved, rerr := filepath.EvalSymlinks(dir)
			if rerr != nil {
				resolved = dir
			}
			return &DestInRepoError{Dest: dest, Resolved: resolved}
		}
		if st.Dev == top.Dev && st.Ino == top.Ino {
			return nil
		}
	}
	return fmt.Errorf("%q is nested too deeply to check against the repo", dir)
}

// openForWrite opens the regular file name in dir for writing without ever
// following a symlink at name: os.Root only confines a symlink to dir, which
// may itself contain the repo (~/.config/dotfiles). An existing file keeps its
// contents until the caller truncates it.
func openForWrite(dir *os.Root, name string, mode os.FileMode) (*os.File, error) {
	f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if !errors.Is(err, fs.ErrExist) {
		return f, err
	}
	before, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", name)
	}
	f, err = dir.OpenFile(name, os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	if after, err := f.Stat(); err != nil || !os.SameFile(before, after) {
		_ = f.Close()
		return nil, errors.Join(fmt.Errorf("%q changed while opening", name), err)
	}
	return f, nil
}

// writeFileIn writes in to the regular file name in dir, creating or
// overwriting it. Chmod enforces mode exactly, independent of the umask.
func writeFileIn(dir *os.Root, name string, in io.Reader, mode os.FileMode) error {
	f, err := openForWrite(dir, name, mode)
	if err != nil {
		return err
	}
	err = f.Truncate(0)
	if err == nil {
		_, err = io.Copy(f, in)
	}
	if err == nil {
		err = f.Chmod(mode)
	}
	return errors.Join(err, f.Close())
}

// copyIn copies the file or directory tree srcName in src to dstName in dst,
// creating dst's parent dirs and preserving permission bits. Symlinks inside a
// tree are recreated rather than followed, so a plugin-link-heavy config dir
// cannot fan out into an unbounded copy; sockets, fifos and device nodes inside
// one carry no configuration state and are skipped (top reports whether srcName
// is the dest itself, which is always copied).
func copyIn(src *os.Root, srcName string, dst *os.Root, dstName string, top bool) error {
	info, err := src.Lstat(srcName)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return copyDirIn(src, srcName, dst, dstName, info.Mode().Perm())
	}
	if err := dst.MkdirAll(filepath.Dir(dstName), dirPerm); err != nil {
		return err
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		if top {
			return fmt.Errorf("%q became a symlink", srcName)
		}
		link, err := src.Readlink(srcName)
		if err != nil {
			return err
		}
		return dst.Symlink(link, dstName)
	case info.Mode().IsRegular() || top:
		in, err := src.Open(srcName)
		if err != nil {
			return err
		}
		defer func() { _ = in.Close() }()
		return writeFileIn(dst, dstName, in, info.Mode().Perm())
	default:
		return nil
	}
}

// copyDirIn is copyIn for a directory. The copy gets mode only after its
// children exist: a restrictive one such as 0500 would make creating them fail.
func copyDirIn(src *os.Root, srcName string, dst *os.Root, dstName string, mode os.FileMode) error {
	if err := dst.MkdirAll(dstName, dirPerm); err != nil {
		return err
	}
	d, err := src.Open(srcName)
	if err != nil {
		return err
	}
	ents, err := d.ReadDir(-1)
	_ = d.Close()
	if err != nil {
		return err
	}
	for _, ent := range ents {
		if err := copyIn(src, filepath.Join(srcName, ent.Name()), dst, filepath.Join(dstName, ent.Name()), false); err != nil {
			return err
		}
	}
	out, err := dst.Open(dstName)
	if err != nil {
		return err
	}
	return errors.Join(out.Chmod(mode), out.Close())
}
