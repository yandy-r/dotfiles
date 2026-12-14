// Package symlink is the native dotfiles symlink engine.
//
// It handles link creation, real-file replacement, dry-run, post-run
// validation, broken-link handling, and the Zed copy exception as a
// Plan/Apply/Validate engine driven by a static, typed link table
// (DefaultTable). Every real file or directory a link replaces is backed up first unless Options.Backup is false; the Zed
// settings copy is skipped when identical, and a differing file is backed up
// before it is overwritten.
// Because every managed destination lives under $HOME, the engine uses pure
// os.* calls and needs no privilege escalation.
//
// The engine takes repoRoot (the dotfiles source tree) and home ($HOME) as
// constructor parameters, keeping it free of environment lookups so tests can
// drive it hermetically against t.TempDir().
package symlink

import (
	"os"
	"path/filepath"

	"github.com/yandy-r/dotfiles/internal/platform"
)

// Facet gates a LinkSpec to the OS families / flags on which it applies.
type Facet int

// Facet values are logical OS/flag gates.
const (
	// FacetAll applies on every OS: bash/zsh/common/prompt/app/utility/
	// completions/special groups plus the Zed settings copy.
	FacetAll Facet = iota
	// FacetMacOS applies only on macOS.
	FacetMacOS
	// FacetHyprland applies on Linux-family hosts only when the opt-in
	// ManageHyprland flag is set, except on an Omarchy host (FacetOmarchy). It is the Hyprland/wlroots stack (hypr,
	// waybar, swayosd, mako, wlogout, fuzzel, satty plus the generic launchers)
	// and is categorically wrong for a KDE/Plasma host, which wants dotf plasma.
	FacetHyprland
	// FacetLinux applies on every Linux-family host, resolved through the local
	// isLinuxFamily (which deliberately excludes platform.OSLinux), NOT
	// platform.IsLinuxFamily.
	FacetLinux
	// FacetUnix applies on macOS and on every canonical Linux-family host,
	// including generic Linux and WSL. It excludes native Windows and unknown OSes.
	FacetUnix
	// FacetArchDesktop applies on Arch-family hosts only when the opt-in
	// ManageHyprland flag is set: Arch-branded desktop entries that must not
	// install on any other Linux family. Like FacetHyprland it is skipped on
	// an Omarchy host, whose own shell replaces these desktop entries.
	FacetArchDesktop
	// FacetOmarchy applies on an Omarchy host (platform.Info.Omarchy) when the
	// opt-in ManageHyprland flag is set, in place of FacetHyprland. It is the
	// omarchy/hypr overlay: single-file links into ~/.config/hypr that Omarchy's
	// own hyprland.lua loads after its defaults, leaving Omarchy's Quickshell
	// bar, notifications, OSD, menus and monitors.lua untouched.
	FacetOmarchy
)

// LinkSpec is one managed dotfiles-to-$HOME mapping. Src is repo-relative;
// Dest is $HOME-relative.
type LinkSpec struct {
	// Src is the source path relative to the dotfiles repo root.
	Src string
	// Dest is the destination path relative to $HOME.
	Dest string
	// IsDir marks a directory source. It is DESCRIPTIVE ONLY and does not
	// change link behavior (files and directories are linked identically).
	IsDir bool
	// Copy marks the Zed exception: the source is copied (overwrite, 0644),
	// not symlinked.
	Copy bool
	// Facet is the OS/flag gate controlling when this entry applies.
	Facet Facet
	// RequiresDir, when set, is a $HOME-relative directory that must exist for
	// the entry to apply: an app that creates it on first run, so a host
	// without the app gets no stray link.
	RequiresDir string
}

// DefaultTable returns the static link table, plus the Zed settings copy
// entry. TestTable_Golden locks it against an inline golden copy.
func DefaultTable() []LinkSpec {
	return []LinkSpec{
		// bash_files
		{Src: "bash/bashrc", Dest: ".bashrc", Facet: FacetAll},
		{Src: "bash/bash_profile", Dest: ".bash_profile", Facet: FacetAll},
		{Src: "bash/profile", Dest: ".profile", Facet: FacetAll},
		{Src: "bash/.fzf.bash", Dest: ".fzf.bash", Facet: FacetAll},

		// zsh_files
		{Src: "zsh/zshrc", Dest: ".zshrc", Facet: FacetAll},
		{Src: "zsh/zprofile", Dest: ".zprofile", Facet: FacetAll},
		{Src: "zsh/fzf.zsh", Dest: ".fzf.zsh", Facet: FacetAll},

		// common_files
		{Src: "common/gitconfig", Dest: ".gitconfig", Facet: FacetAll},
		{Src: "common/gitignore", Dest: ".gitignore", Facet: FacetAll},
		{Src: "common/tmux.conf", Dest: ".tmux.conf", Facet: FacetAll},
		{Src: "common/screenrc", Dest: ".screenrc", Facet: FacetAll},
		{Src: "common/wgetrc", Dest: ".wgetrc", Facet: FacetAll},
		{Src: "shellcheck/shellcheckrc", Dest: ".shellcheckrc", Facet: FacetAll},

		// prompt_config
		{Src: "starship.toml", Dest: ".config/starship.toml", Facet: FacetAll},

		// app_configs (directories)
		{Src: "nvim", Dest: ".config/nvim", IsDir: true, Facet: FacetAll},
		{Src: "wezterm", Dest: ".config/wezterm", IsDir: true, Facet: FacetAll},
		{Src: "ghostty", Dest: ".config/ghostty", IsDir: true, Facet: FacetAll},
		{Src: "mise", Dest: ".config/mise", IsDir: true, Facet: FacetAll},
		{Src: "alacritty", Dest: ".config/alacritty", IsDir: true, Facet: FacetAll},
		{Src: "blesh", Dest: ".config/blesh", IsDir: true, Facet: FacetAll},

		// macos_configs (Darwin only)
		{Src: "aerospace", Dest: ".config/aerospace", IsDir: true, Facet: FacetMacOS},
		// Rex keeps window, sync-server and session state in its plist, so only
		// the hand-kept init.lua (keybindings) is linked; the app owns the rest.
		{Src: "rex/init.lua", Dest: ".config/rex/init.lua", Facet: FacetMacOS},

		// unix_configs (macOS and all Linux families; herdr is a single file so runtime
		// logs stay local; espanso reads ~/.config/espanso on both)
		{Src: "herdr/config.toml", Dest: ".config/herdr/config.toml", Facet: FacetUnix},
		// The Herdr GUI app owns ~/.config/herdr-app (layouts, state, generated docs),
		// so only the person's files are linked: keys, settings, theme and own mods.
		{Src: "herdr-app/keys.json", Dest: ".config/herdr-app/keys.json", Facet: FacetUnix},
		{Src: "herdr-app/settings.json", Dest: ".config/herdr-app/settings.json", Facet: FacetUnix},
		{Src: "herdr-app/themes/catppuccin-mocha.json", Dest: ".config/herdr-app/themes/catppuccin-mocha.json", Facet: FacetUnix},
		{Src: "herdr-app/mods/prefix", Dest: ".config/herdr-app/mods/prefix", IsDir: true, Facet: FacetUnix},
		{Src: "herdr-app/mods/broadcast", Dest: ".config/herdr-app/mods/broadcast", IsDir: true, Facet: FacetUnix},
		{Src: "espanso", Dest: ".config/espanso", IsDir: true, Facet: FacetUnix},
		// T3 Code: the files it writes through symlinks whole. keybindings.json
		// and keybindings-migrations travel together, or T3 re-adds defaults.
		// The JSON settings files hold machine state and are dotf t3's job.
		{Src: "t3/keybindings.json", Dest: ".t3/userdata/keybindings.json", Facet: FacetUnix, RequiresDir: ".t3/userdata"},
		{Src: "t3/keybindings-migrations", Dest: ".t3/userdata/keybindings-migrations", Facet: FacetUnix, RequiresDir: ".t3/userdata"},
		{Src: "t3/themes", Dest: ".t3/userdata/themes", IsDir: true, Facet: FacetUnix, RequiresDir: ".t3/userdata"},

		// generic_linux_desktop_configs (Linux family, opt-in; directories —
		// LinuxDesktopGuardError refuses to write this set with backups off)
		{Src: "hypr", Dest: ".config/hypr", IsDir: true, Facet: FacetHyprland},
		{Src: "waybar", Dest: ".config/waybar", IsDir: true, Facet: FacetHyprland},
		{Src: "swayosd", Dest: ".config/swayosd", IsDir: true, Facet: FacetHyprland},
		{Src: "mako", Dest: ".config/mako", IsDir: true, Facet: FacetHyprland},
		{Src: "wlogout", Dest: ".config/wlogout", IsDir: true, Facet: FacetHyprland},
		{Src: "fuzzel", Dest: ".config/fuzzel", IsDir: true, Facet: FacetHyprland},
		{Src: "satty", Dest: ".config/satty", IsDir: true, Facet: FacetHyprland},

		// omarchy_hypr_overlay (Omarchy host, opt-in; single files so Omarchy
		// keeps owning the rest of ~/.config/hypr, including monitors.lua)
		{Src: "omarchy/hypr/hyprland.lua", Dest: ".config/hypr/hyprland.lua", Facet: FacetOmarchy},
		{Src: "omarchy/hypr/bindings.lua", Dest: ".config/hypr/bindings.lua", Facet: FacetOmarchy},
		{Src: "omarchy/hypr/input.lua", Dest: ".config/hypr/input.lua", Facet: FacetOmarchy},
		{Src: "omarchy/hypr/looknfeel.lua", Dest: ".config/hypr/looknfeel.lua", Facet: FacetOmarchy},
		{Src: "omarchy/hypr/envs.lua", Dest: ".config/hypr/envs.lua", Facet: FacetOmarchy},
		{Src: "omarchy/hypr/windows.lua", Dest: ".config/hypr/windows.lua", Facet: FacetOmarchy},
		{Src: "omarchy/hypr/autostart.lua", Dest: ".config/hypr/autostart.lua", Facet: FacetOmarchy},
		// Shared window rules and keybindings, also loaded by the standalone
		// hypr/ set through its own dir link (hypr/lib/common.lua).
		{Src: "hypr/lib", Dest: ".config/hypr/lib", IsDir: true, Facet: FacetOmarchy},
		// Quickshell bar widgets (ports of the waybar disk/net scripts); the
		// shell discovers them here, omarchy/setup.sh enables and places them.
		{Src: "omarchy/plugins/disk-activity", Dest: ".config/omarchy/plugins/dotfiles.disk-activity", IsDir: true, Facet: FacetOmarchy},
		{Src: "omarchy/plugins/net-activity", Dest: ".config/omarchy/plugins/dotfiles.net-activity", IsDir: true, Facet: FacetOmarchy},

		// launcher_configs (Linux family, opt-in)
		{Src: "launchers/applications/alacritty-float.desktop", Dest: ".local/share/applications/alacritty-float.desktop", Facet: FacetHyprland},
		{Src: "launchers/applications/arch-update.desktop", Dest: ".local/share/applications/arch-update.desktop", Facet: FacetArchDesktop},
		{Src: "launchers/applications/gedit-float.desktop", Dest: ".local/share/applications/gedit-float.desktop", Facet: FacetHyprland},
		{Src: "launchers/applications/wifi-tui.desktop", Dest: ".local/share/applications/wifi-tui.desktop", Facet: FacetHyprland},

		// linux_configs (Linux family — ADR-12: the unit is not Arch-specific)
		{Src: "common/systemd/user/tmux.service", Dest: ".config/systemd/user/tmux.service", Facet: FacetLinux},
		{Src: "claude-desktop/claude-desktop-flags.conf", Dest: ".config/claude-desktop-flags.conf", Facet: FacetLinux},
		{Src: "launchers/applications/securecrt-url.desktop", Dest: ".local/share/applications/securecrt-url.desktop", Facet: FacetLinux},

		// utility_dirs (directory)
		{Src: "bin", Dest: ".bin", IsDir: true, Facet: FacetAll},

		// special_symlinks
		{Src: "ssh/config", Dest: ".ssh/config", Facet: FacetAll},
		{Src: "dotenv", Dest: ".config/direnv", IsDir: true, Facet: FacetAll},
		{Src: "branchlet/settings.json", Dest: ".branchlet/settings.json", Facet: FacetAll},
		{Src: "atuin/config.toml", Dest: ".config/atuin/config.toml", Facet: FacetAll},
		{Src: "lazygit/config.yml", Dest: ".config/lazygit/config.yml", Facet: FacetAll},
		{Src: "ripgrep/config", Dest: ".config/ripgrep/config", Facet: FacetAll},
		{Src: "zed/keymap.json", Dest: ".config/zed/keymap.json", Facet: FacetAll},

		// Zed settings copy exception (copy+overwrite, 0644; not symlinked)
		{Src: "zed/settings.json", Dest: ".config/zed/settings.json", Copy: true, Facet: FacetAll},
	}
}

// isLinuxFamily reports whether os is treated as a Linux-family host, mirroring
// the Ansible `is_linux_family` predicate (os_family in RedHat/Debian/Suse/
// Archlinux).
//
// OSWSL is deliberately included: modern WSL with /etc/os-release resolves to a
// concrete distro family (matching Ansible), so only a WSL host lacking
// os-release yields OSWSL. Treating OSWSL as Linux-family preserves parity for
// that edge case; see TestFaceting_WSL.
func isLinuxFamily(os platform.OS) bool {
	switch os {
	case platform.OSDebian, platform.OSRedHat, platform.OSArch, platform.OSSUSE, platform.OSWSL:
		return true
	default:
		return false
	}
}

// applies reports whether spec is active on the host: the Facet gates plus the
// spec's RequiresDir, when it names one.
func (e *Engine) applies(spec LinkSpec, info platform.Info, opts Options) bool {
	if !applies(spec, info, opts) {
		return false
	}
	if spec.RequiresDir == "" {
		return true
	}
	fi, err := os.Stat(filepath.Join(e.home, spec.RequiresDir))
	return err == nil && fi.IsDir()
}

// applies reports whether spec is active on the host described by info under
// opts, implementing the Facet gates.
func applies(spec LinkSpec, info platform.Info, opts Options) bool {
	switch spec.Facet {
	case FacetAll:
		return true
	case FacetMacOS:
		return info.OS == platform.OSMacOS
	case FacetHyprland:
		return isLinuxFamily(info.OS) && opts.ManageHyprland && !info.Omarchy
	case FacetLinux:
		return isLinuxFamily(info.OS)
	case FacetUnix:
		return info.OS == platform.OSMacOS || platform.IsLinuxFamily(info.OS)
	case FacetArchDesktop:
		return info.OS == platform.OSArch && opts.ManageHyprland && !info.Omarchy
	case FacetOmarchy:
		return info.OS == platform.OSArch && opts.ManageHyprland && info.Omarchy
	default:
		return false
	}
}
