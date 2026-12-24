package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	dotfiles "github.com/yandy-r/dotfiles"
	"github.com/yandy-r/dotfiles/internal/backend"
	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/httpx"
	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// onlineTimeout bounds all the sidecar downloads of one --online run, so a
// stalled server becomes a probe error instead of hanging the report.
var onlineTimeout = 30 * time.Second

// runStatus resolves the manifest, probes installed state for every declared
// package (read-only), and prints sorted greppable key=value lines to stdout.
// Returns exit code 1 when a probe failed.
func runStatus(args []string, stdout, stderr io.Writer, r exec.Runner) int {
	return runDrift(args, stdout, stderr, r, false)
}

// runDiff resolves the manifest, probes installed state (read-only), and prints
// only declared-not-installed drift as greppable key=value lines. Returns exit
// code 1 when any drift is present or a probe failed.
func runDiff(args []string, stdout, stderr io.Writer, r exec.Runner) int {
	code, err := runDriftWithCount(args, stdout, stderr, r, true)
	if err != nil {
		return reportErr(stderr, err)
	}
	return code
}

func runDrift(args []string, stdout, stderr io.Writer, r exec.Runner, onlyMissing bool) int {
	code, err := runDriftWithCount(args, stdout, stderr, r, onlyMissing)
	if err != nil {
		return reportErr(stderr, err)
	}
	return code
}

func runDriftWithCount(args []string, stdout, stderr io.Writer, r exec.Runner, onlyMissing bool) (int, error) {
	fs := flag.NewFlagSet("drift", flag.ContinueOnError)
	fs.SetOutput(stderr)

	manifestPath, jsonOut, counts, online := setDriftFlags(fs)
	noUserConfig := setNoUserConfigFlag(fs)

	if err := fs.Parse(args); err != nil {
		return 2, nil
	}
	cmd := "status"
	if onlyMissing {
		cmd = "diff"
	}
	if rejectStrayArgs(fs, cmd, stderr) {
		return 2, nil
	}

	m, err := manifest.Resolve(*manifestPath, os.Getenv("DOTF_MANIFEST"), dotfiles.ManifestFS,
		manifestOverlayOptions(noUserConfigEnabled(*noUserConfig), stderr))
	if err != nil {
		return 1, err
	}

	// The lock decides which tag a pinned package installs, so the
	// version-aware state compares receipts against it too. Reading it is
	// local and read-only; a missing sibling lock is tolerated.
	lock, err := lockfile.Resolve("", *manifestPath, os.Getenv("DOTF_MANIFEST"), dotfiles.ManifestFS)
	if err != nil {
		return 1, err
	}

	info := platform.Detect(r)
	engine := backend.Default(r, nil, os.Getenv("DOTFILES_ROOT"), lock)
	if *online {
		engine.CheckSidecars()
		ctx, cancel := context.WithTimeout(context.Background(), onlineTimeout)
		defer cancel()
		defer httpx.WithContext(ctx)()
	}

	driftCount, err := driftReport(stdout, m, engine, info, onlyMissing, *jsonOut, *counts)
	// driftReport joins every probe failure: print one prefixed line each.
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		for _, e := range joined.Unwrap() {
			reportErr(stderr, e)
		}
		return 1, nil
	}
	if err != nil {
		return 1, err
	}

	if onlyMissing && driftCount > 0 {
		return 1, nil
	}

	return 0, nil
}

// stateProbeError is the report state of a package whose probe failed, so its
// installed state is unknown.
const stateProbeError = "error"

// driftReport enumerates m.Packages, probes each package through probePackages
// (read-only, in parallel), sorts by package name, and writes the result to
// stdout. Packages whose backend cannot run on this host (repo on a non-apt host, aur on
// non-Arch) are never probed: status emits them with applicable=false, diff
// excludes them from drift entirely. When onlyMissing is false every applicable
// package is emitted with installed=true|false; when true only packages with
// installed=false are emitted with drift=declared-not-installed.
//
// A failed probe never hides the other packages: its row carries state=error
// (drift=probe-error in diff), the rest of the report is still written, and the
// probe errors come back joined in err. They are not part of driftCount.
//
// A single loop over the probe results builds the human key=value lines and the
// structured JSON rows so the two renderings can never disagree. When jsonOut is
// false the greppable lines are written (byte-identical to before --json
// existed); when true a commandReport is emitted instead. driftCount is
// returned regardless of format so diff's exit code is unaffected by --json.
//
// counts (the --counts flag) appends an aggregate backend/class histogram: sorted
// count.* lines in text mode, a commandReport.Summary object in JSON mode. It is
// purely additive — with counts=false the output is byte-identical to before.
// Every row carries the package's effective class so the summary and the JSON
// rows agree.
func driftReport(stdout io.Writer, m *manifest.Manifest, engine *backend.Engine, info platform.Info, onlyMissing, jsonOut, counts bool) (driftCount int, err error) {
	pkgs := append([]manifest.Package(nil), m.Packages...)
	sort.Slice(pkgs, func(i, j int) bool {
		return pkgs[i].Name < pkgs[j].Name
	})

	optional := optionalPackages(m)
	lines := make([]string, 0, len(pkgs))
	reports := make([]packageReport, 0, len(pkgs))
	var probeErrs []error
	for i, probe := range probePackages(pkgs, engine, info) {
		pkg := pkgs[i]
		class := string(pkg.EffectiveClass())
		opt := optional[pkg.Name]
		if probe.err != nil {
			probeErrs = append(probeErrs, probe.err)
			line := fmt.Sprintf("package=%s backend=%s state=%s", pkg.Name, pkg.Backend, stateProbeError)
			if onlyMissing {
				line = fmt.Sprintf("drift=probe-error package=%s backend=%s", pkg.Name, pkg.Backend)
			}
			lines = append(lines, line)
			reports = append(reports, packageReport{Name: pkg.Name, Backend: string(pkg.Backend), Applicable: probe.applicable, Class: class, State: stateProbeError, Error: probe.err.Error(), Optional: opt})
			continue
		}
		if !probe.applicable {
			if !onlyMissing {
				lines = append(lines, fmt.Sprintf("package=%s backend=%s applicable=false", pkg.Name, pkg.Backend))
				reports = append(reports, packageReport{Name: pkg.Name, Backend: string(pkg.Backend), Applicable: false, Class: class, Optional: opt})
			}
			continue
		}

		// The system mise config owns a system-provided package (install
		// skips it): it is never drift, whatever dotf's own probe says.
		if probe.provided {
			if !onlyMissing {
				lines = append(lines, fmt.Sprintf("package=%s backend=%s system-provided=true", pkg.Name, pkg.Backend))
				reports = append(reports, packageReport{Name: pkg.Name, Backend: string(pkg.Backend), Applicable: true, Class: class, SystemProvided: true, Optional: opt})
			}
			continue
		}

		ps := probe.state
		installed := ps.State.Present()
		row := packageReport{Name: pkg.Name, Backend: string(pkg.Backend), Applicable: true, Installed: &installed, Class: class, State: string(ps.State), Optional: opt}
		if ps.State.Versioned() {
			row.Version, row.WantVersion = ps.Have, ps.Want
		}

		if onlyMissing {
			switch ps.State {
			case backend.StateMissing:
				driftCount++
				lines = append(lines, fmt.Sprintf("drift=declared-not-installed package=%s backend=%s", pkg.Name, pkg.Backend))
				row.Action = "install"
				reports = append(reports, row)
			case backend.StateOutdated:
				driftCount++
				lines = append(lines, fmt.Sprintf("drift=declared-outdated package=%s backend=%s have=%s want=%s", pkg.Name, pkg.Backend, versionToken(ps.Have), versionToken(ps.Want)))
				row.Action = "update"
				reports = append(reports, row)
			}
			continue
		}

		line := fmt.Sprintf("package=%s backend=%s installed=%t", pkg.Name, pkg.Backend, installed)
		if ps.State.Versioned() {
			// Only receipt-backed packages carry a state, so every other line
			// stays byte-identical to the presence-only output.
			line += " state=" + string(ps.State)
		}
		lines = append(lines, line)
		reports = append(reports, row)
	}

	// A failed probe establishes no drift, so diff's histogram over the drift
	// set leaves it out; status counts every declared package.
	counted := reports
	if onlyMissing {
		counted = slices.DeleteFunc(slices.Clone(reports), func(r packageReport) bool { return r.State == stateProbeError })
	}

	if jsonOut {
		command := "status"
		if onlyMissing {
			command = "diff"
		}
		cr := commandReport{Command: command, Packages: reports}
		if counts {
			s := summarize(counted)
			cr.Summary = &s
		}
		return driftCount, errors.Join(append(probeErrs, writeJSON(stdout, cr))...)
	}

	if counts {
		lines = append(lines, countLines(summarize(counted))...)
	}

	if len(lines) == 0 {
		return driftCount, nil
	}

	_, err = io.WriteString(stdout, strings.Join(lines, "\n")+"\n")
	return driftCount, errors.Join(append(probeErrs, err)...)
}

// countLines renders a classSummary as sorted greppable count.* lines: the
// total first, then per-backend counts, then per-class counts, each group
// sorted so the output is deterministic and grep-friendly (grep '^count\.').
func countLines(s classSummary) []string {
	lines := []string{fmt.Sprintf("count.total=%d", s.Total)}

	backends := make([]string, 0, len(s.ByBackend))
	for b := range s.ByBackend {
		backends = append(backends, b)
	}
	sort.Strings(backends)
	for _, b := range backends {
		lines = append(lines, fmt.Sprintf("count.backend.%s=%d", b, s.ByBackend[b]))
	}

	classes := make([]string, 0, len(s.ByClass))
	for c := range s.ByClass {
		classes = append(classes, c)
	}
	sort.Strings(classes)
	for _, c := range classes {
		lines = append(lines, fmt.Sprintf("count.class.%s=%d", c, s.ByClass[c]))
	}

	return lines
}

// versionToken renders a version for a key=value line: "unknown" for an
// install that predates receipts (or a ref-less default branch), and the
// version otherwise. Versions are tags, refs or URLs, none of which contain
// whitespace, so the line stays one greppable token per field.
func versionToken(v string) string {
	if v == "" {
		return "unknown"
	}
	return v
}
