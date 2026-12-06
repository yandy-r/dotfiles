package backend

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

// SystemPkgInstalledEnv replaces the live system package database query behind
// system_pkg deferral with a fixed list, for hermetic tests. When the variable
// is set (even empty) no package manager is run: a package counts as installed
// only if its name, or "manager:name", appears in the comma-separated list.
const SystemPkgInstalledEnv = "DOTF_SYSTEM_PKG_INSTALLED"

// SystemPkgProvider reports the native package (from pkg.SystemPkg) that is
// installed on this host and supersedes dotf's own copy of pkg, as a short
// description such as `pacman package "oh-my-pi"`. ok is false for a package
// without system_pkg and when none of its system packages is installed.
// Managers are tried in sorted order; a manager whose query tool is missing,
// or a query that fails, counts as not installed, so a broken probe never stops
// dotf installing its own copy.
func SystemPkgProvider(pkg manifest.Package) (desc string, ok bool) {
	if len(pkg.SystemPkg) == 0 {
		return "", false
	}
	mgrs := make([]string, 0, len(pkg.SystemPkg))
	for mgr := range pkg.SystemPkg {
		mgrs = append(mgrs, mgr)
	}
	sort.Strings(mgrs)
	for _, mgr := range mgrs {
		name := pkg.SystemPkg[mgr]
		if systemPkgInstalled(mgr, name) {
			return fmt.Sprintf("%s package %q", mgr, name), true
		}
	}
	return "", false
}

// SystemProvider reports what on this host already provides pkg, so dotf must
// not install or update its own copy: a system-wide mise config declaring
// pkg.SystemMise (checked first), else an installed native package from
// pkg.SystemPkg. source describes the provider for messages.
func SystemProvider(pkg manifest.Package) (source string, ok bool) {
	if path, ok := SystemMiseProvider(pkg); ok {
		return fmt.Sprintf("the system mise config %s (tool %q)", path, pkg.SystemMise), true
	}
	if desc, ok := SystemPkgProvider(pkg); ok {
		return "the system " + desc, true
	}
	return "", false
}

// systemPkgInstalled reports whether the native package name is installed
// according to mgr's package database. Only the database is consulted, never
// the manager's repositories, so the probe is read-only and needs no root.
func systemPkgInstalled(mgr, name string) bool {
	if list, set := os.LookupEnv(SystemPkgInstalledEnv); set {
		for _, f := range strings.Split(list, ",") {
			f = strings.TrimSpace(f)
			if f == name || f == mgr+":"+name {
				return true
			}
		}
		return false
	}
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
	if _, err := exec.LookPath(cmd); err != nil {
		return false
	}
	out, err := exec.Command(cmd, args...).Output() // #nosec G204 -- fixed query argv; name is a validated manifest value
	if err != nil {
		return false
	}
	if mgr == "apt" {
		return dpkgStatusInstalled(out)
	}
	return true
}
