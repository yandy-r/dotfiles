// Package omarchyplugins records the Omarchy shell plugins installed from git
// at pinned commits, so another host can install exactly the same code. The
// list lives in the repo (omarchy/plugins.json); this package reads and writes
// it, and later layers compare it with the checkouts on a host.
//
// The list is read strictly because it drives git clones of third-party code:
// unknown fields, short hashes, odd ids and URLs that are not plain https are
// all errors rather than being guessed at.
package omarchyplugins

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/yandy-r/dotfiles/internal/gitpin"
)

// listVersion is the only list format this package reads or writes.
const listVersion = 1

// reservedPrefix marks Omarchy's own plugins, which ship with it and are never
// recorded.
const reservedPrefix = "omarchy."

// Sections are the bar sections a widget can sit in, in bar order.
var Sections = []string{"left", "centerBegin", "center", "centerEnd", "tray", "right"}

// idPattern is Omarchy's plugin id rule; ".." is rejected separately.
var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Plugin is one git-installed plugin pinned to a commit.
type Plugin struct {
	ID     string `json:"id"`
	URL    string `json:"url"`
	Commit string `json:"commit"`
	// Enabled is whether the plugin is on at export time; a disabled plugin is
	// installed but its state is left alone.
	Enabled bool `json:"enabled"`
	// Section and After place an enabled bar widget. After is the widget before
	// it in the same section and is empty when it comes first.
	Section string `json:"section,omitempty"`
	After   string `json:"after,omitempty"`
}

// List is the contents of omarchy/plugins.json.
type List struct {
	Version int      `json:"version"`
	Plugins []Plugin `json:"plugins"`
}

// URLCheck decides whether a plugin URL may be cloned. Tests substitute a
// permissive one so they can clone local repositories.
type URLCheck = gitpin.URLCheck

// ParseList decodes and validates a list. A nil check means gitpin.CheckURL.
func ParseList(data []byte, check URLCheck) (List, error) {
	if check == nil {
		check = gitpin.CheckURL
	}
	l, err := gitpin.DecodeList[List](data, "plugin list")
	if err != nil {
		return List{}, err
	}
	if l.Version != listVersion {
		return List{}, fmt.Errorf("plugin list: unsupported version %d (want %d)", l.Version, listVersion)
	}
	if l.Plugins == nil {
		l.Plugins = []Plugin{}
	}
	seen := make(map[string]bool, len(l.Plugins))
	for i, p := range l.Plugins {
		if err := validatePlugin(p, check); err != nil {
			return List{}, fmt.Errorf("plugin list: plugin %d (%q): %w", i+1, p.ID, err)
		}
		if seen[p.ID] {
			return List{}, fmt.Errorf("plugin list: duplicate plugin id %q", p.ID)
		}
		seen[p.ID] = true
	}
	return l, nil
}

// validID applies Omarchy's id rule, which also covers a neighbour in After.
func validID(id string) bool {
	return idPattern.MatchString(id) && !strings.Contains(id, "..")
}

func validatePlugin(p Plugin, check URLCheck) error {
	if !validID(p.ID) {
		return errors.New("invalid id: use letters, digits, '.', '_' and '-', starting with a letter or digit, without '..'")
	}
	if strings.HasPrefix(p.ID, reservedPrefix) {
		return fmt.Errorf("id is reserved for Omarchy's own plugins (%s*)", reservedPrefix)
	}
	if err := check(p.URL); err != nil {
		return err
	}
	if !gitpin.CommitPattern.MatchString(p.Commit) {
		return errors.New("commit must be a full 40-character lowercase hash")
	}
	if p.Section != "" && !slices.Contains(Sections, p.Section) {
		return fmt.Errorf("unknown section %q (want one of %s)", p.Section, strings.Join(Sections, ", "))
	}
	if p.After != "" && !validID(p.After) {
		return fmt.Errorf("invalid after %q: want a plugin id", p.After)
	}
	if p.After != "" && p.Section == "" {
		return errors.New("after needs a section")
	}
	if !p.Enabled && p.Section != "" {
		return errors.New("a section is only for an enabled plugin; this one is not enabled")
	}
	return nil
}

// LoadList reads the list at path. A missing file is not an error: it returns
// exists=false so a first export can create it.
func LoadList(path string, check URLCheck) (l List, exists bool, err error) {
	return gitpin.LoadList(path, func(data []byte) (List, error) {
		return ParseList(data, check)
	})
}

// Encode renders the list with two-space indentation and a trailing newline.
// An empty list is "plugins": [], never null.
func (l List) Encode() ([]byte, error) {
	if l.Plugins == nil {
		l.Plugins = []Plugin{}
	}
	return gitpin.EncodeList(l, "plugin list")
}
