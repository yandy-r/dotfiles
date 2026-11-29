package omarchy

import (
	"errors"
	"io/fs"
	"os"
)

// Drift is one way the host differs from what the stored state renders.
type Drift struct {
	Item   string `json:"item"` // hypr-file, script, menu, hook, package
	Path   string `json:"path,omitempty"`
	Detail string `json:"detail"`
}

// Report is the read-only status of `dotf omarchy`.
type Report struct {
	State      State
	Configured bool // the state file exists
	Drift      []Drift
}

// Check compares the host with the stored state. installed probes one pacman
// package. An unconfigured host (no state file) never drifts.
func Check(p Paths, installed func(string) bool) (Report, error) {
	st, exists, err := LoadState(p.State, p.Home)
	rep := Report{State: st, Configured: exists}
	if err != nil || !exists {
		return rep, err
	}
	plan, err := Render(st, p)
	if err != nil {
		return rep, err
	}
	for _, c := range plan.Changes {
		item := "script"
		switch c.Path {
		case p.State:
			continue // a hand-formatted but valid state file is not drift
		case p.HyprFile:
			item = "hypr-file"
		case p.MenuFile:
			item = "menu"
		}
		rep.Drift = append(rep.Drift, Drift{Item: item, Path: c.Path, Detail: changeDetail(c)})
	}
	if !HookPresent(p.Bindings) {
		rep.Drift = append(rep.Drift, Drift{Item: "hook", Path: p.Bindings,
			Detail: "does not load " + HyprModule + " (needs the dotfiles omarchy/hypr/bindings.lua; run: dotf link --hyprland)"})
	}
	if t, ok := LookupTool(st.ScreenshotTool); ok && installed != nil {
		for _, pkg := range t.Packages {
			if !installed(pkg) {
				rep.Drift = append(rep.Drift, Drift{Item: "package", Path: pkg, Detail: "package " + pkg + " is not installed"})
			}
		}
	}
	return rep, nil
}

// changeDetail describes a pending change for a drift row.
func changeDetail(c Change) string {
	if c.Remove {
		return "stale; would be removed"
	}
	if _, err := os.Stat(c.Path); errors.Is(err, fs.ErrNotExist) {
		return "missing"
	}
	return "outdated"
}
