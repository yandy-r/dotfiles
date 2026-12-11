package omarchyplugins

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// State is how one installed plugin compares with its list entry.
type State string

// The states, in the order inspect decides them (the commit states come last).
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

// Item is one listed plugin as found on this host.
type Item struct {
	Plugin Plugin `json:"plugin"`
	State  State  `json:"state"`
	// Head is the checkout's commit, when there is a usable checkout.
	Head string `json:"head,omitempty"`
	// Enabled is nil when the shell is not running or does not know the plugin.
	Enabled *bool `json:"enabled"`
}

// Drifted reports whether the host differs from the list: the checkout is not
// at the pin, or the plugin is listed enabled and the shell says it is off.
func (i Item) Drifted() bool {
	if i.State != StateOK {
		return true
	}
	return i.Plugin.Enabled && i.Enabled != nil && !*i.Enabled
}

// Report is the result of Status.
type Report struct {
	// Exists is whether the list file exists.
	Exists       bool
	ShellRunning bool
	// Items are the listed plugins, in list order.
	Items []Item
	// Unlisted are the ids, sorted, of git checkouts that are not in the list.
	Unlisted []string
}

// Status compares the list with this host. It is read-only and offline: it
// never fetches, and it asks git not to refresh the index.
func (e *Engine) Status() (Report, error) {
	l, exists, err := LoadList(e.ListPath, e.CheckURL)
	if err != nil {
		return Report{}, err
	}
	live, running := e.live()
	rep := Report{Exists: exists, ShellRunning: running, Items: make([]Item, 0, len(l.Plugins))}
	listed := make(map[string]bool, len(l.Plugins))
	for _, p := range l.Plugins {
		listed[p.ID] = true
		state, head, err := e.inspect(p)
		if err != nil {
			return Report{}, fmt.Errorf("plugin %s: %w", p.ID, err)
		}
		it := Item{Plugin: p, State: state, Head: head}
		if lp, ok := live[p.ID]; ok {
			enabled := lp.Enabled
			it.Enabled = &enabled
		}
		rep.Items = append(rep.Items, it)
	}
	rep.Unlisted, err = e.unlisted(listed)
	if err != nil {
		return Report{}, err
	}
	return rep, nil
}

// Remedies says how to settle the differences in rep: one phrase per kind of
// fix, each given once. Status and doctor both use it,
// so neither suggests a plain `apply` for a plugin that apply leaves alone.
func (e *Engine) Remedies(rep Report) []string {
	apply := false
	var ahead, diverged, look []string
	for _, it := range rep.Items {
		if !it.Drifted() {
			continue
		}
		switch it.State {
		case StateAhead:
			ahead = append(ahead, it.Plugin.ID)
		case StateDiverged:
			diverged = append(diverged, it.Plugin.ID)
		case StateModified, StateWrongURL, StateNotGit:
			look = append(look, fmt.Sprintf("%s (%s)", filepath.Join(e.PluginsDir, it.Plugin.ID), it.State))
		default: // missing, behind, differs, or at the pin but off
			apply = true
		}
	}

	var out []string
	if apply {
		out = append(out, "run `dotf omarchy plugins apply`")
	}
	if record := slices.Concat(ahead, rep.Unlisted); len(record) > 0 {
		remedy := "run `dotf omarchy plugins export` to record " + strings.Join(record, ", ")
		if len(ahead) > 0 {
			remedy += fmt.Sprintf(" (first push any local commits in %s: export refuses unpushed ones)", strings.Join(ahead, ", "))
		}
		out = append(out, remedy)
	}
	if len(diverged) > 0 {
		drops := "this drops local commits"
		if len(ahead) > 0 { // --force resets these as well
			drops += ", also those of " + strings.Join(ahead, ", ")
		}
		out = append(out, fmt.Sprintf("run `dotf omarchy plugins apply --force` to reset %s to the pin (%s)", strings.Join(diverged, ", "), drops))
	}
	if len(look) > 0 {
		them := "it"
		if len(look) > 1 {
			them = "them"
		}
		out = append(out, fmt.Sprintf("check %s yourself, apply will not touch %s", strings.Join(look, ", "), them))
	}
	return out
}

// inspect classifies the checkout of p and returns the state and its HEAD. The
// checks run in a fixed order, and the first that applies wins: missing,
// not-git, wrong-url, modified, then the commit comparison. It never fetches.
func (e *Engine) inspect(p Plugin) (State, string, error) {
	dir := filepath.Join(e.PluginsDir, p.ID)
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return StateMissing, "", nil
	}
	if err != nil {
		return "", "", err
	}
	// A symlink is never treated as a checkout, even to a good one: apply must
	// not write through it.
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return StateNotGit, "", nil
	}
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return StateNotGit, "", nil
		}
		return "", "", err
	}
	head, err := e.git(dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		if exitCode(err) > 0 { // a .git that git cannot read a HEAD from is no checkout
			return StateNotGit, "", nil
		}
		return "", "", err
	}

	// config --get, not `remote get-url`: get-url applies insteadOf rules, and
	// the list records the URL as it was given to clone.
	origin, err := e.git(dir, "config", "--get", "remote.origin.url")
	if err != nil && exitCode(err) != 1 { // exit 1 is "no such key"
		return "", "", err
	}
	if normalizeURL(origin) != normalizeURL(p.URL) {
		return StateWrongURL, head, nil
	}

	dirty, err := e.localChanges(dir)
	if err != nil {
		return "", "", err
	}
	if dirty != "" {
		return StateModified, head, nil
	}

	if head == p.Commit {
		return StateOK, head, nil
	}
	if _, err := e.git(dir, "cat-file", "-e", p.Commit+"^{commit}"); err != nil {
		if exitCode(err) > 0 {
			return StateDiffers, head, nil
		}
		return "", "", err
	}
	behind, err := e.isAncestor(dir, head, p.Commit)
	if err != nil {
		return "", "", err
	}
	if behind {
		return StateBehind, head, nil
	}
	ahead, err := e.isAncestor(dir, p.Commit, head)
	if err != nil {
		return "", "", err
	}
	if ahead {
		return StateAhead, head, nil
	}
	return StateDiverged, head, nil
}

// localChanges is git's list of changed and untracked files, empty for a clean
// checkout. The flag overrides status.showUntrackedFiles, which can hide files.
func (e *Engine) localChanges(dir string) (string, error) {
	return e.git(dir, "--no-optional-locks", "status", "--porcelain", "--untracked-files=normal")
}

// isAncestor reports whether commit a is an ancestor of b (or equal to it).
func (e *Engine) isAncestor(dir, a, b string) (bool, error) {
	_, err := e.git(dir, "merge-base", "--is-ancestor", a, b)
	switch {
	case err == nil:
		return true, nil
	case exitCode(err) == 1:
		return false, nil
	default:
		return false, err
	}
}

// normalizeURL makes two spellings of one remote compare equal: git accepts a
// URL with or without the trailing ".git" and "/".
func normalizeURL(u string) string {
	u = strings.TrimRight(u, "/")
	u = strings.TrimSuffix(u, ".git")
	return strings.TrimRight(u, "/")
}

// unlisted returns the sorted ids of git checkouts in the plugins folder that
// are not in listed. Symlinks, hidden folders (apply's staging area), folders
// without .git and Omarchy's own ids are not plugins this tool tracks.
func (e *Engine) unlisted(listed map[string]bool) ([]string, error) {
	entries, err := os.ReadDir(e.PluginsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, ent := range entries {
		id := ent.Name()
		if listed[id] || strings.HasPrefix(id, ".") || strings.HasPrefix(id, reservedPrefix) || !ent.IsDir() {
			continue // DirEntry.IsDir is false for a symlink, even to a folder
		}
		if _, err := os.Lstat(filepath.Join(e.PluginsDir, id, ".git")); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}
