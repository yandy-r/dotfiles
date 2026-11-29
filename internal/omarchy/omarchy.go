// Package omarchy replaces Omarchy built-in desktop tools with alternatives
// (first: Satty for screenshots) without editing anything Omarchy owns. One
// user-local state file is the single source of truth; every artifact dotf
// writes from it — a generated Hyprland Lua module, a capture script, and a
// marker-delimited block in Omarchy's menu extension file — is rendered
// deterministically, so re-running is byte-identical and restoring is a
// re-render with the Omarchy tool selected.
//
// The package is a library: it never prompts, never prints and runs no
// commands, so cmd/dotf owns every interactive decision, the package
// installation and the live reload, and every test stays hermetic.
package omarchy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ToolOmarchy is the SCREENSHOT_TOOL value for Omarchy's own capture tools.
const ToolOmarchy = "omarchy"

// RoleScreenshot is the screenshot role, the only replaceable role so far.
const RoleScreenshot = "screenshot"

// Tool is one replacement a user can select with `dotf omarchy screenshot use <name>`.
type Tool struct {
	// Name is the CLI name and the stored SCREENSHOT_TOOL value.
	Name string
	// Role is the Omarchy role the tool replaces.
	Role string
	// Packages are the pacman packages the tool needs at runtime.
	Packages []string
	// Uninstall are the packages `restore --uninstall` removes: only the
	// tool itself, never shared utilities such as grim or jq.
	Uninstall []string
	// Script is the file name of the embedded capture script.
	Script string
}

// Tools is the ordered registry of replacement tools.
var Tools = []Tool{
	{
		Name:      "satty",
		Role:      RoleScreenshot,
		Packages:  []string{"satty", "grim", "slurp", "wl-clipboard", "jq"},
		Uninstall: []string{"satty"},
		Script:    "dotf-capture-satty",
	},
}

// Roles is the ordered set of replaceable roles.
var Roles = []string{RoleScreenshot}

// ToolNames lists the registry's tool names in order.
func ToolNames() []string {
	names := make([]string, 0, len(Tools))
	for _, t := range Tools {
		names = append(names, t.Name)
	}
	return names
}

// LookupTool returns the registered tool called name.
func LookupTool(name string) (Tool, bool) {
	for _, t := range Tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

// Paths are the absolute locations dotf reads and writes. Hyprland's Lua path
// and Omarchy's menu extension are fixed under $HOME/.config (Omarchy's
// bootstrap and shell hard-code them), so they ignore XDG_CONFIG_HOME; the
// dotf-owned state and script follow the XDG base directories.
type Paths struct {
	Home      string
	State     string // ${XDG_CONFIG_HOME}/dotf/omarchy.env
	HyprFile  string // ~/.config/hypr/dotf-omarchy.lua
	Bindings  string // ~/.config/hypr/bindings.lua (must load HyprFile)
	MenuFile  string // ~/.config/omarchy/extensions/omarchy-menu.jsonc
	ScriptDir string // ${XDG_DATA_HOME}/dotf/omarchy/bin
	// DefaultMenu is Omarchy's stock menu (read for the screenshot row's
	// display fields); empty uses the built-in ones.
	DefaultMenu string // ${OMARCHY_PATH:-/usr/share/omarchy}/default/omarchy/omarchy-menu.jsonc
}

// NewPaths resolves Paths from home and the caller-resolved XDG config and
// data homes.
func NewPaths(home, configHome, dataHome string) Paths {
	return Paths{
		Home:        home,
		State:       filepath.Join(configHome, "dotf", "omarchy.env"),
		HyprFile:    filepath.Join(home, ".config", "hypr", HyprModuleFile),
		Bindings:    filepath.Join(home, ".config", "hypr", "bindings.lua"),
		MenuFile:    filepath.Join(home, ".config", "omarchy", "extensions", "omarchy-menu.jsonc"),
		ScriptDir:   filepath.Join(dataHome, "dotf", "omarchy", "bin"),
		DefaultMenu: DefaultMenuFile(omarchyPath()),
	}
}

// omarchyPath is Omarchy's install root: $OMARCHY_PATH, else the package's.
func omarchyPath() string {
	if p := os.Getenv("OMARCHY_PATH"); p != "" {
		return p
	}
	return "/usr/share/omarchy"
}

// ScriptPath is where tool's capture script is installed.
func (p Paths) ScriptPath(t Tool) string {
	return filepath.Join(p.ScriptDir, t.Script)
}

// DefaultScreenshotDir is Omarchy's screenshot directory.
func DefaultScreenshotDir(home string) string {
	return filepath.Join(home, "Pictures", "Screenshots")
}

// DefaultRecordingDir is Omarchy's screen-recording directory.
func DefaultRecordingDir(home string) string {
	return filepath.Join(home, "Videos")
}

// ExpandPath expands a leading ~ to home and makes p absolute and clean.
// Relative paths resolve against the current directory. A path with a newline
// or NUL is rejected: it could not round-trip through the line-based state
// file or be passed safely to the generated config.
func ExpandPath(p, home string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", errors.New("empty path")
	}
	if strings.ContainsAny(p, "\n\r\x00") {
		return "", fmt.Errorf("path %q contains a newline or NUL", p)
	}
	switch {
	case p == "~":
		p = home
	case strings.HasPrefix(p, "~/"):
		p = filepath.Join(home, p[2:])
	case strings.HasPrefix(p, "~"):
		return "", fmt.Errorf("path %q: only ~ and ~/ are expanded", p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", p, err)
	}
	return abs, nil
}

// validTool reports whether name is a storable SCREENSHOT_TOOL value.
func validTool(name string) bool {
	return name == ToolOmarchy || slices.Contains(ToolNames(), name)
}

// WriteFileAtomic writes data to path through a temp file and rename, creating
// parent directories. It reports changed=false, writing nothing, when path
// already holds exactly data with mode perm.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) (bool, error) {
	// Write through a symlink (e.g. a menu file linked into a repo) instead of
	// replacing the link with a regular file.
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if cur, err := os.ReadFile(path); err == nil && string(cur) == string(data) {
		if st, err := os.Stat(path); err == nil && st.Mode().Perm() == perm {
			return false, nil
		}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, fmt.Errorf("create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return false, fmt.Errorf("chmod %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	return true, nil
}
