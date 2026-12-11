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
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
)

// listVersion is the only list format this package reads or writes.
const listVersion = 1

// reservedPrefix marks Omarchy's own plugins, which ship with it and are never
// recorded.
const reservedPrefix = "omarchy."

// Sections are the bar sections a widget can sit in, in bar order.
var Sections = []string{"left", "centerBegin", "center", "centerEnd", "tray", "right"}

var (
	// idPattern is Omarchy's plugin id rule; ".." is rejected separately.
	idPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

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
type URLCheck func(string) error

// CheckURL is the production URLCheck: a plain https URL with a host and no
// credentials. Its errors never repeat the URL, which may carry a secret; the
// caller names the plugin instead.
func CheckURL(raw string) error {
	if !strings.HasPrefix(raw, "https://") {
		return errors.New("url must start with https://")
	}
	for _, r := range raw {
		if r <= ' ' || r == 0x7f {
			return errors.New("url contains whitespace or a control character")
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		// url.Error repeats the input, which may hold credentials.
		return errors.New("url is not a valid https URL")
	}
	if u.User != nil {
		return errors.New("url must not contain credentials")
	}
	if u.Hostname() == "" {
		return errors.New("url has no host")
	}
	return nil
}

// ParseList decodes and validates a list. A nil check means CheckURL.
func ParseList(data []byte, check URLCheck) (List, error) {
	if check == nil {
		check = CheckURL
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var l List
	if err := dec.Decode(&l); err != nil {
		return List{}, fmt.Errorf("plugin list: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return List{}, errors.New("plugin list: trailing data after the document")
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
	if !commitPattern.MatchString(p.Commit) {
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
// An empty list is "plugins": [], never null.
func (l List) Encode() ([]byte, error) {
	if l.Plugins == nil {
		l.Plugins = []Plugin{}
	}
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode plugin list: %w", err)
	}
	return append(data, '\n'), nil
}
