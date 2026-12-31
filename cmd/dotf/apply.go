package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	dotfiles "github.com/yandy-r/dotfiles"
	"github.com/yandy-r/dotfiles/internal/backend"
	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/failure"
	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/plasma"
	"github.com/yandy-r/dotfiles/internal/platform"
	"github.com/yandy-r/dotfiles/internal/privilege"
	"github.com/yandy-r/dotfiles/internal/symlink"
	"github.com/yandy-r/dotfiles/internal/sysconfig"
	"github.com/yandy-r/dotfiles/internal/t3config"
	"github.com/yandy-r/dotfiles/internal/tui"
)

// runApply orchestrates the full provisioning pipeline in PRD order —
// sysconfig identity → packages → symlinks → plasma → firewall — behind a
// headless-vs-guided gate with bootstrap.sh flag/env parity (see applyopts.go).
// Sudo is primed exactly ONCE for the whole run (a deliberate divergence from
// the per-subcommand priming in install.go/sysconfig.go); every engine emits
// literal sudo argv kept warm by the single keep-alive. Non-fatal step failures
// are accumulated in a failure.Collector so the run reaches the end, prints one
// summary, and returns one exit code.
//
// Exit codes: 0 = converged/all-applied; 1 = completed-with-failures (soft);
// 2 = usage error (flag parse / invalid --homebrew or firewall value); 3 = hard
// abort (manifest/home/repo resolve, sudo prime, or non-TTY refusal); 130 = user
// aborted the guided wizard (Ctrl+C/Esc). Code 3 is an apply-only additive
// extension over the sibling 0/1/2 convention (via the local reportFatal), and
// 130 is the Unix SIGINT convention (via wizardExit/reportAbort), so CI can
// distinguish a hard abort and a user cancellation from a soft failure.
func runApply(args []string, stdout, stderr io.Writer, r exec.Runner) int {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	fs.SetOutput(stderr)

	f := setApplyFlags(fs)

	if err := fs.Parse(args); err != nil {
		return 2
	}
	return withRunReport("apply", f.JSON, f.DryRun, stdout, stderr, func(stdout, stderr io.Writer, rep *runReport) int {
		if rejectStrayArgs(fs, "apply", stderr) {
			return 2
		}
		return applyRun(f, stdout, stderr, r, rep)
	})
}

// applyRun is runApply after flag parsing.
func applyRun(f *applyFlags, stdout, stderr io.Writer, r exec.Runner, rep *runReport) (code int) {
	forceDesktop(f.Desktop)
	opts := resolveApplyOptions(*f, os.Getenv)

	if !validHomebrew(opts.Homebrew) {
		_, _ = fmt.Fprintf(stderr, "%s: invalid --homebrew %q: want one of \"\", true, false\n", progName, opts.Homebrew)
		return 2
	}

	m, err := manifest.Resolve(opts.Manifest, os.Getenv("DOTF_MANIFEST"), dotfiles.ManifestFS,
		manifestOverlayOptions(opts.NoUserConfig, stderr))
	if err != nil {
		return reportFatal(stderr, err)
	}

	// Load the lock beside the resolved manifest (embedded seed as fallback) so
	// the packages phase verifies pinned-artifact checksums. Reading it is a
	// file op only, so the dry-run path stays no-network.
	lock, err := lockfile.Resolve("", opts.Manifest, os.Getenv("DOTF_MANIFEST"), dotfiles.ManifestFS)
	if err != nil {
		return reportFatal(stderr, err)
	}

	// Reject unknown user-typed --intent names before resolveIntents runs, so
	// a typo cannot silently resolve to an empty package set and exit 0. This
	// single gate covers both the real apply path and the dry-run path.
	if err := validateIntents(m, opts.Intents); err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", progName, err)
		return 2
	}
	// --with adds to the selection; beside --only, which replaces it, there is
	// nothing to add to. Unknown --with names are the same usage error as
	// unknown --only names, caught here before the wizard or sudo.
	if len(opts.With) > 0 && len(opts.Only) > 0 {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", progName, errWithAndOnly)
		return 2
	}
	if err := validatePackageNames(m, opts.With); err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", progName, err)
		return 2
	}

	info := platform.Detect(r)

	// The symlink engine refuses the Hyprland desktop set with backups off on
	// the hosts where that set applies (LinuxDesktopGuardError); catch the
	// contradictory flags there as a usage error, before sudo is primed or any
	// phase has mutated the host.
	if hyprlandNoBackupConflict(opts, info.OS) {
		_, _ = fmt.Fprintf(stderr, "%s: apply: --hyprland cannot be combined with --no-backup (use --dry-run to preview)\n", progName)
		return 2
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return reportFatal(stderr, fmt.Errorf("resolve home dir: %w", err))
	}
	repoRoot := resolveRepoRoot()
	if repoRoot == "" {
		return reportFatal(stderr, errors.New("could not locate the dotfiles repo root (set DOTFILES_ROOT)"))
	}

	fwMode := manifestFirewallMode(m)
	if !sysconfig.ValidFirewallMode(fwMode) {
		_, _ = fmt.Fprintf(stderr, "%s: invalid firewall %q: want one of ufw, firewalld, auto, off\n", progName, fwMode)
		return 2
	}

	sshMode := manifestSSHServerMode(m)
	if !sysconfig.ValidSSHServerMode(sshMode) {
		_, _ = fmt.Fprintf(stderr, "%s: invalid ssh-server %q: want one of on, off\n", progName, sshMode)
		return 2
	}

	// Mode gate. --dry-run composes previews and NEVER primes sudo. Headless
	// resolves the intent set non-interactively. A TTY without --headless drops
	// into the guided TUI, where the user's confirmed per-package selection
	// (sel.Packages) is honored verbatim. A non-TTY without --headless refuses
	// (hard abort).
	var pkgs []manifest.Package
	var osOverride platform.OS // set when the guided wizard overrides the detected OS
	switch {
	case opts.DryRun:
		return applyDryRun(stdout, stderr, r, m, opts, info, home, repoRoot, fwMode, sshMode, rep)
	case opts.Headless:
		intents := resolveIntents(m, opts)
		pkgs, err = withAdditions(m, packagesForIntents(m, intents), intents, opts.All, opts.With)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "%s: %v\n", progName, err)
			return 2
		}
	case stdoutIsTTY(stdout):
		accessible := os.Getenv("ACCESSIBLE") != ""
		// --with names arrive ticked in the Packages step and --all ticks the
		// selected intents' optional members, so both are shown before the
		// user confirms; the confirmed set is then honored verbatim.
		extras := tui.Extras{With: withPlatformSiblings(m, opts.With), All: opts.All}
		sel, serr := tui.RunWith(m, info, wizardApplies(r), accessible, extras, opts.requestedIntents()...)
		if serr != nil {
			return wizardExit(stderr, serr)
		}
		if !sel.Confirmed {
			_, _ = fmt.Fprintf(stderr, "%s: apply not confirmed\n", progName)
			return 1
		}
		// Honor the user's exact confirmed package set, including individual
		// package deselections within an intent and an empty package set.
		pkgs = packagesByName(m, sel.Packages)
		// Honor the OS the user confirmed in step 1: every later phase (host
		// filtering, backends, sysconfig, symlinks) runs against it, the same
		// host the Packages step filtered for.
		info, osOverride = wizardOS(stderr, info, sel.OS)
		// The desktop guard above checked the detected OS; recheck it against
		// the confirmed one before sudo or any phase mutates the host.
		if hyprlandNoBackupConflict(opts, info.OS) {
			_, _ = fmt.Fprintf(stderr, "%s: apply: --hyprland cannot be combined with --no-backup on %s (use --dry-run to preview)\n", progName, info.OS)
			return 2
		}
	default:
		return reportFatal(stderr, errors.New("refusing to apply without --headless/--force (non-interactive)"))
	}

	// Package-level --only/--skip narrowing, applied to whichever set the mode
	// gate resolved (headless intents or the guided selection) before the package
	// phase runs. --only selects independent of --intent; --skip excludes after.
	// An unknown package name is a usage error (exit 2), matching validateIntents.
	pkgs, err = filterPackagesForHost(m, pkgs, opts.Only, opts.Skip, info)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", progName, err)
		return 2
	}

	// Prime sudo ONCE for the whole run (snapper needs root), keep it warm
	// across every phase, and always cancel the keep-alive on return.
	sudo := privilege.NewSudo()
	if err := sudo.Prime(r); err != nil {
		return reportFatal(stderr, fmt.Errorf("sudo prime: %w", err))
	}
	ctx, r, stop := withExecutionSignals(r)
	defer stop()
	defer mapAbortExit(ctx, stderr, &code)
	cancel := sudo.KeepAlive(ctx, r)
	defer cancel()

	// After a signal every remaining phase is skipped: the in-flight step
	// finishes (or its child is killed), then the run goes straight to the
	// summary and the deferred exit-130 mapping. Without these gates the pure-Go
	// phases (symlinks, plasma, t3) would keep mutating $HOME after the user
	// asked to stop, and the privileged ones would fail through the canceled
	// runner as spurious "failed" steps.
	interrupted := applyInterruptGate(ctx, stderr)

	// Best-effort snapper snapshot. Its outcome is a warning only — never
	// recorded in the collector, mirroring bootstrap's log_warning.
	if opts.Snapper && !interrupted() {
		applySnapshot(stderr, r, info)
	}

	coll := rep.Failures
	var (
		idRes, fwRes, sshRes sysconfig.Result
		results              []installResult
		report               *symlink.Report
		plasmaReport         *plasma.Report
		t3Result             *t3config.ApplyResult
	)

	// Ensure the standard XDG/dev directories exist before symlinks and
	// tooling reference them. Idempotent; a failure is recorded, not fatal.
	if !interrupted() {
		applyDirs(home, coll)
		rep.addPhase("directories", nil)
	}

	// Put the user-level tool directories on this process's PATH before any
	// package work. dotf inherits the invoking shell's PATH, which on a fresh
	// machine predates every directory the run is about to populate.
	applyUserToolPath(home)

	// Identity sysconfig, packages, symlinks, firewall. Each phase
	// records its sub-outcomes into coll without aborting the run.
	eng := sysconfig.Default(r, "")
	// Holds the identity, firewall and ssh-server results, as on stdout.
	var sysPhase *phaseReport
	if !interrupted() {
		sysPhase = rep.addPhase("sysconfig", nil)
		idRes = applySysconfigPass(eng, identityConfig(m), info, coll)
	}

	// Bootstrap Homebrew before packages so the pkg backend's `brew install`
	// has a working brew (macOS always; linuxbrew when --homebrew=true). A fresh
	// install is put on PATH and the platform re-detected so PkgMgrHomebrew is
	// selected for the packages phase; a bootstrap failure is non-fatal.
	if !interrupted() {
		info = applyBrew(r, stderr, info, opts, coll)
		// A fresh Homebrew install re-detects the platform; keep the user's
		// wizard OS override (and the re-detected brew manager) across it.
		if osOverride != "" {
			info.OS = osOverride
		}
	}

	specs := symlink.DefaultTable()
	if !interrupted() {
		engine := backend.Default(r, privilege.NewDropper(ctx), repoRoot, lock)
		if linksMiseDir(specs) {
			// The symlink phase below links ~/.config/mise to the repo after
			// packages; a mise fragment written first must land in the repo.
			engine.ExpectMiseLink()
		}
		results = applyPackages(ctx, engine, pkgs, info, opts.Force, coll)
		rep.addPhase("packages", packageResultItems(backend.ActionInstall, results))
	}

	if !interrupted() {
		se := symlink.NewEngine(repoRoot, home)
		sopts := applySymlinkOptions(opts)
		report = applySymlinks(se, specs, info, sopts, coll)
		rep.addLinkPhase(report)
	}

	// The opt-in KDE Plasma merge. It runs AFTER symlinks — plasma writes
	// into $HOME/.config, exactly where symlinks were just provisioned, and the
	// two engines never claim the same path — and BEFORE firewall, which is
	// privileged system work and stays last. It is unprivileged $HOME work, so
	// no extra sudo prime is needed.
	if opts.Plasma && !interrupted() {
		plasmaReport = applyPlasmaPhase(r, info, opts, repoRoot, home, stderr, coll)
		phase := rep.addPhase("plasma", nil)
		if plasmaReport != nil {
			phase.Items, phase.BackupDir = plasmaItems(plasmaReport.Applied), plasmaReport.BackupDir
		} else {
			phase.Skipped = !coll.FailedPhase("plasma")
		}
	}

	// The opt-in T3 Code merge, unprivileged $HOME work like plasma. It
	// reuses nothing from the symlink phase: the two own different files.
	if opts.T3 && !interrupted() {
		t3Result = applyT3Phase(r, opts, repoRoot, home, stderr, coll)
		phase := rep.addPhase("t3", nil)
		if t3Result != nil {
			phase.Items, phase.BackupDir = t3Items(t3Result.Actions), t3Result.BackupDir
		} else {
			phase.Skipped = !coll.FailedPhase("t3")
		}
	}

	// Firewall and ssh-server run after packages so ufw/firewalld is present.
	if !interrupted() {
		fwRes = applySysconfigPass(eng, sysconfig.Config{Firewall: fwMode, User: realUserName()}, info, coll)
	}
	if !interrupted() {
		sshRes = applySysconfigPass(eng, sysconfig.Config{SSHServer: sshMode, User: realUserName()}, info, coll)
	}

	// Greppable stdout results, then the single stderr summary + exit code.
	sysRes := mergeSysconfigResults(idRes, fwRes, sshRes)
	if sysPhase != nil {
		sysPhase.Items = sysconfigResultItems(sysRes)
	}
	code = applySummary(stdout, stderr, sysRes, results, report, plasmaReport, t3Result, coll, sudo)
	// A clean run refreshes the shell's platform env cache from the final
	// (post-brew-bootstrap) detection; a write failure is only a warning.
	// The cache records detection, never the wizard's OS override, which is
	// scoped to this run.
	if code == 0 && ctx.Err() == nil {
		cacheInfo := info
		if osOverride != "" {
			cacheInfo = platform.Detect(r)
		}
		refreshPlatformCache(stderr, r, cacheInfo)
	}
	return code
}

// applySummary writes the per-phase greppable result lines to stdout, then the
// run's aggregate summary (plus any advisory keep-alive failure) to stderr, and
// returns the collector's exit code (0 or 1).
func applySummary(stdout, stderr io.Writer, syscfg sysconfig.Result, results []installResult, report *symlink.Report, plasmaReport *plasma.Report, t3Result *t3config.ApplyResult, coll *failure.Collector, sudo *privilege.Sudo) int {
	if err := printSysconfigResults(stdout, syscfg); err != nil {
		return reportErr(stderr, err)
	}
	if err := printInstallResults(stdout, results); err != nil {
		return reportErr(stderr, err)
	}
	var applied []symlink.Action
	if report != nil {
		applied = report.Applied
	}
	if err := printLinkResults(stdout, applied); err != nil {
		return reportErr(stderr, err)
	}
	if plasmaReport != nil {
		if err := writeLines(stdout, plasmaActionLines(plasmaReport.Applied)); err != nil {
			return reportErr(stderr, err)
		}
	}

	if t3Result != nil {
		if err := writeLines(stdout, t3ActionLines(t3Result.Actions)); err != nil {
			return reportErr(stderr, err)
		}
	}

	coll.WriteSummary(stderr, progName)
	printNotApplicableReasons(stderr, results)
	printLinkBackupDir(stderr, report)
	if err := sudo.KeepAliveErr(); err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: sudo keep-alive: %v\n", progName, err)
	}
	return coll.ExitCode()
}

// reportFatal writes a progName-prefixed diagnostic to stderr and returns exit
// code 3. It marks an apply-only HARD abort (a failed precondition) distinct
// from reportErr's soft exit 1, so CI can tell a precondition failure from a
// completed-with-failures run. A failure to write the diagnostic is itself
// unactionable and deliberately discarded.
func reportFatal(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintf(stderr, "%s: %v\n", progName, err)
	return 3
}

// validHomebrew reports whether the --homebrew tristate is one of the accepted
// values ("" for OS default, or an explicit true/false).
func validHomebrew(v string) bool {
	switch v {
	case "", "true", "false":
		return true
	default:
		return false
	}
}

// manifestFirewallMode returns the firewall backend declared in the manifest's
// optional [sysconfig] table, or FirewallUnset when no manifest default exists.
func manifestFirewallMode(m *manifest.Manifest) sysconfig.FirewallMode {
	if m.Sysconfig == nil {
		return sysconfig.FirewallUnset
	}
	return sysconfig.FirewallMode(m.Sysconfig.Firewall)
}

// manifestSSHServerMode returns the ssh-server toggle declared in the manifest's
// optional [sysconfig] table, or SSHServerUnset when no manifest default exists.
func manifestSSHServerMode(m *manifest.Manifest) sysconfig.SSHServerMode {
	if m.Sysconfig == nil {
		return sysconfig.SSHServerUnset
	}
	return sysconfig.SSHServerMode(m.Sysconfig.SSHServer)
}

// linksMiseDir reports whether the symlink table links the whole
// ~/.config/mise directory to the repo's mise dir (an all-hosts entry), which
// is what makes a fragment written into <repo>/mise/conf.d live.
func linksMiseDir(specs []symlink.LinkSpec) bool {
	for _, s := range specs {
		if s.Src == "mise" && s.Dest == ".config/mise" && s.IsDir && s.Facet == symlink.FacetAll {
			return true
		}
	}
	return false
}
