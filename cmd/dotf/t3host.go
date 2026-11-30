package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/failure"
	"github.com/yandy-r/dotfiles/internal/t3config"
)

// This file is T3 Code's half of `dotf apply` and `dotf doctor`.

// openT3 returns the engine and file states for the opt-in apply phase, or nil
// when there is nothing to do here: T3 not installed, or never exported.
func openT3(r exec.Runner, repoRoot, home string, stderr io.Writer) (*t3config.Engine, []*t3config.FileState, error) {
	base, err := t3config.ResolveBase("", os.Getenv, home)
	if err != nil {
		return nil, nil, err
	}
	eng := t3config.NewEngine(repoRoot, home, base, r)
	switch {
	case !eng.Installed():
		_, _ = fmt.Fprintf(stderr, "%s: t3 requested but T3 Code is not installed; skipping\n", progName)
		return nil, nil, nil
	case !eng.Exported():
		_, _ = fmt.Fprintf(stderr, "%s: t3: t3/files/ does not exist; skipping\n", progName)
		return nil, nil, nil
	}
	states, err := eng.InspectAll()
	return eng, states, err
}

// applyT3Phase merges the T3 settings, recording one "t3" outcome unless there
// was nothing to do. A running desktop app is a recorded failure: the requested
// merge did not happen.
func applyT3Phase(r exec.Runner, opts applyOptions, repoRoot, home string, stderr io.Writer, coll *failure.Collector) *t3config.ApplyResult {
	eng, states, err := openT3(r, repoRoot, home, stderr)
	if err != nil {
		coll.Record("t3", err)
		return nil
	}
	if eng == nil {
		return nil
	}
	if have, want := eng.Version(), eng.RepoVersion(); t3config.VersionMismatch(have, want) {
		_, _ = fmt.Fprintf(stderr, "%s: t3: installed version %s differs from the exported %s\n", progName, have, want)
	}
	if slices.ContainsFunc(states, (*t3config.FileState).Drifted) && eng.App() != t3config.AppStopped {
		coll.Record("t3", fmt.Errorf("%w to dotf t3 apply", errT3AppRunning))
		return nil
	}
	res, err := eng.Apply(states, !opts.NoBackup)
	coll.Record("t3", err)
	if res.BackupDir != "" {
		_, _ = fmt.Fprintf(stderr, "%s: t3: backup in %s\n", progName, res.BackupDir)
	}
	return res
}

// applyT3DryRunPlan previews the phase; problems are warnings, as for plasma.
func applyT3DryRunPlan(stderr io.Writer, r exec.Runner, opts applyOptions, repoRoot, home string) []t3config.Action {
	if !opts.T3 {
		return nil
	}
	eng, states, err := openT3(r, repoRoot, home, stderr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: t3: %v; skipping\n", progName, err)
		return nil
	}
	if eng == nil {
		return nil
	}
	return t3config.PlanApply(states)
}

// checkT3 returns the t3.drift and t3.version checks, or nothing when T3 Code is
// not installed or not exported. Neither ever fails.
func checkT3(repoRoot, home string, r exec.Runner) []doctorCheck {
	base, err := t3config.ResolveBase("", os.Getenv, home)
	if err != nil || !filepath.IsAbs(repoRoot) || !filepath.IsAbs(base) {
		return nil
	}
	eng := t3config.NewEngine(repoRoot, home, base, r)
	if !eng.Installed() || !eng.Exported() {
		return nil
	}

	drift := doctorCheck{Category: "t3", Name: "drift", Status: checkOK, Detail: "T3 Code settings converged"}
	states, err := eng.InspectAll()
	if err != nil {
		drift.Status, drift.Detail = checkWarn, err.Error()
		drift.Remedy = "resolve the offending file, then re-run `dotf t3 diff`"
	}
	for _, st := range states {
		if st.Drifted() {
			drift.Items = append(drift.Items, doctorItem{Kind: "t3", Action: "drift", Dest: st.Spec.Path})
		}
	}
	if n := len(drift.Items); n > 0 {
		drift.Status, drift.Detail = checkWarn, fmt.Sprintf("%d T3 Code settings file(s) drifted", n)
		drift.Remedy = "run `dotf t3 diff`, then `dotf t3 apply` or `dotf t3 export`"
	}

	have, want := eng.Version(), eng.RepoVersion()
	ver := doctorCheck{
		Category: "t3", Name: "version", Status: checkOK,
		Detail: fmt.Sprintf("installed=%s exported=%s", have, want),
	}
	if t3config.VersionMismatch(have, want) {
		ver.Status = checkWarn
		ver.Remedy = "check `dotf t3 diff`, then re-run `dotf t3 export`"
	}
	return []doctorCheck{drift, ver}
}
