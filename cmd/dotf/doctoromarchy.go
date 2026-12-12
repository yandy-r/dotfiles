package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/omarchy"
	"github.com/yandy-r/dotfiles/internal/omarchyplugins"
	"github.com/yandy-r/dotfiles/internal/omarchythemes"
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

// omarchyPluginsEngine returns the plugins engine for the repo at repoRoot, or
// nil when the root is unknown.
func omarchyPluginsEngine(r exec.Runner, repoRoot, home string) *omarchyplugins.Engine {
	if repoRoot == "" {
		return nil
	}
	return omarchyplugins.New(r, repoRoot, home)
}

// checkOmarchyPlugins composes the omarchyplugins engine's read-only Status
// into the omarchy.plugins check: warn when the plugins on this host differ
// from the list omarchy/plugins.json, ok otherwise. Status is offline, so the
// check never fetches. It never fails, and the row is omitted on a host that
// does not run Omarchy, when the repo root is unknown (e is nil) and when
// there is no list. The remedy is Engine.Remedies, the rule `status` uses.
func checkOmarchyPlugins(info platform.Info, e *omarchyplugins.Engine) []doctorCheck {
	if !info.Omarchy || e == nil {
		return nil
	}
	// Without a list there is nothing to compare, and Status would still ask the
	// shell for its plugins.
	if _, err := os.Stat(e.ListPath); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	rep, err := e.Status()
	if err != nil {
		return []doctorCheck{{
			Category: "omarchy", Name: "plugins", Status: checkWarn,
			Detail: err.Error(), Remedy: "fix " + e.ListPath + " or the plugin folders; `dotf omarchy plugins status` shows the same error",
		}}
	}
	if !rep.Exists {
		return nil
	}

	var items []doctorItem
	for _, it := range rep.Items {
		if !it.Drifted() {
			continue
		}
		action := string(it.State)
		if it.State == omarchyplugins.StateOK {
			action = "disabled" // at its pin, but the list says it is on
		}
		items = append(items, doctorItem{Kind: "omarchy", Name: it.Plugin.ID, Action: action})
	}
	for _, id := range rep.Unlisted {
		items = append(items, doctorItem{Kind: "omarchy", Name: id, Action: "unlisted"})
	}
	if len(items) == 0 {
		noun := "plugins"
		if len(rep.Items) == 1 {
			noun = "plugin"
		}
		return []doctorCheck{{
			Category: "omarchy", Name: "plugins", Status: checkOK,
			Detail: fmt.Sprintf("%d %s", len(rep.Items), noun) + omarchyPluginsUnchecked(rep),
		}}
	}

	var parts []string
	if n := len(items) - len(rep.Unlisted); n > 0 {
		parts = append(parts, fmt.Sprintf("%d of %d listed plugin(s) differ from the list", n, len(rep.Items)))
	}
	if len(rep.Unlisted) > 0 {
		parts = append(parts, "not in the list: "+strings.Join(rep.Unlisted, ", "))
	}
	return []doctorCheck{{
		Category: "omarchy", Name: "plugins", Status: checkWarn,
		Detail: strings.Join(parts, "; "), Remedy: strings.Join(e.Remedies(rep), "; "), Items: items,
	}}
}

// omarchyPluginsUnchecked is the part of the ok row that says which listed-on
// plugins could not be checked for being on, or empty when all were.
func omarchyPluginsUnchecked(rep omarchyplugins.Report) string {
	var ids []string
	for _, it := range rep.Items {
		if it.Plugin.Enabled && it.Enabled == nil {
			ids = append(ids, it.Plugin.ID)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	verb, them := "is", "it"
	if len(ids) > 1 {
		verb, them = "are", "them"
	}
	why := "the Omarchy shell is not running"
	if rep.ShellRunning {
		why = "the Omarchy shell does not list " + them
	}
	return fmt.Sprintf("; not checked whether %s %s enabled: %s", strings.Join(ids, ", "), verb, why)
}

// omarchyThemesEngine returns the themes engine for the repo at repoRoot, or
// nil when the root is unknown.
func omarchyThemesEngine(r exec.Runner, repoRoot, home, omarchyPath string) *omarchythemes.Engine {
	if repoRoot == "" {
		return nil
	}
	return omarchythemes.New(r, repoRoot, home, omarchyPath)
}

// checkOmarchyThemes composes the omarchythemes engine's read-only Status into
// the omarchy.themes check: warn when the themes on this host, or the theme in
// use, differ from the list omarchy/themes.json, ok otherwise. Status is
// offline, so the check never fetches. It never fails, and the row is omitted
// on a host that does not run Omarchy, when the repo root is unknown (e is
// nil) and when there is no list. The remedy is Engine.Remedies, the rule
// `status` uses.
func checkOmarchyThemes(info platform.Info, e *omarchythemes.Engine) []doctorCheck {
	if !info.Omarchy || e == nil {
		return nil
	}
	if _, err := os.Stat(e.ListPath); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	rep, err := e.Status()
	if err != nil {
		return []doctorCheck{{
			Category: "omarchy", Name: "themes", Status: checkWarn,
			Detail: err.Error(), Remedy: "fix " + e.ListPath + " or the theme folders; `dotf omarchy themes status` shows the same error",
		}}
	}
	if !rep.Exists {
		return nil
	}

	var items []doctorItem
	for _, it := range rep.Items {
		if it.Drifted() {
			items = append(items, doctorItem{Kind: "omarchy", Name: it.Theme.Name, Action: string(it.State)})
		}
	}
	listedDrift := len(items)
	if rep.CurrentDrifted() {
		items = append(items, doctorItem{Kind: "omarchy", Name: rep.Current, Action: "not-current"})
	}
	for _, name := range rep.Unlisted {
		items = append(items, doctorItem{Kind: "omarchy", Name: name, Action: "unlisted"})
	}
	if len(items) == 0 {
		noun := "themes"
		if len(rep.Items) == 1 {
			noun = "theme"
		}
		detail := fmt.Sprintf("%d %s", len(rep.Items), noun)
		if rep.Current != "" {
			detail += "; current " + rep.Current
		}
		return []doctorCheck{{Category: "omarchy", Name: "themes", Status: checkOK, Detail: detail}}
	}

	var parts []string
	if listedDrift > 0 {
		parts = append(parts, fmt.Sprintf("%d of %d listed theme(s) differ from the list", listedDrift, len(rep.Items)))
	}
	if rep.CurrentDrifted() {
		here := rep.CurrentHere
		if here == "" {
			here = "none recorded"
		}
		parts = append(parts, fmt.Sprintf("current theme is %s, the list has %s", here, rep.Current))
	}
	if len(rep.Unlisted) > 0 {
		parts = append(parts, "not in the list: "+strings.Join(rep.Unlisted, ", "))
	}
	return []doctorCheck{{
		Category: "omarchy", Name: "themes", Status: checkWarn,
		Detail: strings.Join(parts, "; "), Remedy: strings.Join(e.Remedies(rep), "; "), Items: items,
	}}
}
