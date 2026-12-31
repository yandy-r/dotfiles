package gitpin

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// Pin holds the origin URL and commit read from an existing checkout for export.
type Pin struct {
	URL    string
	Commit string
	// Usable reports whether HEAD resolved to a commit. When false, URL and
	// status checks were skipped.
	Usable bool
	// URLValid reports whether Origin was non-empty and accepted by checkURL.
	URLValid bool
}

// ReadPin reads a checkout's HEAD commit and origin URL for export, returning
// every reason it cannot be recorded. It may fetch from origin once to confirm
// the commit is pushed. A nil checkURL means CheckURL.
func (g Git) ReadPin(dir string, checkURL URLCheck) (Pin, []string) {
	if checkURL == nil {
		checkURL = CheckURL
	}
	head, err := g.Run(dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return Pin{}, []string{"not a usable git checkout"}
	}
	pin := Pin{Commit: head, Usable: true}
	var issues []string

	origin, err := g.Origin(dir)
	if err != nil || origin == "" {
		issues = append(issues, "has no origin remote")
	}
	pin.URL = origin
	pin.URLValid = origin != ""
	if pin.URLValid {
		if err := checkURL(origin); err != nil {
			issues = append(issues, "url rejected: "+err.Error())
			pin.URLValid = false
		}
	}

	if dirty, err := g.LocalChanges(dir); err != nil {
		issues = append(issues, "cannot read git status")
	} else if dirty != "" {
		issues = append(issues, "has local changes")
	}

	if pin.URLValid {
		if msg := g.CheckPushed(dir, pin.Commit); msg != "" {
			issues = append(issues, msg)
		}
	}
	return pin, issues
}

// RemedyInput collects the drifted checkouts for Remedies.
type RemedyInput struct {
	CommandPrefix string // e.g. "dotf omarchy plugins"
	Apply         bool
	Ahead         []string
	Diverged      []string
	Look          []string
	Unlisted      []string
}

// Remedies builds the standard fix suggestions for drifted git-pinned
// checkouts: one phrase per kind of fix, each given once.
func Remedies(in RemedyInput) []string {
	var out []string
	if in.Apply {
		out = append(out, "run `"+in.CommandPrefix+" apply`")
	}
	if record := slices.Concat(in.Ahead, in.Unlisted); len(record) > 0 {
		remedy := "run `" + in.CommandPrefix + " export` to record " + strings.Join(record, ", ")
		if len(in.Ahead) > 0 {
			remedy += fmt.Sprintf(" (first push any local commits in %s: export refuses unpushed ones)", strings.Join(in.Ahead, ", "))
		}
		out = append(out, remedy)
	}
	if len(in.Diverged) > 0 {
		drops := "this drops local commits"
		if len(in.Ahead) > 0 { // --force resets these as well
			drops += ", also those of " + strings.Join(in.Ahead, ", ")
		}
		out = append(out, fmt.Sprintf("run `%s apply --force` to reset %s to the pin (%s)", in.CommandPrefix, strings.Join(in.Diverged, ", "), drops))
	}
	if len(in.Look) > 0 {
		them := "it"
		if len(in.Look) > 1 {
			them = "them"
		}
		out = append(out, fmt.Sprintf("check %s yourself, apply will not touch %s", strings.Join(in.Look, ", "), them))
	}
	return out
}
