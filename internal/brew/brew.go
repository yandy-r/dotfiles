// Package brew bootstraps Homebrew on hosts that lack it, so the pkg backend's
// `brew install` path (internal/backend/pkg.go) has a working brew to shell out
// to. It mirrors the legacy bootstrap.sh install_homebrew() step: install
// Homebrew via the official installer when absent — on macOS always (brew is the
// only package manager there) and on Linux only when explicitly requested
// (linuxbrew via --homebrew=true).
//
// The installer is executed through the exec.Runner seam so tests assert the
// argv without touching the network. The installer command is a compile-time
// constant (no interpolation of caller-controlled input), which is why the
// otherwise-avoided `bash -c` form is acceptable here; the installer URL is
// passed as a positional argument rather than interpolated.
package brew

import (
	"fmt"
	"path/filepath"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// installerURL is the official Homebrew installer script.
const installerURL = "https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh"

// installScript downloads the installer named by $1 to a temp file and runs it
// non-interactively. It deliberately does NOT pipe curl into bash: without
// pipefail a failed download (network down, 404, rate limit) feeds empty stdin
// to bash, which exits 0 and reports a bootstrap that never happened. Here
// `set -euo pipefail` plus the separate download step make any curl failure
// fail the script before the installer runs. NONINTERACTIVE=1 is Homebrew's own
// flag for suppressing its confirmation prompt. The script is a constant and
// the URL is passed as a positional argument, never templated into it.
const installScript = `set -euo pipefail
tmp="$(mktemp)"
trap 'rm -f "$tmp"' EXIT
curl -fsSL "$1" -o "$tmp"
NONINTERACTIVE=1 /bin/bash "$tmp"`

// installArgs is the argv (after "bash") that runs installScript against url;
// "bash" fills $0 so url lands in $1.
func installArgs(url string) []string {
	return []string{"-c", installScript, "bash", url}
}

// Applicable reports whether a Homebrew bootstrap should run on info given the
// --homebrew tristate. An explicit --homebrew=false disables the bootstrap on
// every OS and is checked first. Otherwise macOS bootstraps brew by default (it
// is the canonical package manager); a Linux-family host bootstraps linuxbrew
// only when the caller opted in with --homebrew=true AND the architecture is one
// Homebrew actually supports. Homebrew publishes no aarch64-Linux bottles and
// its installer refuses to run there, so an arm64 Linux host is declined rather
// than handed a doomed installer whose failure would fail the whole run.
// Everything else is a no-op.
func Applicable(info platform.Info, homebrew string) bool {
	switch {
	case homebrew == "false":
		return false
	case info.OS == platform.OSMacOS:
		return true
	case platform.IsLinuxFamily(info.OS) && homebrew == "true":
		return info.Arch != platform.ArchARM64
	default:
		return false
	}
}

// DeclinedUnsupportedArch reports whether info+homebrew asked for a Linux
// Homebrew bootstrap that Applicable refuses purely because of the
// architecture, so the caller can say so on stderr instead of silently doing
// nothing with an opt-in flag the user explicitly passed.
func DeclinedUnsupportedArch(info platform.Info, homebrew string) bool {
	return platform.IsLinuxFamily(info.OS) && homebrew == "true" && info.Arch == platform.ArchARM64
}

// Bootstrap installs Homebrew when it is absent and applicable to this host. It
// is a no-op — returning (false, nil) — when brew is already on PATH or when a
// bootstrap does not apply to this host/tristate. On a successful install it
// returns (true, nil); the caller should then add BinDir(info) to PATH and
// re-run platform.Detect so PkgMgrHomebrew is selected for the packages phase.
// An installer failure — including a failed download — or an installer that
// exits 0 without leaving a runnable brew under BinDir(info) returns
// (false, err) so the caller can record it non-fatally.
func Bootstrap(r exec.Runner, info platform.Info, homebrew string) (bool, error) {
	if _, err := r.LookPath("brew"); err == nil {
		return false, nil // already installed
	}
	if !Applicable(info, homebrew) {
		return false, nil
	}
	if err := r.Run("bash", installArgs(installerURL)...); err != nil {
		return false, fmt.Errorf("brew: bootstrap Homebrew: %w", err)
	}
	// Confirm the installer actually produced a working brew at the prefix the
	// caller is about to put on PATH, rather than trusting its exit status.
	bin := filepath.Join(BinDir(info), "brew")
	if err := r.Run(bin, "--version"); err != nil {
		return false, fmt.Errorf("brew: bootstrap Homebrew: installer exited 0 but %s does not run: %w", bin, err)
	}
	return true, nil
}

// BinDir returns the bin directory of the Homebrew prefix for info: Apple
// Silicon macOS uses /opt/homebrew, Intel macOS /usr/local, and every
// Linux-family host the shared linuxbrew prefix. The freshly-run installer does
// not touch the current process PATH, so the caller prepends this directory
// before re-detecting the package manager and running `brew install`.
func BinDir(info platform.Info) string {
	return filepath.Join(prefix(info), "bin")
}

// prefix returns the Homebrew installation prefix for info, mirroring
// bin/install-brew.sh's prefix selection.
func prefix(info platform.Info) string {
	switch {
	case info.OS == platform.OSMacOS && info.Arch == platform.ArchARM64:
		return "/opt/homebrew"
	case info.OS == platform.OSMacOS:
		return "/usr/local"
	default:
		return "/home/linuxbrew/.linuxbrew"
	}
}
