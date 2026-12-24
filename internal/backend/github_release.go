package backend

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

type githubReleaseBackend struct {
	r          exec.Runner
	lock       *lockfile.Lock
	installDir func() (string, error)
	receipts   receiptStore
	hashCache  extractHashCache
}

// newGitHubReleaseBackend constructs the github-release backend. lock is
// nil-tolerant: a nil lock means the read/no-verification path, where Install
// falls back to the manifest's asset template and inline sha256.
func newGitHubReleaseBackend(r exec.Runner, lock *lockfile.Lock) *githubReleaseBackend {
	return &githubReleaseBackend{
		r:    r,
		lock: lock,
		installDir: func() (string, error) {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", fmt.Errorf("resolve home directory: %w", err)
			}
			return filepath.Join(home, ".local", "bin"), nil
		},
	}
}

// releaseTokens maps a platform.Info to the (os, arch) tokens that key a lock
// artifact and template a release asset. It is the SINGLE source used by both
// resolve (record) and Install (lookup) so the two never silently disagree on
// how a host maps to a locked entry.
func releaseTokens(info platform.Info) (osToken, archToken string) {
	return string(info.OS), info.Arch.ReleaseArch()
}

// Install downloads a verified GitHub release asset, extracts (or places) it,
// and puts the package binary on PATH (~/.local/bin/<Binary||Name>), along with
// any ExtraBinaries from the same archive.
//
// When the lock carries an artifact for (pkg.Name, host tokens) it downloads
// the LOCKED asset from the LOCKED tag and verifies the LOCKED sha256,
// overriding the manifest. On a lock miss it routes through resolveAsset — the
// SAME resolver that records lock entries — which resolves the asset (explicit
// template or auto-detected) and its checksum (per-target map, inline, or
// sidecar). A Pinnable package that resolves no checksum fails fast, before any
// download.
func (b *githubReleaseBackend) Install(pkg manifest.Package, info platform.Info) error {
	tag, asset, wantSHA, err := b.resolveInstallCoords(pkg, info)
	if err != nil {
		return err
	}

	downloadURL := githubReleaseURL(pkg.Repo, tag, asset)

	stagingDir, err := os.MkdirTemp("", "dotf-ghr-*")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(stagingDir) }()

	if err := fetchVerifyExtract(downloadURL, wantSHA, stagingDir, asset); err != nil {
		return err
	}

	binaries, err := findReleaseBinaries(stagingDir, pkg)
	if err != nil {
		return err
	}
	if wantSHA != "" {
		for _, bin := range binaries {
			if binSHA, err := fileSHA256(bin.path); err == nil {
				b.hashCache.put(wantSHA, bin.name, binSHA)
			}
		}
	}

	installDir, err := b.installDir()
	if err != nil {
		return err
	}
	if err := installReleaseBinaries(binaries, installDir); err != nil {
		return err
	}

	return b.receipts.record(Receipt{Package: pkg.Name, Backend: manifest.BackendGitHubRelease, Version: tag, SHA256: wantSHA, Asset: asset})
}

// resolveInstallCoords resolves the concrete release coordinates (tag, asset,
// expected archive sha256) Install/Adopt/UpdateOrAdopt verify and download.
func (b *githubReleaseBackend) resolveInstallCoords(pkg manifest.Package, info platform.Info) (tag, asset, wantSHA string, err error) {
	if err := validateGitHubRepo(pkg.Repo); err != nil {
		return "", "", "", err
	}

	osToken, archToken := releaseTokens(info)
	if art, lockedTag, ok := b.lockedArtifact(pkg, osToken, archToken); ok {
		asset = art.Asset
		wantSHA = art.SHA256
		tag = lockedTag
	} else if stale, ok := b.staleLockTag(pkg); ok && lockfile.Pinnable(pkg) {
		// The lock froze this pinned package at another tag. Its checksum
		// cannot vouch for the new release, and a same-origin sidecar is a
		// weaker anchor than the lock it replaces, so fail closed.
		return "", "", "", fmt.Errorf("pinned artifact %q is locked at %s but the manifest pins %s; run `dotf lock`", pkg.Name, stale, pkg.Tag)
	} else {
		ra, err := b.resolveAsset(pkg, info)
		if err != nil {
			return "", "", "", err
		}
		asset = ra.Asset
		tag = ra.Tag
		wantSHA = ra.SHA256
	}

	if lockfile.Pinnable(pkg) && wantSHA == "" {
		return "", "", "", pinnedNoChecksumErr(pkg.Name, osToken, archToken)
	}
	return tag, asset, wantSHA, nil
}

func (b *githubReleaseBackend) canAdopt(pkg manifest.Package, _ platform.Info) bool {
	return lockfile.Pinnable(pkg)
}

func (b *githubReleaseBackend) adopt(pkg manifest.Package, info platform.Info) (AdoptResult, error) {
	adopted, reason, err := b.verifyOrInstall(pkg, info, false)
	if err != nil {
		return AdoptResult{}, err
	}
	if adopted {
		return AdoptResult{Status: AdoptAdopted}, nil
	}
	return AdoptResult{Status: AdoptMismatch, Reason: reason}, nil
}

func (b *githubReleaseBackend) updateOrAdopt(pkg manifest.Package, info platform.Info) (bool, error) {
	if !lockfile.Pinnable(pkg) {
		return false, b.Update(pkg, info)
	}
	adopted, _, err := b.verifyOrInstall(pkg, info, true)
	return adopted, err
}

// verifyOrInstall checks whether every ~/.local/bin/<target> (the primary binary
// and any ExtraBinaries) already matches the pinned release binary. When they
// all match (directly against wantSHA for bare binaries, via the
// extracted-binary hash cache, or after downloading and verifying the archive
// in staging), it writes the receipt without replacing the installed binaries
// and returns adopted=true. On a mismatch it either
// returns AdoptMismatch (replaceOnMismatch=false) or replaces the binaries from
// the already-extracted staging tree in a single pass (replaceOnMismatch=true).
func (b *githubReleaseBackend) verifyOrInstall(pkg manifest.Package, info platform.Info, replaceOnMismatch bool) (adopted bool, reason string, err error) {
	tag, asset, wantSHA, err := b.resolveInstallCoords(pkg, info)
	if err != nil {
		return false, "", err
	}
	if wantSHA == "" {
		if !replaceOnMismatch {
			return false, "", &ActionUnsupportedError{Action: ActionAdopt, Backend: manifest.BackendGitHubRelease, Package: pkg.Name}
		}
		return false, "", b.Install(pkg, info)
	}

	targets := binaryNames(pkg)
	installDir, err := b.installDir()
	if err != nil {
		return false, "", err
	}
	rec := Receipt{Package: pkg.Name, Backend: manifest.BackendGitHubRelease, Version: tag, SHA256: wantSHA, Asset: asset}
	adopt := func() (bool, string, error) {
		if err := b.receipts.write(rec); err != nil {
			return false, "", err
		}
		return true, "", nil
	}
	mismatch := func(target string) string {
		return fmt.Sprintf("installed binary %q does not match pinned %s", target, tag)
	}

	installed, absent, err := hashInstalled(installDir, targets)
	if err != nil && !replaceOnMismatch {
		return false, "", err
	}
	if absent != "" && !replaceOnMismatch {
		return false, fmt.Sprintf("installed binary %q not found at %s", absent, filepath.Join(installDir, absent)), nil
	}

	if len(installed) == len(targets) {
		// Bare-binary fast path: the pinned asset SHA-256 is the binary's own
		// SHA-256, so a match verifies the binary with no download. Require
		// detectFormat(dest) == "binary" (matching fetchVerifyExtract) so an
		// archive placed at dest never passes as an installed executable. A
		// bare asset holds one binary, so it cannot vouch for extras.
		if len(targets) == 1 && strings.EqualFold(installed[targets[0]], wantSHA) {
			if format, fmtErr := detectFormat(filepath.Join(installDir, targets[0])); fmtErr == nil && format == "binary" {
				return adopt()
			}
		}
		// Cached extracted-binary hash path: a prior verified extraction of
		// this exact archive SHA-256 already recorded each binary's digest.
		if cached, ok := b.cachedHashes(wantSHA, targets); ok {
			differs := firstMismatch(targets, installed, cached)
			if differs == "" {
				return adopt()
			}
			if !replaceOnMismatch {
				return false, mismatch(differs), nil
			}
		}
	}

	downloadURL := githubReleaseURL(pkg.Repo, tag, asset)
	stagingDir, err := os.MkdirTemp("", "dotf-ghr-*")
	if err != nil {
		return false, "", fmt.Errorf("create staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(stagingDir) }()

	if err := fetchVerifyExtract(downloadURL, wantSHA, stagingDir, asset); err != nil {
		return false, "", err
	}

	binaries, err := findReleaseBinaries(stagingDir, pkg)
	if err != nil {
		return false, "", err
	}
	extracted := make(map[string]string, len(binaries))
	for _, bin := range binaries {
		sum, err := fileSHA256(bin.path)
		if err != nil {
			return false, "", fmt.Errorf("hash extracted binary %q: %w", bin.name, err)
		}
		extracted[bin.name] = sum
		b.hashCache.put(wantSHA, bin.name, sum)
	}

	// Re-hash the installed binaries after the download and extraction window
	// so one replaced concurrently while downloading is never certified by a
	// stale pre-download digest.
	installed, _, err = hashInstalled(installDir, targets)
	if err != nil && !replaceOnMismatch {
		return false, "", err
	}
	differs := firstMismatch(targets, installed, extracted)
	if differs == "" {
		return adopt()
	}
	if !replaceOnMismatch {
		return false, mismatch(differs), nil
	}

	if err := installReleaseBinaries(binaries, installDir); err != nil {
		return false, "", err
	}
	return false, "", b.receipts.record(rec)
}

// hashInstalled returns the SHA-256 of each target that is a regular file in
// installDir. absent names the first target that is not there. An unreadable
// target is left out of sums and its error returned with the rest.
func hashInstalled(installDir string, targets []string) (sums map[string]string, absent string, err error) {
	sums = make(map[string]string, len(targets))
	for _, target := range targets {
		dest := filepath.Join(installDir, target)
		if !isRegularFile(dest) {
			if absent == "" {
				absent = target
			}
			continue
		}
		sum, hashErr := fileSHA256(dest)
		if hashErr != nil {
			if err == nil {
				err = fmt.Errorf("hash installed binary %q: %w", dest, hashErr)
			}
			continue
		}
		sums[target] = sum
	}
	return sums, absent, err
}

// cachedHashes returns the cached extracted digest of every target, or ok=false
// when any of them is not cached for archiveSHA.
func (b *githubReleaseBackend) cachedHashes(archiveSHA string, targets []string) (map[string]string, bool) {
	sums := make(map[string]string, len(targets))
	for _, target := range targets {
		sum, ok := b.hashCache.get(archiveSHA, target)
		if !ok {
			return nil, false
		}
		sums[target] = sum
	}
	return sums, true
}

// firstMismatch returns the first target whose digest in have is missing or
// differs from want, or "" when all of them match.
func firstMismatch(targets []string, have, want map[string]string) string {
	for _, target := range targets {
		if have[target] == "" || !strings.EqualFold(have[target], want[target]) {
			return target
		}
	}
	return ""
}

// Update re-installs the package: it re-downloads the pinned (or locked) asset,
// re-verifies its checksum, and overwrites ~/.local/bin/<Binary||Name> and any
// ExtraBinaries. Bumping the manifest tag/lock is what moves the version; Update
// converges the host to it.
func (b *githubReleaseBackend) Update(pkg manifest.Package, info platform.Info) error {
	return b.Install(pkg, info)
}

// lockedArtifact returns the lock's artifact for this host and the tag it was
// locked at. A lock row whose tag differs from the manifest tag is stale — the
// manifest was bumped without re-running `dotf lock` — and is not returned, so
// the old locked release is never silently reinstalled over the bump (Install
// fails closed for a pinned package; see staleLockTag). A row with no recorded
// tag predates tag tracking and is honored as before.
func (b *githubReleaseBackend) lockedArtifact(pkg manifest.Package, osToken, archToken string) (lockfile.Artifact, string, bool) {
	art, ok := b.lock.Artifact(pkg.Name, osToken, archToken)
	if !ok {
		return lockfile.Artifact{}, "", false
	}
	tag := pkg.Tag
	if lp, ok := b.lock.Package(pkg.Name); ok && lp.Tag != "" {
		if pkg.Tag != "" && lp.Tag != pkg.Tag {
			return lockfile.Artifact{}, "", false
		}
		tag = lp.Tag
	}
	return art, tag, true
}

// offlineChecksum is the checksum resolveChecksum would pick without the
// network: the per-target checksums entry, else the inline sha256. A sidecar
// (checksums_asset) needs a download, so it yields "".
func offlineChecksum(pkg manifest.Package, info platform.Info) string {
	if sum, ok := pkg.Checksums[targetKey(info)]; ok {
		return sum
	}
	return pkg.SHA256
}

// staleLockTag reports the tag a stale lock row froze pkg at, when the lock
// carries pkg at a tag other than the manifest's.
func (b *githubReleaseBackend) staleLockTag(pkg manifest.Package) (string, bool) {
	lp, ok := b.lock.Package(pkg.Name)
	if !ok || lp.Tag == "" || pkg.Tag == "" || lp.Tag == pkg.Tag {
		return "", false
	}
	return lp.Tag, true
}

var (
	_ Backend       = (*githubReleaseBackend)(nil)
	_ Updater       = (*githubReleaseBackend)(nil)
	_ adopter       = (*githubReleaseBackend)(nil)
	_ adoptUpdater  = (*githubReleaseBackend)(nil)
	_ stateProber   = (*githubReleaseBackend)(nil)
	_ sidecarProber = (*githubReleaseBackend)(nil)
)

// Installed reports whether the package is present, honoring an explicit
// Provides/InstalledWhen probe and falling back to a PATH lookup of pkg.Name.
func (b *githubReleaseBackend) Installed(pkg manifest.Package, _ platform.Info) (bool, error) {
	return probeInstalled(b.r, pkg)
}

// state compares the install receipt with the tag Install would download now:
// the locked tag when the lock carries a current artifact for this host, else
// the manifest tag. It is network-free, so the expected checksum is the locked
// one, else the manifest's per-target or inline sha256 (resolveChecksum's
// precedence, minus the sidecar that needs a download; see recheckSidecar).
// The expected asset is the locked one, else the manifest's explicit template;
// an auto-detected asset needs the release page, so it is not compared. A
// binary away from ~/.local/bin/<Binary||Name> is foreign; a receipt-less one
// there is a dotf install from before receipts (unknown).
//
// Presence follows the primary binary, so --update and --adopt still reach a
// dotf install that lacks an extra (one from before the extra_binaries entry).
// Its receipt reads as outdated, not current. A foreign primary without its
// extras is missing, as Installed says: install then places dotf's own set.
func (b *githubReleaseBackend) state(pkg manifest.Package, info platform.Info) (PackageState, error) {
	primary := pkg
	primary.ExtraBinaries = nil
	installed, err := probeInstalled(b.r, primary)
	if err != nil || !installed {
		return PackageState{State: StateMissing}, err
	}
	complete, err := probeInstalled(b.r, pkg)
	if err != nil {
		return PackageState{State: StateMissing}, err
	}

	osToken, archToken := releaseTokens(info)
	want := receiptPin{
		Version: pkg.Tag,
		SHA256:  offlineChecksum(pkg, info),
		Asset:   templateGitHubAsset(pkg.Asset, info),
	}
	if art, lockedTag, ok := b.lockedArtifact(pkg, osToken, archToken); ok {
		want = receiptPin{Version: lockedTag, SHA256: art.SHA256, Asset: art.Asset}
	}

	loc, extrasOwned := locElsewhere, true
	if dir, err := b.installDir(); err == nil {
		if isRegularFile(filepath.Join(dir, binaryName(pkg))) {
			loc = locOwned
		}
		for _, extra := range pkg.ExtraBinaries {
			extrasOwned = extrasOwned && isRegularFile(filepath.Join(dir, extra))
		}
	}
	ps := b.receipts.state(pkg, want, loc)
	switch {
	case ps.State == StateForeign && !complete:
		return PackageState{State: StateMissing}, nil
	case ps.State == StateCurrent && !extrasOwned:
		ps.State = StateOutdated
	}
	return ps, nil
}

// recheckSidecar implements sidecarProber through resolveAsset, the resolver
// Install uses on a lock miss. A locked artifact or a checksum in the manifest
// already decided the state, so neither fetches anything.
func (b *githubReleaseBackend) recheckSidecar(pkg manifest.Package, info platform.Info, current PackageState) (PackageState, error) {
	osToken, archToken := releaseTokens(info)
	if _, _, locked := b.lockedArtifact(pkg, osToken, archToken); locked || pkg.ChecksumsAsset == "" || offlineChecksum(pkg, info) != "" {
		return current, nil
	}
	ra, err := b.resolveAsset(pkg, info)
	if err != nil {
		return PackageState{}, err
	}
	// Only a package at dotf's own location reads as current.
	return b.receipts.state(pkg, receiptPin{Version: ra.Tag, SHA256: ra.SHA256, Asset: ra.Asset}, locOwned), nil
}

// resolvedAsset is the outcome of resolving a github-release package for one
// host: the repo/tag coordinates, the concrete asset filename (explicit or
// auto-detected), and its expected sha256 (per-target map, inline, or sidecar).
// Install downloads it; resolve freezes it into a lockfile.Artifact.
type resolvedAsset struct {
	// Tag is the release tag to download from.
	Tag string

	// Asset is the resolved release asset filename.
	Asset string

	// SHA256 is the expected checksum, or "" when no source resolves one (the
	// caller applies the Pinnable fail-closed rule).
	SHA256 string
}

// resolveAsset resolves pkg for info into concrete download coordinates via the
// shared resolveGitHubArtifact, the SINGLE resolver both the lock-record path
// (resolve) and the lock-miss install path route through.
func (b *githubReleaseBackend) resolveAsset(pkg manifest.Package, info platform.Info) (resolvedAsset, error) {
	a, err := resolveGitHubArtifact(pkg, info, nil)
	if err != nil {
		return resolvedAsset{}, err
	}
	return resolvedAsset{Tag: pkg.Tag, Asset: a.Asset, SHA256: a.SHA256}, nil
}

// resolve records a frozen Artifact for target by routing through resolveAsset —
// the SAME resolver Install uses — so a recorded artifact always matches the
// verify-time lookup. Unlike the pre-#45 path it records the DECLARED/sidecar
// sha256 without a full asset download. A target no checksum source covers is
// an error, so `dotf lock` records a per-target failure instead of an empty sha.
func (b *githubReleaseBackend) resolve(pkg manifest.Package, target platform.Info) (lockfile.Artifact, error) {
	ra, err := b.resolveAsset(pkg, target)
	if err != nil {
		return lockfile.Artifact{}, err
	}

	osToken, archToken := releaseTokens(target)
	if ra.SHA256 == "" {
		return lockfile.Artifact{}, unresolvedChecksumErr(pkg.Name, osToken, archToken)
	}
	return lockfile.Artifact{
		OS:     osToken,
		Arch:   archToken,
		Asset:  ra.Asset,
		Binary: binaryName(pkg),
		SHA256: ra.SHA256,
	}, nil
}

// binaryName is the installed executable name: the explicit Binary override when
// set, else the package Name.
func binaryName(pkg manifest.Package) string {
	if pkg.Binary != "" {
		return pkg.Binary
	}
	return pkg.Name
}

// binaryNames is every executable the package installs: binaryName first, then
// its ExtraBinaries.
func binaryNames(pkg manifest.Package) []string {
	return append([]string{binaryName(pkg)}, pkg.ExtraBinaries...)
}

// isRegularFile reports whether path is (or links to) a regular file.
func isRegularFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// releaseBinary is one executable found in the staging tree and the name it is
// installed under.
type releaseBinary struct {
	name, path string
}

// findReleaseBinaries locates every binary pkg installs in the staging tree of
// the checksum-verified asset, the primary one first. With extras, every binary
// must match by name: findReleaseBinary's sole-file fallback would install one
// file under two names.
func findReleaseBinaries(root string, pkg manifest.Package) ([]releaseBinary, error) {
	names := binaryNames(pkg)
	found := make([]releaseBinary, 0, len(names))
	for _, name := range names {
		path, err := findReleaseBinary(root, name)
		if err != nil {
			return nil, err
		}
		if len(names) > 1 && filepath.Base(path) != name {
			return nil, fmt.Errorf("github-release: binary %q not found in release archive", name)
		}
		found = append(found, releaseBinary{name: name, path: path})
	}
	return found, nil
}

// installReleaseBinaries puts binaries into installDir, creating it if needed.
// A directory in the way of any of them fails before one is placed. The primary
// binary (first) goes last, so a failed first install never leaves it on PATH
// without its extras.
func installReleaseBinaries(binaries []releaseBinary, installDir string) error {
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		return fmt.Errorf("create install directory %q: %w", installDir, err)
	}
	for _, bin := range binaries {
		dest := filepath.Join(installDir, bin.name)
		if fi, err := os.Lstat(dest); err == nil && fi.IsDir() {
			return fmt.Errorf("install %q: %q is a directory", bin.name, dest)
		}
	}
	for _, bin := range slices.Backward(binaries) {
		if err := replaceFile(bin.path, filepath.Join(installDir, bin.name), 0o755); err != nil {
			return fmt.Errorf("install %q: %w", bin.name, err)
		}
	}
	return nil
}

// findReleaseBinary locates the installed binary in the extracted/placed
// staging tree. It prefers a regular file whose basename equals target
// (Binary||Name); when no name matches — a bare binary or a single-file archive
// whose entry is named differently — it falls back to the SOLE extracted regular
// file. Multiple name matches, or no name match with several files, are typed
// errors asking the user to pin `binary`.
func findReleaseBinary(root, target string) (string, error) {
	var nameMatches, allFiles []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.Type().IsRegular() {
			return nil
		}
		allFiles = append(allFiles, path)
		if filepath.Base(path) == target {
			nameMatches = append(nameMatches, path)
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("search extracted archive: %w", err)
	}

	switch len(nameMatches) {
	case 1:
		return nameMatches[0], nil
	case 0:
		// fall through to the single-file fallback below.
	default:
		return "", fmt.Errorf("github-release: multiple files named %q in release archive", target)
	}

	switch len(allFiles) {
	case 0:
		return "", fmt.Errorf("github-release: binary %q not found in release archive", target)
	case 1:
		return allFiles[0], nil
	default:
		return "", fmt.Errorf("github-release: could not identify binary %q among %d extracted files; set `binary`", target, len(allFiles))
	}
}

// replaceFile installs src at dest by copying it to a temp file beside dest,
// flushing it to disk, and renaming it into place. Unlike truncating dest in
// place, the rename works while the old binary is running (an in-place write
// fails with ETXTBSY — `dotf install --update herdr` from inside herdr) and
// never leaves a half-written binary behind on a failed or interrupted copy:
// dest is either the old file or the complete new one. The fsync before the
// rename keeps a crash from leaving a renamed but empty file.
func replaceFile(src, dest string, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(dest), "."+filepath.Base(dest)+".dotf-*")
	if err != nil {
		return fmt.Errorf("create temp file beside %q: %w", dest, err)
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	if err := copyFileSync(src, tmpPath, mode); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("chmod %q: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename into %q: %w", dest, err)
	}
	// Best effort: persist the directory entry too. Some filesystems cannot
	// fsync a directory, and the rename itself already succeeded.
	if d, err := os.Open(filepath.Dir(dest)); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func copyFile(src, dest string, mode os.FileMode) error {
	return copyFileOpts(src, dest, mode, false)
}

// copyFileSync is copyFile plus an fsync of dest before it is closed.
func copyFileSync(src, dest string, mode os.FileMode) error {
	return copyFileOpts(src, dest, mode, true)
}

func copyFileOpts(src, dest string, mode os.FileMode, sync bool) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open %q: %w", src, err)
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("create %q: %w", dest, err)
	}

	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("copy to %q: %w", dest, err)
	}
	if sync {
		if err := out.Sync(); err != nil {
			_ = out.Close()
			return fmt.Errorf("sync %q: %w", dest, err)
		}
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close %q: %w", dest, err)
	}
	return nil
}
