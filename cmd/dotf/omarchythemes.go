package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"

	"github.com/yandy-r/dotfiles/internal/omarchythemes"
)

// This file is the `dotf omarchy themes` group: export, apply and status over
// the pinned theme list in the repo (omarchy/themes.json). The engine is
// internal/omarchythemes; the host and root checks, the group/verb parse and
// the flag tables are shared with the other groups in omarchy.go.
//
// Output follows the plugins group: results are key=value lines on stdout (or
// one JSON document under --json), and errors, warnings and notes are
// `dotf: ...` lines on stderr. Free text never goes into a key=value line.

// omarchyGroupThemes is the themes group's canonical name.
const omarchyGroupThemes = "themes"

// omarchyThemesVerbs is the ordered, closed set of `dotf omarchy themes` verbs.
var omarchyThemesVerbs = []string{"export", "apply", "status"}

// omarchyThemesFlagVerbs is the themes group's flagVerbs.
var omarchyThemesFlagVerbs = map[string][]string{
	"dry-run":     {"export", "apply"},
	"prune":       {"export"},
	"yes":         {"apply"},
	"force":       {"apply"},
	"set-current": {"apply"},
}

// omarchyThemesConfirmPrompt gates apply.
const omarchyThemesConfirmPrompt = "apply these theme changes? [y/N] "

// newOmarchyThemesEngine builds the engine for the repo at root and home, with
// Omarchy's built-in themes under $OMARCHY_PATH.
func newOmarchyThemesEngine(env omarchyEnv, root string) *omarchythemes.Engine {
	return omarchythemes.New(env.r, root, env.paths.Home, os.Getenv("OMARCHY_PATH"))
}

// runOmarchyThemes runs one themes verb. runOmarchy has already parsed the
// verb, checked its flags and operands, and checked the host and the user.
//
// Exit codes: 0 success, 1 failure or refusal (also any theme that could not
// be applied), 130 on a Ctrl+C at the confirmation.
func runOmarchyThemes(env omarchyEnv) int {
	root := resolveRepoRoot()
	if root == "" {
		return omarchyFail(env, errors.New("could not locate the dotfiles repo root (set DOTFILES_ROOT)"))
	}
	eng := newOmarchyThemesEngine(env, root)
	switch env.verb {
	case "export":
		return omarchyThemesExport(env, eng)
	case "apply":
		return omarchyThemesApply(env, eng)
	default:
		return omarchyThemesStatus(env, eng)
	}
}

// ---- status ----------------------------------------------------------------

// omarchyThemesItem is one listed theme in the status document.
type omarchyThemesItem struct {
	omarchythemes.Item
	Drifted bool `json:"drifted"`
}

type omarchyThemesStatusDoc struct {
	omarchyListHead
	ListPath       string              `json:"list_path"`
	Configured     bool                `json:"configured"`
	Themes         []omarchyThemesItem `json:"themes"`
	Current        string              `json:"current"`
	CurrentHere    string              `json:"current_here"`
	CurrentDrifted bool                `json:"current_drifted"`
	Unlisted       []string            `json:"unlisted"`
	DriftCount     int                 `json:"drift_count"`
}

// omarchyThemesStatus reports how the host differs from the list. Drift never
// fails the command, like the other status verbs.
func omarchyThemesStatus(env omarchyEnv, eng *omarchythemes.Engine) int {
	rep, err := eng.Status()
	if err != nil {
		return omarchyFail(env, err)
	}
	doc := omarchyThemesStatusDoc{
		omarchyListHead: omarchyListHeadFor(env), ListPath: eng.ListPath, Configured: rep.Exists,
		Themes: []omarchyThemesItem{}, Current: rep.Current, CurrentHere: rep.CurrentHere,
		CurrentDrifted: rep.CurrentDrifted(), Unlisted: append([]string{}, rep.Unlisted...), DriftCount: rep.DriftCount(),
	}
	lines := []string{
		"omarchy.themes.list=" + eng.ListPath,
		"omarchy.themes.configured=" + strconv.FormatBool(rep.Exists),
	}
	var differs []string
	for _, it := range rep.Items {
		if it.State == omarchythemes.StateDiffers {
			differs = append(differs, it.Theme.Name)
		}
		doc.Themes = append(doc.Themes, omarchyThemesItem{Item: it, Drifted: it.Drifted()})
		lines = append(lines, fmt.Sprintf("omarchy.theme=%s source=%s state=%s", it.Theme.Name, it.Theme.Source(), it.State))
	}
	lines = append(lines,
		"omarchy.themes.current="+rep.Current,
		"omarchy.themes.current.here="+rep.CurrentHere,
	)
	for _, name := range rep.Unlisted {
		lines = append(lines, "omarchy.theme.unlisted="+name)
	}
	lines = append(lines, "omarchy.themes.drift.count="+strconv.Itoa(doc.DriftCount))
	if err := omarchyListEmit(env, doc, lines); err != nil {
		return reportErr(env.stderr, err)
	}

	if !rep.Exists {
		_, _ = fmt.Fprintf(env.stderr, "%s: no theme list at %s; create it with `dotf omarchy themes export` on a host that has the themes\n",
			progName, eng.ListPath)
	}
	if doc.DriftCount > 0 {
		_, _ = fmt.Fprintf(env.stderr, "%s: %d drift item(s)\n", progName, doc.DriftCount)
	}
	for _, name := range differs {
		_, _ = fmt.Fprintf(env.stderr, "%s: theme %s differs: its pinned commit is not in the checkout, so it may be ahead or behind; apply fetches it and decides\n",
			progName, name)
	}
	if len(rep.Unlisted) > 0 {
		_, _ = fmt.Fprintf(env.stderr, "%s: %d installed git theme(s) are not in the list: %s\n",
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

type omarchyThemesExportDoc struct {
	omarchyListHead
	ListPath string                `json:"list_path"`
	Count    int                   `json:"count"`
	Current  string                `json:"current"`
	Changed  bool                  `json:"changed"`
	Dropped  []string              `json:"dropped"`
	Local    []string              `json:"local"`
	Notes    []string              `json:"notes"`
	Themes   []omarchythemes.Theme `json:"themes"`
}

// omarchyThemesExport writes the list from the themes installed on this host.
func omarchyThemesExport(env omarchyEnv, eng *omarchythemes.Engine) int {
	res, err := eng.Export(env.o.prune, env.o.dryRun)
	if err != nil {
		return omarchyFail(env, err)
	}
	doc := omarchyThemesExportDoc{
		omarchyListHead: omarchyListHeadFor(env), ListPath: eng.ListPath, Count: len(res.List.Themes),
		Current: res.List.Current, Changed: res.Changed, Dropped: append([]string{}, res.Dropped...),
		Local: append([]string{}, res.Local...), Notes: append([]string{}, res.Notes...),
		Themes: append([]omarchythemes.Theme{}, res.List.Themes...),
	}
	var lines []string
	if env.o.dryRun {
		lines = append(lines, "dry-run=true")
	}
	lines = append(lines,
		"omarchy.themes.list="+eng.ListPath,
		"omarchy.themes.count="+strconv.Itoa(doc.Count),
		"omarchy.themes.current="+doc.Current,
		"omarchy.themes.changed="+strconv.FormatBool(res.Changed),
	)
	for _, name := range res.Dropped {
		lines = append(lines, "omarchy.themes.dropped="+name)
	}
	for _, name := range res.Local {
		lines = append(lines, "omarchy.themes.local="+name)
	}
	if env.o.dryRun {
		data, err := res.List.Encode()
		if err != nil {
			return omarchyFail(env, err)
		}
		lines = append(lines, strings.TrimSuffix(string(data), "\n"))
	}
	if err := omarchyListEmit(env, doc, lines); err != nil {
		return reportErr(env.stderr, err)
	}
	if len(res.Local) > 0 {
		_, _ = fmt.Fprintf(env.stderr, "%s: not recorded, no git source: %s\n", progName, strings.Join(res.Local, ", "))
	}
	for _, note := range res.Notes {
		_, _ = fmt.Fprintf(env.stderr, "%s: note: %s\n", progName, note)
	}
	if !env.o.dryRun && res.Changed {
		_, _ = fmt.Fprintf(env.stderr, "%s: wrote %s; commit it so your other hosts install the same themes\n", progName, eng.ListPath)
	}
	return 0
}

// ---- apply -----------------------------------------------------------------

type omarchyThemesApplyDoc struct {
	omarchyListHead
	ListPath       string                        `json:"list_path"`
	Plan           []omarchythemes.Step          `json:"plan"`
	CurrentPlan    omarchythemes.CurrentStep     `json:"current_plan"`
	Outcomes       []omarchythemes.Outcome       `json:"outcomes"`
	CurrentOutcome *omarchythemes.CurrentOutcome `json:"current_outcome"`
	Failed         int                           `json:"failed"`
}

// omarchyThemesPlanLines is the plan as key=value lines: one per theme (where
// it comes from, its pin and the action; for a reset also the HEAD it leaves
// behind), then the current theme.
func omarchyThemesPlanLines(plan omarchythemes.Plan) []string {
	lines := make([]string, 0, len(plan.Steps)+1)
	for _, s := range plan.Steps {
		line := fmt.Sprintf("omarchy.theme.plan=%s source=%s", s.Theme.Name, s.Theme.Source())
		if !s.Theme.Builtin {
			line += fmt.Sprintf(" url=%s commit=%s", s.Theme.URL, s.Theme.Commit)
		}
		line += " action=" + string(s.Action)
		if s.Action == omarchythemes.ActionReset {
			line += " head=" + s.Head
		}
		lines = append(lines, line)
	}
	cur := fmt.Sprintf("omarchy.themes.current.plan=%s here=%s action=%s", plan.Current.Name, plan.Current.Here, plan.Current.Action)
	if plan.Current.RefreshHere {
		cur += " refresh_here=true"
	}
	return append(lines, cur)
}

// omarchyThemesWriteDetails prints the plan's free text on stderr: every
// step's in a dry run, otherwise only what loses or changes something.
func omarchyThemesWriteDetails(env omarchyEnv, plan omarchythemes.Plan, all bool) {
	for _, s := range plan.Steps {
		if s.Detail != "" && (all || s.Action == omarchythemes.ActionReset) {
			_, _ = fmt.Fprintf(env.stderr, "%s: theme %s: %s\n", progName, s.Theme.Name, s.Detail)
		}
	}
	cs := plan.Current
	if cs.Detail != "" && (all || cs.Action == omarchythemes.CurrentSet || cs.Action == omarchythemes.CurrentRefresh) {
		_, _ = fmt.Fprintf(env.stderr, "%s: current theme: %s\n", progName, cs.Detail)
	}
	if cs.RefreshHere {
		_, _ = fmt.Fprintf(env.stderr, "%s: current theme: %s, in use here, changes; it is refreshed with `omarchy theme refresh` if it stays in use\n", progName, cs.Here)
	}
}

// omarchyThemesApply shows the plan, asks once, then installs and updates the
// listed themes and refreshes or switches the theme in use. One theme's
// failure (or refusal) does not stop the others; any of them makes the exit
// code 1.
func omarchyThemesApply(env omarchyEnv, eng *omarchythemes.Engine) int {
	plan, err := eng.Plan(env.o.force, env.o.dryRun, env.o.setCurrent)
	if err != nil {
		return omarchyFail(env, err)
	}
	doc := omarchyThemesApplyDoc{
		omarchyListHead: omarchyListHeadFor(env), ListPath: eng.ListPath,
		Plan: append([]omarchythemes.Step{}, plan.Steps...), CurrentPlan: plan.Current, Outcomes: []omarchythemes.Outcome{},
	}

	if env.o.dryRun {
		return omarchyThemesDryRun(env, plan, doc)
	}

	if plan.NeedsConfirm() {
		_ = writeLines(env.stderr, omarchyThemesPlanLines(plan))
		omarchyThemesWriteDetails(env, plan, false)
		if code, msg, ok := omarchyThemesConfirm(env); !ok {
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

	outcomes, cur := eng.Apply(plan)
	doc.Outcomes, doc.CurrentOutcome = outcomes, &cur
	var failed []string
	for _, o := range outcomes {
		if o.Error != "" {
			failed = append(failed, o.Name)
		}
	}
	if cur.Error != "" {
		failed = append(failed, "current theme "+cur.Name)
	}
	doc.Failed = len(failed)
	if len(failed) > 0 {
		doc.Error = fmt.Sprintf("%d item(s) failed: %s", len(failed), strings.Join(failed, ", "))
	}
	writeErr := omarchyListEmit(env, doc, omarchyThemesResultLines(doc))
	omarchyThemesWriteNotes(env, outcomes, cur)
	if writeErr != nil {
		// Themes may have changed without the caller being told.
		_ = reportErr(env.stderr, fmt.Errorf("write the results: %w", writeErr))
	}
	switch {
	case len(failed) > 0:
		return reportErr(env.stderr, errors.New(doc.Error))
	case writeErr != nil:
		return 1
	case !omarchyThemesAnythingHappened(outcomes, cur):
		_, _ = fmt.Fprintf(env.stderr, "%s: themes already up to date\n", progName)
	}
	return 0
}

// omarchyThemesDryRun prints the plan to stdout, dry-run=true first, and
// changes nothing. A plan with a refused theme exits 1: a real run would not
// succeed either.
func omarchyThemesDryRun(env omarchyEnv, plan omarchythemes.Plan, doc omarchyThemesApplyDoc) int {
	var refused []string
	for _, s := range plan.Steps {
		if s.Action == omarchythemes.ActionRefuse {
			refused = append(refused, s.Theme.Name)
		}
	}
	if len(refused) > 0 {
		doc.Error = fmt.Sprintf("%d theme(s) cannot be applied: %s", len(refused), strings.Join(refused, ", "))
	}
	lines := append([]string{"dry-run=true"}, omarchyThemesPlanLines(plan)...)
	if err := omarchyListEmit(env, doc, lines); err != nil {
		return reportErr(env.stderr, err)
	}
	omarchyThemesWriteDetails(env, plan, true)
	if len(refused) > 0 {
		return reportErr(env.stderr, errors.New(doc.Error))
	}
	return 0
}

// omarchyThemesConfirm gates a plan that changes themes: --yes proceeds, no
// terminal refuses, and a Ctrl+C at the prompt aborts with 130. It returns
// ok=false with the exit code and, for a code of 1, the message to report.
func omarchyThemesConfirm(env omarchyEnv) (code int, msg string, ok bool) {
	if env.o.yes {
		return 0, "", true
	}
	if !stdoutIsTTY(env.stdout) {
		return 1, "refusing to apply the theme changes without --yes (non-interactive)", false
	}
	// Under --json stdout must stay a document, so the prompt goes to stderr.
	prompt := env.stdout
	if env.o.jsonOut {
		prompt = env.stderr
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	switch confirmPromptCtx(ctx, prompt, omarchyThemesConfirmPrompt, env.stdin) {
	case confirmAborted:
		return reportAbort(env.stderr), "", false
	case confirmNo:
		return 1, "theme changes not confirmed", false
	default:
		return 0, "", true
	}
}

// omarchyThemesAnythingHappened reports whether apply did something or has
// something to say.
func omarchyThemesAnythingHappened(outcomes []omarchythemes.Outcome, cur omarchythemes.CurrentOutcome) bool {
	for _, o := range outcomes {
		if o.Action != omarchythemes.ActionNone || o.Warning != "" || o.Error != "" {
			return true
		}
	}
	return cur.Action != omarchythemes.CurrentNone || cur.Refreshed != "" || cur.Warning != "" || cur.Error != ""
}

// omarchyThemesResultLines is what apply did as key=value lines: one per
// theme, the current theme, and the failure count.
func omarchyThemesResultLines(doc omarchyThemesApplyDoc) []string {
	lines := make([]string, 0, len(doc.Outcomes)+2)
	for _, o := range doc.Outcomes {
		lines = append(lines, fmt.Sprintf("omarchy.theme.result=%s action=%s ok=%t", o.Name, o.Action, o.Error == ""))
	}
	if c := doc.CurrentOutcome; c != nil {
		line := fmt.Sprintf("omarchy.themes.current.result=%s action=%s ok=%t", c.Name, c.Action, c.Error == "")
		if c.Refreshed != "" {
			line += " refreshed=" + c.Refreshed
		}
		lines = append(lines, line)
	}
	return append(lines, "omarchy.themes.failed="+strconv.Itoa(doc.Failed))
}

// omarchyThemesWriteNotes prints every warning and error, whole, on stderr.
func omarchyThemesWriteNotes(env omarchyEnv, outcomes []omarchythemes.Outcome, cur omarchythemes.CurrentOutcome) {
	for _, o := range outcomes {
		if o.Warning != "" {
			_, _ = fmt.Fprintf(env.stderr, "%s: warning: theme %s: %s\n", progName, o.Name, o.Warning)
		}
		if o.Error != "" {
			_, _ = fmt.Fprintf(env.stderr, "%s: theme %s: %s\n", progName, o.Name, o.Error)
		}
	}
	if cur.Warning != "" {
		_, _ = fmt.Fprintf(env.stderr, "%s: warning: current theme: %s\n", progName, cur.Warning)
	}
	if cur.Error != "" {
		_, _ = fmt.Fprintf(env.stderr, "%s: current theme: %s\n", progName, cur.Error)
	}
}
