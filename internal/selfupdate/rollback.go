package selfupdate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/yandy-r/dotfiles/internal/platform"
	"github.com/yandy-r/dotfiles/internal/version"
)

// prevSuffix names the kept binary next to the installed one: dotf -> dotf.prev.
const prevSuffix = ".prev"

// ErrNoPrevious is returned by Rollback when no previous binary was kept.
var ErrNoPrevious = errors.New("self-update: no previous binary to roll back to")

// previousPath is where the binary replaced at exe is kept.
func previousPath(exe string) string { return exe + prevSuffix }

// Rollback swaps the installed binary with the kept previous one, offline. The
// replaced binary becomes the new dotf.prev, so a second Rollback undoes the
// first. It also works when dotf.prev itself is running, for a release too
// broken to start. With dryRun it only reports the paths.
func Rollback(dryRun bool, info platform.Info) (Result, error) {
	if err := checkSupported(info); err != nil {
		return Result{}, err
	}
	exe, err := resolveExecutable()
	if err != nil {
		return Result{}, err
	}
	exe = strings.TrimSuffix(exe, prevSuffix)
	prev := previousPath(exe)
	res := Result{Current: normalize(version.Version), Target: exe, Previous: prev}

	fi, err := os.Lstat(prev)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return res, fmt.Errorf("%w: %s does not exist", ErrNoPrevious, prev)
	case err != nil:
		return res, fmt.Errorf("self-update: %w", err)
	case !fi.Mode().IsRegular() || fi.Size() == 0:
		return res, fmt.Errorf("%w: %s is not a usable binary", ErrNoPrevious, prev)
	}
	if dryRun {
		return res, nil
	}
	return res, swapBinary(exe, prev)
}
