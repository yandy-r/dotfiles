// Package selfupdate discovers the latest (or a pinned) published dotf release,
// verifies its tar.gz against the release checksums.txt with the SAME SHA-256
// contract bootstrap.sh uses, and atomically replaces the running binary,
// keeping the old one as dotf.prev for Rollback. It is scoped to
// the dotf binary only — it never resolves the manifest or touches
// manifest-declared tools (issue #53).
package selfupdate

import (
	"errors"
	"fmt"

	"github.com/yandy-r/dotfiles/internal/httpx"
	"github.com/yandy-r/dotfiles/internal/platform"
	"github.com/yandy-r/dotfiles/internal/version"
)

// defaultRepo is the release source. Releases are published to github by
// GoReleaser (.goreleaser.yml release.github), so self-update targets
// github.com/yandy-r/dotfiles regardless of the Forgejo origin remote.
const defaultRepo = "yandy-r/dotfiles"

// binaryName is the installed executable name, matching .goreleaser.yml
// builds.binary and the AssetName prefix.
const binaryName = "dotf"

// ChecksumsAsset is the release checksum sidecar filename. It MUST match
// .goreleaser.yml checksum.name_template and bootstrap.sh's "checksums.txt"
// literal (pinned by TestAssetNaming_MatchesBootstrap).
const ChecksumsAsset = "checksums.txt"

// httpDo is the GitHub REST seam (release-metadata calls, which need
// Accept/Authorization headers). Tests replace it to aim at an httptest.Server.
// The default bounds connect and idle time and honors Ctrl+C (see httpx).
var httpDo = httpx.Do

// ErrDevBuild is returned by Run on the actual replace path when the running
// binary's version is unparseable (the "dev" default) and --force was not
// given. --check and --dry-run are pure reports and never return it.
var ErrDevBuild = errors.New("self-update: current version is a dev build; re-run with --force to replace it anyway")

// ErrUnsupportedOS is returned when the host has no prebuilt release binary
// (windows, or an unknown OS). Windows in-place replacement is deferred; the
// bootstrap installer guards the same way.
var ErrUnsupportedOS = errors.New("self-update is not supported on this operating system (only linux and macOS have prebuilt binaries)")

// ErrInvalidVersion is returned when Options.Version is not a release version.
var ErrInvalidVersion = errors.New("invalid release version")

// Options controls a self-update run.
type Options struct {
	// Version pins the run to one release tag (vX.Y.Z, leading "v" optional)
	// instead of the latest. An older version is a deliberate downgrade and does
	// not need Force.
	Version string
	// Force replaces even when already current, newer, or an unparseable dev build.
	Force bool
	// DryRun resolves and reports the target without downloading or replacing.
	DryRun bool
	// Check reports the latest version and availability without any I/O beyond
	// the release-metadata query.
	Check bool
}

// Result is the outcome of a run, rendered by the command layer as key=value or
// JSON.
type Result struct {
	// Current is the running version.Version, leading-"v" normalized.
	Current string
	// Latest is the latest release tag, leading-"v" normalized. Empty on a pinned
	// run, which never looks it up.
	Latest string
	// Pinned is the release requested with Options.Version, leading-"v"
	// normalized; empty otherwise.
	Pinned string
	// Available reports whether Latest is strictly newer than Current, or, on a
	// pinned run, whether Pinned differs from Current. Always true when Current is
	// an unparseable dev build.
	Available bool
	// Asset is the resolved release asset name for this host.
	Asset string
	// Target is the resolved real path of the running binary (populated for
	// dry-run and the actual replace path; empty for --check).
	Target string
	// Previous is the path the replaced binary was kept at (empty when nothing
	// was replaced).
	Previous string
	// Updated reports whether an actual replace happened.
	Updated bool
}

// AssetName is the release asset filename for this host, e.g.
// "dotf_linux_amd64.tar.gz".
//
// It MUST stay in lockstep with two other consumers of the SAME naming
// convention, whose single source of truth is .goreleaser.yml:
//   - .goreleaser.yml archives.name_template ("dotf_{{ .Os }}_{{ .Arch }}") +
//     formats [tar.gz]
//   - bootstrap.sh's ASSET= line (search bootstrap.sh for `ASSET=`)
//
// TestAssetNaming_MatchesBootstrap pins this equality against bootstrap.sh in
// CI, so drift fails the build.
func AssetName(info platform.Info) string {
	return fmt.Sprintf("%s_%s_%s.tar.gz", binaryName, info.OS.ReleaseOS(), info.Arch.ReleaseArch())
}

// checkSupported fails on a host with no prebuilt release binary.
func checkSupported(info platform.Info) error {
	if releaseOS := info.OS.ReleaseOS(); releaseOS == "windows" || releaseOS == "" {
		return fmt.Errorf("%w (detected %q)", ErrUnsupportedOS, info.OS)
	}
	return nil
}

// resolveTag returns the release tag to act on: the pinned version when one is
// given, otherwise the latest release.
func resolveTag(repo, pin string) (string, error) {
	if pin == "" {
		return latestRelease(repo)
	}
	if _, _, _, _, err := parseVersion(pin); err != nil {
		return "", fmt.Errorf("self-update: %w %q: want vX.Y.Z", ErrInvalidVersion, pin)
	}
	return releaseByTag(repo, "v"+normalize(pin))
}

// Run discovers the latest release (or the pinned one), decides whether to act, and — unless Check
// or DryRun — verifies and atomically replaces the running binary. info supplies
// the os/arch tokens for the asset name. Windows/unknown hosts fail fast with
// ErrUnsupportedOS. On the replace path a dev build without Force yields
// ErrDevBuild; an already-current/newer build without Force is an idempotent
// no-op (Updated=false, nil error).
func Run(opts Options, info platform.Info) (Result, error) {
	if err := checkSupported(info); err != nil {
		return Result{}, err
	}

	repo := defaultRepo

	tag, err := resolveTag(repo, opts.Version)
	if err != nil {
		return Result{}, err
	}

	current := normalize(version.Version)
	wanted := normalize(tag)
	pinned := opts.Version != ""

	res := Result{Current: current, Asset: AssetName(info)}
	if pinned {
		res.Pinned = wanted
	} else {
		res.Latest = wanted
	}

	// A dev build has an unparseable core version; treat it as "an update is
	// available" but gate the actual replace behind --force.
	_, _, _, _, parseErr := parseVersion(current)
	isDev := parseErr != nil
	if isDev {
		res.Available = true
	} else {
		cmp, cmpErr := compareVersions(current, wanted)
		if cmpErr != nil {
			return res, fmt.Errorf("self-update: compare %q and %q: %w", current, wanted, cmpErr)
		}
		res.Available = cmp < 0
		if pinned {
			// Identity, not precedence: +build metadata does not affect precedence.
			res.Available = current != wanted
		}
	}

	// --check and --dry-run are pure reports: no download, no replace, exit 0 —
	// even on a dev build (only the actual replace path enforces ErrDevBuild).
	if opts.Check || opts.DryRun {
		if opts.DryRun {
			target, tErr := resolveUpdateTarget()
			if tErr != nil {
				return res, tErr
			}
			res.Target = target
		}
		return res, nil
	}

	if isDev && !opts.Force {
		return res, ErrDevBuild
	}

	// Already current (or newer than the latest) without --force: idempotent no-op.
	if !res.Available && !opts.Force {
		return res, nil
	}

	target, err := replaceBinary(repo, tag, info)
	res.Target = target
	if err != nil {
		return res, err
	}
	res.Previous = previousPath(target)
	res.Updated = true
	return res, nil
}
