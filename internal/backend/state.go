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
	// StateOutdated means the receipt differs from the manifest/lock pin.
	// `dotf diff` reports it as drift; `dotf install --update` converges it.
	StateOutdated InstallState = "outdated"
	// StateUnknown means the package is present without a receipt, either at
	// dotf's own install location or from a backend that cannot tell where its
	// installer put it: a dotf install from before receipts. Its version is
	// unknown, so it is not counted as drift, but `dotf install --update`
	// reinstalls it and records a receipt.
	StateUnknown InstallState = "unknown"
	// StateForeign means the package is on the host but not where dotf
	// installs it (a package-manager copy, or a dotf install since replaced by
	// another route). Update leaves it alone unless forced, so a
	// system-package binary is never shadowed.
	StateForeign InstallState = "foreign"
)

// Present reports whether the state means the package is on the host.
func (s InstallState) Present() bool {
	return s != StateMissing && s != ""
}

// Versioned reports whether the state came from a receipt-backed probe
// (current/outdated/unknown/foreign) rather than a plain presence probe.
func (s InstallState) Versioned() bool {
	return s == StateCurrent || s == StateOutdated || s == StateUnknown || s == StateForeign
}

// PackageState is a package's installed state plus the versions behind it.
// Have and Want are empty when the backend has no version to compare; Have is
// also empty for an unknown or foreign install (no usable receipt).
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

// sidecarProber is implemented by stateProbers whose only checksum source can
// be a sidecar (checksums_asset). recheckSidecar is called for a package state
// reported as current; it fetches the sidecar when nothing local decides the
// checksum, and returns the state after comparing it with the receipt.
type sidecarProber interface {
	recheckSidecar(pkg manifest.Package, info platform.Info, current PackageState) (PackageState, error)
}

// State reports pkg's version-aware installed state, dispatching to the
// backend registered for pkg.Backend. It honors the same OS gate as Installed
// (off-platform reads as missing). A backend without stateProber yields
// StateInstalled or StateMissing from its Installed probe. It is network-free
// unless CheckSidecars was called.
func (e *Engine) State(pkg manifest.Package, info platform.Info) (PackageState, error) {
	b, ok := e.backends[pkg.Backend]
	if !ok {
		return PackageState{}, &UnknownBackendError{Backend: pkg.Backend}
	}
	if !HostAllows(pkg, info) {
		return PackageState{State: StateMissing}, nil
	}
	if sp, ok := b.(stateProber); ok {
		ps, err := sp.state(pkg, info)
		if sc, ok := b.(sidecarProber); ok && e.checkSidecars && err == nil && ps.State == StateCurrent {
			return sc.recheckSidecar(pkg, info, ps)
		}
		return ps, err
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
