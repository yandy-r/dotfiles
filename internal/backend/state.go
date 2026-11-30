package backend

import (
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// InstallState is a package's version-aware installed state.
type InstallState string

const (
	// StateMissing means the package is not on the host.
	StateMissing InstallState = "missing"
	// StateInstalled means the package is present and its backend has no
	// version to compare (pkg, aur, repo, toolchain, ...): the package manager
	// or toolchain owns its version.
	StateInstalled InstallState = "installed"
	// StateCurrent means dotf's receipt matches what the manifest/lock pins.
	StateCurrent InstallState = "current"
	// StateOutdated means the receipt differs from the manifest/lock, or the
	// package sits where dotf installs it but predates receipts (version
	// unknown). `dotf install --update` converges it.
	StateOutdated InstallState = "outdated"
	// StateForeign means the package is on the host but dotf did not install
	// it (no receipt, outside dotf's install location). Update leaves it alone
	// unless forced, so a system-package binary is never shadowed.
	StateForeign InstallState = "foreign"
)

// Present reports whether the state means the package is on the host.
func (s InstallState) Present() bool {
	return s != StateMissing && s != ""
}

// Versioned reports whether the state came from a receipt comparison
// (current/outdated/foreign) rather than a plain presence probe.
func (s InstallState) Versioned() bool {
	return s == StateCurrent || s == StateOutdated || s == StateForeign
}

// PackageState is a package's installed state plus the versions behind it.
// Have and Want are empty when the backend has no version to compare; Have is
// also empty for an outdated install that predates receipts.
type PackageState struct {
	State InstallState
	Have  string
	Want  string
}

// stateProber is implemented by backends that record install receipts and so
// can report current/outdated/foreign. Same optional-interface shape as
// platformGated/lockable; backends without it get a presence-only state.
type stateProber interface {
	state(pkg manifest.Package, info platform.Info) (PackageState, error)
}

// State reports pkg's version-aware installed state, dispatching to the
// backend registered for pkg.Backend. It honors the same OS gate as Installed
// (off-platform reads as missing). A backend without stateProber yields
// StateInstalled or StateMissing from its Installed probe.
func (e *Engine) State(pkg manifest.Package, info platform.Info) (PackageState, error) {
	b, ok := e.backends[pkg.Backend]
	if !ok {
		return PackageState{}, &UnknownBackendError{Backend: pkg.Backend}
	}
	if !HostAllows(pkg, info) {
		return PackageState{State: StateMissing}, nil
	}
	if sp, ok := b.(stateProber); ok {
		return sp.state(pkg, info)
	}
	installed, err := b.Installed(pkg, info)
	if err != nil {
		return PackageState{}, err
	}
	if installed {
		return PackageState{State: StateInstalled}, nil
	}
	return PackageState{State: StateMissing}, nil
}
