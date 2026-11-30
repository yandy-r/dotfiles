package orca

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// KeybindingsState compares ~/.orca/keybindings.json with the repo copy.
type KeybindingsState string

// Keybindings states, as diff and status print them.
const (
	KeybindingsAbsent   KeybindingsState = "absent"    // neither side has a file
	KeybindingsInSync   KeybindingsState = "in-sync"   // identical, or live links to the repo
	KeybindingsChanged  KeybindingsState = "changed"   // both exist and differ
	KeybindingsRepoOnly KeybindingsState = "repo-only" // apply would create the live file
	KeybindingsLiveOnly KeybindingsState = "live-only" // export would capture it
)

// Drifted reports whether apply would write the live file.
func (s KeybindingsState) Drifted() bool {
	return s == KeybindingsChanged || s == KeybindingsRepoOnly
}

// The keybindings file holds sparse overrides only ("commonOverrides" for
// every OS, "platformOverrides" per OS), so one copy serves Linux and macOS.
// It is copied verbatim in both directions rather than symlinked: dotf never
// has to guess the file's schema (it only ever carries a file Orca wrote), and
// no link is created on hosts that do not run Orca.

func readOptional(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("orca: read %s: %w", path, err)
	}
	return data, true, nil
}

// linksTo reports whether link is a symlink resolving to target.
func linksTo(link, target string) bool {
	fi, err := os.Lstat(link)
	if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		return false
	}
	a, errA := filepath.EvalSymlinks(link)
	b, errB := filepath.EvalSymlinks(target)
	return errA == nil && errB == nil && a == b
}

func (e *Engine) keybindingsState() (KeybindingsState, error) {
	if linksTo(e.Paths.Keybindings, e.Paths.RepoKeybindings) {
		return KeybindingsInSync, nil
	}
	live, liveOK, err := readOptional(e.Paths.Keybindings)
	if err != nil {
		return "", err
	}
	repo, repoOK, err := readOptional(e.Paths.RepoKeybindings)
	if err != nil {
		return "", err
	}
	switch {
	case !liveOK && !repoOK:
		return KeybindingsAbsent, nil
	case !liveOK:
		return KeybindingsRepoOnly, nil
	case !repoOK:
		return KeybindingsLiveOnly, nil
	case bytes.Equal(live, repo):
		return KeybindingsInSync, nil
	default:
		return KeybindingsChanged, nil
	}
}

// validKeybindings checks the repo copy is a JSON object before it replaces
// the live file: a hand-edit typo must not break Orca's keybindings.
func validKeybindings(data []byte, path string) error {
	if _, err := DecodeDoc(data); err != nil {
		return fmt.Errorf("orca: %s: %w", path, err)
	}
	return nil
}

func copyKeybindings(src, dst string, perm fs.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("orca: read %s: %w", src, err)
	}
	if err := validKeybindings(data, src); err != nil {
		return err
	}
	// Replace through a symlink's target when the live path is one (a
	// pre-existing user link), the same way Orca's own writer resolves links.
	if resolved, err := filepath.EvalSymlinks(dst); err == nil {
		dst = resolved
	}
	if err := writeFileAtomic(dst, data); err != nil {
		return err
	}
	return os.Chmod(dst, perm)
}
