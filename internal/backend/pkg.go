package backend

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// pkgBackend installs packages via the host's native package manager.
type pkgBackend struct {
	r exec.Runner

	// aptRefresh guards the once-per-run `apt-get update`. A fresh
	// Debian/Ubuntu host ships with empty package lists, so the first apt
	// install or upgrade of a run must refresh the index first; later ones
	// reuse it. aptRefreshErr keeps the refresh failure so it can be reported
	// alongside any install/upgrade that then fails.
	aptRefresh    sync.Once
	aptRefreshErr error
}

// newPkgBackend constructs a pkgBackend backed by r.
func newPkgBackend(r exec.Runner) Backend {
	return &pkgBackend{r: r}
}

// MissingPkgNameError is returned when pkg.Names carries no usable entry for
// the detected package manager — the key is absent, or present with an empty
// value (which would otherwise interpolate into `install ""`).
type MissingPkgNameError struct {
	Package string
	PkgMgr  platform.PkgMgr
}

// Error implements the error interface.
func (e *MissingPkgNameError) Error() string {
	return fmt.Sprintf("backend/pkg: package %q: no name for package manager %q", e.Package, e.PkgMgr)
}

// UnsupportedPkgMgrError is returned when info.PkgMgr is not handled by
// the pkg backend.
type UnsupportedPkgMgrError struct {
	PkgMgr platform.PkgMgr
}

// Error implements the error interface.
func (e *UnsupportedPkgMgrError) Error() string {
	return fmt.Sprintf("backend/pkg: unsupported package manager %q", e.PkgMgr)
}

// Install resolves the manager-specific name and runs the native install
// command for info.PkgMgr.
func (b *pkgBackend) Install(pkg manifest.Package, info platform.Info) error {
	info = b.hostInfo(pkg, info)
	name, err := resolvePkgName(pkg, info)
	if err != nil {
		return err
	}

	argv, err := installArgv(info.PkgMgr, name)
	if err != nil {
		return err
	}

	argv = withDNFExclude(argv, pkg, info)
	return b.runAfterRefresh(argv, info)
}

// Update resolves the manager-specific name and runs the native upgrade command
// for info.PkgMgr. The argv carry sudo exactly as Install's do.
func (b *pkgBackend) Update(pkg manifest.Package, info platform.Info) error {
	info = b.hostInfo(pkg, info)
	name, err := resolvePkgName(pkg, info)
	if err != nil {
		return err
	}

	argv, err := upgradeArgv(info.PkgMgr, name)
	if err != nil {
		return err
	}

	argv = withDNFExclude(argv, pkg, info)
	return b.runAfterRefresh(argv, info)
}

// aptGetArgv builds a root apt-get argv with debconf's noninteractive
// frontend, so no package prompt can block a headless run. Every backend apt-get
// call goes through it.
func aptGetArgv(args ...string) []string {
	return append([]string{"sudo", "env", "DEBIAN_FRONTEND=noninteractive", "apt-get"}, args...)
}

// aptUpdateArgv refreshes the apt package index non-interactively.
var aptUpdateArgv = aptGetArgv("update")

// runAfterRefresh runs an install or upgrade argv, first refreshing the apt
// package index once per run on apt hosts. The other managers need no
// explicit refresh: dnf and zypper refresh expired metadata themselves, brew
// auto-updates, and pacman's `-Sy` without `-u` is an unsupported partial
// upgrade on Arch.
//
// A failed refresh does not stop the install: one unreachable third-party
// source makes `apt-get update` exit non-zero even when the lists the package
// needs were fetched. If the install then fails, both errors are returned.
func (b *pkgBackend) runAfterRefresh(argv []string, info platform.Info) error {
	if info.PkgMgr != platform.PkgMgrAPT {
		return b.r.Run(argv[0], argv[1:]...)
	}
	b.aptRefresh.Do(func() {
		if err := b.r.Run(aptUpdateArgv[0], aptUpdateArgv[1:]...); err != nil {
			b.aptRefreshErr = fmt.Errorf("backend/pkg: apt-get update: %w", err)
		}
	})
	if err := b.r.Run(argv[0], argv[1:]...); err != nil {
		if b.aptRefreshErr != nil {
			return errors.Join(err, b.aptRefreshErr)
		}
		return err
	}
	return nil
}

// Remove resolves the manager-specific name and runs the native remove command
// for info.PkgMgr. The argv carry sudo exactly as Install's do.
func (b *pkgBackend) Remove(pkg manifest.Package, info platform.Info) error {
	info = b.hostInfo(pkg, info)
	name, err := resolvePkgName(pkg, info)
	if err != nil {
		return err
	}

	argv, err := removeArgv(info.PkgMgr, name)
	if err != nil {
		return err
	}

	return b.r.Run(argv[0], argv[1:]...)
}

// Installed reports whether pkg is present on the host via a read-only
// package-manager query.
func (b *pkgBackend) Installed(pkg manifest.Package, info platform.Info) (bool, error) {
	info = b.hostInfo(pkg, info)
	name, err := resolvePkgName(pkg, info)
	if err != nil {
		return false, err
	}

	cmd, args, err := installedQuery(info.PkgMgr, name)
	if err != nil {
		return false, err
	}

	out, found, err := queryPackageDB(b.r, cmd, args...)
	if err != nil || !found {
		return false, err
	}
	if info.PkgMgr == platform.PkgMgrAPT {
		return dpkgStatusInstalled(out), nil
	}
	return true, nil
}

// nativeFallbackMgrs are the native managers a native_fallback package may
// fall back to, in detectPkgMgr's probe order (yum is left out: the pkg
// backend has no argv for it).
var nativeFallbackMgrs = []platform.PkgMgr{
	platform.PkgMgrAPT,
	platform.PkgMgrDNF,
	platform.PkgMgrPacman,
	platform.PkgMgrZypper,
}

// hostInfo returns info with PkgMgr set to the manager that installs pkg. That
// is info.PkgMgr, except for a native_fallback package on a Linux host whose
// primary manager is Homebrew and for which Names has no homebrew name: there
// it is the first native manager that is on PATH and has a name in Names, so a
// distro-only package (Homebrew has no formula for it) still installs. With no
// such manager info is returned unchanged, so the package reads as not
// applicable exactly as before.
func (b *pkgBackend) hostInfo(pkg manifest.Package, info platform.Info) platform.Info {
	if !pkg.NativeFallback || info.PkgMgr != platform.PkgMgrHomebrew || !platform.IsLinuxFamily(info.OS) {
		return info
	}
	if pkg.Names[string(platform.PkgMgrHomebrew)] != "" {
		return info
	}
	for _, mgr := range nativeFallbackMgrs {
		if pkg.Names[string(mgr)] == "" {
			continue
		}
		// The manager's own binary, as detectPkgMgr probes it.
		if _, err := b.r.LookPath(string(mgr)); err == nil {
			info.PkgMgr = mgr
			return info
		}
	}
	return info
}

func resolvePkgName(pkg manifest.Package, info platform.Info) (string, error) {
	name, ok := pkg.Names[string(info.PkgMgr)]
	if !ok || name == "" {
		return "", &MissingPkgNameError{Package: pkg.Name, PkgMgr: info.PkgMgr}
	}
	return name, nil
}

// applicableFor reports whether pkg can be installed on info through the host's
// native package manager: the entry must declare a NON-EMPTY name for
// info.PkgMgr. It uses the SAME pkg.Names[string(info.PkgMgr)] lookup and the
// same non-empty check as resolvePkgName so applicability and the
// MissingPkgNameError path can never disagree — and so a typo'd `dnf = ""`
// cannot read as applicable and then interpolate into `install ""`. Every other
// Names consumer (repo.go, repo_dnf.go, toolchain.go, font.go) applies the same
// non-empty rule. A manifest entry is applicable exactly where it has a name,
// which turns a genuinely unpackaged tool from a fail-late probe error (a
// state=error row and a non-zero dotf status) into one clean applicable=false
// row.
func (b *pkgBackend) applicableFor(pkg manifest.Package, info platform.Info) bool {
	info = b.hostInfo(pkg, info)
	name, ok := pkg.Names[string(info.PkgMgr)]
	return ok && name != ""
}

// withDNFExclude inserts pkg.DNFExclude as --exclude=<glob> flags right after
// the dnf subcommand ("sudo dnf install -y ..."), and is a no-op on every other
// package manager.
func withDNFExclude(argv []string, pkg manifest.Package, info platform.Info) []string {
	if info.PkgMgr != platform.PkgMgrDNF || len(pkg.DNFExclude) == 0 {
		return argv
	}
	// argv is ["sudo", "dnf", <verb>, ...]: flags go after the verb.
	out := append([]string{}, argv[:3]...)
	for _, g := range pkg.DNFExclude {
		out = append(out, "--exclude="+g)
	}
	return append(out, argv[3:]...)
}

func installArgv(mgr platform.PkgMgr, name string) ([]string, error) {
	switch mgr {
	case platform.PkgMgrPacman:
		return []string{"sudo", "pacman", "-S", "--noconfirm", "--needed", name}, nil
	case platform.PkgMgrAPT:
		return aptGetArgv("install", "-y", name), nil
	case platform.PkgMgrDNF:
		return []string{"sudo", "dnf", "install", "-y", name}, nil
	case platform.PkgMgrZypper:
		return []string{"sudo", "zypper", "--non-interactive", "install", name}, nil
	case platform.PkgMgrHomebrew:
		return []string{"brew", "install", name}, nil
	default:
		return nil, &UnsupportedPkgMgrError{PkgMgr: mgr}
	}
}

// upgradeArgv builds the manager-specific in-place upgrade command for name,
// mirroring installArgv's sudo/non-interactive conventions per manager.
func upgradeArgv(mgr platform.PkgMgr, name string) ([]string, error) {
	switch mgr {
	case platform.PkgMgrPacman:
		return []string{"sudo", "pacman", "-S", "--noconfirm", "--needed", name}, nil
	case platform.PkgMgrAPT:
		return aptGetArgv("install", "--only-upgrade", "-y", name), nil
	case platform.PkgMgrDNF:
		return []string{"sudo", "dnf", "upgrade", "-y", name}, nil
	case platform.PkgMgrZypper:
		return []string{"sudo", "zypper", "--non-interactive", "update", name}, nil
	case platform.PkgMgrHomebrew:
		return []string{"brew", "upgrade", name}, nil
	default:
		return nil, &UnsupportedPkgMgrError{PkgMgr: mgr}
	}
}

// removeArgv builds the manager-specific remove command for name, mirroring
// installArgv's sudo/non-interactive conventions per manager.
func removeArgv(mgr platform.PkgMgr, name string) ([]string, error) {
	switch mgr {
	case platform.PkgMgrPacman:
		return []string{"sudo", "pacman", "-Rns", "--noconfirm", name}, nil
	case platform.PkgMgrAPT:
		return aptGetArgv("remove", "-y", name), nil
	case platform.PkgMgrDNF:
		return []string{"sudo", "dnf", "remove", "-y", name}, nil
	case platform.PkgMgrZypper:
		return []string{"sudo", "zypper", "--non-interactive", "remove", name}, nil
	case platform.PkgMgrHomebrew:
		return []string{"brew", "uninstall", name}, nil
	default:
		return nil, &UnsupportedPkgMgrError{PkgMgr: mgr}
	}
}

func installedQuery(mgr platform.PkgMgr, name string) (string, []string, error) {
	switch mgr {
	case platform.PkgMgrPacman:
		return "pacman", []string{"-Q", name}, nil
	case platform.PkgMgrAPT:
		cmd, args := dpkgInstalledQuery(name)
		return cmd, args, nil
	case platform.PkgMgrDNF:
		return "rpm", []string{"-q", name}, nil
	case platform.PkgMgrZypper:
		// zypper's own search (`zypper se -i`) substring-matches, so probe
		// the RPM database directly for an exact name match instead.
		return "rpm", []string{"-q", name}, nil
	case platform.PkgMgrHomebrew:
		return "brew", []string{"list", name}, nil
	default:
		return "", nil, &UnsupportedPkgMgrError{PkgMgr: mgr}
	}
}

// dpkgInstalledQuery returns the exact-status dpkg probe for name. The
// ${db:Status-Status} field (dpkg >= 1.17.11) prints the package state so
// callers can distinguish installed packages from removed-but-not-purged
// ones, for which dpkg still exits 0.
func dpkgInstalledQuery(name string) (string, []string) {
	return "dpkg-query", []string{"-W", "-f=${db:Status-Status}", name}
}

// dpkgStatusInstalled reports whether a dpkg ${db:Status-Status} probe
// output denotes a fully installed package (state "installed", as opposed
// to e.g. "config-files" for removed-but-not-purged packages).
func dpkgStatusInstalled(out []byte) bool {
	return strings.TrimSpace(string(out)) == "installed"
}

var (
	_ Backend      = (*pkgBackend)(nil)
	_ Updater      = (*pkgBackend)(nil)
	_ Remover      = (*pkgBackend)(nil)
	_ packageGated = (*pkgBackend)(nil)
)
