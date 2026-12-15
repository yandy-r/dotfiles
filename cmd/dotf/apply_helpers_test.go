package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// brewInstallerCalled reports whether the official Homebrew installer was
// invoked through f (the constant `bash -c <script> bash <Homebrew/install URL>` call
// issued by the brew-bootstrap step).
func brewInstallerCalled(f *exectest.Fake) bool {
	for _, c := range f.CallsSnapshot() {
		if c.Name == "bash" && len(c.Args) == 4 && c.Args[0] == "-c" && strings.Contains(c.Args[3], "Homebrew/install") {
			return true
		}
	}
	return false
}

const applyToolchainManifest = testToolchainManifest + `
[intents.base]
description = "base"
default = true
packages = ["rg", "fd"]
`

const applyRgIntent = `
[intents.base]
description = "base"
default = true
packages = ["rg"]
`

// applyLocalePkgManifest declares a locale (so the identity sysconfig pass emits
// a `sudo localectl set-locale …` mutation on any Linux family) plus one cargo
// package (so the packages phase runs a `cargo install rg`). The concrete
// mutation is family-dependent: on RedHat the locale step installs a langpack
// and keeps the target at en_US.UTF-8, while on other families the missing
// locale-gen degrades the target to C. Match it with setLocaleIndex rather than
// hard-coding a LANG= value.
const applyLocalePkgManifest = testRustProvider + applyRgIntent + `
[sysconfig]
locale = "en_US.UTF-8"

[[package]]
name = "rg"
backend = "toolchain"
tool = "cargo"
`

// applyFirewallPkgManifest declares an explicit ufw firewall (so the firewall
// pass emits ufw steps regardless of the host's distro family) plus one cargo
// package (so ordering relative to the packages phase is observable).
const applyFirewallPkgManifest = testRustProvider + applyRgIntent + `
[sysconfig]
firewall = "ufw"

[[package]]
name = "rg"
backend = "toolchain"
tool = "cargo"
`

// applySSHServerPkgManifest declares ssh_server=on (so the ssh-server pass
// emits steps regardless of other manifest defaults) plus one cargo package.
const applySSHServerPkgManifest = testRustProvider + applyRgIntent + `
[sysconfig]
ssh_server = "on"

[[package]]
name = "rg"
backend = "toolchain"
tool = "cargo"
`

// applySSHServerFirewallPkgManifest declares both ufw and ssh_server=on so
// applyFirewall and applySSHServer both run and their ordering is observable.
const applySSHServerFirewallPkgManifest = testRustProvider + applyRgIntent + `
[sysconfig]
firewall = "ufw"
ssh_server = "on"

[[package]]
name = "rg"
backend = "toolchain"
tool = "cargo"
`

// applyRuntimesManifest declares an opt-in `runtimes` intent whose packages use
// the custom-script backend, so a dry-run of `--intent runtimes` exercises the
// provisioning-parity planning path without needing a package manager.
const applyRuntimesManifest = `
[intents.runtimes]
description = "runtimes"
default = false
packages = ["mise", "rust"]

[[package]]
name = "mise"
backend = "custom-script"
script = "bin/install-mise.sh"
class = "rolling"
justification = "self-updating runtime manager"

[[package]]
name = "rust"
backend = "custom-script"
script = "bin/install-rust.sh"
class = "rolling"
justification = "rustup self-updating toolchain"
`

// newApplyFake returns a fake that forces a Linux-family OS via `uname -s`.
// The concrete distro still comes from the host's /etc/os-release: every Linux
// family dispatches to the same sysconfig/snapper/symlink code paths, but the
// concrete sysconfig mutations those paths emit are family-dependent, so a test
// must not pin a distro-specific argv (see setLocaleIndex).
func newApplyFake(t *testing.T) *exectest.Fake {
	t.Helper()
	f := exectest.NewFake()
	f.AddCommand("uname", []string{"-s"}, []byte("Linux\n"), nil)
	f.AddCommand("uname", []string{"-m"}, []byte("x86_64\n"), nil)
	return f
}

// newApplyDarwinFake forces macOS via `uname -s`, so snapper is unavailable and
// the sysconfig identity pass dispatches to the darwin configurer regardless of
// the host the test runs on.
func newApplyDarwinFake(t *testing.T) *exectest.Fake {
	t.Helper()
	f := exectest.NewFake()
	f.AddCommand("uname", []string{"-s"}, []byte("Darwin\n"), nil)
	f.AddCommand("uname", []string{"-m"}, []byte("arm64\n"), nil)
	return f
}

// writeRepoFile writes content to root/rel, creating parent directories, so a
// symlink source exists for the symlink phase to link into $HOME.
func writeRepoFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q) error = %v", filepath.Dir(p), err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", p, err)
	}
}

// cargoInstallIndex returns the index of the first `cargo install <name>` call,
// or -1.
func cargoInstallIndex(calls []exectest.FakeCall, name string) int {
	for i, c := range calls {
		if c.Name == "cargo" && len(c.Args) == 2 && c.Args[0] == "install" && c.Args[1] == name {
			return i
		}
	}
	return -1
}

// setLocaleIndex returns the index of the first recorded
// `sudo localectl set-locale …` call, or -1. It matches on the verb alone,
// irrespective of the LANG= value, because the locale the sysconfig pass
// settles on is family-dependent (see applyLocalePkgManifest) — an ordering
// assertion must not be coupled to the host distro the test runs on.
func setLocaleIndex(calls []exectest.FakeCall) int {
	for i, c := range calls {
		if c.Name == "sudo" && len(c.Args) >= 2 && c.Args[0] == "localectl" && c.Args[1] == "set-locale" {
			return i
		}
	}
	return -1
}

// setLocaleLang returns the `LANG=<value>` argument the sysconfig locale step
// emits on the host family the fake resolves to, so a test can inject a failure
// keyed to the argv that actually runs.
func setLocaleLang(f *exectest.Fake) string {
	if platform.Detect(f).OS == platform.OSRedHat {
		return "LANG=en_US.UTF-8"
	}
	return "LANG=C"
}

// isDesktopFamily reports whether os is a Linux family on which the opt-in
// desktop symlink facet applies (mirrors symlink.isLinuxFamily, which excludes
// bare OSLinux). Used to skip the desktop test on a host whose os-release does
// not resolve to a concrete family.
func isDesktopFamily(os platform.OS) bool {
	switch os {
	case platform.OSDebian, platform.OSRedHat, platform.OSArch, platform.OSSUSE, platform.OSWSL:
		return true
	default:
		return false
	}
}

// TestWizardOS pins YAN-1302: the OS confirmed in the guided wizard's first
// step rebases the host every apply phase runs against, instead of being
// silently discarded.
func TestWizardOS(t *testing.T) {
	detected := platform.Info{OS: platform.OSDebian, Arch: platform.ArchX86_64, PkgMgr: platform.PkgMgrAPT}

	tests := []struct {
		name         string
		confirmed    platform.OS
		wantOS       platform.OS
		wantMgr      platform.PkgMgr
		wantOverride platform.OS
		wantNote     bool
	}{
		{"kept detected", platform.OSDebian, platform.OSDebian, platform.PkgMgrAPT, "", false},
		{"empty", "", platform.OSDebian, platform.PkgMgrAPT, "", false},
		{"overridden linux", platform.OSArch, platform.OSArch, platform.PkgMgrPacman, platform.OSArch, true},
		{"overridden macos", platform.OSMacOS, platform.OSMacOS, platform.PkgMgrHomebrew, platform.OSMacOS, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr strings.Builder
			got, override := wizardOS(&stderr, detected, tt.confirmed)
			if got.OS != tt.wantOS || got.PkgMgr != tt.wantMgr || got.Arch != detected.Arch {
				t.Errorf("wizardOS() info = %s/%s/%s, want %s/%s/%s", got.OS, got.PkgMgr, got.Arch, tt.wantOS, tt.wantMgr, detected.Arch)
			}
			if override != tt.wantOverride {
				t.Errorf("wizardOS() override = %q, want %q", override, tt.wantOverride)
			}
			if note := strings.Contains(stderr.String(), "using OS "+string(tt.confirmed)); note != tt.wantNote {
				t.Errorf("stderr = %q, want note %v", stderr.String(), tt.wantNote)
			}
		})
	}
}

// TestHyprlandNoBackupConflict pins that the desktop guard is evaluated per
// OS, so apply can recheck it after a wizard OS override (YAN-1302).
func TestHyprlandNoBackupConflict(t *testing.T) {
	both := applyOptions{Hyprland: true, NoBackup: true}
	if !hyprlandNoBackupConflict(both, platform.OSArch) {
		t.Error("arch: want conflict")
	}
	if hyprlandNoBackupConflict(both, platform.OSMacOS) {
		t.Error("macos: want no conflict")
	}
	dry := both
	dry.DryRun = true
	if hyprlandNoBackupConflict(dry, platform.OSArch) {
		t.Error("dry-run: want no conflict")
	}
	if hyprlandNoBackupConflict(applyOptions{Hyprland: true}, platform.OSArch) {
		t.Error("backups on: want no conflict")
	}
}
