// Package omarchythemes records the Omarchy themes installed from git at
// pinned commits, and the theme in use, so another host can install exactly
// the same themes and, on request, switch to the same one. The list lives in
// the repo (omarchy/themes.json); this package reads and writes it, compares
// it with a host, and changes the host to match.
//
// The list is read strictly because it drives git clones of third-party
// repositories: unknown fields, short hashes, odd names and URLs that are not
// plain https are all errors rather than being guessed at.
package omarchythemes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"

	"github.com/yandy-r/dotfiles/internal/gitpin"
)

// listVersion is the only list format this package reads or writes.
const listVersion = 1

// namePattern is `omarchy theme install`'s rule for a theme's folder name.
var namePattern = regexp.MustCompile(`^[a-z0-9_][a-z0-9._+-]*$`)

// Theme is one listed theme: installed from git and pinned to a commit, or one
// of Omarchy's built-in themes, recorded by name.
type Theme struct {
	Name    string `json:"name"`
	URL     string `json:"url,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Builtin bool   `json:"builtin,omitempty"`
}

// Source is "builtin" or "git".
func (t Theme) Source() string {
	if t.Builtin {
		return "builtin"
	}
	return "git"
}

// List is the contents of omarchy/themes.json.
type List struct {
	Version int `json:"version"`
	// Current is the theme in use at export time; empty when it could not be
	// recorded. It always names a listed theme.
	Current string  `json:"current,omitempty"`
	Themes  []Theme `json:"themes"`
}

// URLCheck decides whether a theme URL may be cloned. Tests substitute a
// permissive one so they can clone local repositories.
type URLCheck func(string) error

// ValidName reports whether name is a theme folder name Omarchy accepts.
func ValidName(name string) bool {
	return namePattern.MatchString(name)
}

// ParseList decodes and validates a list. A nil check means gitpin.CheckURL.
func ParseList(data []byte, check URLCheck) (List, error) {
	if check == nil {
		check = gitpin.CheckURL
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var l List
	if err := dec.Decode(&l); err != nil {
		return List{}, fmt.Errorf("theme list: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return List{}, errors.New("theme list: trailing data after the document")
	}
	if l.Version != listVersion {
		return List{}, fmt.Errorf("theme list: unsupported version %d (want %d)", l.Version, listVersion)
	}
	if l.Themes == nil {
		l.Themes = []Theme{}
	}
	seen := make(map[string]bool, len(l.Themes))
	for i, t := range l.Themes {
		if err := validateTheme(t, check); err != nil {
			return List{}, fmt.Errorf("theme list: theme %d (%q): %w", i+1, t.Name, err)
		}
		if seen[t.Name] {
			return List{}, fmt.Errorf("theme list: duplicate theme name %q", t.Name)
		}
		seen[t.Name] = true
	}
	if l.Current != "" && !seen[l.Current] {
		return List{}, fmt.Errorf("theme list: current theme %q is not listed", l.Current)
	}
	return l, nil
}

func validateTheme(t Theme, check URLCheck) error {
	if !ValidName(t.Name) {
		return errors.New("invalid name: use lowercase letters, digits, '.', '_', '+' and '-', starting with a letter, digit or '_'")
	}
	if t.Builtin {
		if t.URL != "" || t.Commit != "" {
			return errors.New("a built-in theme has no url or commit")
		}
		return nil
	}
	if err := check(t.URL); err != nil {
		return err
	}
	if !gitpin.CommitPattern.MatchString(t.Commit) {
		return errors.New("commit must be a full 40-character lowercase hash")
	}
	return nil
}

// LoadList reads the list at path. A missing file is not an error: it returns
// exists=false so a first export can create it.
func LoadList(path string, check URLCheck) (l List, exists bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return List{}, false, nil
	}
	if err != nil {
		return List{}, true, fmt.Errorf("read %s: %w", path, err)
	}
	l, err = ParseList(data, check)
	if err != nil {
		return List{}, true, fmt.Errorf("%s: %w", path, err)
	}
	return l, true, nil
}

// Encode renders the list with two-space indentation and a trailing newline.
// An empty list is "themes": [], never null.
func (l List) Encode() ([]byte, error) {
	if l.Themes == nil {
		l.Themes = []Theme{}
	}
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode theme list: %w", err)
	}
	return append(data, '\n'), nil
}
