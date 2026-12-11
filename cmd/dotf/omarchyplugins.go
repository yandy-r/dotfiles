package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"

	"github.com/yandy-r/dotfiles/internal/omarchyplugins"
)

// This file is the `dotf omarchy plugins` group: export, apply and status over
// the pinned plugin list in the repo (omarchy/plugins.json). The engine is
// internal/omarchyplugins; the host and root checks, the group/verb parse and
// the flag tables are shared with the screenshot group in omarchy.go.
//
// Output follows the screenshot group: results are key=value lines on stdout
// (or one JSON document under --json), and errors and warnings are `dotf: ...`
// lines on stderr. An engine error or warning can span several lines; it goes
// to stderr as is and never into a key=value line.

// omarchyGroupPlugins is the plugins group's canonical name.
const omarchyGroupPlugins = "plugins"

// omarchyPluginsVerbs is the ordered, closed set of `dotf omarchy plugins` verbs.
var omarchyPluginsVerbs = []string{"export", "apply", "status"}

// omarchyPluginsFlagVerbs is the plugins group's flagVerbs.
var omarchyPluginsFlagVerbs = map[string][]string{
	"dry-run": {"export", "apply"},
	"prune":   {"export"},
	"yes":     {"apply"},
	"force":   {"apply"},
}

// omarchyPluginsConfirmPrompt gates apply: the plugins are third-party code.
const omarchyPluginsConfirmPrompt = "apply these plugin changes? Plugins run unsandboxed in the Omarchy shell. [y/N] "

// omarchyPluginsHead is what every plugins --json document starts with, and the
// whole document of a failure that happened before any result existed.
type omarchyPluginsHead struct {
	Command string `json:"command"`
	Group   string `json:"group"`
	Verb    string `json:"verb"`
	DryRun  bool   `json:"dry_run"`
	Error   string `json:"error,omitempty"`
}

func omarchyPluginsHeadFor(env omarchyEnv) omarchyPluginsHead {
	return omarchyPluginsHead{Command: "omarchy", Group: env.group, Verb: env.verb, DryRun: env.o.dryRun}
}

// omarchyPluginsCheckOperands rejects any operand: no plugins verb takes one.
func omarchyPluginsCheckOperands(verb string, operands []string, stderr io.Writer) bool {
	if len(operands) > 0 {
		_, _ = fmt.Fprintf(stderr, "%s: omarchy plugins %s takes no arguments, got %d\n", progName, verb, len(operands))
		return false
	}
	return true
}

// runOmarchyPlugins runs one plugins verb. runOmarchy has already parsed the
// verb, checked its flags and operands, and checked the host and the user.
//
// Exit codes: 0 success, 1 failure or refusal (also any plugin that could not
// be applied), 130 on a Ctrl+C at the confirmation.
func runOmarchyPlugins(env omarchyEnv) int {
	root := resolveRepoRoot()
	if root == "" {
		return omarchyFail(env, errors.New("could not locate the dotfiles repo root (set DOTFILES_ROOT)"))
	}
	eng := omarchyplugins.New(env.r, root, env.paths.Home)
	switch env.verb {
	case "export":
		return omarchyPluginsExport(env, eng)
	case "apply":
		return omarchyPluginsApply(env, eng)
	default:
		return omarchyPluginsStatus(env, eng)
	}
}

// omarchyPluginsEmit writes the verb's result to stdout: doc under --json,
// otherwise lines.
func omarchyPluginsEmit(env omarchyEnv, doc any, lines []string) error {
	if env.o.jsonOut {
		return writeJSON(env.stdout, doc)
	}
	return writeLines(env.stdout, lines)
}

// ---- status ----------------------------------------------------------------

// omarchyPluginsItem is one listed plugin in the status document.
type omarchyPluginsItem struct {
	omarchyplugins.Item
	Drifted bool `json:"drifted"`
}

type omarchyPluginsStatusDoc struct {
	omarchyPluginsHead
	ListPath     string               `json:"list_path"`
	Configured   bool                 `json:"configured"`
	ShellRunning bool                 `json:"shell_running"`
	Plugins      []omarchyPluginsItem `json:"plugins"`
	Unlisted     []string             `json:"unlisted"`
	DriftCount   int                  `json:"drift_count"`
}

// omarchyPluginsStatus reports how the host differs from the list. Drift never
// fails the command, like `screenshot status`. Unlisted plugins are reported
// but are not drift: the list does not claim them.
func omarchyPluginsStatus(env omarchyEnv, eng *omarchyplugins.Engine) int {
	rep, err := eng.Status()
	if err != nil {
		return omarchyFail(env, err)
	}
	doc := omarchyPluginsStatusDoc{
		omarchyPluginsHead: omarchyPluginsHeadFor(env), ListPath: eng.ListPath, Configured: rep.Exists,
		ShellRunning: rep.ShellRunning, Plugins: []omarchyPluginsItem{}, Unlisted: append([]string{}, rep.Unlisted...),
	}
	lines := []string{
		"omarchy.plugins.list=" + eng.ListPath,
		"omarchy.plugins.configured=" + strconv.FormatBool(rep.Exists),
	}
	var differs []string
	for _, it := range rep.Items {
		drifted := it.Drifted()
		if drifted {
			doc.DriftCount++
		}
		if it.State == omarchyplugins.StateDiffers {
			differs = append(differs, it.Plugin.ID)
		}
		doc.Plugins = append(doc.Plugins, omarchyPluginsItem{Item: it, Drifted: drifted})
		enabled := "unknown"
		if it.Enabled != nil {
			enabled = strconv.FormatBool(*it.Enabled)
		}
		lines = append(lines, fmt.Sprintf("omarchy.plugin=%s state=%s enabled=%s", it.Plugin.ID, it.State, enabled))
	}
	for _, id := range rep.Unlisted {
		lines = append(lines, "omarchy.plugin.unlisted="+id)
	}
	lines = append(lines, "omarchy.plugins.drift.count="+strconv.Itoa(doc.DriftCount))
	if err := omarchyPluginsEmit(env, doc, lines); err != nil {
		return reportErr(env.stderr, err)
	}

	if !rep.Exists {
		_, _ = fmt.Fprintf(env.stderr, "%s: no plugin list at %s; create it with `dotf omarchy plugins export` on a host that has the plugins\n",
			progName, eng.ListPath)
	}
	if doc.DriftCount > 0 {
		_, _ = fmt.Fprintf(env.stderr, "%s: %d drift item(s)\n", progName, doc.DriftCount)
	}
	for _, id := range differs {
		_, _ = fmt.Fprintf(env.stderr, "%s: plugin %s differs: its pinned commit is not in the checkout, so it may be ahead or behind; apply fetches it and decides\n",
			progName, id)
	}
	if len(rep.Unlisted) > 0 {
		_, _ = fmt.Fprintf(env.stderr, "%s: %d installed plugin(s) are not in the list: %s\n",
			progName, len(rep.Unlisted), strings.Join(rep.Unlisted, ", "))
	}
	if rep.Exists { // without a list, the line above already says to export
		for _, remedy := range eng.Remedies(rep) {
			_, _ = fmt.Fprintf(env.stderr, "%s: to fix: %s\n", progName, remedy)
		}
	}
	return 0
}

// ---- export ----------------------------------------------------------------

type omarchyPluginsExportDoc struct {
	omarchyPluginsHead
	ListPath string                  `json:"list_path"`
	Count    int                     `json:"count"`
	Changed  bool                    `json:"changed"`
	Dropped  []string                `json:"dropped"`
	Plugins  []omarchyplugins.Plugin `json:"plugins"`
}

// omarchyPluginsExport writes the list from the plugins installed on this host.
func omarchyPluginsExport(env omarchyEnv, eng *omarchyplugins.Engine) int {
	res, err := eng.Export(env.o.prune, env.o.dryRun)
	if err != nil {
		return omarchyFail(env, err)
	}
	doc := omarchyPluginsExportDoc{
		omarchyPluginsHead: omarchyPluginsHeadFor(env), ListPath: eng.ListPath, Count: len(res.List.Plugins), Changed: res.Changed,
		Dropped: append([]string{}, res.Dropped...), Plugins: append([]omarchyplugins.Plugin{}, res.List.Plugins...),
	}
	var lines []string
	if env.o.dryRun {
		lines = append(lines, "dry-run=true")
	}
	lines = append(lines,
		"omarchy.plugins.list="+eng.ListPath,
		"omarchy.plugins.count="+strconv.Itoa(doc.Count),
		"omarchy.plugins.changed="+strconv.FormatBool(res.Changed),
	)
	for _, id := range res.Dropped {
		lines = append(lines, "omarchy.plugins.dropped="+id)
	}
	if env.o.dryRun {
		data, err := res.List.Encode()
		if err != nil {
			return omarchyFail(env, err)
		}
		lines = append(lines, strings.TrimSuffix(string(data), "\n"))
	}
	if err := omarchyPluginsEmit(env, doc, lines); err != nil {
		return reportErr(env.stderr, err)
	}
	if !env.o.dryRun && res.Changed {
		_, _ = fmt.Fprintf(env.stderr, "%s: wrote %s; commit it so your other hosts install the same plugins\n", progName, eng.ListPath)
	}
	return 0
}

// ---- apply -----------------------------------------------------------------

type omarchyPluginsApplyDoc struct {
	omarchyPluginsHead
	ListPath     string                   `json:"list_path"`
	ShellRunning bool                     `json:"shell_running"`
	Plan         []omarchyplugins.Step    `json:"plan"`
	Outcomes     []omarchyplugins.Outcome `json:"outcomes"`
	Failed       int                      `json:"failed"`
}

// omarchyPluginsPlanLine is one step of the plan: the plugin, where it comes
// from, the commit it is pinned to and what apply will do; for a reset also the
// HEAD it leaves behind. The step's detail is free text, so it is reported on
// stderr instead.
func omarchyPluginsPlanLine(s omarchyplugins.Step) string {
	line := fmt.Sprintf("omarchy.plugin.plan=%s url=%s commit=%s action=%s", s.Plugin.ID, s.Plugin.URL, s.Plugin.Commit, s.Action)
	if s.Action == omarchyplugins.ActionReset {
		line += " head=" + s.Head
	}
	if s.Enable {
		line += " enable=true"
	}
	return line
}

// omarchyPluginsWriteDetail prints a step's free text on stderr, if it has any.
func omarchyPluginsWriteDetail(env omarchyEnv, s omarchyplugins.Step) {
	if s.Detail != "" {
		_, _ = fmt.Fprintf(env.stderr, "%s: plugin %s: %s\n", progName, s.Plugin.ID, s.Detail)
	}
}

func omarchyPluginsPlanLines(plan omarchyplugins.Plan) []string {
	lines := make([]string, 0, len(plan.Steps))
	for _, s := range plan.Steps {
		lines = append(lines, omarchyPluginsPlanLine(s))
	}
	return lines
}

// omarchyPluginsApply shows the plan, asks once, then installs, updates and
// enables the listed plugins. One plugin's failure (or refusal) does not stop
// the others; any of them makes the exit code 1.
func omarchyPluginsApply(env omarchyEnv, eng *omarchyplugins.Engine) int {
	plan, err := eng.Plan(env.o.force, env.o.dryRun)
	if err != nil {
		return omarchyFail(env, err)
	}
	doc := omarchyPluginsApplyDoc{
		omarchyPluginsHead: omarchyPluginsHeadFor(env), ListPath: eng.ListPath, ShellRunning: plan.ShellRunning,
		Plan: append([]omarchyplugins.Step{}, plan.Steps...), Outcomes: []omarchyplugins.Outcome{},
	}
	if !plan.ShellRunning && len(plan.Steps) > 0 {
		_, _ = fmt.Fprintf(env.stderr, "%s: warning: the Omarchy shell is not running, so plugins cannot be enabled or checked; run apply again in the desktop session\n", progName)
	}

	if env.o.dryRun {
		return omarchyPluginsDryRun(env, plan, doc)
	}

	if plan.NeedsConfirm() {
		_ = writeLines(env.stderr, omarchyPluginsPlanLines(plan))
		for _, s := range plan.Steps {
			// Only a reset loses something. The other details are outcomes too,
			// reported after the run.
			if s.Action == omarchyplugins.ActionReset {
				omarchyPluginsWriteDetail(env, s)
			}
		}
		if code, msg, ok := omarchyPluginsConfirm(env); !ok {
			if code != 1 {
				return code
			}
			doc.Error = msg
			if env.o.jsonOut {
				if err := writeJSON(env.stdout, doc); err != nil {
					return reportErr(env.stderr, err)
				}
			}
			return reportErr(env.stderr, errors.New(msg))
		}
	}

	doc.Outcomes = eng.Apply(plan)
	failed := omarchyPluginsFailed(doc.Outcomes)
	doc.Failed = len(failed)
	if len(failed) > 0 {
		doc.Error = fmt.Sprintf("%d plugin(s) failed: %s", len(failed), strings.Join(failed, ", "))
	}
	if env.o.jsonOut {
		if err := writeJSON(env.stdout, doc); err != nil {
			return reportErr(env.stderr, err)
		}
	}
	omarchyPluginsWriteOutcomes(env, doc.Outcomes)
	switch {
	case len(failed) > 0:
		return reportErr(env.stderr, errors.New(doc.Error))
	case !omarchyPluginsAnythingHappened(doc.Outcomes):
		_, _ = fmt.Fprintf(env.stderr, "%s: plugins already up to date\n", progName)
	}
	return 0
}

// omarchyPluginsDryRun prints the plan to stdout, dry-run=true first, and
// changes nothing. A plan with a refused plugin exits 1: a real run would not
// succeed either.
func omarchyPluginsDryRun(env omarchyEnv, plan omarchyplugins.Plan, doc omarchyPluginsApplyDoc) int {
	var refused []string
	for _, s := range plan.Steps {
		if s.Action == omarchyplugins.ActionRefuse {
			refused = append(refused, s.Plugin.ID)
		}
	}
	if len(refused) > 0 {
		doc.Error = fmt.Sprintf("%d plugin(s) cannot be applied: %s", len(refused), strings.Join(refused, ", "))
	}
	lines := append([]string{"dry-run=true"}, omarchyPluginsPlanLines(plan)...)
	if err := omarchyPluginsEmit(env, doc, lines); err != nil {
		return reportErr(env.stderr, err)
	}
	for _, s := range plan.Steps {
		omarchyPluginsWriteDetail(env, s)
	}
	if len(refused) > 0 {
		return reportErr(env.stderr, errors.New(doc.Error))
	}
	return 0
}

// omarchyPluginsConfirm gates a plan that changes plugins: --yes proceeds, no
// terminal refuses, and a Ctrl+C at the prompt aborts with 130. It returns
// ok=false with the exit code and, for a code of 1, the message to report.
func omarchyPluginsConfirm(env omarchyEnv) (code int, msg string, ok bool) {
	if env.o.yes {
		return 0, "", true
	}
	if !stdoutIsTTY(env.stdout) {
		return 1, "refusing to apply the plugin changes without --yes (non-interactive)", false
	}
	// Under --json stdout must stay a document, so the prompt goes to stderr.
	prompt := env.stdout
	if env.o.jsonOut {
		prompt = env.stderr
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	switch confirmPromptCtx(ctx, prompt, omarchyPluginsConfirmPrompt, env.stdin) {
	case confirmAborted:
		return reportAbort(env.stderr), "", false
	case confirmNo:
		return 1, "plugin changes not confirmed", false
	default:
		return 0, "", true
	}
}

// omarchyPluginsFailed returns the ids of the outcomes that carry an error.
func omarchyPluginsFailed(outcomes []omarchyplugins.Outcome) []string {
	var ids []string
	for _, o := range outcomes {
		if o.Error != "" {
			ids = append(ids, o.ID)
		}
	}
	return ids
}

// omarchyPluginsAnythingHappened reports whether any outcome did something or
// has something to say.
func omarchyPluginsAnythingHappened(outcomes []omarchyplugins.Outcome) bool {
	for _, o := range outcomes {
		if o.Action != omarchyplugins.ActionNone || o.Warning != "" || o.Error != "" {
			return true
		}
	}
	return false
}

// omarchyPluginsWriteOutcomes reports what apply did: one key=value line per
// plugin and the failure count on stdout (not under --json, where the document
// carries them), and every error and warning, whole, on stderr. It returns the
// number of failed plugins.
func omarchyPluginsWriteOutcomes(env omarchyEnv, outcomes []omarchyplugins.Outcome) int {
	failed := 0
	var lines []string
	for _, o := range outcomes {
		if o.Error != "" {
			failed++
		}
		lines = append(lines, fmt.Sprintf("omarchy.plugin.result=%s action=%s enabled_now=%t ok=%t", o.ID, o.Action, o.Enabled, o.Error == ""))
	}
	lines = append(lines, "omarchy.plugins.failed="+strconv.Itoa(failed))
	if !env.o.jsonOut {
		if err := writeLines(env.stdout, lines); err != nil {
			_, _ = fmt.Fprintf(env.stderr, "%s: %v\n", progName, err)
		}
	}
	for _, o := range outcomes {
		if o.Warning != "" {
			_, _ = fmt.Fprintf(env.stderr, "%s: warning: plugin %s: %s\n", progName, o.ID, o.Warning)
		}
		if o.Error != "" {
			_, _ = fmt.Fprintf(env.stderr, "%s: plugin %s: %s\n", progName, o.ID, o.Error)
		}
	}
	return failed
}
