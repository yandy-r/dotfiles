package orca

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

// Paths locates one Orca profile on the live side and the export on the repo
// side.
type Paths struct {
	// Home is $HOME, the root of the "~" rewrite for path-valued keys.
	Home string
	// DataDir is Orca's userData dir: $XDG_CONFIG_HOME/orca on Linux,
	// ~/Library/Application Support/orca on macOS.
	DataDir string
	// ProfileID is the profile acted on.
	ProfileID string
	// DB is DataDir/profiles/<ProfileID>/profile-state.db.
	DB string
	// RepoDir is <repo>/orca/files, holding <domain>.json and meta.json.
	RepoDir string
	// Keybindings is Orca's sparse keybinding overrides, ~/.orca/keybindings.json
	// on every OS.
	Keybindings string
	// RepoKeybindings is <repo>/orca/keybindings.json.
	RepoKeybindings string
}

// DataDir returns Orca's userData directory for an OS family ("darwin" or
// anything else, which is treated as Linux).
func DataDir(goos, home, configHome string) string {
	if goos == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "orca")
	}
	return filepath.Join(configHome, "orca")
}

// profileIDRE bounds a profile ID to a single safe path segment, so neither a
// --profile flag nor a tampered orca-profile-index.json can point the DB path
// outside the profiles dir.
var profileIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ErrNoProfile means the profile index names no active profile.
var ErrNoProfile = errors.New("orca: orca-profile-index.json has no activeProfileId (pass --profile)")

// DefaultProfileID is the profile Orca creates on first launch.
const DefaultProfileID = "local-default"

// ResolvePaths picks the profile: the requested one, else the index's
// activeProfileId, else DefaultProfileID when there is no index yet (a
// never-launched install, which apply can seed).
func ResolvePaths(home, dataDir, repoRoot, requested string) (Paths, error) {
	p := Paths{
		Home:            home,
		DataDir:         dataDir,
		RepoDir:         filepath.Join(repoRoot, "orca", "files"),
		Keybindings:     filepath.Join(home, ".orca", "keybindings.json"),
		RepoKeybindings: filepath.Join(repoRoot, "orca", "keybindings.json"),
	}
	id := requested
	if id == "" {
		var err error
		if id, err = activeProfileID(dataDir); err != nil {
			return p, err
		}
	}
	if !profileIDRE.MatchString(id) || id == "." || id == ".." {
		return p, fmt.Errorf("orca: invalid profile id %q", id)
	}
	p.ProfileID = id
	p.DB = filepath.Join(dataDir, "profiles", id, "profile-state.db")
	return p, nil
}

func activeProfileID(dataDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dataDir, "orca-profile-index.json"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return DefaultProfileID, nil
	case err != nil:
		return "", fmt.Errorf("orca: read profile index: %w", err)
	}
	var idx struct {
		ActiveProfileID string `json:"activeProfileId"`
	}
	if err := json.Unmarshal(data, &idx); err != nil {
		return "", fmt.Errorf("orca: parse profile index: %w", err)
	}
	if idx.ActiveProfileID == "" {
		return "", ErrNoProfile
	}
	return idx.ActiveProfileID, nil
}

// RepoFile is the export path of a domain.
func (p Paths) RepoFile(domain string) string { return filepath.Join(p.RepoDir, domain+".json") }

// MetaFile records the domain versions an export was taken from.
func (p Paths) MetaFile() string { return filepath.Join(p.RepoDir, "meta.json") }

// ProfileDir is DataDir/profiles/<ProfileID>.
func (p Paths) ProfileDir() string { return filepath.Dir(p.DB) }

// HasDB reports whether the profile DB exists.
func (p Paths) HasDB() bool {
	fi, err := os.Stat(p.DB)
	return err == nil && fi.Mode().IsRegular()
}
