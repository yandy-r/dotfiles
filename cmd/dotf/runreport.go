package main

import (
	"errors"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/yandy-r/dotfiles/internal/backend"
	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/failure"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/plasma"
	"github.com/yandy-r/dotfiles/internal/platform"
	"github.com/yandy-r/dotfiles/internal/symlink"
	"github.com/yandy-r/dotfiles/internal/sysconfig"
	"github.com/yandy-r/dotfiles/internal/t3config"
)

// runReport is the `--json` envelope shared by apply, install, link, sysconfig,
// setup and platform. See docs/reference/json-output.md.
type runReport struct {
	Command string `json:"command"`
	// OK is true exactly when the command exits 0.
	OK     bool `json:"ok"`
	DryRun bool `json:"dry_run,omitempty"`
	// Intents is the intent set an apply --dry-run resolved.
	Intents []string `json:"intents,omitempty"`
	// Phases lists what the run did (or would do) in order. A phase the run
	// never reached is absent.
	Phases []*phaseReport `json:"phases"`
	// Failures holds every failure; a step is "<phase>" or "<phase>:<item>",
	// or the command name when the run stopped outside a phase.
	Failures *failure.Collector `json:"failures"`
	// Platform is populated by `dotf platform` only.
	Platform *platformReport `json:"platform,omitempty"`

	jsonOut bool
}

// phaseReport is one phase of a run.
type phaseReport struct {
	Name string `json:"name"`
	// OK is false when Failures holds a step of this phase.
	OK bool `json:"ok"`
	// Skipped marks a requested phase that had nothing to act on here (e.g.
	// --plasma off Linux); the reason is on stderr.
	Skipped bool `json:"skipped,omitempty"`
	// BackupDir holds the copies of the real files this phase replaced.
	BackupDir string      `json:"backup_dir,omitempty"`
	Items     []phaseItem `json:"items"`
}

// phaseItem is one row of a phase. The field set is a superset across phases,
// as in doctorItem: each phase fills only what it can report.
type phaseItem struct {
	// Name is the package, sysconfig domain, link dest, managed file or setup
	// step target. It can repeat: a domain may take several steps, and a
	// replaced link dest is also backed up and removed.
	Name string `json:"name"`
	// Kind is the setup step kind.
	Kind string `json:"kind,omitempty"`
	// Backend is the package's install mechanism.
	Backend string `json:"backend,omitempty"`
	// Action is the operation, "none" when a dry run plans nothing for the item.
	Action string `json:"action,omitempty"`
	// Status is the outcome, or why Action is "none".
	Status string `json:"status,omitempty"`
	// Want is the requested sysconfig value (dry run).
	Want string `json:"want,omitempty"`
	// Command is the argv of a sysconfig command step.
	Command []string `json:"command,omitempty"`
	// File is the system file a sysconfig file step installs.
	File string `json:"file,omitempty"`
	// Src is the repo-relative symlink source.
	Src    string `json:"src,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Keys are the KConfig keys a plasma merge writes.
	Keys []plasmaKeyReport `json:"keys,omitempty"`
	// Changes are the names of the settings keys a t3 merge writes.
	Changes []string `json:"changes,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// platformReport is every field platform.Detect fills. All fields are always
// present; an undetected one is empty.
type platformReport struct {
	OS             platform.OS        `json:"os"`
	Arch           platform.Arch      `json:"arch"`
	Pkg            platform.PkgMgr    `json:"pkg"`
	Container      platform.Container `json:"container"`
	Distro         string             `json:"distro"`
	Codename       string             `json:"codename"`
	VersionID      string             `json:"version_id"`
	UbuntuCodename string             `json:"ubuntu_codename"`
	BaseDistro     string             `json:"base_distro"`
	BaseCodename   string             `json:"base_codename"`
	Desktop        bool               `json:"desktop"`
	Omarchy        bool               `json:"omarchy"`
}

// withRunReport runs body and, with jsonOut, replaces its stdout with one
// runReport document, written on every path out of body. Without jsonOut body
// gets the real streams and the report is dropped.
//
// With jsonOut, body's stdout is not a terminal, so the guided wizard and the
// confirmation prompts take their non-interactive path, and the output of child
// commands goes to stderr so that stdout carries the document alone.
func withRunReport(command string, jsonOut, dryRun bool, stdout, stderr io.Writer, body func(stdout, stderr io.Writer, rep *runReport) int) int {
	rep := &runReport{
		Command:  command,
		DryRun:   dryRun,
		Phases:   []*phaseReport{},
		Failures: &failure.Collector{},
		jsonOut:  jsonOut,
	}
	if !jsonOut {
		return body(stdout, stderr, rep)
	}

	defer exec.RedirectStdout(os.Stderr)()
	diag := &diagWriter{w: stderr}
	code := body(io.Discard, diag, rep)

	// A run that stopped outside a phase only told stderr why. An abort is
	// reported even when a step had already failed.
	if code != 0 && (!rep.Failures.Failed() || code == abortExitCode) {
		rep.Failures.Record(command, errors.New(diag.message()))
	}
	rep.OK = code == 0
	for _, p := range rep.Phases {
		p.OK = !rep.Failures.FailedPhase(p.Name)
	}
	if err := writeJSON(stdout, rep); err != nil {
		return max(code, reportErr(stderr, err))
	}
	return code
}

// diagWriter forwards to w and remembers the last diagnostic, which is the
// reason for the exit when a command stops early.
type diagWriter struct {
	w    io.Writer
	last string
}

func (d *diagWriter) Write(p []byte) (int, error) {
	if s := strings.TrimSpace(string(p)); s != "" {
		d.last = s
	}
	return d.w.Write(p)
}

func (d *diagWriter) message() string {
	if d.last == "" {
		return "failed without a diagnostic"
	}
	return strings.TrimPrefix(d.last, progName+": ")
}

// addPhase appends a phase and returns it for further detail.
func (r *runReport) addPhase(name string, items []phaseItem) *phaseReport {
	if items == nil {
		items = []phaseItem{}
	}
	p := &phaseReport{Name: name, Items: items}
	r.Phases = append(r.Phases, p)
	return p
}

// packagePlanItems are the rows of a dry-run packages phase: the packages the
// run would act on, then the ones it would skip.
func packagePlanItems(engine *backend.Engine, action backend.Action, pkgs []manifest.Package, notApplicable []string) []phaseItem {
	items := make([]phaseItem, 0, len(pkgs)+len(notApplicable))
	for _, pkg := range pkgs {
		item := phaseItem{Name: pkg.Name, Backend: string(pkg.Backend), Action: action.String()}
		if action != backend.ActionRemove {
			if src, ok := engine.SystemProvider(pkg); ok {
				item.Action, item.Status, item.Reason = "none", "system-provided", "provided by "+src
			}
		}
		items = append(items, item)
	}
	for _, name := range notApplicable {
		items = append(items, phaseItem{Name: name, Action: "none", Status: "not-applicable"})
	}
	return items
}

// packageResultItems are the rows of an executed packages phase. A result that
// carries an error without having failed (foreign, unsupported, ...) reports it
// as the reason.
func packageResultItems(action backend.Action, results []installResult) []phaseItem {
	items := make([]phaseItem, 0, len(results))
	for _, res := range results {
		item := phaseItem{
			Name: res.name, Backend: string(res.backend), Action: "none",
			Status: res.status, Reason: res.reason,
		}
		switch res.status {
		case "failed", "ok", "updated", "removed", "adopted":
			item.Action = action.String()
		}
		if res.err != nil {
			if res.status == "failed" {
				item.Error = res.err.Error()
			} else {
				item.Reason = res.err.Error()
			}
		}
		items = append(items, item)
	}
	return items
}

// linkItems are the rows of a symlinks phase, planned or applied.
func linkItems(actions []symlink.Action) []phaseItem {
	items := make([]phaseItem, 0, len(actions))
	for _, a := range actions {
		items = append(items, phaseItem{Name: a.Spec.Dest, Action: actionBucket(a), Src: a.Spec.Src, Reason: a.Reason})
	}
	return items
}

// addLinkPhase reports an apply of the link table; report is nil when planning
// failed.
func (r *runReport) addLinkPhase(report *symlink.Report) {
	if report == nil {
		r.addPhase("symlinks", nil)
		return
	}
	r.addPhase("symlinks", linkItems(report.Applied)).BackupDir = report.BackupDir
}

// staleItems are the rows of a prune phase.
func staleItems(links []symlink.StaleLink) []phaseItem {
	items := make([]phaseItem, 0, len(links))
	for _, l := range links {
		items = append(items, phaseItem{Name: l.Dest, Action: "remove", Reason: l.Reason})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

// brokenItems are the rows of link's validate phase.
func brokenItems(dests []string) []phaseItem {
	items := make([]phaseItem, 0, len(dests))
	for _, dest := range dests {
		items = append(items, phaseItem{Name: dest, Status: "broken"})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

// sysconfigStepItem is the row of one sysconfig step.
func sysconfigStepItem(s sysconfig.Step) phaseItem {
	item := phaseItem{Name: s.Domain, Command: s.Argv}
	if s.File != nil {
		item.File = s.File.Dest
	}
	return item
}

// sysconfigPlanItems are the rows of a dry-run sysconfig phase: the planned
// steps, then the domains with nothing to do (converged or not managed; only a
// managed one has a Want).
func sysconfigPlanItems(cfg sysconfig.Config, steps []sysconfig.Step, skipped []string) []phaseItem {
	want := map[string]string{
		"hostname":   cfg.Hostname,
		"timezone":   cfg.Timezone,
		"locale":     cfg.Locale,
		"shell":      cfg.Shell,
		"firewall":   string(cfg.Firewall),
		"ssh-server": string(cfg.SSHServer),
	}
	items := make([]phaseItem, 0, len(steps)+len(skipped))
	for _, s := range steps {
		item := sysconfigStepItem(s)
		item.Action, item.Want = "apply", want[s.Domain]
		items = append(items, item)
	}
	for _, domain := range sortedCopy(skipped) {
		items = append(items, phaseItem{Name: domain, Action: "none", Status: "skipped", Want: want[domain]})
	}
	return items
}

// sysconfigResultItems are the rows of an executed sysconfig phase.
func sysconfigResultItems(res sysconfig.Result) []phaseItem {
	items := make([]phaseItem, 0, len(res.Applied)+len(res.Skipped))
	for _, sr := range res.Applied {
		item := sysconfigStepItem(sr.Step)
		item.Action, item.Status = "apply", "ok"
		if sr.Err != nil {
			item.Status, item.Error = "failed", sr.Err.Error()
		}
		items = append(items, item)
	}
	for _, domain := range sortedCopy(res.Skipped) {
		items = append(items, phaseItem{Name: domain, Action: "none", Status: "skipped"})
	}
	return items
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// plasmaItems are the rows of apply's plasma phase, with the same key detail as
// `dotf plasma apply --json`.
func plasmaItems(actions []plasma.FileAction) []phaseItem {
	items := make([]phaseItem, 0, len(actions))
	for _, f := range plasmaFileReports(actions) {
		items = append(items, phaseItem{Name: f.Path, Action: f.Action, Reason: f.Reason, Keys: f.Keys, Error: f.Error})
	}
	return items
}

// t3Items are the rows of apply's t3 phase. Like the text output they name the
// keys and leave the values out.
func t3Items(actions []t3config.Action) []phaseItem {
	items := make([]phaseItem, 0, len(actions))
	for _, a := range actions {
		item := phaseItem{Name: a.Path, Action: a.Kind, Reason: a.Reason}
		for _, c := range a.Changes {
			item.Changes = append(item.Changes, t3config.Name(c.Path))
		}
		if a.Err != nil {
			item.Reason, item.Error = "", a.Err.Error()
		}
		items = append(items, item)
	}
	return items
}

// setupPlanItems are the rows of a dry-run module, in step order.
func setupPlanItems(mod manifest.Module) []phaseItem {
	items := make([]phaseItem, 0, len(mod.Steps))
	for _, step := range mod.Steps {
		kind, target, ok := step.Resolve()
		item := phaseItem{Name: target, Kind: string(kind), Action: "run"}
		if !ok {
			item.Action, item.Status = "none", "invalid"
		}
		items = append(items, item)
	}
	return items
}

// setupResultItems are the rows of an executed module, in step order.
func setupResultItems(results []setupStepResult) []phaseItem {
	items := make([]phaseItem, 0, len(results))
	for _, res := range results {
		item := phaseItem{Name: res.target, Kind: string(res.kind), Action: "run", Status: res.status}
		if res.err != nil {
			item.Error = res.err.Error()
		}
		items = append(items, item)
	}
	return items
}
