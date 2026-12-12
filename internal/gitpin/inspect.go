package gitpin

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// State is how one checkout compares with the commit its list pins it to.
type State string

// The states, in the order Inspect decides them (the commit states come last).
const (
	StateOK       State = "ok"
	StateMissing  State = "missing"
	StateBehind   State = "behind"    // the pin is ahead of the checkout
	StateAhead    State = "ahead"     // the checkout is ahead of the pin
	StateDiverged State = "diverged"  // each has commits the other lacks
	StateDiffers  State = "differs"   // the pin is not in the checkout, so which side is newer is unknown
	StateModified State = "modified"  // local changes, tracked or untracked
	StateWrongURL State = "wrong-url" // origin is not the listed URL
	StateNotGit   State = "not-git"   // a folder without .git, or a symlink
)

// Inspect classifies the checkout at dir against url and commit, and returns
// the state and its HEAD. The checks run in a fixed order, and the first that
// applies wins: missing, not-git, wrong-url, modified, then the commit
// comparison. It never fetches.
func (g Git) Inspect(dir, url, commit string) (State, string, error) {
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return StateMissing, "", nil
	}
	if err != nil {
		return "", "", err
	}
	// A symlink is never treated as a checkout, even to a good one: nothing may
	// write through it.
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return StateNotGit, "", nil
	}
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return StateNotGit, "", nil
		}
		return "", "", err
	}
	head, err := g.Run(dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		if ExitCode(err) > 0 { // a .git that git cannot read a HEAD from is no checkout
			return StateNotGit, "", nil
		}
		return "", "", err
	}

	// config --get, not `remote get-url`: get-url applies insteadOf rules, and
	// the list records the URL as it was given to clone.
	origin, err := g.Run(dir, "config", "--get", "remote.origin.url")
	if err != nil && ExitCode(err) != 1 { // exit 1 is "no such key"
		return "", "", err
	}
	if NormalizeURL(origin) != NormalizeURL(url) {
		return StateWrongURL, head, nil
	}

	dirty, err := g.LocalChanges(dir)
	if err != nil {
		return "", "", err
	}
	if dirty != "" {
		return StateModified, head, nil
	}

	if head == commit {
		return StateOK, head, nil
	}
	if _, err := g.Run(dir, "cat-file", "-e", commit+"^{commit}"); err != nil {
		if ExitCode(err) > 0 {
			return StateDiffers, head, nil
		}
		return "", "", err
	}
	behind, err := g.IsAncestor(dir, head, commit)
	if err != nil {
		return "", "", err
	}
	if behind {
		return StateBehind, head, nil
	}
	ahead, err := g.IsAncestor(dir, commit, head)
	if err != nil {
		return "", "", err
	}
	if ahead {
		return StateAhead, head, nil
	}
	return StateDiverged, head, nil
}

// Origin is the checkout's origin URL as configured (insteadOf rules are not
// applied), or empty when it has none.
func (g Git) Origin(dir string) (string, error) {
	origin, err := g.Run(dir, "config", "--get", "remote.origin.url")
	if err != nil && ExitCode(err) == 1 {
		return "", nil
	}
	return origin, err
}
