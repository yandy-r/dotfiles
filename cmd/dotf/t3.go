package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/t3config"
)

// t3Verbs is the closed set of `dotf t3` verbs, shared by the dispatch, the
// usage errors and the generated completions.
var t3Verbs = []string{"export", "apply", "diff", "status"}

const t3ConfirmPrompt = "apply T3 Code settings? [y/N] "

// errT3AppRunning is apply's refusal while the desktop app may be running.
var errT3AppRunning = errors.New("the T3 Code desktop app is running (or the process list is unreadable) and would " +
	"overwrite the applied client settings; quit it, or pass --force")

// t3Opts holds the parsed flags for `dotf t3`.
type t3Opts struct {
	baseDir  string
	dryRun   bool
	backup   bool
	noBackup bool
	force    bool
	yes      bool
	jsonOut  bool
}

// setT3Flags registers t3's flags; shared with help and completion.
func setT3Flags(fs *flag.FlagSet) *t3Opts {
	o := &t3Opts{}
	fs.StringVar(&o.baseDir, "base-dir", "", "T3 Code home path (default $T3CODE_HOME, else ~/.t3)")
	fs.BoolVar(&o.dryRun, "dry-run", false, "print the plan without writing")
	fs.BoolVar(&o.backup, "backup", false, "back up every live file apply modifies (the default)")
	fs.BoolVar(&o.noBackup, "no-backup", false, "apply without backing up the live files first")
	fs.BoolVar(&o.force, "force", false, "apply even while the T3 Code desktop app is running")
	fs.BoolVar(&o.yes, "yes", false, "apply without an interactive confirmation prompt")
	fs.BoolVar(&o.jsonOut, "json", false, jsonFlagUsage)
	return o
}

// runT3 syncs T3 Code's portable settings. Exit codes: 0 converged, 1 failure
// (or drift, for diff), 2 usage, 130 on Ctrl+C at the apply confirmation.
func runT3(args []string, stdout, stderr io.Writer, stdin io.Reader, r exec.Runner) int {
	fs := flag.NewFlagSet("t3", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o := setT3Flags(fs)

	// Pull the verb out order-independently, as runPlasma does.
	var verbs []string
	for rest := args; ; {
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		verbs = append(verbs, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if len(verbs) != 1 || !slices.Contains(t3Verbs, verbs[0]) {
		_, _ = fmt.Fprintf(stderr, "%s: t3 takes exactly one verb: %s\n", progName, strings.Join(t3Verbs, ", "))
		return 2
	}
	if o.backup && o.noBackup {
		_, _ = fmt.Fprintf(stderr, "%s: t3: --backup cannot be combined with --no-backup\n", progName)
		return 2
	}
	if verbs[0] != "apply" && (o.force || o.noBackup) {
		_, _ = fmt.Fprintf(stderr, "%s: --force and --no-backup apply only to \"dotf t3 apply\"\n", progName)
		return 2
	}

	t := &t3Run{stdout: stdout, stderr: stderr, stdin: stdin, o: o, rep: t3Report{Command: "t3", Verb: verbs[0], DryRun: o.dryRun, Files: []t3FileReport{}}}
	if err := t.open(r); err != nil {
		return t.fail(err)
	}
	switch verbs[0] {
	case "export":
		return t.export()
	case "apply":
		return t.apply()
	case "diff":
		return t.diff()
	default:
		return t.status()
	}
}

// t3Run is one invocation's context.
type t3Run struct {
	stdout, stderr io.Writer
	stdin          io.Reader
	o              *t3Opts
	eng            *t3config.Engine
	states         []*t3config.FileState
	rep            t3Report
}

// open resolves the paths and reads both sides of every managed file.
func (t *t3Run) open(r exec.Runner) error {
	repoRoot := resolveRepoRoot()
	if repoRoot == "" {
		return errors.New("could not locate the dotfiles repo root (set DOTFILES_ROOT)")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home dir: %w", err)
	}
	base, err := t3config.ResolveBase(t.o.baseDir, os.Getenv, home)
	if err != nil {
		return err
	}
	t.eng = t3config.NewEngine(repoRoot, home, base, r)
	if !t.eng.Installed() {
		return fmt.Errorf("t3: %s does not exist; start T3 Code once, or set --base-dir", t.eng.UserData())
	}
	if t.states, err = t.eng.InspectAll(); err != nil {
		return err
	}
	t.rep.App = t.eng.App()
	t.rep.Version, t.rep.ExportedVersion = t.eng.Version(), t.eng.RepoVersion()
	for _, st := range t.states {
		t.rep.addFile(st)
	}
	t.rep.Exported = t.eng.Exported()
	return nil
}

func (t *t3Run) fail(err error) int {
	t.rep.Error = err.Error()
	if t.o.jsonOut {
		_ = writeJSON(t.stdout, t.rep)
	}
	return reportErr(t.stderr, err)
}

// emit writes the run's stdout: the JSON document, or the header and lines.
func (t *t3Run) emit(lines []string) error {
	if t.o.jsonOut {
		return writeJSON(t.stdout, t.rep)
	}
	return writeLines(t.stdout, append(t3HeaderLines(&t.rep), lines...))
}

func (t *t3Run) warnVersion() {
	if t3config.VersionMismatch(t.rep.Version, t.rep.ExportedVersion) {
		_, _ = fmt.Fprintf(t.stderr, "%s: t3: installed version %s differs from the exported %s; settings formats may have changed\n",
			progName, t.rep.Version, t.rep.ExportedVersion)
	}
}

func (t *t3Run) export() int {
	acts, err := t.eng.Export(t.states, t.o.dryRun)
	t.rep.setActions(acts)
	if err != nil {
		// What did land is named, so the caller knows the worktree changed.
		if !t.o.jsonOut {
			_ = writeLines(t.stdout, t3ActionLines(acts))
		}
		return t.fail(err)
	}
	for _, st := range t.states {
		if len(st.Rejected) > 0 {
			_, _ = fmt.Fprintf(t.stderr, "%s: t3: %s: not exported, looks machine-local or secret, or is incomplete: %s\n",
				progName, st.Spec.Path, strings.Join(st.Rejected, ", "))
		}
	}
	if err := t.emit(append(t3ActionLines(acts), t3KeyLines(t.states, false)...)); err != nil {
		return reportErr(t.stderr, err)
	}
	return 0
}

func (t *t3Run) apply() int {
	if !t.eng.Exported() {
		return t.fail(errors.New("t3: t3/files/ does not exist; run `dotf t3 export` first"))
	}
	t.warnVersion()
	if t.o.dryRun {
		acts := t3config.PlanApply(t.states)
		t.rep.setActions(acts)
		if err := t.emit(t3ActionLines(acts)); err != nil {
			return reportErr(t.stderr, err)
		}
		return 0
	}
	if t.blocked() {
		return t.fail(errT3AppRunning)
	}
	authorized := t.o.yes || t.drifted()
	if code, ok := t.confirm(); !ok {
		return code
	}
	// Both asked again: the app may have started, and T3 may have created or
	// saved a file, while the prompt was open.
	var err error
	if t.states, err = t.eng.InspectAll(); err != nil {
		return t.fail(err)
	}
	t.rep.Files = []t3FileReport{}
	for _, st := range t.states {
		t.rep.addFile(st)
	}
	if t.rep.App = t.eng.App(); t.blocked() {
		return t.fail(errT3AppRunning)
	}

	if t.drifted() && !authorized {
		return t.fail(errors.New("t3: the settings changed while apply was starting; run it again"))
	}

	res, applyErr := t.eng.Apply(t.states, !t.o.noBackup)
	t.rep.setActions(res.Actions)
	t.rep.BackupDir = res.BackupDir
	if applyErr != nil {
		t.rep.Error = applyErr.Error()
	}
	lines := t3ActionLines(res.Actions)
	if res.BackupDir != "" {
		lines = append(lines, "t3.backup-dir="+res.BackupDir)
	}
	if err := t.emit(lines); err != nil {
		return reportErr(t.stderr, err)
	}
	if applyErr != nil {
		return reportErr(t.stderr, applyErr)
	}
	return 0
}

func (t *t3Run) drifted() bool {
	return slices.ContainsFunc(t.states, (*t3config.FileState).Drifted)
}

// blocked reports whether the desktop app stands in the way of a write. An
// apply with nothing to write never conflicts with it.
func (t *t3Run) blocked() bool {
	return t.drifted() && !t.o.force && t.rep.App != t3config.AppStopped
}

// confirm gates the writing apply, unless nothing would be written.
func (t *t3Run) confirm() (int, bool) {
	if t.o.yes || !t.drifted() {
		return 0, true
	}
	// Under --json the prompt would corrupt the document.
	if t.o.jsonOut || !stdoutIsTTY(t.stdout) {
		return t.fail(errors.New("refusing to run t3 apply without --yes (non-interactive)")), false
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	switch confirmPromptCtx(ctx, t.stdout, t3ConfirmPrompt, t.stdin) {
	case confirmYes:
		return 0, true
	case confirmAborted:
		return reportAbort(t.stderr), false
	default:
		_, _ = fmt.Fprintf(t.stderr, "%s: t3 not confirmed\n", progName)
		return 1, false
	}
}

func (t *t3Run) diff() int {
	t.warnVersion()
	if err := t.emit(t3DiffLines(t.states)); err != nil {
		return reportErr(t.stderr, err)
	}
	if t.drifted() {
		return 1
	}
	return 0
}

func (t *t3Run) status() int {
	t.warnVersion()
	if err := t.emit(t3StatusLines(t.states)); err != nil {
		return reportErr(t.stderr, err)
	}
	return 0
}
