package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/omarchy"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// This file is the COMMAND half of `dotf omarchy`: the flag surface, the
// group/verb parse, and the read-only verbs (status, path without arguments).
// The mutating flow (use/restore/path) lives in omarchyapply.go; the rendering
// it drives is internal/omarchy.
//
// `dotf omarchy` is a set of feature GROUPS, each with its own verbs:
// `dotf omarchy <group> <verb> [operands] [flags]`. A group owns one replaced
// Omarchy role (screenshot) or one managed set (plugins), so a later group adds
// its own verbs and flags without colliding with another's. The plugins group
// lives in omarchyplugins.go.

// omarchyGroupScreenshot is the screenshot group's canonical name.
const omarchyGroupScreenshot = "screenshot"

// omarchyScreenshotVerbs is the ordered, closed set of `dotf omarchy
// screenshot` verbs.
var omarchyScreenshotVerbs = []string{"use", "restore", "path", "status"}

// omarchyGroup is one `dotf omarchy <group>`: its canonical name, the short
// aliases that dispatch to it, its verbs, and which verbs accept each
// verb-specific flag.
type omarchyGroup struct {
	name    string
	aliases []string
	verbs   []string
	// flagVerbs maps each verb-specific flag to the verbs that accept it. --json
	// applies to every verb and is absent; any other flag that is absent is a
	// usage error for the whole group.
	flagVerbs map[string][]string
}

// omarchyGroups is the ordered, closed set of `dotf omarchy` groups: the single
// source for dispatch, usage errors, help, and (via completionOmarchyGroups)
// shell completions.
var omarchyGroups = []omarchyGroup{
	{name: omarchyGroupScreenshot, aliases: []string{"ss"}, verbs: omarchyScreenshotVerbs, flagVerbs: omarchyFlagVerbs},
	{name: omarchyGroupPlugins, verbs: omarchyPluginsVerbs, flagVerbs: omarchyPluginsFlagVerbs},
	{name: omarchyGroupThemes, verbs: omarchyThemesVerbs, flagVerbs: omarchyThemesFlagVerbs},
}

// omarchyLookupGroup resolves a group name or alias.
func omarchyLookupGroup(name string) (omarchyGroup, bool) {
	for _, g := range omarchyGroups {
		if g.name == name || slices.Contains(g.aliases, name) {
			return g, true
		}
	}
	return omarchyGroup{}, false
}

// omarchyGroupWords lists every group name and alias, in order, for usage
// errors and completions ("screenshot", "ss", ...).
func omarchyGroupWords() []string {
	var words []string
	for _, g := range omarchyGroups {
		words = append(words, g.name)
		words = append(words, g.aliases...)
	}
	return words
}

// omarchyGroupList renders the groups for a usage error: "screenshot (ss), plugins".
func omarchyGroupList() string {
	parts := make([]string, 0, len(omarchyGroups))
	for _, g := range omarchyGroups {
		if len(g.aliases) > 0 {
			parts = append(parts, g.name+" ("+strings.Join(g.aliases, ", ")+")")
			continue
		}
		parts = append(parts, g.name)
	}
	return strings.Join(parts, ", ")
}

// omarchyDetect reports whether the host runs Omarchy. A package var so tests
// can fake either answer on any CI host (platform detection only reports
// Omarchy on an Arch-family os-release).
var omarchyDetect = func(r exec.Runner) bool { return platform.Detect(r).Omarchy }

// omarchyGetenv reads the environment for the live-reload decision; a package
// var so tests never depend on the developer's own Hyprland session.
var omarchyGetenv = os.Getenv

// omarchyOpts holds the parsed flag values for `dotf omarchy`.
type omarchyOpts struct {
	path       string
	videoPath  string
	dryRun     bool
	yes        bool
	noReload   bool
	uninstall  bool
	reset      bool
	prune      bool
	force      bool
	setCurrent bool
	jsonOut    bool
}

// setOmarchyFlags registers omarchy's flags on fs and returns the opts pointer
// they parse into. Single source of truth for the flag surface, shared by
// runOmarchy, the help renderer, and the completion generator. --path and
// --video-path say "path" so the completion generator offers file completion.
func setOmarchyFlags(fs *flag.FlagSet) *omarchyOpts {
	o := &omarchyOpts{}
	fs.StringVar(&o.path, "path", "",
		"screenshot directory path (use; default: the stored one, else ~/Pictures/Screenshots)")
	fs.StringVar(&o.videoPath, "video-path", "",
		"screen-recording directory path (use, path; default: the stored one, else ~/Videos)")
	fs.BoolVar(&o.dryRun, "dry-run", false, "print the plan without executing")
	fs.BoolVar(&o.yes, "yes", false,
		"install (use) or uninstall (restore --uninstall) packages, or change plugins or themes (plugins apply, themes apply), without a confirmation prompt")
	fs.BoolVar(&o.noReload, "no-reload", false,
		"write the files but do not reload Hyprland, the session environment, the menu or the shell")
	fs.BoolVar(&o.uninstall, "uninstall", false, "also remove the replacement tool's package (restore)")
	fs.BoolVar(&o.reset, "reset", false, "reset both capture directories to Omarchy's defaults (path)")
	fs.BoolVar(&o.prune, "prune", false, "drop listed plugins or themes that are not installed here from the list (plugins export, themes export)")
	fs.BoolVar(&o.force, "force", false,
		"reset a plugin or theme that is ahead of, or has diverged from, its pinned commit (plugins apply, themes apply)")
	fs.BoolVar(&o.setCurrent, "set-current", false,
		"also switch to the list's current theme (themes apply)")
	fs.BoolVar(&o.jsonOut, "json", false, jsonFlagUsage)
	return o
}

// omarchyFlagVerbs is the screenshot group's flagVerbs: each verb-specific flag
// and the verbs that accept it; --json applies everywhere and is absent here.
var omarchyFlagVerbs = map[string][]string{
	"path":       {"use"},
	"video-path": {"use", "path"},
	"dry-run":    {"use", "restore", "path"},
	"yes":        {"use", "restore"},
	"no-reload":  {"use", "restore", "path"},
	"uninstall":  {"restore"},
	"reset":      {"path"},
}

// omarchyEnv bundles what every verb needs.
type omarchyEnv struct {
	stdout, stderr io.Writer
	stdin          io.Reader
	r              exec.Runner
	paths          omarchy.Paths
	o              *omarchyOpts
	group          string
	verb           string
}

// runOmarchy replaces Omarchy built-in tools (screenshots: Satty) and manages
// the capture directories.
//
// Exit codes: 0 success, 1 runtime failure, refusal or non-Omarchy host, 2
// usage, 130 on a Ctrl+C at the package confirmation.
func runOmarchy(args []string, stdout, stderr io.Writer, stdin io.Reader, r exec.Runner) int {
	fs := flag.NewFlagSet("omarchy", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o := setOmarchyFlags(fs)

	var positionals []string
	rest := args
	for {
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		positionals = append(positionals, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if len(positionals) == 0 {
		_, _ = fmt.Fprintf(stderr, "%s: omarchy requires a group; available: %s\n", progName, omarchyGroupList())
		return 2
	}
	g, ok := omarchyLookupGroup(positionals[0])
	if !ok {
		_, _ = fmt.Fprintf(stderr, "%s: unknown omarchy group %q; available: %s\n", progName, positionals[0], omarchyGroupList())
		return 2
	}
	if len(positionals) == 1 {
		_, _ = fmt.Fprintf(stderr, "%s: omarchy %s requires a verb; available: %s\n", progName, g.name, strings.Join(g.verbs, ", "))
		return 2
	}
	verb, operands := positionals[1], positionals[2:]
	if !slices.Contains(g.verbs, verb) {
		_, _ = fmt.Fprintf(stderr, "%s: unknown omarchy %s verb %q; available: %s\n", progName, g.name, verb, strings.Join(g.verbs, ", "))
		return 2
	}
	if !omarchyCheckFlags(fs, g, verb, stderr) {
		return 2
	}
	if g.name == omarchyGroupPlugins || g.name == omarchyGroupThemes {
		if !omarchyListCheckOperands(g.name, verb, operands, stderr) {
			return 2
		}
	} else if !omarchyCheckOperands(verb, operands, o, stderr) {
		return 2
	}

	env := omarchyEnv{stdout: stdout, stderr: stderr, stdin: stdin, r: r, o: o, group: g.name, verb: verb}
	// A non-Omarchy host is an error, not a usage error: the invocation was
	// well-formed, the host simply has no Omarchy tools to replace.
	if !omarchyDetect(r) {
		return omarchyFail(env, errors.New("not an Omarchy host (no os-release ID=omarchy or $OMARCHY_PATH/default/hypr)"))
	}
	// Under sudo every file would be written as root into the user's home; only
	// the pacman step elevates, and it prompts for sudo itself.
	if os.Geteuid() == 0 && os.Getenv("SUDO_USER") != "" {
		return omarchyFail(env, errors.New(
			"refusing to run as root; run as your normal user — only the package step elevates, and it will prompt for sudo itself"))
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return omarchyFail(env, fmt.Errorf("resolve home dir: %w", err))
	}
	env.paths = omarchy.NewPaths(home, xdgConfigHome(home), xdgDataHome(home))

	switch g.name {
	case omarchyGroupPlugins:
		return runOmarchyPlugins(env)
	case omarchyGroupThemes:
		return runOmarchyThemes(env)
	}

	switch verb {
	case "use":
		return omarchyUse(env, operands[0])
	case "restore":
		return omarchyRestore(env)
	case "path":
		if len(operands) == 0 && o.videoPath == "" && !o.reset {
			return omarchyPrintPath(env)
		}
		return omarchyPath(env, operands)
	default:
		return omarchyStatus(env)
	}
}

// omarchyCheckFlags rejects a flag explicitly set on a verb of group g that does
// not accept it, and an explicitly empty --path / --video-path. Every group has
// its own flagVerbs table: a flag absent from it (other than --json) applies to
// none of the group's verbs.
func omarchyCheckFlags(fs *flag.FlagSet, g omarchyGroup, verb string, stderr io.Writer) bool {
	ok := true
	fs.Visit(func(f *flag.Flag) {
		if !ok || f.Name == "json" {
			return
		}
		verbs, scoped := g.flagVerbs[f.Name]
		switch {
		case !scoped || !slices.Contains(verbs, verb):
			_, _ = fmt.Fprintf(stderr, "%s: --%s does not apply to \"dotf omarchy %s %s\"\n", progName, f.Name, g.name, verb)
			ok = false
		case (f.Name == "path" || f.Name == "video-path") && strings.TrimSpace(f.Value.String()) == "":
			_, _ = fmt.Fprintf(stderr, "%s: --%s needs a directory, got an empty value\n", progName, f.Name)
			ok = false
		}
	})
	return ok
}

// omarchyCheckOperands validates each verb's operand arity and values.
func omarchyCheckOperands(verb string, operands []string, o *omarchyOpts, stderr io.Writer) bool {
	usage := func(format string, a ...any) bool {
		_, _ = fmt.Fprintf(stderr, "%s: "+format+"\n", append([]any{progName}, a...)...)
		return false
	}
	switch verb {
	case "use":
		if len(operands) != 1 {
			return usage("omarchy screenshot use requires exactly one tool; available: %s", strings.Join(omarchy.ToolNames(), ", "))
		}
		if _, ok := omarchy.LookupTool(operands[0]); !ok {
			return usage("unknown tool %q; available: %s (restore Omarchy's own with: dotf omarchy screenshot restore)",
				operands[0], strings.Join(omarchy.ToolNames(), ", "))
		}
	case "restore":
		if len(operands) > 0 {
			return usage("omarchy screenshot restore takes no arguments, got %d", len(operands))
		}
	case "path":
		if len(operands) > 1 {
			return usage("omarchy screenshot path takes at most one directory, got %d", len(operands))
		}
		if len(operands) == 1 && strings.TrimSpace(operands[0]) == "" {
			return usage("omarchy screenshot path needs a directory, got an empty value")
		}
		if o.reset && (len(operands) > 0 || o.videoPath != "") {
			return usage("--reset cannot be combined with a directory or --video-path")
		}
		if o.dryRun && len(operands) == 0 && o.videoPath == "" && !o.reset {
			return usage("--dry-run needs a change: a directory, --video-path or --reset")
		}
		if o.noReload && len(operands) == 0 && o.videoPath == "" && !o.reset {
			return usage("--no-reload needs a change: a directory, --video-path or --reset")
		}
	default: // status
		if len(operands) > 0 {
			return usage("omarchy screenshot status takes no arguments, got %d", len(operands))
		}
	}
	return true
}

// omarchyFail reports err, first emitting the --json envelope so a machine
// consumer always gets a document.
func omarchyFail(env omarchyEnv, err error) int {
	if env.o.jsonOut {
		var doc any = omarchyResult{Command: "omarchy", Group: env.group, Verb: env.verb, DryRun: env.o.dryRun, Error: err.Error()}
		if env.group == omarchyGroupPlugins || env.group == omarchyGroupThemes {
			head := omarchyListHeadFor(env)
			head.Error = err.Error()
			doc = head
		}
		if werr := writeJSON(env.stdout, doc); werr != nil {
			return reportErr(env.stderr, werr)
		}
	}
	return reportErr(env.stderr, err)
}

// omarchyInstalled probes one package with pacman -Q.
func omarchyInstalled(r exec.Runner) func(string) bool {
	return func(pkg string) bool {
		_, err := r.Output("pacman", "-Q", pkg)
		return err == nil
	}
}

// omarchyStatusJSON is `dotf omarchy screenshot status --json`.
type omarchyStatusJSON struct {
	Command       string          `json:"command"`
	Group         string          `json:"group"`
	Verb          string          `json:"verb"`
	Configured    bool            `json:"configured"`
	State         string          `json:"state"`
	Tool          string          `json:"screenshot_tool"`
	ScreenshotDir string          `json:"screenshot_dir"`
	RecordingDir  string          `json:"recording_dir"`
	Drift         []omarchy.Drift `json:"drift"`
}

// omarchyStatus reports the stored state and any drift from it. Drift never
// fails the command; `dotf doctor` surfaces it as a warning.
func omarchyStatus(env omarchyEnv) int {
	rep, err := omarchy.Check(env.paths, omarchyInstalled(env.r))
	if err != nil {
		return omarchyFail(env, err)
	}
	if env.o.jsonOut {
		doc := omarchyStatusJSON{
			Command: "omarchy", Group: env.group, Verb: "status", Configured: rep.Configured, State: env.paths.State,
			Tool: rep.State.ScreenshotTool, ScreenshotDir: rep.State.ScreenshotDir,
			RecordingDir: rep.State.RecordingDir, Drift: rep.Drift,
		}
		if doc.Drift == nil {
			doc.Drift = []omarchy.Drift{}
		}
		if err := writeJSON(env.stdout, doc); err != nil {
			return reportErr(env.stderr, err)
		}
		return 0
	}
	var b strings.Builder
	fmt.Fprintf(&b, "omarchy.state=%s configured=%t\n", env.paths.State, rep.Configured)
	writeOmarchyState(&b, rep.State)
	for _, d := range rep.Drift {
		fmt.Fprintf(&b, "omarchy.drift=%s path=%s detail=%s\n", d.Item, d.Path, d.Detail)
	}
	fmt.Fprintf(&b, "omarchy.drift.count=%d\n", len(rep.Drift))
	if _, err := io.WriteString(env.stdout, b.String()); err != nil {
		return reportErr(env.stderr, err)
	}
	if len(rep.Drift) > 0 {
		_, _ = fmt.Fprintf(env.stderr, "%s: %d drift item(s); %s to fix\n", progName, len(rep.Drift), omarchyCaptureRemedy(rep))
	}
	return 0
}

// omarchyCaptureRemedy returns the fix suggestion for a drifted capture setup,
// shared by `dotf omarchy screenshot status` and `dotf doctor`.
func omarchyCaptureRemedy(rep omarchy.Report) string {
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
	return remedy
}

// omarchyPrintPath prints the current capture directories.
func omarchyPrintPath(env omarchyEnv) int {
	st, _, err := omarchy.LoadState(env.paths.State, env.paths.Home)
	if err != nil {
		return omarchyFail(env, err)
	}
	if env.o.jsonOut {
		doc := omarchyResult{Command: "omarchy", Group: env.group, Verb: "path", Tool: st.ScreenshotTool,
			ScreenshotDir: st.ScreenshotDir, RecordingDir: st.RecordingDir, Reload: omarchyReloadSkipped}
		if err := writeJSON(env.stdout, doc.normalized()); err != nil {
			return reportErr(env.stderr, err)
		}
		return 0
	}
	var b strings.Builder
	writeOmarchyState(&b, st)
	if _, err := io.WriteString(env.stdout, b.String()); err != nil {
		return reportErr(env.stderr, err)
	}
	return 0
}

// writeOmarchyState writes the three state lines every verb prints.
func writeOmarchyState(b *strings.Builder, st omarchy.State) {
	fmt.Fprintf(b, "omarchy.screenshot.tool=%s\n", st.ScreenshotTool)
	fmt.Fprintf(b, "omarchy.screenshot.dir=%s\n", st.ScreenshotDir)
	fmt.Fprintf(b, "omarchy.recording.dir=%s\n", st.RecordingDir)
}
