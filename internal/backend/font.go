package backend

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// fontBackend installs a patched font family: through the host package manager
// where a patched build exists, otherwise by extracting the checksum-verified
// upstream release archive into the user's fonts directory.
type fontBackend struct {
	r        exec.Runner
	fontsDir func(platform.Info) (string, error)
	receipts receiptStore
}

// newFontBackend constructs the font backend backed by r. fontsDir is a field
// for the same reason githubReleaseBackend.installDir is: tests replace it so
// an install never writes into the developer's real fonts directory.
func newFontBackend(r exec.Runner) *fontBackend {
	return &fontBackend{r: r, fontsDir: defaultFontsDir}
}

// FontNoChecksumError is returned when a download-route font resolves no
// expected sha256. VerifySHA256 treats an empty want as "skip verification", so
// the font backend rejects it BEFORE downloading rather than installing an
// unverified archive. Manifest validation makes this unreachable from a valid
// manifest; this is the defense-in-depth half.
type FontNoChecksumError struct {
	Package string
	Archive string
}

// Error implements the error interface.
func (e *FontNoChecksumError) Error() string {
	return fmt.Sprintf("backend/font: package %q has no checksum source for asset %q; set sha256 or checksums_asset", e.Package, e.Archive)
}

// defaultFontsDir resolves the per-user fonts directory for info: macOS reads
// ~/Library/Fonts; every other host follows the XDG spec — $XDG_DATA_HOME/fonts
// when that variable is absolute, else ~/.local/share/fonts.
func defaultFontsDir(info platform.Info) (string, error) {
	if info.OS == platform.OSMacOS {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory: %w", err)
		}
		return filepath.Join(home, "Library", "Fonts"), nil
	}

	if dataHome := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(dataHome) {
		return filepath.Join(dataHome, "fonts"), nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".local", "share", "fonts"), nil
}

// fontRoute is how one host installs one font family.
type fontRoute int

const (
	fontRouteNone fontRoute = iota
	fontRoutePacman
	fontRouteBrewCask
	fontRouteDownload
)

// fontRouteFor picks how THIS host installs pkg, and the name/archive that
// route needs. Package-manager routes win over the download route because a
// distro-patched build is updated by the package authority. Install and
// Installed both route through it, so the two can never disagree about which
// mechanism owns a family.
func fontRouteFor(pkg manifest.Package, info platform.Info) (fontRoute, string) {
	if info.PkgMgr == platform.PkgMgrPacman {
		if name := pkg.Names[string(platform.PkgMgrPacman)]; name != "" {
			return fontRoutePacman, name
		}
	}
	if info.OS == platform.OSMacOS {
		if name := pkg.Names[string(platform.PkgMgrHomebrew)]; name != "" {
			return fontRouteBrewCask, name
		}
	}
	if pkg.Font != nil && pkg.Font.Archive != "" && pkg.Repo != "" {
		return fontRouteDownload, pkg.Font.Archive
	}
	return fontRouteNone, ""
}

// applicable reports whether the font backend can run on this host. Every
// non-Windows host has either a patched package or the extract route; Windows
// font installation is deferred with the rest of the Windows port.
func (b *fontBackend) applicable(info platform.Info) bool {
	return info.OS != platform.OSWindows
}

// Install provisions the family through the route fontRouteFor picks: the
// distro-patched package where one exists, else the verified upstream archive.
func (b *fontBackend) Install(pkg manifest.Package, info platform.Info) error {
	route, name := fontRouteFor(pkg, info)
	switch route {
	case fontRoutePacman:
		return b.r.Run("sudo", "pacman", "-S", "--noconfirm", "--needed", name)
	case fontRouteBrewCask:
		// --cask, not the bare `brew install` of installArgv: Homebrew ships
		// font formulae as casks only.
		return b.r.Run("brew", "install", "--cask", name)
	case fontRouteDownload:
		return b.installArchive(pkg, info, name)
	default:
		return &UnsupportedPlatformError{
			Backend: manifest.BackendFont,
			OS:      info.OS,
			PkgMgr:  info.PkgMgr,
		}
	}
}

// installArchive downloads "<archiveBase>.zip" from the pinned release, verifies
// it against the resolved sha256, and promotes the extracted family into the
// fonts directory in one atomic rename.
func (b *fontBackend) installArchive(pkg manifest.Package, info platform.Info, archiveBase string) error {
	archive := archiveBase + ".zip"

	wantSHA, err := fontChecksum(pkg, archive)
	if err != nil {
		return err
	}
	if wantSHA == "" {
		return &FontNoChecksumError{Package: pkg.Name, Archive: archive}
	}

	dir, err := b.fontsDir(info)
	if err != nil {
		return err
	}
	dest := filepath.Join(dir, archiveBase)
	// Captured before the new receipt overwrites it: the directory the
	// previous archive extracted into, removed below once the new one is in.
	oldBase := b.recordedArchive(pkg.Name)

	// Extraction is atomic: entries land in a staging directory and dest appears
	// only once every one of them is on disk. extractZip writes entries one at a
	// time, so extracting straight into dest would leave a partially populated
	// directory behind on a mid-loop error — or on a SIGINT, which no cleanup can
	// run for at all — and the Installed probe reads any non-empty dest as
	// installed forever. The staging directory lives INSIDE the fonts directory
	// so the promoting rename never crosses a filesystem boundary, and is
	// dot-prefixed to keep what a killed run leaves behind out of the way.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create fonts directory %q: %w", dir, err)
	}
	staging, err := os.MkdirTemp(dir, ".dotf-font-*")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	if err := fetchVerifyExtract(githubReleaseURL(pkg.Repo, pkg.Tag, archive), wantSHA, staging, archive); err != nil {
		return err
	}

	if err := promoteFontStaging(staging, dest); err != nil {
		return err
	}
	b.removeStaleFontDir(dir, pkg.Name, oldBase, archiveBase)

	// Best-effort cache refresh: a missing or failing fc-cache is never an
	// install failure, since the fonts are on disk and the cache rebuilds at
	// next login.
	if _, err := b.r.LookPath("fc-cache"); err == nil {
		_ = b.r.Run("fc-cache", "-f", dir)
	}
	return b.receipts.record(Receipt{Package: pkg.Name, Backend: manifest.BackendFont, Version: pkg.Tag, SHA256: wantSHA, Asset: archive})
}

// removeStaleFontDir deletes the previous archive's extract directory after
// a changed font.archive has been extracted successfully, so fontconfig no
// longer sees two copies of the family. Only the exact directory the
// previous receipt recorded is removed: oldBase must be a plain directory
// name (recordedArchive already rejects empty, ".", ".." and separator
// names, and the parent check below repeats that guard at the deletion
// site), the target must be a direct child of the fonts directory, and the
// removal is skipped while another installed font package's receipt still
// records the old asset — that package still extracts into the same
// directory. A failed removal only warns: the new fonts are on disk, so
// failing the install would misreport a working install.
func (b *fontBackend) removeStaleFontDir(fontsDir, pkgName, oldBase, newBase string) {
	if oldBase == "" || oldBase == newBase {
		return
	}
	if oldBase == "." || oldBase == ".." || filepath.Base(oldBase) != oldBase {
		return
	}
	target := filepath.Join(fontsDir, oldBase)
	if filepath.Dir(target) != filepath.Clean(fontsDir) {
		return
	}
	if b.fontAssetStillUsed(pkgName, oldBase+".zip") {
		return
	}
	if fi, err := os.Lstat(target); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		// Never follow a symlink out of the fonts directory: drop the link
		// itself and leave whatever it points at alone.
		if err := os.Remove(target); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "dotf: warning: could not remove previous font directory %q: %v\n", target, err)
		}
		return
	}
	if err := os.RemoveAll(target); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "dotf: warning: could not remove previous font directory %q: %v\n", target, err)
	}
}

// fontAssetStillUsed reports whether another font package's receipt still
// records asset. A receipt scan that cannot complete counts as still used,
// so a corrupt or unreadable receipt never causes a shared directory to be
// deleted from under its owner.
func (b *fontBackend) fontAssetStillUsed(pkgName, asset string) bool {
	recs, err := b.receipts.all()
	if err != nil {
		return true
	}
	for _, rec := range recs {
		if rec.Package != pkgName && rec.Backend == manifest.BackendFont && rec.Asset == asset {
			return true
		}
	}
	return false
}

// promoteFontStaging atomically promotes staging into dest (same filesystem),
// moving any previous install aside and restoring it if the rename fails.
func promoteFontStaging(staging, dest string) error {
	// MkdirTemp creates the staging directory 0o700; restore the 0o755 extractZip
	// gives every directory it creates itself, so the promoted family stays
	// readable the way a direct extraction would have left it.
	if err := os.Chmod(staging, 0o755); err != nil {
		return fmt.Errorf("set permissions on %q: %w", staging, err)
	}
	old := ""
	if _, err := os.Lstat(dest); err == nil {
		old = staging + ".old"
		if err := os.Rename(dest, old); err != nil {
			return fmt.Errorf("move previous install %q aside: %w", dest, err)
		}
	}
	if err := os.Rename(staging, dest); err != nil {
		if old != "" {
			if rerr := os.Rename(old, dest); rerr != nil {
				return fmt.Errorf("install fonts into %q: %w (and restoring the previous install from %q failed: %v)", dest, err, old, rerr)
			}
		}
		return fmt.Errorf("install fonts into %q: %w", dest, err)
	}
	if old != "" {
		_ = os.RemoveAll(old)
	}
	return nil
}

func (b *fontBackend) canAdopt(pkg manifest.Package, info platform.Info) bool {
	route, _ := fontRouteFor(pkg, info)
	return route == fontRouteDownload
}

func (b *fontBackend) adopt(pkg manifest.Package, info platform.Info) (AdoptResult, error) {
	route, archiveBase := fontRouteFor(pkg, info)
	if route != fontRouteDownload {
		return AdoptResult{}, &ActionUnsupportedError{Action: ActionAdopt, Backend: manifest.BackendFont, Package: pkg.Name}
	}
	adopted, reason, err := b.verifyOrInstallArchive(pkg, info, archiveBase, false)
	if err != nil {
		return AdoptResult{}, err
	}
	if adopted {
		return AdoptResult{Status: AdoptAdopted}, nil
	}
	return AdoptResult{Status: AdoptMismatch, Reason: reason}, nil
}

func (b *fontBackend) updateOrAdopt(pkg manifest.Package, info platform.Info) (bool, error) {
	route, archiveBase := fontRouteFor(pkg, info)
	if route != fontRouteDownload {
		return false, b.Update(pkg, info)
	}
	adopted, _, err := b.verifyOrInstallArchive(pkg, info, archiveBase, true)
	return adopted, err
}

func (b *fontBackend) verifyOrInstallArchive(pkg manifest.Package, info platform.Info, archiveBase string, replaceOnMismatch bool) (adopted bool, reason string, err error) {
	archive := archiveBase + ".zip"

	wantSHA, err := fontChecksum(pkg, archive)
	if err != nil {
		return false, "", err
	}
	if wantSHA == "" {
		return false, "", &FontNoChecksumError{Package: pkg.Name, Archive: archive}
	}

	dir, err := b.fontsDir(info)
	if err != nil {
		return false, "", err
	}
	dest := filepath.Join(dir, archiveBase)
	oldBase := b.recordedArchive(pkg.Name)
	if !replaceOnMismatch && !b.extracted(info, archiveBase) {
		return false, fmt.Sprintf("font directory %s is missing or empty", dest), nil
	}

	stagingParent := ""
	stagingPattern := "dotf-font-adopt-*"
	if replaceOnMismatch {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return false, "", fmt.Errorf("create fonts directory %q: %w", dir, err)
		}
		stagingParent = dir
		stagingPattern = ".dotf-font-*"
	}
	staging, err := os.MkdirTemp(stagingParent, stagingPattern)
	if err != nil {
		return false, "", fmt.Errorf("create staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	if err := fetchVerifyExtract(githubReleaseURL(pkg.Repo, pkg.Tag, archive), wantSHA, staging, archive); err != nil {
		return false, "", err
	}

	rec := Receipt{Package: pkg.Name, Backend: manifest.BackendFont, Version: pkg.Tag, SHA256: wantSHA, Asset: archive}
	matched, err := dirTreesMatch(staging, dest)
	if err != nil {
		return false, "", err
	}
	if matched {
		if err := b.receipts.write(rec); err != nil {
			return false, "", err
		}
		if replaceOnMismatch {
			// The new archive's directory is already in place and now
			// recorded, so a changed archive's old directory can go. A
			// plain adopt (replaceOnMismatch false) replaces nothing and
			// removes nothing.
			b.removeStaleFontDir(dir, pkg.Name, oldBase, archiveBase)
		}
		return true, "", nil
	}
	if !replaceOnMismatch {
		return false, fmt.Sprintf("installed fonts in %s do not match pinned %s", dest, pkg.Tag), nil
	}

	if err := promoteFontStaging(staging, dest); err != nil {
		return false, "", err
	}
	b.removeStaleFontDir(dir, pkg.Name, oldBase, archiveBase)
	if _, err := b.r.LookPath("fc-cache"); err == nil {
		_ = b.r.Run("fc-cache", "-f", dir)
	}
	return false, "", b.receipts.record(rec)
}

// Update converges the family to the declared version through the route
// Install would take: the package manager upgrades its own build, and the
// download route re-extracts the pinned release over the old one (atomically,
// as Install does).
func (b *fontBackend) Update(pkg manifest.Package, info platform.Info) error {
	route, name := fontRouteFor(pkg, info)
	switch route {
	case fontRoutePacman:
		return b.r.Run("sudo", "pacman", "-S", "--noconfirm", "--needed", name)
	case fontRouteBrewCask:
		return b.r.Run("brew", "upgrade", "--cask", name)
	default:
		return b.Install(pkg, info)
	}
}

// state reports a version-aware state for the download route only; the
// package-manager routes own their version, so they report plain presence.
// A download-route family found outside dotf's fonts directory (a system font)
// is foreign; a receipt-less one inside it predates receipts (unknown).
//
// font.archive names the extract directory, so after it changes the installed
// copy sits in the directory of the archive the receipt records. That still
// counts as dotf's own location, and as installed on a host without fc-list
// (which has only the directory to go by), so the change reads as outdated
// rather than foreign or missing.
func (b *fontBackend) state(pkg manifest.Package, info platform.Info) (PackageState, error) {
	installed, err := b.Installed(pkg, info)
	if err != nil {
		return PackageState{State: StateMissing}, err
	}
	route, archiveBase := fontRouteFor(pkg, info)
	if route != fontRouteDownload {
		if !installed {
			return PackageState{State: StateMissing}, nil
		}
		return PackageState{State: StateInstalled}, nil
	}
	owned := b.extracted(info, archiveBase) || b.extracted(info, b.recordedArchive(pkg.Name))
	if !installed {
		if _, known := b.fontconfigHas(pkg.Font.Family); known || !owned {
			return PackageState{State: StateMissing}, nil
		}
	}
	loc := locElsewhere
	if owned {
		loc = locOwned
	}
	return b.receipts.state(pkg, receiptPin{Version: pkg.Tag, SHA256: pkg.SHA256, Asset: archiveBase + ".zip"}, loc), nil
}

// recheckSidecar implements sidecarProber. An inline sha256 already decided the
// state, so it fetches nothing.
func (b *fontBackend) recheckSidecar(pkg manifest.Package, info platform.Info, current PackageState) (PackageState, error) {
	if pkg.SHA256 != "" || pkg.ChecksumsAsset == "" {
		return current, nil
	}
	_, archiveBase := fontRouteFor(pkg, info)
	archive := archiveBase + ".zip"
	sha, err := fontChecksum(pkg, archive)
	if err != nil {
		return PackageState{}, err
	}
	// Only a family in dotf's fonts directory reads as current.
	return b.receipts.state(pkg, receiptPin{Version: pkg.Tag, SHA256: sha, Asset: archive}, locOwned), nil
}

// recordedArchive is the archive base name in the receipt for name, or "" when
// there is no usable one. It becomes a directory name, so anything but a plain
// file name is ignored.
func (b *fontBackend) recordedArchive(name string) string {
	rec, ok, err := b.receipts.read(name)
	if err != nil || !ok || rec.Backend != manifest.BackendFont {
		return ""
	}
	base := strings.TrimSuffix(rec.Asset, ".zip")
	if base == "." || base == ".." || filepath.Base(base) != base {
		return ""
	}
	return base
}

// extracted reports whether archiveBase's extract directory holds anything.
// Entries are counted, rather than the path stat-ed, so an empty directory left
// by a failed install does not read as installed.
func (b *fontBackend) extracted(info platform.Info, archiveBase string) bool {
	dir, err := b.fontsDir(info)
	if err != nil || archiveBase == "" {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(dir, archiveBase))
	return err == nil && len(entries) > 0
}

// fontChecksum resolves the expected sha256 for archive: the inline sha256 when
// pinned, else the release's checksum sidecar. A sidecar error is FAIL-CLOSED —
// it propagates instead of degrading into an unverified download.
func fontChecksum(pkg manifest.Package, archive string) (string, error) {
	if pkg.SHA256 != "" {
		return pkg.SHA256, nil
	}
	if pkg.ChecksumsAsset != "" {
		return checksumFor(pkg.Repo, pkg.Tag, pkg.ChecksumsAsset, archive)
	}
	return "", nil
}

// Installed reports whether the family is present, probing through the SAME
// route Install would take. The package-manager routes follow queryPackageDB: a
// query that could not run is an error, not "not installed".
func (b *fontBackend) Installed(pkg manifest.Package, info platform.Info) (bool, error) {
	route, name := fontRouteFor(pkg, info)
	switch route {
	case fontRoutePacman:
		_, found, err := queryPackageDB(b.r, "pacman", "-Q", name)
		return found, err
	case fontRouteBrewCask:
		_, found, err := queryPackageDB(b.r, "brew", "list", "--cask", name)
		return found, err
	case fontRouteDownload:
		return b.installedArchive(pkg, info, name)
	default:
		return false, nil
	}
}

// installedArchive probes a download-route family with fontconfig first, since
// it reports the family name the configs actually pin. When fc-list is absent or
// fails it falls back to the extracted directory.
func (b *fontBackend) installedArchive(pkg manifest.Package, info platform.Info, archiveBase string) (bool, error) {
	if has, known := b.fontconfigHas(pkg.Font.Family); known {
		return has, nil
	}
	if _, err := b.fontsDir(info); err != nil {
		return false, err
	}
	return b.extracted(info, archiveBase), nil
}

// fontconfigHas asks fontconfig for family. known is false when fc-list is
// absent or fails, so there is no answer.
func (b *fontBackend) fontconfigHas(family string) (has, known bool) {
	if _, err := b.r.LookPath("fc-list"); err != nil {
		return false, false
	}
	out, err := b.r.Output("fc-list", ":", "family")
	if err != nil {
		return false, false
	}
	return strings.Contains(string(out), family), true
}

var (
	_ Backend       = (*fontBackend)(nil)
	_ platformGated = (*fontBackend)(nil)
	_ Updater       = (*fontBackend)(nil)
	_ adopter       = (*fontBackend)(nil)
	_ adoptUpdater  = (*fontBackend)(nil)
	_ stateProber   = (*fontBackend)(nil)
	_ sidecarProber = (*fontBackend)(nil)
)
