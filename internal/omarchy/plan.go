package omarchy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// Change is one file write or removal a re-render needs.
type Change struct {
	Path    string
	Content []byte // nil for a removal
	Perm    os.FileMode
	Remove  bool
}

// Plan is everything rendering a State implies, compared against disk.
type Plan struct {
	State State
	// Changes are the writes and removals that differ from disk, in a fixed
	// order: state file, Hyprland module, scripts, menu file.
	Changes []Change
	// MenuChanged reports whether the menu extension file changes.
	MenuChanged bool
	// Dirs are the capture directories to create.
	Dirs []string
	// Warnings are non-fatal problems found while planning.
	Warnings []string
}

// Render plans the artifacts for st. It only reads: the current content of
// every target decides whether it changes.
func Render(st State, p Paths) (Plan, error) {
	plan := Plan{State: st, Dirs: []string{st.ScreenshotDir, st.RecordingDir}}
	add := func(c Change) error {
		changed, err := differs(c)
		if err != nil {
			return err
		}
		if changed {
			plan.Changes = append(plan.Changes, c)
		}
		return nil
	}

	if err := add(Change{Path: p.State, Content: []byte(st.Format()), Perm: 0o644}); err != nil {
		return plan, err
	}
	if err := add(Change{Path: p.HyprFile, Content: []byte(RenderLua(st, p)), Perm: 0o644}); err != nil {
		return plan, err
	}
	for _, t := range Tools {
		c := Change{Path: p.ScriptPath(t), Remove: true}
		if st.ScreenshotTool == t.Name {
			c = Change{Path: p.ScriptPath(t), Content: Script(t), Perm: 0o755}
		}
		if err := add(c); err != nil {
			return plan, err
		}
	}

	menu, err := renderMenu(st, p)
	if err != nil {
		return plan, err
	}
	if menu != nil && menu.Content != nil {
		if _, active := LookupTool(st.ScreenshotTool); active && MenuIDOutsideBlock(string(menu.Content), MenuScreenshotID) {
			plan.Warnings = append(plan.Warnings, p.MenuFile+" defines "+MenuScreenshotID+
				" outside the dotf block; that row wins over dotf's override")
		}
	}
	if menu != nil {
		if err := add(*menu); err != nil {
			return plan, err
		}
		plan.MenuChanged = len(plan.Changes) > 0 && plan.Changes[len(plan.Changes)-1].Path == p.MenuFile
	}
	return plan, nil
}

// renderMenu plans the menu extension file: the managed block when a
// replacement screenshot tool is active, its removal otherwise. It returns nil
// when nothing should be written (no file and nothing to add).
func renderMenu(st State, p Paths) (*Change, error) {
	data, err := os.ReadFile(p.MenuFile)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", p.MenuFile, err)
	}
	cur := string(data)
	perm := os.FileMode(0o644)
	if st, err := os.Stat(p.MenuFile); err == nil {
		perm = st.Mode().Perm()
	}
	t, active := LookupTool(st.ScreenshotTool)
	if !active {
		if !exists {
			return nil, nil
		}
		next, _ := RemoveMenuBlock(cur)
		return &Change{Path: p.MenuFile, Content: []byte(next), Perm: perm}, nil
	}
	if !exists {
		cur = EmptyMenu
	}
	next, err := SetMenuBlock(cur, MenuBlock(CaptureCommand(p.ScriptPath(t), "region"), p.DefaultMenu))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p.MenuFile, err)
	}
	return &Change{Path: p.MenuFile, Content: []byte(next), Perm: perm}, nil
}

// differs reports whether applying c would change disk.
func differs(c Change) (bool, error) {
	if c.Remove {
		_, err := os.Lstat(c.Path)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return err == nil, err
	}
	cur, err := os.ReadFile(c.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", c.Path, err)
	}
	if string(cur) != string(c.Content) {
		return true, nil
	}
	st, err := os.Stat(c.Path)
	if err != nil {
		return false, err
	}
	return st.Mode().Perm() != c.Perm, nil
}

// Apply writes or removes every change, creates the capture directories, and
// returns the paths it changed.
func (plan Plan) Apply() ([]string, error) {
	var done []string
	// Directories first: a capture dir that cannot be created must fail the
	// run before any state or config points at it.
	for _, d := range plan.Dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return done, fmt.Errorf("create %s: %w", d, err)
		}
	}
	for _, c := range plan.Changes {
		if c.Remove {
			if err := os.Remove(c.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return done, fmt.Errorf("remove %s: %w", c.Path, err)
			}
			done = append(done, c.Path)
			continue
		}
		changed, err := WriteFileAtomic(c.Path, c.Content, c.Perm)
		if err != nil {
			return done, err
		}
		if changed {
			done = append(done, c.Path)
		}
	}
	return done, nil
}

// MissingDirs lists the capture directories that do not exist yet.
func (plan Plan) MissingDirs() []string {
	var out []string
	for _, d := range plan.Dirs {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			out = append(out, d)
		}
	}
	return out
}

// HookPresent reports whether the bindings file loads the generated module.
func HookPresent(bindings string) bool {
	data, err := os.ReadFile(bindings)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "--") {
			continue
		}
		if strings.Contains(line, HyprModule) {
			return true
		}
	}
	return false
}
