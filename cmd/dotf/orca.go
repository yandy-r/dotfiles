package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/orca"
	"github.com/yandy-r/dotfiles/internal/symlink"
)

// orcaVerbs is the closed, ordered verb set of `dotf orca`: the dispatch
// switch, the usage errors and the generated completions all read it.
var orcaVerbs = []string{"export", "apply", "diff", "status"}

// orcaConfirmPrompt gates `dotf orca apply` on a terminal (stdout, like the
// plasma and sysconfig prompts).
const orcaConfirmPrompt = "apply Orca settings? [y/N] "

type orcaOpts struct {
	profile  string
	dryRun   bool
	noBackup bool
	yes      bool
	jsonOut  bool
}

// setOrcaFlags registers the flag surface, shared by runOrca, help and the
// completion generator.
func setOrcaFlags(fs *flag.FlagSet) *orcaOpts {
	o := &orcaOpts{}
	fs.StringVar(&o.profile, "profile", "", "Orca profile id (default: the active profile)")
	fs.BoolVar(&o.dryRun, "dry-run", false, "print the plan without writing (export, apply)")
	fs.BoolVar(&o.noBackup, "no-backup", false, "skip the dotf backup set apply takes before writing")
	fs.BoolVar(&o.yes, "yes", false, "apply without an interactive confirmation prompt")
	fs.BoolVar(&o.jsonOut, "json", false, jsonFlagUsage)
	return o
}

// runOrca syncs Orca IDE preferences through the repo. export captures the
// governed subset of the profile's settings and ui documents (plus
// ~/.orca/keybindings.json) into orca/; apply merges them back per key while
// Orca is quit; diff and status are read-only and safe while Orca runs.
//
// Exit codes: 0 converged, 1 failure (or drift, for diff), 2 usage, 130 on a
// Ctrl+C at the apply confirmation.
func runOrca(args []string, stdout, stderr io.Writer, stdin io.Reader, r exec.Runner) int {
	fs := flag.NewFlagSet("orca", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o := setOrcaFlags(fs)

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
	verb, ok := orcaResolveVerb("orca", orcaVerbs, positionals, stderr)
	if !ok {
		return 2
	}
	if verb != "apply" && (o.yes || o.noBackup) {
		_, _ = fmt.Fprintf(stderr, "%s: --yes and --no-backup apply only to \"dotf orca apply\"\n", progName)
		return 2
	}
	if verb == "apply" && o.jsonOut && !o.dryRun && !o.yes {
		_, _ = fmt.Fprintf(stderr, "%s: orca apply --json needs --yes (or --dry-run): the prompt would corrupt the JSON\n", progName)
		return 2
	}
	if (verb == "diff" || verb == "status") && o.dryRun {
		_, _ = fmt.Fprintf(stderr, "%s: --dry-run applies only to export and apply (%s never writes)\n", progName, verb)
		return 2
	}

	eng, err := newOrcaEngine(o.profile, r)
	if err != nil {
		return orcaFail(stdout, stderr, o, verb, err)
	}
	run := &orcaRun{stdout: stdout, stderr: stderr, stdin: stdin, eng: eng, o: o, verb: verb}
	switch verb {
	case "export":
		return run.export()
	case "apply":
		return run.apply()
	case "diff":
		return run.diff()
	default:
		return run.status()
	}
}

// newOrcaEngine resolves the repo, the data dir and the profile, and wires the
// host's in-use detectors. ORCA_USER_DATA_PATH overrides the data dir the way
// Orca itself honors it (the headless server's systemd unit sets it).
func newOrcaEngine(profile string, r exec.Runner) (*orca.Engine, error) {
	repoRoot := resolveRepoRoot()
	if repoRoot == "" {
		return nil, errors.New("could not locate the dotfiles repo root (set DOTFILES_ROOT)")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve home dir: %w", err)
	}
	dataDir := orca.DataDir(runtime.GOOS, home, xdgConfigHome(home))
	if v := os.Getenv("ORCA_USER_DATA_PATH"); filepath.IsAbs(v) {
		dataDir = v
	}
	paths, err := orca.ResolvePaths(home, dataDir, repoRoot, profile)
	if err != nil {
		return nil, err
	}
	var inUse orca.InUseFunc
	if runtime.GOOS == "linux" {
		inUse = orca.AnyInUse(orca.LockInUse(dataDir, "/proc"), orca.ProcInUse("/proc"))
	} else {
		inUse = orca.AnyInUse(orca.LockInUse(dataDir, ""), orca.LsofInUse(r.LookPath, r.Output))
	}
	return &orca.Engine{
		Paths:   paths,
		Domains: orca.DefaultDomains(),
		InUse:   inUse,
		Backup:  symlink.BackupFiles,
		Now:     time.Now,
	}, nil
}

type orcaRun struct {
	stdout, stderr io.Writer
	stdin          io.Reader
	eng            *orca.Engine
	o              *orcaOpts
	verb           string
}

// orcaReport is the --json document of every verb.
type orcaReport struct {
	Command     string            `json:"command"`
	Verb        string            `json:"verb"`
	DryRun      bool              `json:"dry_run"`
	Profile     string            `json:"profile,omitempty"`
	Fresh       bool              `json:"fresh,omitempty"`
	Running     []string          `json:"running,omitempty"`
	Domains     []orcaDomainJSON  `json:"domains,omitempty"`
	Keybindings string            `json:"keybindings,omitempty"`
	Seed        string            `json:"seed,omitempty"`
	BackupDir   string            `json:"backup_dir,omitempty"`
	Skipped     map[string]string `json:"skipped,omitempty"`
	Withheld    []string          `json:"withheld,omitempty"`
	Review      []string          `json:"review,omitempty"`
	Drifted     bool              `json:"drifted"`
	Error       string            `json:"error,omitempty"`
}

type orcaDomainJSON struct {
	Domain    string   `json:"domain"`
	Exported  bool     `json:"exported"`
	Changed   []string `json:"changed,omitempty"`
	RepoOnly  []string `json:"repo_only,omitempty"`
	LiveOnly  []string `json:"live_only,omitempty"`
	Unmanaged []string `json:"unmanaged,omitempty"`
	Rejected  []string `json:"rejected,omitempty"`
	Keys      *int     `json:"keys,omitempty"`
	Written   *bool    `json:"written,omitempty"`
}

func (p *orcaRun) doc() *orcaReport {
	return &orcaReport{Command: "orca", Verb: p.verb, DryRun: p.o.dryRun, Profile: p.eng.Paths.ProfileID}
}

func (p *orcaRun) header() []string {
	var lines []string
	if p.o.dryRun {
		lines = append(lines, "dry-run=true")
	}
	return append(lines, "orca.verb="+p.verb, "orca.profile="+p.eng.Paths.ProfileID)
}

// emit writes --json or the key=value lines.
func (p *orcaRun) emit(lines []string, doc *orcaReport) {
	if p.o.jsonOut {
		_ = writeJSON(p.stdout, doc)
		return
	}
	for _, l := range lines {
		_, _ = fmt.Fprintln(p.stdout, l)
	}
}

func orcaFail(stdout, stderr io.Writer, o *orcaOpts, verb string, err error) int {
	if o.jsonOut {
		_ = writeJSON(stdout, &orcaReport{Command: "orca", Verb: verb, DryRun: o.dryRun, Error: err.Error()})
	}
	return reportErr(stderr, err)
}

func (p *orcaRun) fail(err error) int { return orcaFail(p.stdout, p.stderr, p.o, p.verb, err) }

func orcaDiffJSON(d orca.DomainDiff) orcaDomainJSON {
	return orcaDomainJSON{
		Domain: d.Domain, Exported: d.Exported, Changed: d.Changed, RepoOnly: d.RepoOnly,
		LiveOnly: d.LiveOnly, Unmanaged: d.Unmanaged, Rejected: d.Rejected,
	}
}

func (p *orcaRun) diff() int {
	rep, err := p.eng.Diff()
	if err != nil {
		return p.fail(err)
	}
	lines := p.header()
	doc := p.doc()
	doc.Fresh, doc.Drifted, doc.Keybindings = rep.Fresh, rep.Drifted(), string(rep.Keybindings)
	if rep.Fresh {
		lines = append(lines, "orca.db=absent")
	}
	for _, d := range rep.Domains {
		doc.Domains = append(doc.Domains, orcaDiffJSON(d))
		if !d.Exported {
			lines = append(lines, "orca."+d.Domain+"=not-exported")
		}
		for _, set := range []struct {
			kind string
			keys []string
		}{
			{"changed", d.Changed}, {"repo-only", d.RepoOnly}, {"live-only", d.LiveOnly},
			{"rejected", d.Rejected}, {"unmanaged", d.Unmanaged},
		} {
			for _, k := range set.keys {
				lines = append(lines, fmt.Sprintf("orca.%s.%s=%s", d.Domain, set.kind, k))
			}
		}
	}
	lines = append(lines, "orca.keybindings="+string(rep.Keybindings))
	p.emit(lines, doc)
	if rep.Drifted() {
		return 1
	}
	return 0
}

func (p *orcaRun) status() int {
	rep, err := p.eng.Diff()
	if err != nil {
		return p.fail(err)
	}
	holders, holdErr := p.eng.InUse(p.eng.Paths.DB)
	doc := p.doc()
	doc.Fresh, doc.Drifted, doc.Keybindings = rep.Fresh, rep.Drifted(), string(rep.Keybindings)
	db := "present"
	if rep.Fresh {
		db = "absent"
	}
	running := "false"
	switch {
	case holdErr != nil:
		running = "unknown"
		_, _ = fmt.Fprintf(p.stderr, "%s: %v\n", progName, holdErr)
	case len(holders) > 0:
		running = "true"
		for _, h := range holders {
			doc.Running = append(doc.Running, h.String())
		}
	}
	lines := append(p.header(), "orca.db="+db, "orca.running="+running)
	for _, h := range doc.Running {
		lines = append(lines, "orca.running.by="+h)
	}
	for _, d := range rep.Domains {
		j := orcaDiffJSON(d)
		doc.Domains = append(doc.Domains, j)
		state := "in-sync"
		switch {
		case !d.Exported:
			state = "not-exported"
		case d.Drifted():
			state = "drift"
		}
		lines = append(lines,
			fmt.Sprintf("orca.%s=%s", d.Domain, state),
			fmt.Sprintf("orca.%s.drift=%d", d.Domain, len(d.Changed)+len(d.RepoOnly)),
			fmt.Sprintf("orca.%s.unexported=%d", d.Domain, len(d.LiveOnly)),
			fmt.Sprintf("orca.%s.unmanaged=%d", d.Domain, len(d.Unmanaged)))
	}
	lines = append(lines, "orca.keybindings="+string(rep.Keybindings))
	p.emit(lines, doc)
	return 0
}

func (p *orcaRun) export() int {
	rep, err := p.eng.Export(p.o.dryRun)
	if err != nil {
		return p.fail(err)
	}
	lines := p.header()
	doc := p.doc()
	for _, r := range rep.Domains {
		keys, written := r.Keys, r.Changed && !p.o.dryRun
		doc.Domains = append(doc.Domains, orcaDomainJSON{Domain: r.Domain, Exported: r.Skipped == "", Keys: &keys, Written: &written})
		switch {
		case r.Skipped != "":
			lines = append(lines, fmt.Sprintf("orca.export.%s=skipped (%s)", r.Domain, r.Skipped))
		case r.Changed:
			lines = append(lines, fmt.Sprintf("orca.export.%s=%s keys=%d", r.Domain, orcaPlannedOr(p.o.dryRun, "written"), r.Keys))
		default:
			lines = append(lines, fmt.Sprintf("orca.export.%s=unchanged keys=%d", r.Domain, r.Keys))
		}
		for _, w := range r.Withheld {
			doc.Withheld = append(doc.Withheld, r.Domain+"."+w.Path+": "+w.Reason)
			lines = append(lines, fmt.Sprintf("orca.export.%s.withheld=%s", r.Domain, w.Path))
			_, _ = fmt.Fprintf(p.stderr, "%s: orca: withheld %s.%s from export: %s\n", progName, r.Domain, w.Path, w.Reason)
		}
	}
	kb := "unchanged"
	if rep.Keybindings {
		kb = orcaPlannedOr(p.o.dryRun, "written")
	}
	doc.Keybindings = kb
	lines = append(lines, "orca.export.keybindings="+kb)
	p.emit(lines, doc)
	return 0
}

func orcaPlannedOr(dryRun bool, done string) string {
	if dryRun {
		return "planned"
	}
	return done
}

func (p *orcaRun) apply() int {
	plan, err := p.eng.PlanApply()
	if err != nil {
		return p.fail(err)
	}
	lines := p.header()
	doc := p.doc()
	doc.Skipped = plan.Skipped
	doc.Drifted = !plan.Empty()
	for _, name := range p.eng.SortedDomains(plan.Changed) {
		keys := plan.Changed[name]
		doc.Domains = append(doc.Domains, orcaDomainJSON{Domain: name, Exported: true, Changed: keys})
		lines = append(lines, fmt.Sprintf("orca.apply.%s=%s", name, strings.Join(keys, ",")))
	}
	for _, name := range orcaSortedKeys(plan.Skipped) {
		lines = append(lines, fmt.Sprintf("orca.apply.%s=skipped (%s)", name, plan.Skipped[name]))
	}
	if plan.Seed != nil {
		doc.Seed = plan.Seed.File
		for _, name := range orcaSortedKeys(plan.Seed.Keys) {
			lines = append(lines, fmt.Sprintf("orca.apply.%s=seed keys=%d", name, plan.Seed.Keys[name]))
		}
		lines = append(lines, "orca.apply.seed="+plan.Seed.File)
	}
	if plan.Keybindings {
		doc.Keybindings = "copy"
		lines = append(lines, "orca.apply.keybindings=copy")
	}
	for _, k := range plan.Review {
		doc.Review = append(doc.Review, k)
		lines = append(lines, "orca.apply.review="+k)
		_, _ = fmt.Fprintf(p.stderr, "%s: orca: apply changes %s, which relaxes a safety prompt or trust setting; review it\n", progName, k)
	}
	if p.o.dryRun && (plan.Seed != nil || len(plan.Updates) > 0) {
		if holders, err := p.eng.InUse(p.eng.Paths.DB); err == nil && len(holders) > 0 {
			lines = append(lines, "orca.running=true")
			for _, h := range holders {
				doc.Running = append(doc.Running, h.String())
				lines = append(lines, "orca.running.by="+h.String())
			}
		}
	}
	if plan.Empty() {
		state := "in-sync"
		if len(plan.Changed) == 0 && len(plan.Skipped) == len(p.eng.Domains) && !plan.Keybindings {
			state = "nothing-exported"
			for _, why := range plan.Skipped {
				if why != "not exported" {
					state = "in-sync"
				}
			}
		}
		lines = append(lines, "orca.apply="+state)
		if state == "nothing-exported" {
			_, _ = fmt.Fprintf(p.stderr, "%s: orca: nothing to apply; run `dotf orca export` on the source machine first\n", progName)
		}
		p.emit(lines, doc)
		return 0
	}
	if p.o.dryRun {
		p.emit(lines, doc)
		return 0
	}
	if code, ok := p.confirm(); !ok {
		return code
	}
	res, err := p.eng.Apply(plan, !p.o.noBackup)
	if res.BackupDir != "" {
		doc.BackupDir = res.BackupDir
		lines = append(lines, "orca.backup="+res.BackupDir)
	}
	if err != nil {
		doc.Error = err.Error()
		p.emit(lines, doc)
		return reportErr(p.stderr, err)
	}
	lines = append(lines, "orca.apply=done")
	p.emit(lines, doc)
	return 0
}

func (p *orcaRun) confirm() (int, bool) {
	if p.o.yes {
		return 0, true
	}
	if !stdoutIsTTY(p.stdout) {
		_, _ = fmt.Fprintf(p.stderr, "%s: refusing to run orca apply without --yes (non-interactive)\n", progName)
		return 1, false
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	decision := confirmPromptCtx(ctx, p.stdout, orcaConfirmPrompt, p.stdin)
	stop()
	switch decision {
	case confirmAborted:
		return reportAbort(p.stderr), false
	case confirmNo:
		_, _ = fmt.Fprintf(p.stderr, "%s: orca apply not confirmed\n", progName)
		return 1, false
	default:
		return 0, true
	}
}

func orcaSortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

// orcaResolveVerb extracts the single verb positional of a verb-dispatched command.
func orcaResolveVerb(cmd string, verbs, positionals []string, stderr io.Writer) (string, bool) {
	available := strings.Join(verbs, ", ")
	switch len(positionals) {
	case 0:
		_, _ = fmt.Fprintf(stderr, "%s: %s requires a verb; available: %s\n", progName, cmd, available)
		return "", false
	case 1:
	default:
		_, _ = fmt.Fprintf(stderr, "%s: %s takes exactly one verb, got %d\n", progName, cmd, len(positionals))
		return "", false
	}
	for _, v := range verbs {
		if positionals[0] == v {
			return v, true
		}
	}
	_, _ = fmt.Fprintf(stderr, "%s: unknown verb %q; available: %s\n", progName, positionals[0], available)
	return "", false
}
