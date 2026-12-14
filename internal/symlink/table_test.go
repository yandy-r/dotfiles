package symlink

import (
	"testing"

	"github.com/yandy-r/dotfiles/internal/platform"
)

func TestTable_Count(t *testing.T) {
	if got, want := len(DefaultTable()), 65; got != want {
		t.Errorf("len(DefaultTable()) = %d, want %d", got, want)
	}
}

func TestTable_FacetCounts(t *testing.T) {
	counts := map[Facet]int{}
	for _, spec := range DefaultTable() {
		counts[spec.Facet]++
	}

	want := map[Facet]int{
		FacetAll:         29,
		FacetMacOS:       2,
		FacetLinux:       3,
		FacetUnix:        10,
		FacetHyprland:    10,
		FacetArchDesktop: 1,
		FacetOmarchy:     10,
	}
	for facet, wantN := range want {
		if got := counts[facet]; got != wantN {
			t.Errorf("facet %d count = %d, want %d", facet, got, wantN)
		}
	}
}

// TestTable_Golden encodes the expected entry set inline and diffs it against
// DefaultTable, so any unintended drift fails CI.
func TestTable_Golden(t *testing.T) {
	want := []LinkSpec{
		{Src: "bash/bashrc", Dest: ".bashrc", Facet: FacetAll},
		{Src: "bash/bash_profile", Dest: ".bash_profile", Facet: FacetAll},
		{Src: "bash/profile", Dest: ".profile", Facet: FacetAll},
		{Src: "bash/.fzf.bash", Dest: ".fzf.bash", Facet: FacetAll},
		{Src: "zsh/zshrc", Dest: ".zshrc", Facet: FacetAll},
		{Src: "zsh/zprofile", Dest: ".zprofile", Facet: FacetAll},
		{Src: "zsh/fzf.zsh", Dest: ".fzf.zsh", Facet: FacetAll},
		{Src: "common/gitconfig", Dest: ".gitconfig", Facet: FacetAll},
		{Src: "common/gitignore", Dest: ".gitignore", Facet: FacetAll},
		{Src: "common/tmux.conf", Dest: ".tmux.conf", Facet: FacetAll},
		{Src: "common/screenrc", Dest: ".screenrc", Facet: FacetAll},
		{Src: "common/wgetrc", Dest: ".wgetrc", Facet: FacetAll},
		{Src: "shellcheck/shellcheckrc", Dest: ".shellcheckrc", Facet: FacetAll},
		{Src: "starship.toml", Dest: ".config/starship.toml", Facet: FacetAll},
		{Src: "nvim", Dest: ".config/nvim", IsDir: true, Facet: FacetAll},
		{Src: "wezterm", Dest: ".config/wezterm", IsDir: true, Facet: FacetAll},
		{Src: "ghostty", Dest: ".config/ghostty", IsDir: true, Facet: FacetAll},
		{Src: "mise", Dest: ".config/mise", IsDir: true, Facet: FacetAll},
		{Src: "alacritty", Dest: ".config/alacritty", IsDir: true, Facet: FacetAll},
		{Src: "blesh", Dest: ".config/blesh", IsDir: true, Facet: FacetAll},
		{Src: "aerospace", Dest: ".config/aerospace", IsDir: true, Facet: FacetMacOS},
		{Src: "rex/init.lua", Dest: ".config/rex/init.lua", Facet: FacetMacOS},
		{Src: "herdr/config.toml", Dest: ".config/herdr/config.toml", Facet: FacetUnix},
		{Src: "herdr-app/keys.json", Dest: ".config/herdr-app/keys.json", Facet: FacetUnix},
		{Src: "herdr-app/settings.json", Dest: ".config/herdr-app/settings.json", Facet: FacetUnix},
		{Src: "herdr-app/themes/catppuccin-mocha.json", Dest: ".config/herdr-app/themes/catppuccin-mocha.json", Facet: FacetUnix},
		{Src: "herdr-app/mods/prefix", Dest: ".config/herdr-app/mods/prefix", IsDir: true, Facet: FacetUnix},
		{Src: "herdr-app/mods/broadcast", Dest: ".config/herdr-app/mods/broadcast", IsDir: true, Facet: FacetUnix},
		{Src: "espanso", Dest: ".config/espanso", IsDir: true, Facet: FacetUnix},
		{Src: "t3/keybindings.json", Dest: ".t3/userdata/keybindings.json", Facet: FacetUnix, RequiresDir: ".t3/userdata"},
		{Src: "t3/keybindings-migrations", Dest: ".t3/userdata/keybindings-migrations", Facet: FacetUnix, RequiresDir: ".t3/userdata"},
		{Src: "t3/themes", Dest: ".t3/userdata/themes", IsDir: true, Facet: FacetUnix, RequiresDir: ".t3/userdata"},
		{Src: "hypr", Dest: ".config/hypr", IsDir: true, Facet: FacetHyprland},
		{Src: "waybar", Dest: ".config/waybar", IsDir: true, Facet: FacetHyprland},
		{Src: "swayosd", Dest: ".config/swayosd", IsDir: true, Facet: FacetHyprland},
		{Src: "mako", Dest: ".config/mako", IsDir: true, Facet: FacetHyprland},
		{Src: "wlogout", Dest: ".config/wlogout", IsDir: true, Facet: FacetHyprland},
		{Src: "fuzzel", Dest: ".config/fuzzel", IsDir: true, Facet: FacetHyprland},
		{Src: "satty", Dest: ".config/satty", IsDir: true, Facet: FacetHyprland},
		{Src: "omarchy/hypr/hyprland.lua", Dest: ".config/hypr/hyprland.lua", Facet: FacetOmarchy},
		{Src: "omarchy/hypr/bindings.lua", Dest: ".config/hypr/bindings.lua", Facet: FacetOmarchy},
		{Src: "omarchy/hypr/input.lua", Dest: ".config/hypr/input.lua", Facet: FacetOmarchy},
		{Src: "omarchy/hypr/looknfeel.lua", Dest: ".config/hypr/looknfeel.lua", Facet: FacetOmarchy},
		{Src: "omarchy/hypr/envs.lua", Dest: ".config/hypr/envs.lua", Facet: FacetOmarchy},
		{Src: "omarchy/hypr/windows.lua", Dest: ".config/hypr/windows.lua", Facet: FacetOmarchy},
		{Src: "omarchy/hypr/autostart.lua", Dest: ".config/hypr/autostart.lua", Facet: FacetOmarchy},
		{Src: "hypr/lib", Dest: ".config/hypr/lib", IsDir: true, Facet: FacetOmarchy},
		{Src: "omarchy/plugins/disk-activity", Dest: ".config/omarchy/plugins/dotfiles.disk-activity", IsDir: true, Facet: FacetOmarchy},
		{Src: "omarchy/plugins/net-activity", Dest: ".config/omarchy/plugins/dotfiles.net-activity", IsDir: true, Facet: FacetOmarchy},
		{Src: "launchers/applications/alacritty-float.desktop", Dest: ".local/share/applications/alacritty-float.desktop", Facet: FacetHyprland},
		{Src: "launchers/applications/arch-update.desktop", Dest: ".local/share/applications/arch-update.desktop", Facet: FacetArchDesktop},
		{Src: "launchers/applications/gedit-float.desktop", Dest: ".local/share/applications/gedit-float.desktop", Facet: FacetHyprland},
		{Src: "launchers/applications/wifi-tui.desktop", Dest: ".local/share/applications/wifi-tui.desktop", Facet: FacetHyprland},
		{Src: "common/systemd/user/tmux.service", Dest: ".config/systemd/user/tmux.service", Facet: FacetLinux},
		{Src: "claude-desktop/claude-desktop-flags.conf", Dest: ".config/claude-desktop-flags.conf", Facet: FacetLinux},
		{Src: "launchers/applications/securecrt-url.desktop", Dest: ".local/share/applications/securecrt-url.desktop", Facet: FacetLinux},
		{Src: "bin", Dest: ".bin", IsDir: true, Facet: FacetAll},
		{Src: "ssh/config", Dest: ".ssh/config", Facet: FacetAll},
		{Src: "dotenv", Dest: ".config/direnv", IsDir: true, Facet: FacetAll},
		{Src: "branchlet/settings.json", Dest: ".branchlet/settings.json", Facet: FacetAll},
		{Src: "atuin/config.toml", Dest: ".config/atuin/config.toml", Facet: FacetAll},
		{Src: "lazygit/config.yml", Dest: ".config/lazygit/config.yml", Facet: FacetAll},
		{Src: "ripgrep/config", Dest: ".config/ripgrep/config", Facet: FacetAll},
		{Src: "zed/keymap.json", Dest: ".config/zed/keymap.json", Facet: FacetAll},
		{Src: "zed/settings.json", Dest: ".config/zed/settings.json", Copy: true, Facet: FacetAll},
	}

	got := DefaultTable()
	if len(got) != len(want) {
		t.Fatalf("len(DefaultTable()) = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestApplies(t *testing.T) {
	tests := []struct {
		name  string
		facet Facet
		os    platform.OS
		ld    bool
		want  bool
	}{
		{"all-on-debian", FacetAll, platform.OSDebian, false, true},
		{"all-on-macos", FacetAll, platform.OSMacOS, false, true},
		{"macos-on-macos", FacetMacOS, platform.OSMacOS, false, true},
		{"macos-on-arch", FacetMacOS, platform.OSArch, false, false},
		{"desktop-arch-ld-on", FacetHyprland, platform.OSArch, true, true},
		{"desktop-arch-ld-off", FacetHyprland, platform.OSArch, false, false},
		{"desktop-debian-ld-on", FacetHyprland, platform.OSDebian, true, true},
		{"desktop-macos-ld-on", FacetHyprland, platform.OSMacOS, true, false},
		{"desktop-generic-linux-ld-on", FacetHyprland, platform.OSLinux, true, false},
		{"linux-on-redhat", FacetLinux, platform.OSRedHat, false, true},
		{"linux-on-arch", FacetLinux, platform.OSArch, false, true},
		{"linux-on-macos", FacetLinux, platform.OSMacOS, false, false},
		{"linux-on-generic-linux", FacetLinux, platform.OSLinux, false, false},
		{"unix-on-macos", FacetUnix, platform.OSMacOS, false, true},
		{"unix-on-debian", FacetUnix, platform.OSDebian, false, true},
		{"unix-on-generic-linux", FacetUnix, platform.OSLinux, false, true},
		{"unix-on-wsl", FacetUnix, platform.OSWSL, false, true},
		{"unix-on-windows", FacetUnix, platform.OSWindows, false, false},
		{"hyprland-on-redhat-ld-on", FacetHyprland, platform.OSRedHat, true, true},
		{"archdesktop-on-arch-ld-on", FacetArchDesktop, platform.OSArch, true, true},
		{"archdesktop-on-arch-ld-off", FacetArchDesktop, platform.OSArch, false, false},
		{"archdesktop-on-redhat-ld-on", FacetArchDesktop, platform.OSRedHat, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := LinkSpec{Facet: tt.facet}
			info := platform.Info{OS: tt.os}
			opts := Options{ManageHyprland: tt.ld}
			if got := applies(spec, info, opts); got != tt.want {
				t.Errorf("applies(facet=%d, os=%s, ld=%t) = %t, want %t",
					tt.facet, tt.os, tt.ld, got, tt.want)
			}
		})
	}
}

// TestApplies_Omarchy locks the Omarchy swap: on an Omarchy host --hyprland
// deploys the FacetOmarchy overlay and never the standalone Hyprland set.
func TestApplies_Omarchy(t *testing.T) {
	tests := []struct {
		name    string
		facet   Facet
		os      platform.OS
		omarchy bool
		ld      bool
		want    bool
	}{
		{"hyprland-on-omarchy-ld-on", FacetHyprland, platform.OSArch, true, true, false},
		{"archdesktop-on-omarchy-ld-on", FacetArchDesktop, platform.OSArch, true, true, false},
		{"omarchy-on-omarchy-ld-on", FacetOmarchy, platform.OSArch, true, true, true},
		{"omarchy-on-omarchy-ld-off", FacetOmarchy, platform.OSArch, true, false, false},
		{"omarchy-on-plain-arch-ld-on", FacetOmarchy, platform.OSArch, false, true, false},
		{"omarchy-on-debian-ld-on", FacetOmarchy, platform.OSDebian, true, true, false},
		{"all-on-omarchy", FacetAll, platform.OSArch, true, false, true},
		{"linux-on-omarchy", FacetLinux, platform.OSArch, true, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := platform.Info{OS: tt.os, Omarchy: tt.omarchy}
			if got := applies(LinkSpec{Facet: tt.facet}, info, Options{ManageHyprland: tt.ld}); got != tt.want {
				t.Errorf("applies(facet=%d, os=%s, omarchy=%t, ld=%t) = %t, want %t",
					tt.facet, tt.os, tt.omarchy, tt.ld, got, tt.want)
			}
		})
	}
}

// TestFaceting_WSL documents the decision to treat OSWSL as Linux-family so a
// WSL host lacking /etc/os-release still gets the Linux desktop set (parity).
func TestFaceting_WSL(t *testing.T) {
	if !isLinuxFamily(platform.OSWSL) {
		t.Error("isLinuxFamily(OSWSL) = false, want true (WSL treated as Linux-family)")
	}
	spec := LinkSpec{Facet: FacetHyprland}
	info := platform.Info{OS: platform.OSWSL}
	if !applies(spec, info, Options{ManageHyprland: true}) {
		t.Error("FacetHyprland does not apply on OSWSL with --hyprland, want it to apply")
	}
}
