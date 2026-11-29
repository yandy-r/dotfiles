package main

import (
	"fmt"

	"github.com/yandy-r/dotfiles/internal/omarchy"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// checkOmarchy composes internal/omarchy's read-only Check into the
// omarchy.capture check: warn when the host has drifted from the stored
// `dotf omarchy` state (a generated file missing or outdated, the bindings
// hook absent, a package missing), ok otherwise. It never fails — a drifted
// capture setup is not a broken host — and the row is omitted entirely on a
// host that does not run Omarchy. installed probes one pacman package.
func checkOmarchy(info platform.Info, p omarchy.Paths, installed func(string) bool) []doctorCheck {
	if !info.Omarchy {
		return nil
	}
	rep, err := omarchy.Check(p, installed)
	switch {
	case err != nil:
		return []doctorCheck{{
			Category: "omarchy", Name: "capture", Status: checkWarn,
			Detail: err.Error(), Remedy: "fix or remove " + p.State,
		}}
	case !rep.Configured:
		return []doctorCheck{{
			Category: "omarchy", Name: "capture", Status: checkOK,
			Detail: "not configured; Omarchy's own capture tools",
		}}
	case len(rep.Drift) > 0:
		items := make([]doctorItem, 0, len(rep.Drift))
		for _, d := range rep.Drift {
			items = append(items, doctorItem{Kind: "omarchy", Name: d.Item, Dest: d.Path, Action: d.Detail})
		}
		remedy := "run `dotf omarchy screenshot use " + rep.State.ScreenshotTool + "`"
		if rep.State.ScreenshotTool == omarchy.ToolOmarchy {
			remedy = "run `dotf omarchy screenshot restore`"
		}
		for _, d := range rep.Drift {
			if d.Item == "hook" {
				remedy += "; run `dotf link --hyprland` for the bindings hook"
				break
			}
		}
		return []doctorCheck{{
			Category: "omarchy", Name: "capture", Status: checkWarn,
			Detail: fmt.Sprintf("screenshot=%s; %d drift item(s)", rep.State.ScreenshotTool, len(rep.Drift)),
			Remedy: remedy, Items: items,
		}}
	default:
		return []doctorCheck{{
			Category: "omarchy", Name: "capture", Status: checkOK,
			Detail: fmt.Sprintf("screenshot=%s screenshots=%s recordings=%s",
				rep.State.ScreenshotTool, rep.State.ScreenshotDir, rep.State.RecordingDir),
		}}
	}
}
