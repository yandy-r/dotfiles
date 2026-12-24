package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	dotfiles "github.com/yandy-r/dotfiles"
	"github.com/yandy-r/dotfiles/internal/backend"
	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
	"github.com/yandy-r/dotfiles/internal/privilege"
)

// installResult records the outcome of a single package install attempt.
type installResult struct {
	name    string
	backend manifest.Backend
	status  string
	err     error
	// reason explains a not-applicable status that is not the package's own
	// host gate (a not-applicable prerequisite), or where a system-provided
	// package comes from; printed on stderr only. It is never an error, so
	// apply's failure collector does not count it.
	reason string
}

// runInstall resolves the manifest, detects the host platform, and installs
// the selected packages via the backend engine. Failures are collected
// non-fatally; the process exits non-zero when one or more installs fail.
// From the sudo prime onward the execution phase runs under a signal context
// (INT/TERM/HUP): a user signal cancels in-flight children and the in-flight
// HTTP download, waits for the current package call to unwind (deferred temp
// cleanup runs), then exits 130 (Unix SIGINT convention) instead of dying
// mid-cleanup. Loops stop before dispatching the next package once canceled.
func runInstall(args []string, stdout, stderr io.Writer, r exec.Runner) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(stderr)

	o := setInstallFlags(fs)
	noUserConfig := setNoUserConfigFlag(fs)

	// Loop-parse to collect positional package names while still parsing the
	// value flags (--intent/--only/--manifest) that may appear before, between,
	// or after them. Go's flag stops at the first non-flag token, so a single
	// fs.Parse would drop any flag that trails a positional; repeatedly parsing
	// and consuming one positional at a time is value-flag-safe and order-
	// independent (`install claude --update`, `install --update claude`, and
	// `install claude codex --update` all resolve correctly).
	var names []string
	rest := args
	for {
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		names = append(names, fs.Arg(0))
		rest = fs.Args()[1:]
	}

	return withRunReport("install", o.jsonOut, o.dryRun, stdout, stderr, func(stdout, stderr io.Writer, rep *runReport) int {
		return installRun(o, noUserConfigEnabled(*noUserConfig), names, stdout, stderr, r, rep)
	})
}

// installRun is runInstall after flag parsing; names are the positional
// package names.
func installRun(o *installOpts, noUserConfig bool, names []string, stdout, stderr io.Writer, r exec.Runner, rep *runReport) (code int) {
	action, err := resolveAction(o.update, o.remove, o.adopt)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", progName, err)
		return 2
	}
	if action == backend.ActionAdopt && o.force {
		_, _ = fmt.Fprintf(stderr, "%s: install: --force cannot be combined with --adopt\n", progName)
		return 2
	}

	// --with adds to a selection, so it has nothing to add to beside an
	// explicit target set; and update/remove/adopt never take a widened selection.
	// Checked before the target rule below, so --all is never mistaken for
	// the target update/remove require.
	if len(o.with) > 0 && (len(o.only) > 0 || len(names) > 0) {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", progName, errWithAndOnly)
		return 2
	}
	if action != backend.ActionInstall && (len(o.with) > 0 || o.all) {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", progName, errAddsWithAction)
		return 2
	}

	// update/remove are scoped, imperative verbs: they must name a target
	// (positional, --only, or --intent) and never operate on the implicit
	// whole-manifest set — "update/remove the world" is deliberately unreachable.
	// --adopt is read-only toward installed binaries (writes receipts only) and
	// defaults to every adoptable package in the manifest when no target is given.
	if (action == backend.ActionUpdate || action == backend.ActionRemove) && len(o.intents) == 0 && len(o.only) == 0 && len(names) == 0 {
		_, _ = fmt.Fprintf(stderr, "%s: install --update/--remove requires a package name, --only, or --intent\n", progName)
		return 2
	}

	m, err := manifest.Resolve(o.manifest, os.Getenv("DOTF_MANIFEST"), dotfiles.ManifestFS,
		manifestOverlayOptions(noUserConfig, stderr))
	if err != nil {
		return reportErr(stderr, err)
	}

	// Load the lock beside the resolved manifest (embedded seed as fallback) so
	// pinned-artifact checksums are verified during Install. A missing sibling
	// lock is tolerated; install has no --lock override.
	lock, err := lockfile.Resolve("", o.manifest, os.Getenv("DOTF_MANIFEST"), dotfiles.ManifestFS)
	if err != nil {
		return reportErr(stderr, err)
	}

	if err := validateIntents(m, o.intents); err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", progName, err)
		return 2
	}

	forceDesktop(o.desktop)
	info := platform.Detect(r)
	pkgs := packagesForInstall(m, o.intents, o.all || (action == backend.ActionAdopt && len(o.intents) == 0))
	// Selection order: intents (or the default set), then --all/--with, then --skip and requires
	// (filterPackagesForAction). An unknown --with name exits 2 like --only.
	pkgs, err = withAdditions(m, pkgs, o.intents, o.all, o.with)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", progName, err)
		return 2
	}

	// Positional names fold into the --only set: an explicit target selection,
	// independent of --intent and validated (unknown name → exit 2) exactly like
	// --only. Package-level narrowing is applied to both the dry-run and the real
	// install, so the two never disagree.
	only := append(append([]string{}, o.only...), names...)
	pkgs, err = filterPackagesForAction(m, pkgs, only, o.skip, action, hostApplies(info))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", progName, err)
		return 2
	}
	// When --adopt runs without explicit package names, narrow to packages
	// whose backend supports verified receipt adoption so the output isn't
	// flooded with presence-only (pkg/aur/npm) packages. Explicitly named
	// packages still reach performPackage and report "unsupported" clearly.
	if action == backend.ActionAdopt && len(only) == 0 {
		probe := backend.Default(r, nil, resolveRepoRoot(), lock)
		pkgs = slices.DeleteFunc(slices.Clone(pkgs), func(pkg manifest.Package) bool {
			return !probe.CanAdopt(pkg, info)
		})
	}

	if o.dryRun {
		// Split off the packages the real run would skip as not-applicable on
		// this host, as apply's preview does, so the dry run never plans work
		// the real run skips. Applicable is a read-only gate: no sudo, no
		// commands beyond probes.
		probe := backend.Default(r, nil, resolveRepoRoot(), lock)
		pkgs, notApplicable := partitionApplicableForPreview(stderr, probe, pkgs, info)
		if rep.jsonOut {
			rep.addPhase("packages", packagePlanItems(probe, action, pkgs, notApplicable))
			return 0
		}
		if err := printInstallDryRun(stdout, probe, action, pkgs, notApplicable); err != nil {
			return reportErr(stderr, err)
		}
		return 0
	}

	// Put the user-level tool directories on PATH before any install, for the
	// same reason apply does: a toolchain package shells out to npm/cargo, which
	// live under the mise shims and ~/.cargo/bin — directories the invoking
	// shell's PATH may predate. Errors here are impossible (a missing $HOME just
	// yields no additions), so this is unconditional and silent.
	if home, err := os.UserHomeDir(); err == nil {
		applyUserToolPath(home)
	}

	// --adopt never invokes root package managers or mutates system files (it
	// only verifies existing installs and writes receipts under XDG_STATE_HOME),
	// so skip sudo priming for it.
	var sudo *privilege.Sudo
	if action != backend.ActionAdopt {
		sudo = privilege.NewSudo()
		if err := sudo.Prime(r); err != nil {
			return reportErr(stderr, fmt.Errorf("sudo prime: %w", err))
		}
	}

	// Execution phase: signal context wraps r (cancel kills in-flight children)
	// and binds backend HTTP downloads. Scope ends at return so no os.Exit can
	// leapfrog the deferred restore/cancel; an early exit code is an ordinary
	// value returned to main.
	ctx, r, stop := withExecutionSignals(r)
	defer stop()
	defer func() {
		if ctxAbortExitCode(ctx) && code != 2 {
			_, _ = fmt.Fprintf(stderr, "%s: aborted\n", progName)
			code = abortExitCode
		}
	}()

	if sudo != nil {
		cancel := sudo.KeepAlive(ctx, r)
		defer cancel()
	}

	drop := privilege.NewDropper(ctx)
	engine := backend.Default(r, drop, resolveRepoRoot(), lock)

	results := make([]installResult, 0, len(pkgs))
	statuses := make(map[string]string, len(pkgs))
	for _, pkg := range pkgs {
		if ctx.Err() != nil {
			// Canceled: stop dispatching further packages. The in-flight call
			// (if any) has already unwound and cleaned its temp files.
			break
		}
		if res, blocked := blockedPrerequisite(action, pkg, statuses); blocked {
			results = append(results, res)
			statuses[pkg.Name] = res.status
			continue
		}
		res := performPackage(engine, action, pkg, info, o.force)
		results = append(results, res)
		statuses[pkg.Name] = res.status
	}

	rep.addPhase("packages", packageResultItems(action, results))
	for _, res := range results {
		if res.status == "failed" {
			rep.Failures.Record("packages:"+res.name, res.err)
		}
	}
	if err := printInstallResults(stdout, results); err != nil {
		return reportErr(stderr, err)
	}
	printInstallSummary(stderr, results)

	return installExitCode(results)
}

// blockedPrerequisite reports whether pkg must not run because a selected
// prerequisite already resolved to a blocking status, and the result to record
// for it. A not-applicable prerequisite (the provider cannot run on this host)
// makes the dependent not-applicable too, with a reason and no error, for every
// action. Only an install also fails the dependent of a failed prerequisite
// (failure wins over not-applicable there): an update or remove of a
// prerequisite can fail on its own terms (e.g. a backend without --update)
// without saying anything about whether its dependents can be updated or
// removed, so those keep the per-package outcome.
func blockedPrerequisite(action backend.Action, pkg manifest.Package, statuses map[string]string) (installResult, bool) {
	notApplicable := ""
	for _, dep := range pkg.Requires {
		switch statuses[dep] {
		case "failed":
			if action != backend.ActionInstall {
				continue
			}
			return installResult{name: pkg.Name, backend: pkg.Backend, status: "failed", err: fmt.Errorf("prerequisite %q failed", dep)}, true
		case "not-applicable":
			if notApplicable == "" {
				notApplicable = dep
			}
		}
	}
	if notApplicable != "" {
		return installResult{
			name:    pkg.Name,
			backend: pkg.Backend,
			status:  "not-applicable",
			reason:  fmt.Sprintf("prerequisite %q is not applicable on this host", notApplicable),
		}, true
	}
	return installResult{}, false
}

// printNotApplicableReasons writes one stderr line per not-applicable result
// that carries a reason (a not-applicable prerequisite). The stdout
// result.<backend>= contract is unchanged.
func printNotApplicableReasons(stderr io.Writer, results []installResult) {
	for _, res := range results {
		if res.status == "not-applicable" && res.reason != "" {
			_, _ = fmt.Fprintf(stderr, "%s: %s: not-applicable: %s\n", progName, res.name, res.reason)
		}
	}
}

// resolveAction maps the --update/--remove/--adopt booleans to a backend.Action.
// At most one may be set; combining any two is a usage error (exit 2). None set
// defaults to ActionInstall, so the classic `dotf install` path is unchanged.
func resolveAction(update, remove, adopt bool) (backend.Action, error) {
	count := 0
	if update {
		count++
	}
	if remove {
		count++
	}
	if adopt {
		count++
	}
	if count > 1 {
		return backend.ActionInstall, fmt.Errorf("install: --update, --remove, and --adopt are mutually exclusive")
	}
	switch {
	case update:
		return backend.ActionUpdate, nil
	case remove:
		return backend.ActionRemove, nil
	case adopt:
		return backend.ActionAdopt, nil
	default:
		return backend.ActionInstall, nil
	}
}

// performPackage probes backend applicability, applies the action-aware
// installed-state gate, then dispatches the lifecycle action to the engine.
// Packages whose backend cannot run on this host (repo on a non-apt host,
// aur on non-Arch) are skipped with status "not-applicable" and no error, so a
// converged host is never failed by a platform-gated manifest entry. A probe
// error (unknown backend) is recorded as a failure.
//
// The installed-state gate is symmetric by action (see the design table):
//
//   - Install skips an already-installed package as "already-installed" (unless
//     force is set) — the idempotency gate that keeps a re-apply from
//     reinstalling rolling tools every run.
//   - Update consults the version-aware state (see updateGate): it skips a
//     not-installed package as "not-installed", a foreign one as "foreign"
//     and a pinned package whose receipt matches as "up-to-date".
//   - Remove skips a not-installed package as "already-absent".
//
// force bypasses Install's skip and Update's foreign/up-to-date skips; the
// not-installed guard of Update and Remove is UNCONDITIONAL (force cannot
// override it — this is what makes a non-idempotent script uninstall safe).
// A forced install or update also passes --force to uv, pipx and mise (see
// Engine.PerformForced). A probe error never skips and never fails: it falls
// through to dispatch so the host still converges (the flaky-probe rule).
// An ActionUnsupportedError from an update surfaces as "unsupported" with its
// reason (exit 0); from a remove it is still "failed" (exit 1).
func performPackage(engine *backend.Engine, action backend.Action, pkg manifest.Package, info platform.Info, force bool) installResult {
	res := installResult{name: pkg.Name, backend: pkg.Backend}

	applicable, err := engine.Applicable(pkg, info)
	switch {
	case err != nil:
		res.status = "failed"
		res.err = err
		return res
	case !applicable:
		res.status = "not-applicable"
		return res
	}

	// A system-wide mise config (system_mise) or an installed native package
	// (system_pkg; Omarchy ships its agent CLIs both ways) owns the package:
	// installing or updating dotf's own copy would only duplicate or shadow
	// it. Remove still runs, so a leftover dotf copy can be cleaned up (the
	// installer leaves the system copy alone).
	if src, ok := engine.SystemProvider(pkg); ok {
		if action != backend.ActionRemove {
			res.status = "system-provided"
			res.reason = fmt.Sprintf("provided by %s; dotf leaves install and updates to it", src)
			return res
		}
		// The normal probe would see the system copy (a mise shim or a
		// /usr/bin binary on PATH) and report dotf's copy present; only
		// dotf's own leftovers count.
		if len(backend.SystemMiseLeftovers(pkg)) == 0 {
			res.status = "already-absent"
			return res
		}
		if err := engine.Perform(action, pkg, info); err != nil {
			res.status = "failed"
			res.err = err
			return res
		}
		res.status = actionSuccessStatus(action)
		return res
	}

	if action == backend.ActionAdopt {
		return performAdopt(engine, pkg, info)
	}

	var updateState backend.InstallState
	if action == backend.ActionUpdate {
		skip, st := updateGate(engine, pkg, info, force)
		if skip != nil {
			return *skip
		}
		updateState = st
	} else if action != backend.ActionInstall || !force {
		// Only probe when the gate can act on the result: Install consults it
		// unless forced; Remove always consults it (force cannot bypass it).
		if installed, probeErr := engine.Installed(pkg, info); probeErr == nil {
			switch action {
			case backend.ActionInstall:
				if installed { // !force guaranteed by the outer guard
					res.status = "already-installed"
					return res
				}
			case backend.ActionRemove:
				if !installed {
					res.status = "already-absent"
					return res
				}
			}
		}
	}

	if action == backend.ActionUpdate && !force && updateState == backend.StateUnknown {
		adopted, err := engine.UpdateOrAdopt(pkg, info)
		if err != nil {
			var unsupported *backend.ActionUnsupportedError
			if errors.As(err, &unsupported) {
				res.status = "unsupported"
				res.err = err
				return res
			}
			res.status = "failed"
			res.err = err
			return res
		}
		if adopted {
			res.status = "adopted"
			return res
		}
		res.status = actionSuccessStatus(action)
		return res
	}

	perform := engine.Perform
	if force {
		perform = engine.PerformForced
	}
	if err := perform(action, pkg, info); err != nil {
		var unsupported *backend.ActionUnsupportedError
		if action == backend.ActionUpdate && errors.As(err, &unsupported) {
			// An update the backend cannot perform leaves the package as it
			// is; it is reported with its reason, not counted as a failure.
			res.status = "unsupported"
			res.err = err
			return res
		}
		res.status = "failed"
		res.err = err
		return res
	}
	res.status = actionSuccessStatus(action)
	return res
}

// performAdopt probes pkg's version-aware state and, for a receipt-less
// (StateUnknown) install, verifies it against the manifest/lock pin and records
// its receipt without replacing any binaries. Every other state is skipped with
// a truthful status and without mutating the host.
func performAdopt(engine *backend.Engine, pkg manifest.Package, info platform.Info) installResult {
	res := installResult{name: pkg.Name, backend: pkg.Backend}
	ps, err := engine.State(pkg, info)
	if err != nil {
		res.status = "failed"
		res.err = err
		return res
	}
	switch ps.State {
	case backend.StateMissing, "":
		res.status = "not-installed"
		return res
	case backend.StateCurrent:
		res.status = "up-to-date"
		return res
	case backend.StateOutdated:
		res.status = "outdated"
		res.err = fmt.Errorf("already has a receipt (%s != %s); run `dotf install --update %s`", versionToken(ps.Have), versionToken(ps.Want), pkg.Name)
		return res
	case backend.StateForeign:
		res.status = "foreign"
		res.err = errors.New("installed outside dotf's install location; not adopted")
		return res
	case backend.StateInstalled:
		res.status = "unsupported"
		res.err = &backend.ActionUnsupportedError{Action: backend.ActionAdopt, Backend: pkg.Backend, Package: pkg.Name}
		return res
	}

	out, err := engine.Adopt(pkg, info)
	if err != nil {
		var unsupported *backend.ActionUnsupportedError
		if errors.As(err, &unsupported) {
			res.status = "unsupported"
			res.err = err
			return res
		}
		res.status = "failed"
		res.err = err
		return res
	}
	if out.Status == backend.AdoptAdopted {
		res.status = "adopted"
		return res
	}
	res.status = "mismatch"
	res.err = fmt.Errorf("%s; run `dotf install --update %s` to replace it", out.Reason, pkg.Name)
	return res
}

// pinnedByReceipt reports whether a current receipt means nothing can have
// changed: a pinned-class package, a font (its download route pins a release
// tag; package-manager routes never read as current), or a toolchain package
// whose tag is one exact version (manifest.IsExactToolchainVersion). A rolling
// installer, a git-clone ref (possibly a branch) or a moving toolchain
// selector ("latest", a mise prefix like "20") can move under the same
// receipt, so those are always re-dispatched.
func pinnedByReceipt(pkg manifest.Package) bool {
	return pkg.EffectiveClass() == manifest.ClassPinned || pkg.Backend == manifest.BackendFont ||
		(pkg.Backend == manifest.BackendToolchain && manifest.IsExactToolchainVersion(pkg.Tool, pkg.Tag))
}

// updateGate is the version-aware installed-state gate for --update. It
// returns the skip result, or nil when the update should be dispatched:
//
//   - missing: "not-installed" (update never installs fresh; force cannot
//     override this).
//   - foreign (on the host, but not installed by dotf): "foreign", unless
//     forced — updating would put a second copy beside one a package manager
//     or another route owns.
//   - current and pinned by its receipt (see pinnedByReceipt): "up-to-date",
//     unless forced — the receipt already matches the pin, so there is
//     nothing to download.
//
// Outdated and unknown (receipt-less, predating receipts) packages, and
// packages whose backend has no version to compare, are dispatched. A probe error never skips (the flaky-probe rule).
func updateGate(engine *backend.Engine, pkg manifest.Package, info platform.Info, force bool) (*installResult, backend.InstallState) {
	ps, err := engine.State(pkg, info)
	if err != nil {
		return nil, ""
	}
	res := installResult{name: pkg.Name, backend: pkg.Backend}
	switch {
	case !ps.State.Present():
		res.status = "not-installed"
	case ps.State == backend.StateForeign && !force:
		res.status = "foreign"
		res.err = errors.New("installed outside dotf's install location; rerun with --force to replace it with the manifest version")
	case ps.State == backend.StateCurrent && pinnedByReceipt(pkg) && !force:
		res.status = "up-to-date"
	default:
		return nil, ps.State
	}
	return &res, ps.State
}

// actionSuccessStatus is the result status for a successful dispatch of action.
func actionSuccessStatus(action backend.Action) string {
	switch action {
	case backend.ActionUpdate:
		return "updated"
	case backend.ActionRemove:
		return "removed"
	case backend.ActionAdopt:
		return "adopted"
	default:
		return "ok"
	}
}

// installOpts holds the parsed flag values for `dotf install`.
type installOpts struct {
	manifest string
	dryRun   bool
	force    bool
	update   bool
	remove   bool
	adopt    bool
	desktop  bool
	all      bool
	jsonOut  bool
	intents  multiFlag
	only     multiFlag
	with     multiFlag
	skip     multiFlag
}

// setInstallFlags registers install's flags on fs and returns the opts pointer
// they parse into. It is the single source of truth for install's flag surface:
// runInstall calls it before fs.Parse, and the help renderer calls it on a
// throwaway flagset to print the Flags section (DRY — no re-typed usage text).
func setInstallFlags(fs *flag.FlagSet) *installOpts {
	o := &installOpts{}
	fs.StringVar(&o.manifest, "manifest", "", manifestFlagUsage)
	fs.BoolVar(&o.dryRun, "dry-run", false, "print the install plan without executing")
	fs.BoolVar(&o.force, "force", false, "reinstall packages even when already installed; with --update, also replace foreign and up-to-date installs (uv, pipx and mise get their own --force)")
	fs.BoolVar(&o.update, "update", false, "update the named package(s) in place (backend must support it)")
	fs.BoolVar(&o.remove, "remove", false, "remove the named package(s) (backend must support it)")
	fs.BoolVar(&o.adopt, "adopt", false, "verify receipt-less (unknown) installs against their pin and record receipts without replacing binaries")
	fs.BoolVar(&o.desktop, "desktop", false, desktopFlagUsage)
	fs.Var(&o.intents, "intent", "install this intent's automatic members instead of the default set (repeatable)")
	fs.Var(&o.only, "only", "install only these named packages, independent of --intent (repeatable)")
	fs.Var(&o.with, "with", withFlagUsage)
	fs.BoolVar(&o.all, "all", false, installAllFlagUsage)
	fs.Var(&o.skip, "skip", "exclude these named packages after intent/only/with selection (repeatable)")
	fs.BoolVar(&o.jsonOut, "json", false, jsonFlagUsage)
	return o
}

// multiFlag collects a repeatable list flag (--intent, --only, --with, --skip,
// --platform). Each occurrence may also carry a comma-separated list, so
// "--only a --only b" and "--only a,b" are equivalent; values are trimmed and
// empty items dropped. A value with no items at all (--only "") is a usage
// error, so an empty shell variable cannot silently widen a selection to the
// default set.
type multiFlag []string

func (m *multiFlag) String() string {
	return strings.Join(*m, ",")
}

func (m *multiFlag) Set(value string) error {
	n := len(*m)
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			*m = append(*m, item)
		}
	}
	if len(*m) == n {
		return errors.New("empty value")
	}
	return nil
}

// validateIntents rejects user-typed --intent names that the manifest does not
// define. Without this gate a typo (--intent devs for dev) would be silently
// dropped by packagesForIntents, resolve to an empty package set, and exit 0 —
// silent success on a no-op. Only explicit user input goes through here; the
// the gaming opt-in append in resolveIntents stays tolerant.
func validateIntents(m *manifest.Manifest, intents []string) error {
	for _, intentName := range intents {
		if _, ok := m.Intents[intentName]; !ok {
			valid := make([]string, 0, len(m.Intents))
			for name := range m.Intents {
				valid = append(valid, name)
			}
			sort.Strings(valid)
			return fmt.Errorf("unknown intent %q; manifest defines: %s", intentName, strings.Join(valid, ", "))
		}
	}
	return nil
}

// packagesForInstall returns install's base selection. With --intent flags it
// is those intents' packages. With none, bare install selects the same default
// set as bare `apply --headless` (the default intents' automatic members), and
// --all widens that to every manifest package, opt-in intents included.
func packagesForInstall(m *manifest.Manifest, intents []string, all bool) []manifest.Package {
	if len(intents) > 0 {
		return packagesForIntents(m, intents)
	}
	if all {
		return m.Packages
	}
	return packagesForIntents(m, resolveIntents(m, applyOptions{}))
}

// packagesForIntents returns packages referenced by the selected intents in
// manifest order, deduplicated. An empty intent selection returns no packages.
func packagesForIntents(m *manifest.Manifest, intents []string) []manifest.Package {
	names := make(map[string]struct{})
	for _, intentName := range intents {
		intent, ok := m.Intents[intentName]
		if !ok {
			continue
		}
		// Automatic members only: an intent's optional members are offered,
		// not installed, unless asked for by name.
		for _, name := range intent.Packages {
			names[name] = struct{}{}
		}
	}

	out := make([]manifest.Package, 0, len(names))
	for _, pkg := range m.Packages {
		if _, ok := names[pkg.Name]; ok {
			out = append(out, pkg)
		}
	}
	return out
}

// filterPackages narrows a package set with the package-level --only/--skip
// flags so a single tool can be provisioned or verified in isolation (#42). Its
// semantics, in order:
//
//   - Validate: every name in only and in skip must name a package the manifest
//     declares (m.Packages). The first unknown name is a usage error listing the
//     valid set — mirroring validateIntents — and maps to exit code 2 at the
//     call sites.
//   - Select: when only is non-empty, the base set becomes exactly the manifest
//     packages whose Name is in only (manifest order, deduped), REPLACING the
//     passed-in intent-derived pkgs entirely — this is the "--only selects
//     independent of --intent" contract. Otherwise the base set is pkgs.
//   - Skip: any package whose Name is in skip is then removed from the base set.
//   - Requires: the prerequisites of what survived the skip are added and
//     ordered dependency-first. A prerequisite reached only through a skipped
//     package is therefore not selected, while skipping a prerequisite of a
//     surviving package fails closed.
//
// The result may be empty; an empty set is a valid "nothing to do" outcome, not
// an error.
//
// filterPackages is the host-independent form: every selected package counts as
// applicable, so dotf lock pins every prerequisite regardless of the current
// host.
func filterPackages(m *manifest.Manifest, pkgs []manifest.Package, only, skip []string) ([]manifest.Package, error) {
	return filterPackagesForAction(m, pkgs, only, skip, backend.ActionInstall, nil)
}

// filterPackagesForHost is the host-aware install-action filter used by dotf
// apply and apply --dry-run: Requires are followed only from packages whose
// static host gates (backend.HostAllows) admit info. The backend/package-manager
// check is deliberately not used — apply re-detects the package manager after
// filtering. dotf install calls filterPackagesForAction with hostApplies
// directly, because it carries its own action (install/update/remove).
func filterPackagesForHost(m *manifest.Manifest, pkgs []manifest.Package, only, skip []string, info platform.Info) ([]manifest.Package, error) {
	return filterPackagesForAction(m, pkgs, only, skip, backend.ActionInstall, hostApplies(info))
}

// hostApplies returns the filterPackagesForAction applicability predicate for
// info.
func hostApplies(info platform.Info) func(manifest.Package) bool {
	return func(pkg manifest.Package) bool { return backend.HostAllows(pkg, info) }
}

// filterPackagesForAction implements the filterPackages semantics for action.
// Requires are expanded and ordered only for backend.ActionInstall; other
// actions return the validated, selected, skipped set unexpanded.
//
// applies decides whose Requires are followed. A nil applies treats every
// package as applicable. Otherwise a selected package it rejects (e.g. an
// arm64-gated platform sibling on x86_64) stays in the result — it reports as
// not-applicable later — but its Requires are neither expanded nor visited:
// it pulls in no prerequisite, does not fail closed on an excluded or missing
// one, and is not checked for prerequisite cycles through it.
func filterPackagesForAction(m *manifest.Manifest, pkgs []manifest.Package, only, skip []string, action backend.Action, applies func(manifest.Package) bool) ([]manifest.Package, error) {
	if err := validatePackageNames(m, only); err != nil {
		return nil, err
	}
	if err := validatePackageNames(m, skip); err != nil {
		return nil, err
	}

	only, skip = withPlatformSiblings(m, only), withPlatformSiblings(m, skip)
	base := pkgs
	if len(only) > 0 {
		base = packagesByName(m, only)
	}

	// Skip before expanding prerequisites, so one pulled in only by a skipped
	// package does not outlive it.
	excluded := make(map[string]bool)
	for _, name := range skip {
		excluded[name] = true
	}
	base = slices.DeleteFunc(slices.Clone(base), func(pkg manifest.Package) bool { return excluded[pkg.Name] })

	// Expand explicit manifest prerequisites, not backend-specific guesses, and
	// only from packages that apply to this host.
	followsRequires := func(pkg manifest.Package) bool { return applies == nil || applies(pkg) }
	selected := make(map[string]bool)
	for _, pkg := range base {
		selected[pkg.Name] = true
	}
	for changed := action == backend.ActionInstall; changed; {
		changed = false
		for _, pkg := range m.Packages {
			if selected[pkg.Name] && followsRequires(pkg) {
				for _, dep := range pkg.Requires {
					if !selected[dep] {
						selected[dep] = true
						changed = true
					}
				}
			}
		}
	}
	if len(selected) > len(base) {
		base = nil
		for _, pkg := range m.Packages {
			if selected[pkg.Name] {
				base = append(base, pkg)
			}
		}
	}
	var out []manifest.Package
	byName := make(map[string]manifest.Package)
	for _, pkg := range base {
		if !excluded[pkg.Name] {
			out = append(out, pkg)
			byName[pkg.Name] = pkg
		}
	}
	if action != backend.ActionInstall {
		return out, nil
	}
	// Stable dependency-first order; cycles and omitted prerequisites of an
	// applicable package fail closed. A non-applicable package is emitted
	// without visiting its Requires, so a cycle that passes through it is not
	// detected here; manifest.Validate rejects every requires cycle
	// host-independently at load, and this check stays as defense in depth.
	var ordered []manifest.Package
	state := make(map[string]int)
	var visit func(string) error
	visit = func(name string) error {
		if state[name] == 2 {
			return nil
		}
		if state[name] == 1 {
			return fmt.Errorf("package prerequisite cycle at %q", name)
		}
		pkg, ok := byName[name]
		if !ok {
			return fmt.Errorf("required package %q excluded or missing", name)
		}
		if !followsRequires(pkg) {
			state[name] = 2
			ordered = append(ordered, pkg)
			return nil
		}
		state[name] = 1
		for _, dep := range pkg.Requires {
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[name] = 2
		ordered = append(ordered, pkg)
		return nil
	}
	for _, pkg := range out {
		if err := visit(pkg.Name); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}

// validatePackageNames rejects any name the manifest does not declare as a
// package. It mirrors validateIntents: the first unknown name errors with the
// sorted set of valid package names, so a --only/--skip typo fails clearly
// instead of silently selecting nothing. Empty input passes.
func validatePackageNames(m *manifest.Manifest, names []string) error {
	if len(names) == 0 {
		return nil
	}
	known := make(map[string]struct{}, len(m.Packages))
	for _, pkg := range m.Packages {
		known[pkg.Name] = struct{}{}
	}
	for _, name := range names {
		if _, ok := known[name]; !ok {
			valid := make([]string, 0, len(m.Packages))
			for _, pkg := range m.Packages {
				valid = append(valid, pkg.Name)
			}
			sort.Strings(valid)
			return fmt.Errorf("unknown package %q; manifest defines: %s", name, strings.Join(valid, ", "))
		}
	}
	return nil
}

// withPlatformSiblings adds the manifest.PlatformSiblingSuffixes siblings of
// each name the manifest declares
// (exact suffix match only, so "claude" never pulls in "claude-desktop"). A
// logical tool split by backend shape into OS- or arch-gated entries
// (claude-desktop + -macos + -fedora, herdr + herdr-macos, obsidian +
// obsidian-arm64) is then selected — or skipped — by its one user-facing name;
// the OS/arch gates keep only the host's entry applicable. An explicit sibling
// name expands to nothing further.
func withPlatformSiblings(m *manifest.Manifest, names []string) []string {
	out := append([]string(nil), names...)
	for _, name := range names {
		for _, suffix := range manifest.PlatformSiblingSuffixes {
			for _, pkg := range m.Packages {
				if pkg.Name == name+suffix {
					out = append(out, pkg.Name)
					break
				}
			}
		}
	}
	return out
}

// packagesByName returns the manifest packages whose names appear in names, in
// manifest order and deduplicated. It backs dotf apply's guided path, where the
// user confirms an explicit package set in the TUI (tui.Selection.Packages)
// that must be honored verbatim — including an empty selection, which installs
// nothing.
func packagesByName(m *manifest.Manifest, names []string) []manifest.Package {
	want := make(map[string]struct{}, len(names))
	for _, name := range names {
		want[name] = struct{}{}
	}

	out := make([]manifest.Package, 0, len(want))
	for _, pkg := range m.Packages {
		if _, ok := want[pkg.Name]; ok {
			out = append(out, pkg)
		}
	}
	return out
}

// resolveRepoRoot returns DOTFILES_ROOT when set, otherwise walks upward from
// the working directory looking for manifest/packages.toml.
func resolveRepoRoot() string {
	if root := os.Getenv("DOTFILES_ROOT"); root != "" {
		return root
	}
	return findRepoRootFromCWD()
}

func findRepoRootFromCWD() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		candidate := filepath.Join(dir, "manifest", "packages.toml")
		if _, err := os.Stat(candidate); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// printInstallDryRun writes the would-apply package set as greppable key=value
// lines to stdout without mutating the host. The leading action= line reflects
// the lifecycle verb (install|update|remove|adopt) so the plan is unambiguous. pkgs
// is already applicability-filtered; the names that filter excluded go on a
// single plan.not-applicable= line, matching apply's preview.
func printInstallDryRun(stdout io.Writer, engine *backend.Engine, action backend.Action, pkgs []manifest.Package, notApplicable []string) error {
	names := make([]string, len(pkgs))
	for i, pkg := range pkgs {
		names[i] = pkg.Name
	}

	lines := []string{
		fmt.Sprintf("action=%s", action),
		"dry-run=true",
		fmt.Sprintf("packages=%s", strings.Join(names, ",")),
	}

	byBackend := groupPackagesByBackendSlice(pkgs)
	for _, backendName := range sortedBackendKeys(byBackend) {
		lines = append(lines, fmt.Sprintf("plan.%s=%s", backendName, strings.Join(byBackend[backendName], ",")))
	}
	if len(notApplicable) > 0 {
		lines = append(lines, "plan.not-applicable="+strings.Join(notApplicable, ","))
	}
	// Install/update skip these at run time (system-provided); say so up front.
	if action != backend.ActionRemove {
		var provided []string
		for _, pkg := range pkgs {
			if _, ok := engine.SystemProvider(pkg); ok {
				provided = append(provided, pkg.Name)
			}
		}
		if len(provided) > 0 {
			sort.Strings(provided)
			lines = append(lines, "skip.system-provided="+strings.Join(provided, ","))
		}
	}

	_, err := io.WriteString(stdout, strings.Join(lines, "\n")+"\n")
	return err
}

// groupPackagesByBackendSlice groups package names by backend without a
// manifest lookup — the caller already holds the selected Package records.
func groupPackagesByBackendSlice(pkgs []manifest.Package) map[string][]string {
	groups := make(map[string][]string)
	for _, pkg := range pkgs {
		backendName := string(pkg.Backend)
		groups[backendName] = append(groups[backendName], pkg.Name)
	}
	return groups
}

// printInstallResults writes per-backend result lines to stdout in sorted
// backend order. Each line lists package outcomes as name:status pairs.
func printInstallResults(stdout io.Writer, results []installResult) error {
	byBackend := make(map[string][]string)
	for _, res := range results {
		backendName := string(res.backend)
		byBackend[backendName] = append(byBackend[backendName], res.name+":"+res.status)
	}

	keys := sortedBackendKeys(byBackend)
	lines := make([]string, 0, len(keys))
	for _, backendName := range keys {
		sort.Strings(byBackend[backendName])
		lines = append(lines, fmt.Sprintf("result.%s=%s", backendName, strings.Join(byBackend[backendName], ",")))
	}

	if len(lines) == 0 {
		return nil
	}

	_, err := io.WriteString(stdout, strings.Join(lines, "\n")+"\n")
	return err
}

// printInstallSummary writes an aggregate count and per-failure diagnostics
// to stderr. Platform-inapplicable, already-installed, and no-op skip
// (already-absent/not-installed/system-provided) packages are counted in their own buckets so
// they are never reported as succeeded or failed. The succeeded bucket spans the
// action success statuses (ok/updated/removed/adopted).
func printInstallSummary(stderr io.Writer, results []installResult) {
	var failed, succeeded, notApplicable, alreadyInstalled, skipped int
	var failures, notes, systemProvided []installResult
	for _, res := range results {
		switch res.status {
		case "failed":
			failed++
			failures = append(failures, res)
		case "not-applicable":
			notApplicable++
		case "already-installed":
			alreadyInstalled++
		case "already-absent", "not-installed", "up-to-date":
			skipped++
		case "foreign", "unsupported", "mismatch", "outdated":
			skipped++
			notes = append(notes, res)
		case "system-provided":
			skipped++
			systemProvided = append(systemProvided, res)
		default: // ok, updated, removed, adopted
			succeeded++
		}
	}

	_, _ = fmt.Fprintf(stderr, "%s: install summary: total=%d succeeded=%d already-installed=%d skipped=%d not-applicable=%d failed=%d\n",
		progName, len(results), succeeded, alreadyInstalled, skipped, notApplicable, failed)

	sort.Slice(failures, func(i, j int) bool {
		return failures[i].name < failures[j].name
	})
	for _, res := range failures {
		_, _ = fmt.Fprintf(stderr, "%s: %s: %v\n", progName, res.name, res.err)
	}
	sort.Slice(notes, func(i, j int) bool {
		return notes[i].name < notes[j].name
	})
	for _, res := range notes {
		_, _ = fmt.Fprintf(stderr, "%s: %s: skipped (%s): %v\n", progName, res.name, res.status, res.err)
	}
	sort.Slice(systemProvided, func(i, j int) bool {
		return systemProvided[i].name < systemProvided[j].name
	})
	for _, res := range systemProvided {
		_, _ = fmt.Fprintf(stderr, "%s: %s: skipped (system-provided): %s\n", progName, res.name, res.reason)
	}
	printNotApplicableReasons(stderr, results)
}

func installExitCode(results []installResult) int {
	for _, res := range results {
		if res.status == "failed" {
			return 1
		}
	}
	return 0
}
