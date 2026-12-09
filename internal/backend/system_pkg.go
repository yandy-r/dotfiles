package backend

import (
	"fmt"
	"sort"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/manifest"
)

// SystemPkgProvider reports the native package (from pkg.SystemPkg) that is
// installed on this host and supersedes dotf's own copy of pkg, as a short
// description such as `pacman package "oh-my-pi"`. ok is false for a package
// without system_pkg and when none of its system packages is installed.
// Managers are tried in sorted order; a manager whose query tool is missing,
// or a query that fails, counts as not installed, so a broken probe never stops
// dotf installing its own copy. The package database is queried through r; a
// nil r probes nothing (no system package is installed).
func SystemPkgProvider(r exec.Runner, pkg manifest.Package) (desc string, ok bool) {
	if r == nil || len(pkg.SystemPkg) == 0 {
		return "", false
	}
	mgrs := make([]string, 0, len(pkg.SystemPkg))
	for mgr := range pkg.SystemPkg {
		mgrs = append(mgrs, mgr)
	}
	sort.Strings(mgrs)
	for _, mgr := range mgrs {
		name := pkg.SystemPkg[mgr]
		if systemPkgInstalled(r, mgr, name) {
			return fmt.Sprintf("%s package %q", mgr, name), true
		}
	}
	return "", false
}

// SystemProvider reports what on this host already provides pkg, so dotf must
// not install or update its own copy: a system-wide mise config declaring
// pkg.SystemMise (checked first), else an installed native package from
// pkg.SystemPkg (queried through r). source describes the provider for
// messages.
func SystemProvider(r exec.Runner, pkg manifest.Package) (source string, ok bool) {
	if path, ok := SystemMiseProvider(pkg); ok {
		return fmt.Sprintf("the system mise config %s (tool %q)", path, pkg.SystemMise), true
	}
	if desc, ok := SystemPkgProvider(r, pkg); ok {
		return "the system " + desc, true
	}
	return "", false
}

// systemPkgInstalled reports whether the native package name is installed
// according to mgr's package database. Only the database is consulted, never
// the manager's repositories, so the probe is read-only and needs no root.
func systemPkgInstalled(r exec.Runner, mgr, name string) bool {
	var cmd string
	var args []string
	switch mgr {
	case "pacman":
		cmd, args = "pacman", []string{"-Q", name}
	case "apt":
		cmd, args = dpkgInstalledQuery(name)
	case "dnf", "zypper":
		cmd, args = "rpm", []string{"-q", name}
	default:
		return false
	}
	if _, err := r.LookPath(cmd); err != nil {
		return false
	}
	out, err := r.Output(cmd, args...)
	if err != nil {
		return false
	}
	if mgr == "apt" {
		return dpkgStatusInstalled(out)
	}
	return true
}

// SystemProvider reports what on this host already provides pkg (see the
// package-level SystemProvider), querying the native package database through
// the engine's runner.
func (e *Engine) SystemProvider(pkg manifest.Package) (source string, ok bool) {
	return SystemProvider(e.r, pkg)
}
