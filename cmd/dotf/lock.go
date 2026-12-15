package main

import (
	"bytes"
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
)

// lockOpts holds the parsed flag values for `dotf lock`.
type lockOpts struct {
	manifest  string
	lock      string
	only      multiFlag
	skip      multiFlag
	platforms multiFlag
	check     bool
	dryRun    bool
	jsonOut   bool
}

// setLockFlags registers lock's flags on fs and returns the opts pointer they
// parse into. It is the single source of truth for lock's flag surface: runLock
// calls it before fs.Parse, and the help/completion renderers call it on a
// throwaway flagset to derive the Flags section and completions (DRY).
func setLockFlags(fs *flag.FlagSet) *lockOpts {
	o := &lockOpts{}
	fs.StringVar(&o.manifest, "manifest", "", manifestFlagUsage)
	fs.StringVar(&o.lock, "lock", "", "path to the output lock file, overriding the manifest's sibling dotf.lock")
	fs.Var(&o.only, "only", "lock only these named packages, independent of class (repeatable)")
	fs.Var(&o.skip, "skip", "exclude these named packages after selection (repeatable)")
	fs.Var(&o.platforms, "platform", "additional os/arch target to lock beyond the host (repeatable)")
	fs.BoolVar(&o.check, "check", false, "re-resolve and diff against the committed lock without writing; exit 1 on drift")
	fs.BoolVar(&o.dryRun, "dry-run", false, "print the resolved artifacts without writing the lock")
	fs.BoolVar(&o.jsonOut, "json", false, jsonFlagUsage)
	return o
}

// lockFailure records a single per-(package, target) resolution failure so the
// run can collect and summarize them non-fatally instead of wedging on one dead
// asset URL.
type lockFailure struct {
	name   string
	target string
	err    error
}

// runLock resolves every pinnable package for the target platform(s), records
// their frozen checksums, and writes/checks/prints manifest/dotf.lock. Non-
// pinnable packages (rolling/managed) are silently excluded. Per-package
// resolution failures are non-fatal; the run exits 1 if any failed (or, with
// --check, on drift).
func runLock(args []string, stdout, stderr io.Writer, r exec.Runner) int {
	fs := flag.NewFlagSet("lock", flag.ContinueOnError)
	fs.SetOutput(stderr)

	o := setLockFlags(fs)
	noUserConfig := setNoUserConfigFlag(fs)

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if rejectStrayArgs(fs, "lock", stderr) {
		return 2
	}

	// A scoped check would compare a filtered resolution against the full
	// committed lock and always report false drift, so the combination is a
	// usage error rather than a silently-wrong result.
	if o.check && (len(o.only) > 0 || len(o.skip) > 0) {
		_, _ = fmt.Fprintf(stderr, "%s: --check cannot be combined with --only/--skip\n", progName)
		return 2
	}

	m, err := manifest.Resolve(o.manifest, os.Getenv("DOTF_MANIFEST"), dotfiles.ManifestFS,
		manifestOverlayOptions(noUserConfigEnabled(*noUserConfig), stderr))
	if err != nil {
		return reportErr(stderr, err)
	}

	// --check verifies the committed lock as a whole, so it resolves every
	// target the lock already records (plus any --platform) instead of only the
	// host: a host-only resolution diffed against a multi-OS lock always reports
	// the other targets as removed, i.e. false drift on every machine.
	var committed *lockfile.Lock
	if o.check {
		outPath, err := lockOutputPath(o, resolveRepoRoot())
		if err != nil {
			return reportErr(stderr, err)
		}
		if committed, err = readCommittedLock(outPath); err != nil {
			return reportErr(stderr, err)
		}
	}

	targets, err := lockTargets(r, o.platforms, committed)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", progName, err)
		return 2
	}

	pkgs, err := filterPackages(m, m.Packages, o.only, o.skip)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", progName, err)
		return 2
	}

	// A nil lock: resolution downloads and hashes fresh, so no lock is consulted.
	engine := backend.Default(r, nil, resolveRepoRoot(), nil)

	lock, fallbacks, failures := resolveLock(engine, pkgs, targets, agnosticPins(committed))
	printLockSummary(stderr, lock, failures)
	failed := len(failures) > 0

	switch {
	case o.check:
		return runLockCheck(stdout, stderr, o, committed, lock, refreshCommand(targets, fallbacks), failed)
	case o.jsonOut:
		// --json wins the output format even when --dry-run is also set (both are
		// no-write): the documented `dotf lock --dry-run --json` must emit JSON.
		if err := writeJSON(stdout, buildLockReport(lock)); err != nil {
			return reportErr(stderr, err)
		}
		return lockExit(failed)
	case o.dryRun:
		if err := writeLockText(stdout, lock, true); err != nil {
			return reportErr(stderr, err)
		}
		return lockExit(failed)
	}

	outPath, err := lockOutputPath(o, resolveRepoRoot())
	if err != nil {
		return reportErr(stderr, err)
	}
	if err := writeLockFile(outPath, lock); err != nil {
		return reportErr(stderr, err)
	}
	if err := writeLockText(stdout, lock, false); err != nil {
		return reportErr(stderr, err)
	}
	_, _ = fmt.Fprintf(stderr, "%s: wrote %s\n", progName, outPath)
	return lockExit(failed)
}

// resolveLock resolves each pinnable package for every target into a Lock,
// collecting per-target failures. A package that resolves no artifact at all
// (every target failed) carries no lock entry. Artifacts are deduplicated by
// (os, arch) so a platform-agnostic script-url pin records a single entry even
// across multiple targets.
//
// agnostic names the packages the committed lock holds as platform-agnostic
// pins (--check only). Such a pin records no os/arch, so the target matrix
// derived from the lock may miss the OS its gates allow (a macOS-only checksummed
// script-url in a lock whose only per-platform targets are Debian). When none of
// targets applies, it is resolved under the first canonical lock target that
// does: its checksum is the same on every platform. Those fallback targets are
// returned so a drift hint can name them.
func resolveLock(engine *backend.Engine, pkgs []manifest.Package, targets []platform.Info, agnostic map[string]bool) (*lockfile.Lock, []platform.Info, []lockFailure) {
	lock := &lockfile.Lock{Version: lockfile.Version}
	var fallbacks []platform.Info
	var failures []lockFailure

	for _, pkg := range pkgs {
		if !lockfile.Pinnable(pkg) {
			continue
		}
		lp := lockfile.LockedPackage{
			Name:    pkg.Name,
			Backend: string(pkg.Backend),
			Tag:     pkg.Tag,
			URL:     pkg.URL,
		}
		pkgTargets := applicableTargets(engine, pkg, targets)
		if len(pkgTargets) == 0 && agnostic[pkg.Name] {
			if t, ok := firstApplicableLockTarget(engine, pkg); ok {
				pkgTargets = []platform.Info{t}
				fallbacks = appendTarget(fallbacks, t)
			}
		}
		for _, target := range pkgTargets {
			art, err := engine.Resolve(pkg, target)
			if err != nil {
				failures = append(failures, lockFailure{name: pkg.Name, target: platformToken(target), err: err})
				continue
			}
			lp.Artifacts = appendArtifact(lp.Artifacts, art)
		}
		if len(lp.Artifacts) == 0 {
			continue
		}
		lock.Packages = append(lock.Packages, lp)
	}

	return lock, fallbacks, failures
}

// applicableTargets returns the targets pkg may resolve for. Lock resolution
// is not a running desktop session, so it honors explicit OS/architecture
// restrictions without the graphical-session gate. A target whose
// applicability check errors is kept, so Resolve reports the failure.
func applicableTargets(engine *backend.Engine, pkg manifest.Package, targets []platform.Info) []platform.Info {
	candidate := pkg
	candidate.RequiresDesktop = false
	var out []platform.Info
	for _, target := range targets {
		if ok, err := engine.Applicable(candidate, target); err == nil && !ok {
			continue
		}
		out = append(out, target)
	}
	return out
}

// firstApplicableLockTarget returns the first canonical lock target (every
// lockable OS on amd64, then arm64) that pkg's gates allow.
func firstApplicableLockTarget(engine *backend.Engine, pkg manifest.Package) (platform.Info, bool) {
	var all []platform.Info
	for _, arch := range []platform.Arch{platform.ArchX86_64, platform.ArchARM64} {
		for _, os := range lockOSes {
			all = append(all, lockTarget(os, arch))
		}
	}
	candidate := pkg
	candidate.RequiresDesktop = false
	for _, t := range all {
		if ok, err := engine.Applicable(candidate, t); err == nil && ok {
			return t, true
		}
	}
	return platform.Info{}, false
}

// agnosticPins returns the names of the packages lock records only as
// platform-agnostic artifacts (no os/arch). Nil for a nil lock.
func agnosticPins(lock *lockfile.Lock) map[string]bool {
	if lock == nil {
		return nil
	}
	out := map[string]bool{}
	for _, p := range lock.Packages {
		agnostic := len(p.Artifacts) > 0
		for _, a := range p.Artifacts {
			if a.OS != "" || a.Arch != "" {
				agnostic = false
				break
			}
		}
		if agnostic {
			out[p.Name] = true
		}
	}
	return out
}

// appendArtifact appends a to arts, replacing any existing artifact with the
// same (os, arch) so re-resolving a platform-agnostic pin across targets keeps
// a single entry.
func appendArtifact(arts []lockfile.Artifact, a lockfile.Artifact) []lockfile.Artifact {
	for i, existing := range arts {
		if existing.OS == a.OS && existing.Arch == a.Arch {
			arts[i] = a
			return arts
		}
	}
	return append(arts, a)
}

// lockTargets returns the resolution target matrix. When committed is nil (a
// write, --dry-run or --json run) it is the host first, then each explicit
// --platform os/arch (host-only is the default because you can only checksum
// an asset you can download). When committed is non-nil (--check) it is every
// os/arch the committed lock records, then each --platform, so the check
// re-resolves exactly what the lock claims; it falls back to the host only
// when the lock records no per-platform artifact (missing, empty, or only
// platform-agnostic pins). Duplicate targets are dropped.
//
// Every target, the host included, is the canonical lockTarget for its
// os/arch, so the same targets resolve to the same lock on any machine and a
// check never drifts just because it runs on a different host than the write.
func lockTargets(r exec.Runner, platforms []string, committed *lockfile.Lock) ([]platform.Info, error) {
	var tokens []string
	if committed != nil {
		tokens = committedTargets(committed)
	}
	var targets []platform.Info
	if len(tokens) == 0 {
		host := platform.Detect(r)
		targets = append(targets, lockTarget(host.OS, host.Arch))
	}
	for _, tok := range tokens {
		info, err := parsePlatform(tok)
		if err != nil {
			return nil, fmt.Errorf("committed lock target: %w", err)
		}
		targets = appendTarget(targets, info)
	}
	for _, p := range platforms {
		info, err := parsePlatform(p)
		if err != nil {
			return nil, err
		}
		targets = appendTarget(targets, info)
	}
	return targets, nil
}

// lockTarget is the canonical resolution target for os/arch: the OS's native
// package manager (so a .deb or .rpm pkg-url pin applies to its debian or
// redhat target) and no host-only facet. The lock records only os/arch, so a
// facet the token cannot carry (Omarchy, Linuxbrew as the primary manager)
// must not shape what gets locked, or the lock would depend on the writing
// host. Omarchy hosts lock as plain arch, so manifest validation rejects a
// pinned package gated on os = "omarchy" (it could never be locked).
func lockTarget(os platform.OS, arch platform.Arch) platform.Info {
	return platform.Info{OS: os, Arch: arch, PkgMgr: platform.NativePkgMgr(os)}
}

// committedTargets returns the sorted, unique "os/arch" tokens of every
// per-platform artifact in lock. Platform-agnostic artifacts (no os/arch)
// contribute no target: they resolve identically under any target.
func committedTargets(lock *lockfile.Lock) []string {
	seen := map[string]bool{}
	var tokens []string
	for _, p := range lock.Packages {
		for _, a := range p.Artifacts {
			if a.OS == "" && a.Arch == "" {
				continue
			}
			tok := a.OS + "/" + a.Arch
			if !seen[tok] {
				seen[tok] = true
				tokens = append(tokens, tok)
			}
		}
	}
	sort.Strings(tokens)
	return tokens
}

// appendTarget appends info to targets unless an equal (os, arch) is present.
func appendTarget(targets []platform.Info, info platform.Info) []platform.Info {
	for _, t := range targets {
		if t.OS == info.OS && t.Arch == info.Arch {
			return targets
		}
	}
	return append(targets, info)
}

// lockOSes is the set of OS values a --platform (or a committed lock target)
// may name: every detected platform OS except unknown.
var lockOSes = []platform.OS{
	platform.OSArch, platform.OSDebian, platform.OSLinux, platform.OSMacOS,
	platform.OSRedHat, platform.OSSUSE, platform.OSWindows, platform.OSWSL,
}

// parsePlatform parses an "os/arch" --platform value into a platform.Info.
func parsePlatform(s string) (platform.Info, error) {
	parts := strings.SplitN(s, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return platform.Info{}, fmt.Errorf("invalid --platform %q, want os/arch", s)
	}
	arch := platform.Arch(parts[1])
	switch parts[1] {
	case "amd64":
		arch = platform.ArchX86_64
	case "aarch64":
		arch = platform.ArchARM64
	}
	if arch != platform.ArchX86_64 && arch != platform.ArchARM64 && arch != platform.ArchARM {
		return platform.Info{}, fmt.Errorf("invalid --platform arch %q, want x86_64/amd64, arm64/aarch64 or arm", parts[1])
	}
	osName := platform.OS(parts[0])
	if !slices.Contains(lockOSes, osName) {
		names := make([]string, len(lockOSes))
		for i, v := range lockOSes {
			names[i] = string(v)
		}
		return platform.Info{}, fmt.Errorf("invalid --platform os %q, want one of %s", parts[0], strings.Join(names, ", "))
	}
	return lockTarget(osName, arch), nil
}

// platformToken renders a target as the "os/arch" token used in failure
// diagnostics, matching the release tokens recorded in the lock.
func platformToken(info platform.Info) string {
	return string(info.OS) + "/" + info.Arch.ReleaseArch()
}

// lockOutputPath resolves where the lock is written or checked, with the same
// precedence install/apply/setup/status read it (lockfile.ResolvePath): the
// --lock override, then the dotf.lock sibling of --manifest, then of
// $DOTF_MANIFEST, and only for the embedded default manifest the
// manifest/dotf.lock under the repo root. Erroring when repoRoot is empty there
// is correct — you cannot write into the embed.
func lockOutputPath(o *lockOpts, repoRoot string) (string, error) {
	if p := lockfile.ResolvePath(o.lock, o.manifest, os.Getenv("DOTF_MANIFEST")); p != "" {
		return p, nil
	}
	if repoRoot == "" {
		return "", errors.New("could not locate the dotfiles repo root (set DOTFILES_ROOT) to write manifest/dotf.lock")
	}
	return filepath.Join(repoRoot, "manifest", "dotf.lock"), nil
}

// writeLockFile renders lock to deterministic TOML and writes it to path,
// creating the parent directory if needed.
func writeLockFile(path string, lock *lockfile.Lock) error {
	buf, err := canonicalLock(lock)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create lock directory: %w", err)
	}
	if err := os.WriteFile(path, []byte(buf), 0o644); err != nil {
		return fmt.Errorf("write %q: %w", path, err)
	}
	return nil
}

// runLockCheck diffs the re-resolved lock against the committed one (already
// read by runLock) without writing, exiting 1 on drift. It is the freshness gate
// for manifest/dotf.lock, which no dependency bot manages; CI runs it in go.yml.
// Both sides are normalized through canonicalLock so cosmetic formatting never
// triggers false drift.
func runLockCheck(stdout, stderr io.Writer, o *lockOpts, committed, resolved *lockfile.Lock, refresh string, failed bool) int {
	// A resolution failure means we could not compute the fresh lock, so we
	// cannot honestly claim the committed lock is stale. Report a distinct error
	// verdict (the per-failure diagnostics were already printed to stderr) rather
	// than misattributing a dead URL as drift.
	if failed {
		_, _ = io.WriteString(stdout, "check=error\n")
		return lockExit(failed)
	}

	want, err := canonicalLock(resolved)
	if err != nil {
		return reportErr(stderr, err)
	}
	got, err := canonicalLock(committed)
	if err != nil {
		return reportErr(stderr, err)
	}

	if want != got {
		_, _ = io.WriteString(stdout, "check=drift\n")
		_, _ = fmt.Fprintf(stderr, "%s: dotf.lock is stale; run `%s` to refresh %s\n",
			progName, refresh, lockPathForMessage(o))
		return 1
	}

	_, _ = io.WriteString(stdout, "check=current\n")
	return lockExit(failed)
}

// refreshCommand renders the `dotf lock` invocation that rewrites the lock for
// every target --check resolved: the committed targets, any --platform, and the
// fallback targets that kept gated platform-agnostic pins, so following the
// hint preserves the coverage that was checked.
func refreshCommand(targets, fallbacks []platform.Info) string {
	all := append(append([]platform.Info(nil), targets...), fallbacks...)
	var uniq []platform.Info
	for _, t := range all {
		uniq = appendTarget(uniq, t)
	}
	cmd := "dotf lock"
	for _, t := range uniq {
		cmd += " --platform " + platformToken(t)
	}
	return cmd
}

// lockPathForMessage names the checked lock path for diagnostics, falling back
// to the repo-relative default when it cannot be resolved.
func lockPathForMessage(o *lockOpts) string {
	if p, err := lockOutputPath(o, resolveRepoRoot()); err == nil {
		return p
	}
	return "manifest/dotf.lock"
}

// readCommittedLock parses the committed lock at path. A missing file yields an
// empty &Lock{Version} (drift against a non-empty resolution); a malformed file
// is a hard error.
func readCommittedLock(path string) (*lockfile.Lock, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return &lockfile.Lock{Version: lockfile.Version}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	return lockfile.Parse(f)
}

// canonicalLock renders lock to its deterministic TOML string, the normal form
// used for both writing and drift comparison.
func canonicalLock(lock *lockfile.Lock) (string, error) {
	var buf bytes.Buffer
	if err := lockfile.Write(&buf, lock); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// writeLockText writes the resolved lock as greppable key=value lines: a
// comma-joined locked= list and one artifact.<name>.<os/arch>=<sha256> line per
// artifact (the platform token is "any" for a platform-agnostic pin). dryRun
// prepends a dry-run=true marker.
func writeLockText(w io.Writer, lock *lockfile.Lock, dryRun bool) error {
	pkgs := sortedLockedPackages(lock)

	var lines []string
	if dryRun {
		lines = append(lines, "dry-run=true")
	}

	names := make([]string, len(pkgs))
	for i, p := range pkgs {
		names[i] = p.Name
	}
	lines = append(lines, "locked="+strings.Join(names, ","))

	for _, p := range pkgs {
		for _, a := range sortedArtifacts(p) {
			lines = append(lines, fmt.Sprintf("artifact.%s.%s=%s", p.Name, artifactPlatform(a), a.SHA256))
		}
	}

	_, err := io.WriteString(w, strings.Join(lines, "\n")+"\n")
	return err
}

// buildLockReport builds the --json report from lock in deterministic order.
func buildLockReport(lock *lockfile.Lock) lockReport {
	pkgs := sortedLockedPackages(lock)
	rep := lockReport{Command: "lock", Packages: make([]lockedPackageReport, 0, len(pkgs))}
	for _, p := range pkgs {
		arts := sortedArtifacts(p)
		rows := make([]artifactReport, len(arts))
		for i, a := range arts {
			rows[i] = artifactReport{OS: a.OS, Arch: a.Arch, Asset: a.Asset, Binary: a.Binary, SHA256: a.SHA256}
		}
		rep.Packages = append(rep.Packages, lockedPackageReport{
			Name: p.Name, Backend: p.Backend, Tag: p.Tag, URL: p.URL, Artifacts: rows,
		})
	}
	return rep
}

// sortedLockedPackages returns lock's packages sorted by name (a copy).
func sortedLockedPackages(lock *lockfile.Lock) []lockfile.LockedPackage {
	pkgs := append([]lockfile.LockedPackage(nil), lock.Packages...)
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].Name < pkgs[j].Name })
	return pkgs
}

// sortedArtifacts returns p's artifacts sorted by os then arch (a copy).
func sortedArtifacts(p lockfile.LockedPackage) []lockfile.Artifact {
	arts := append([]lockfile.Artifact(nil), p.Artifacts...)
	sort.Slice(arts, func(i, j int) bool {
		if arts[i].OS != arts[j].OS {
			return arts[i].OS < arts[j].OS
		}
		return arts[i].Arch < arts[j].Arch
	})
	return arts
}

// artifactPlatform renders an artifact's platform token for greppable output:
// "os/arch", or "any" for a platform-agnostic pin.
func artifactPlatform(a lockfile.Artifact) string {
	if a.OS == "" && a.Arch == "" {
		return "any"
	}
	return a.OS + "/" + a.Arch
}

// printLockSummary writes an aggregate count and per-failure diagnostics to
// stderr, mirroring install's summary discipline.
func printLockSummary(stderr io.Writer, lock *lockfile.Lock, failures []lockFailure) {
	sort.Slice(failures, func(i, j int) bool {
		if failures[i].name != failures[j].name {
			return failures[i].name < failures[j].name
		}
		return failures[i].target < failures[j].target
	})

	artifacts := 0
	for _, p := range lock.Packages {
		artifacts += len(p.Artifacts)
	}

	_, _ = fmt.Fprintf(stderr, "%s: lock summary: packages=%d artifacts=%d failed=%d\n",
		progName, len(lock.Packages), artifacts, len(failures))
	for _, f := range failures {
		_, _ = fmt.Fprintf(stderr, "%s: %s (%s): %v\n", progName, f.name, f.target, f.err)
	}
}

// lockExit maps the soft-failure flag to an exit code (1 when any per-package
// resolution failed, else 0).
func lockExit(failed bool) int {
	if failed {
		return 1
	}
	return 0
}
