package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/omarchy"
)

// This file is the mutating half of `dotf omarchy`: use, restore and path all
// compute a new State and hand it to omarchyApply, which installs or removes
// packages, re-renders every artifact, and reloads the live session.

// Reload outcomes printed as omarchy.reload=.
const (
	omarchyReloadOK      = "ok"
	omarchyReloadSkipped = "skipped"
	omarchyReloadFailed  = "failed"
)

// omarchyResult is the --json document of the mutating verbs (and of path
// without arguments and every early failure).
type omarchyResult struct {
	Command       string   `json:"command"`
	Verb          string   `json:"verb"`
	DryRun        bool     `json:"dry_run"`
	Tool          string   `json:"screenshot_tool,omitempty"`
	ScreenshotDir string   `json:"screenshot_dir,omitempty"`
	RecordingDir  string   `json:"recording_dir,omitempty"`
	Install       []string `json:"install"`
	Uninstall     []string `json:"uninstall"`
	Changed       []string `json:"changed"`
	Removed       []string `json:"removed"`
	Mkdir         []string `json:"mkdir"`
	Reload        string   `json:"reload,omitempty"`
	Hook          string   `json:"hook,omitempty"`
	Warnings      []string `json:"warnings"`
	Error         string   `json:"error,omitempty"`
}

// normalized turns nil slices into [] so the JSON shape is stable.
func (d omarchyResult) normalized() omarchyResult {
	for _, s := range []*[]string{&d.Install, &d.Uninstall, &d.Changed, &d.Removed, &d.Mkdir, &d.Warnings} {
		if *s == nil {
			*s = []string{}
		}
	}
	return d
}

// omarchyChange is what one mutating verb asks omarchyApply to do.
type omarchyChange struct {
	next       omarchy.State
	configured bool     // a state file existed before this run
	install    []string // packages to ensure installed (use)
	uninstall  []string // packages to remove (restore --uninstall)
}

// omarchyUse selects a replacement tool, keeping the stored directories unless
// --path / --video-path override them.
func omarchyUse(env omarchyEnv, name string) int {
	t, _ := omarchy.LookupTool(name) // validated by omarchyCheckOperands
	cur, configured, err := omarchy.LoadState(env.paths.State, env.paths.Home)
	if err != nil {
		return omarchyFail(env, err)
	}
	next, err := omarchyWithDirs(env, cur, env.o.path, env.o.videoPath)
	if err != nil {
		return omarchyFail(env, err)
	}
	next.ScreenshotTool = t.Name
	return omarchyApply(env, cur, omarchyChange{next: next, configured: configured, install: t.Packages})
}

// omarchyRestore puts Omarchy's own tools back for the role (only screenshot
// exists, so "all" and "screenshot" are the same), keeping the directories.
func omarchyRestore(env omarchyEnv) int {
	cur, configured := omarchyLoadForRecovery(env)
	next := cur
	next.ScreenshotTool = omarchy.ToolOmarchy
	ch := omarchyChange{next: next, configured: configured}
	if env.o.uninstall {
		if t, ok := omarchy.LookupTool(cur.ScreenshotTool); ok {
			ch.uninstall = t.Uninstall
		} else {
			// Already restored: still honor --uninstall for every known tool.
			for _, t := range omarchy.Tools {
				ch.uninstall = append(ch.uninstall, t.Uninstall...)
			}
		}
	}
	return omarchyApply(env, cur, ch)
}

// omarchyPath changes the capture directories without changing the tool.
func omarchyPath(env omarchyEnv, operands []string) int {
	var (
		cur        omarchy.State
		configured bool
		err        error
	)
	if env.o.reset {
		cur, configured = omarchyLoadForRecovery(env)
	} else if cur, configured, err = omarchy.LoadState(env.paths.State, env.paths.Home); err != nil {
		return omarchyFail(env, err)
	}
	next := cur
	if env.o.reset {
		def := omarchy.DefaultState(env.paths.Home)
		next.ScreenshotDir, next.RecordingDir = def.ScreenshotDir, def.RecordingDir
	} else {
		dir := ""
		if len(operands) == 1 {
			dir = operands[0]
		}
		if next, err = omarchyWithDirs(env, cur, dir, env.o.videoPath); err != nil {
			return omarchyFail(env, err)
		}
	}
	return omarchyApply(env, cur, omarchyChange{next: next, configured: configured})
}

// omarchyLoadForRecovery loads the state for a recovery verb (restore,
// path --reset). Those must work even when the state file is unreadable (a
// hand edit, a tool a newer dotf added), so a parse error is a warning and the
// defaults stand in, still treated as configured so everything re-renders.
func omarchyLoadForRecovery(env omarchyEnv) (omarchy.State, bool) {
	cur, configured, err := omarchy.LoadState(env.paths.State, env.paths.Home)
	if err != nil {
		_, _ = fmt.Fprintf(env.stderr, "%s: warning: %v; using defaults\n", progName, err)
		return omarchy.DefaultState(env.paths.Home), true
	}
	return cur, configured
}

// omarchyWithDirs returns st with the given (non-empty) directories expanded
// into it. An explicitly empty directory never reaches here: it is a usage
// error (omarchyCheckOperands, omarchyCheckFlags).
func omarchyWithDirs(env omarchyEnv, st omarchy.State, shots, videos string) (omarchy.State, error) {
	if shots != "" {
		dir, err := omarchy.ExpandPath(shots, env.paths.Home)
		if err != nil {
			return st, err
		}
		st.ScreenshotDir = dir
	}
	if videos != "" {
		dir, err := omarchy.ExpandPath(videos, env.paths.Home)
		if err != nil {
			return st, err
		}
		st.RecordingDir = dir
	}
	return st, nil
}

// omarchyApply is the shared mutating flow: plan, confirm packages, install,
// write, uninstall, reload, report.
func omarchyApply(env omarchyEnv, cur omarchy.State, ch omarchyChange) int {
	plan, err := omarchy.Render(ch.next, env.paths)
	if err != nil {
		return omarchyFail(env, err)
	}
	installed := omarchyInstalled(env.r)
	res := omarchyResult{
		Command: "omarchy", Verb: env.verb, DryRun: env.o.dryRun, Tool: ch.next.ScreenshotTool,
		ScreenshotDir: ch.next.ScreenshotDir, RecordingDir: ch.next.RecordingDir,
		Mkdir: plan.MissingDirs(), Reload: omarchyReloadSkipped, Warnings: plan.Warnings,
	}
	if _, active := omarchy.LookupTool(ch.next.ScreenshotTool); active && !omarchy.HookPresent(env.paths.Bindings) {
		res.Hook = "missing"
		res.Warnings = append(res.Warnings, env.paths.Bindings+" does not load "+omarchy.HyprModule+
			", so the capture keys and dirs are not applied; run `dotf link --hyprland`")
	}
	for _, pkg := range ch.install {
		if !installed(pkg) {
			res.Install = append(res.Install, pkg)
		}
	}
	for _, pkg := range ch.uninstall {
		if installed(pkg) {
			res.Uninstall = append(res.Uninstall, pkg)
		}
	}
	for _, c := range plan.Changes {
		if c.Remove {
			res.Removed = append(res.Removed, c.Path)
		} else {
			res.Changed = append(res.Changed, c.Path)
		}
	}

	if env.o.dryRun {
		return omarchyReport(env, res, 0)
	}

	if len(res.Install) > 0 || len(res.Uninstall) > 0 {
		if code, ok := omarchyConfirm(env, res); !ok {
			if env.o.jsonOut && code == 1 {
				// Keep stdout a JSON document: nothing was written.
				res.Error = "package change not confirmed"
				res.Changed, res.Removed, res.Mkdir = nil, nil, nil
				return omarchyReport(env, res, 1)
			}
			return code
		}
	}
	if len(res.Install) > 0 {
		args := []string{"pacman", "-S", "--needed"}
		if env.o.yes {
			args = append(args, "--noconfirm")
		}
		if err := omarchyPacman(env, append(args, res.Install...)); err != nil {
			res.Error = fmt.Sprintf("install %s: %v", strings.Join(res.Install, " "), err)
			res.Changed, res.Removed = nil, nil // nothing was written
			return omarchyReport(env, res, 1)
		}
	}

	done, err := plan.Apply()
	res.Changed, res.Removed = nil, nil
	for _, path := range done {
		if slicesContainsRemove(plan.Changes, path) {
			res.Removed = append(res.Removed, path)
		} else {
			res.Changed = append(res.Changed, path)
		}
	}
	if err != nil {
		res.Error = err.Error()
		return omarchyReport(env, res, 1)
	}

	if len(res.Uninstall) > 0 {
		args := []string{"pacman", "-Rns"}
		if env.o.yes {
			args = append(args, "--noconfirm")
		}
		if err := omarchyPacman(env, append(args, res.Uninstall...)); err != nil {
			res.Error = fmt.Sprintf("uninstall %s: %v", strings.Join(res.Uninstall, " "), err)
			// The capture files are already reverted: apply that to the live
			// session even though the package removal failed.
			if !env.o.noReload {
				dirsChanged := cur.ScreenshotDir != ch.next.ScreenshotDir || cur.RecordingDir != ch.next.RecordingDir
				res.Reload = omarchyReload(env, plan, dirsChanged, len(done) > 0)
			}
			return omarchyReport(env, res, 1)
		}
	}

	// The live session is reloaded from what is configured, not only from what
	// changed on disk: a run after a --no-reload one finds every file current
	// but still has to apply it.
	changed := len(done)+len(res.Install)+len(res.Uninstall) > 0
	if !env.o.noReload && (changed || ch.configured) {
		dirsChanged := cur.ScreenshotDir != ch.next.ScreenshotDir || cur.RecordingDir != ch.next.RecordingDir
		res.Reload = omarchyReload(env, plan, dirsChanged, changed)
	}
	return omarchyReport(env, res, 0)
}

// omarchyPacman runs sudo pacman with args. Under --json its standard output
// goes to stderr, so stdout stays a single JSON document.
func omarchyPacman(env omarchyEnv, args []string) error {
	if env.o.jsonOut {
		return exec.RunWithStdout(env.r, env.stderr, "sudo", args...)
	}
	return env.r.Run("sudo", args...)
}

// slicesContainsRemove reports whether path is a removal in changes.
func slicesContainsRemove(changes []omarchy.Change, path string) bool {
	for _, c := range changes {
		if c.Path == path && c.Remove {
			return true
		}
	}
	return false
}

// omarchyConfirm gates the package step: --yes proceeds, no terminal refuses,
// and a Ctrl+C at the prompt aborts with 130. It returns ok=false with the
// exit code for a refusal, a decline, or an abort.
func omarchyConfirm(env omarchyEnv, res omarchyResult) (int, bool) {
	if env.o.yes {
		return 0, true
	}
	what := "install " + strings.Join(res.Install, " ")
	if len(res.Install) == 0 {
		what = "uninstall " + strings.Join(res.Uninstall, " ")
	} else if len(res.Uninstall) > 0 {
		what += " and uninstall " + strings.Join(res.Uninstall, " ")
	}
	if !stdoutIsTTY(env.stdout) {
		_, _ = fmt.Fprintf(env.stderr, "%s: refusing to %s without --yes (non-interactive)\n", progName, what)
		return 1, false
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	switch confirmPromptCtx(ctx, env.stdout, what+" with pacman (sudo)? [y/N] ", env.stdin) {
	case confirmAborted:
		return reportAbort(env.stderr), false
	case confirmNo:
		_, _ = fmt.Fprintf(env.stderr, "%s: package change not confirmed\n", progName)
		return 1, false
	default:
		return 0, true
	}
}

// omarchyReload applies the configured files to the running session, each
// step best-effort: a failure warns but never fails the command. Outside a
// Hyprland session nothing runs (and, when changed, a note says so).
//
// The shell restart is the one disruptive step, so it runs only when the
// session environment's capture directories differ from the state (read
// before updating it), or, when that cannot be read, when this run changed
// them.
func omarchyReload(env omarchyEnv, plan omarchy.Plan, dirsChanged, changed bool) string {
	if omarchyGetenv("HYPRLAND_INSTANCE_SIGNATURE") == "" {
		if changed {
			_, _ = fmt.Fprintf(env.stderr, "%s: not in a Hyprland session; changes apply at the next login (or run hyprctl reload)\n", progName)
		}
		return omarchyReloadSkipped
	}
	restartShell := dirsChanged
	if stale, ok := omarchyLiveDirsStale(env.r, plan.State); ok {
		restartShell = stale
	}
	ran, failed := 0, 0
	step := func(name string, args ...string) {
		if _, err := env.r.LookPath(name); err != nil {
			return
		}
		ran++
		if _, err := env.r.Output(name, args...); err != nil {
			failed++
			_, _ = fmt.Fprintf(env.stderr, "%s: warning: %s %s: %v\n", progName, name, strings.Join(args, " "), err)
		}
	}

	step("hyprctl", "reload")
	if _, err := env.r.LookPath("dbus-update-activation-environment"); err == nil {
		dirs := map[string]string{
			omarchy.EnvScreenshotDir:   plan.State.ScreenshotDir,
			omarchy.EnvOmasnapDir:      plan.State.ScreenshotDir,
			omarchy.EnvScreenrecordDir: plan.State.RecordingDir,
		}
		args := make([]string, 0, 2*len(omarchy.EnvNames)+2)
		for _, n := range omarchy.EnvNames {
			args = append(args, n+"="+dirs[n])
		}
		args = append(args, "dbus-update-activation-environment", "--systemd")
		args = append(args, omarchy.EnvNames...)
		step("env", args...)
	}
	step("omarchy-menu", "refresh")
	// The running shell launches the menu's and bar's capture actions with the
	// environment it started with, so new directories need a fresh shell.
	if restartShell {
		step("omarchy-restart-shell")
	}
	switch {
	case ran == 0:
		return omarchyReloadSkipped
	case failed > 0:
		return omarchyReloadFailed
	default:
		return omarchyReloadOK
	}
}

// omarchyLiveDirsStale reports whether the systemd user environment's capture
// directories differ from st's; ok is false when it cannot be read.
func omarchyLiveDirsStale(r exec.Runner, st omarchy.State) (stale, ok bool) {
	if _, err := r.LookPath("systemctl"); err != nil {
		return false, false
	}
	out, err := r.Output("systemctl", "--user", "show-environment")
	if err != nil {
		return false, false
	}
	live := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if k, v, found := strings.Cut(line, "="); found {
			live[k] = systemdUnquote(v)
		}
	}
	want := map[string]string{
		omarchy.EnvScreenshotDir:   st.ScreenshotDir,
		omarchy.EnvOmasnapDir:      st.ScreenshotDir,
		omarchy.EnvScreenrecordDir: st.RecordingDir,
	}
	for _, n := range omarchy.EnvNames {
		if live[n] != want[n] {
			return true, true
		}
	}
	return false, true
}

// systemdUnquote undoes the $'...' quoting `systemctl show-environment` uses
// for values with spaces or special characters (\\ and \' only; any other
// escape is left as is, which at worst reads as stale).
func systemdUnquote(v string) string {
	if len(v) < 3 || !strings.HasPrefix(v, "$'") || !strings.HasSuffix(v, "'") {
		return v
	}
	return strings.NewReplacer(`\\`, `\`, `\'`, `'`).Replace(v[2 : len(v)-1])
}

// omarchyReport prints res (key=value or --json) and returns code; a set
// res.Error is also reported on stderr.
func omarchyReport(env omarchyEnv, res omarchyResult, code int) int {
	if env.o.jsonOut {
		if err := writeJSON(env.stdout, res.normalized()); err != nil {
			return reportErr(env.stderr, err)
		}
	} else {
		var b strings.Builder
		if res.DryRun {
			b.WriteString("dry-run=true\n")
		}
		writeOmarchyState(&b, omarchy.State{ScreenshotTool: res.Tool, ScreenshotDir: res.ScreenshotDir, RecordingDir: res.RecordingDir})
		for _, kv := range []struct {
			key  string
			vals []string
		}{{"install", res.Install}, {"uninstall", res.Uninstall}} {
			if len(kv.vals) > 0 {
				fmt.Fprintf(&b, "omarchy.%s=%s\n", kv.key, strings.Join(kv.vals, ","))
			}
		}
		for _, p := range res.Changed {
			fmt.Fprintf(&b, "omarchy.changed=%s\n", p)
		}
		for _, p := range res.Removed {
			fmt.Fprintf(&b, "omarchy.removed=%s\n", p)
		}
		for _, p := range res.Mkdir {
			fmt.Fprintf(&b, "omarchy.mkdir=%s\n", p)
		}
		fmt.Fprintf(&b, "omarchy.reload=%s\n", res.Reload)
		if res.Hook != "" {
			fmt.Fprintf(&b, "omarchy.hook=%s\n", res.Hook)
		}
		if _, err := io.WriteString(env.stdout, b.String()); err != nil {
			return reportErr(env.stderr, err)
		}
	}
	for _, w := range res.Warnings {
		_, _ = fmt.Fprintf(env.stderr, "%s: warning: %s\n", progName, w)
	}
	if res.Error != "" {
		return reportErr(env.stderr, errors.New(res.Error))
	}
	if code == 0 && !res.DryRun && len(res.Changed)+len(res.Removed)+len(res.Install)+len(res.Uninstall) == 0 {
		_, _ = fmt.Fprintf(env.stderr, "%s: already up to date\n", progName)
	}
	return code
}
