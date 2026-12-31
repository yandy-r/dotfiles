package fsutil

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// XDGDataHome returns $XDG_DATA_HOME when it is an absolute path (per the XDG
// Base Directory Specification, relative values are invalid and ignored),
// otherwise <home>/.local/share.
func XDGDataHome(home string) string {
	return xdgHome("XDG_DATA_HOME", home, ".local", "share")
}

// XDGConfigHome returns $XDG_CONFIG_HOME when absolute, otherwise
// <home>/.config.
func XDGConfigHome(home string) string {
	return xdgHome("XDG_CONFIG_HOME", home, ".config")
}

// XDGCacheHome returns $XDG_CACHE_HOME when absolute, otherwise <home>/.cache.
func XDGCacheHome(home string) string {
	return xdgHome("XDG_CACHE_HOME", home, ".cache")
}

// XDGStateHome returns $XDG_STATE_HOME when absolute, otherwise
// <home>/.local/state.
func XDGStateHome(home string) string {
	return xdgHome("XDG_STATE_HOME", home, ".local", "state")
}

// UserXDGDataHome returns $XDG_DATA_HOME when absolute, otherwise resolves the
// user's home directory via os.UserHomeDir and returns <home>/.local/share.
func UserXDGDataHome() (string, error) {
	return userXDGHome("XDG_DATA_HOME", ".local", "share")
}

// UserXDGCacheHome returns $XDG_CACHE_HOME when absolute, otherwise resolves
// the user's home directory via os.UserHomeDir and returns <home>/.cache.
func UserXDGCacheHome() (string, error) {
	return userXDGHome("XDG_CACHE_HOME", ".cache")
}

// UserXDGStateHome returns $XDG_STATE_HOME when absolute, otherwise resolves
// the user's home directory via os.UserHomeDir and returns <home>/.local/state.
func UserXDGStateHome() (string, error) {
	return userXDGHome("XDG_STATE_HOME", ".local", "state")
}

// XDGDataDirs returns the absolute entries of $XDG_DATA_DIRS in order,
// defaulting to /usr/local/share and /usr/share when unset or when no entry is
// absolute. Relative entries are dropped per the XDG spec.
func XDGDataDirs() []string {
	var dirs []string
	for _, dir := range strings.Split(os.Getenv("XDG_DATA_DIRS"), string(os.PathListSeparator)) {
		if filepath.IsAbs(dir) {
			dirs = append(dirs, filepath.Clean(dir))
		}
	}
	if len(dirs) == 0 {
		return []string{"/usr/local/share", "/usr/share"}
	}
	return dirs
}

func xdgHome(envVar, home string, fallback ...string) string {
	if v := os.Getenv(envVar); filepath.IsAbs(v) {
		return filepath.Clean(v)
	}
	parts := make([]string, 0, 1+len(fallback))
	parts = append(parts, home)
	parts = append(parts, fallback...)
	return filepath.Join(parts...)
}

func userXDGHome(envVar string, fallback ...string) (string, error) {
	if v := os.Getenv(envVar); filepath.IsAbs(v) {
		return filepath.Clean(v), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	parts := make([]string, 0, 1+len(fallback))
	parts = append(parts, home)
	parts = append(parts, fallback...)
	return filepath.Join(parts...), nil
}
