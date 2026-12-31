package tui

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"charm.land/huh/v2"

	"github.com/yandy-r/dotfiles"
	"github.com/yandy-r/dotfiles/internal/backend"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
	"github.com/yandy-r/dotfiles/internal/privilege"
)

// TestAbortKeyMap asserts the wizard's form-level Quit binding fires on both
// Ctrl+C and Esc, so the user can abort from any step. huh binds Quit to ctrl+c
// only by default; the Esc addition is what makes "graceful exit on Esc" work.
func TestAbortKeyMap(t *testing.T) {
	got := abortKeyMap().Quit.Keys()
	for _, want := range []string{"ctrl+c", "esc"} {
		if !slices.Contains(got, want) {
			t.Errorf("abortKeyMap Quit keys = %v, want to contain %q", got, want)
		}
	}
}

// TestAbortKeyMapDisablesFiltering guards the Esc collision: huh's Select and
// MultiSelect bind Esc to set/clear an active "/" filter, and the form-level
// Quit(esc) shadows that binding. Filtering must therefore be disabled so Esc is
// only ever the abort, never a silently-shadowed filter-clear that aborts the
// wizard mid-filter.
func TestAbortKeyMapDisablesFiltering(t *testing.T) {
	km := abortKeyMap()
	bindings := map[string]bool{
		"Select.Filter":           km.Select.Filter.Enabled(),
		"Select.SetFilter":        km.Select.SetFilter.Enabled(),
		"Select.ClearFilter":      km.Select.ClearFilter.Enabled(),
		"MultiSelect.Filter":      km.MultiSelect.Filter.Enabled(),
		"MultiSelect.SetFilter":   km.MultiSelect.SetFilter.Enabled(),
		"MultiSelect.ClearFilter": km.MultiSelect.ClearFilter.Enabled(),
	}
	for name, enabled := range bindings {
		if enabled {
			t.Errorf("abortKeyMap %s is enabled; want disabled so Esc cannot be shadowed by filter handling", name)
		}
	}
}

// TestErrAbortedAliasesHuh guards the contract that tui.ErrAborted is huh's
// abort sentinel, so cmd/dotf can classify a wizard cancellation via
// errors.Is(err, tui.ErrAborted) without importing huh directly.
func TestErrAbortedAliasesHuh(t *testing.T) {
	if !errors.Is(ErrAborted, huh.ErrUserAborted) {
		t.Errorf("tui.ErrAborted must match huh.ErrUserAborted")
	}
}

// optionSelected reads huh.Option[string]'s unexported "selected" field via
// reflection. huh v2 (charm.land/huh/v2@v2.0.3, see option.go) only exposes
// selection through the fluent Option.Selected(bool) setter used when
// *building* a form field; there is no public getter. Reflect's typed
// accessors (Bool, in this case) can read unexported struct fields directly
// without going through Interface(), so this works without unsafe.
func optionSelected(t *testing.T, opt huh.Option[string]) bool {
	t.Helper()

	f := reflect.ValueOf(opt).FieldByName("selected")
	if !f.IsValid() {
		t.Fatalf("huh.Option[string] has no field named %q; huh API may have changed", "selected")
	}

	return f.Bool()
}

// formOutputPointer reads huh.Form's unexported "output" field via
// reflection and returns the pointer identity of the concrete writer stored
// in it (0 when unset). huh v2 exposes output only through the fluent
// Form.WithOutput setter — there is no public getter — and reflect's
// Pointer accessor can read unexported fields without going through
// Interface(), mirroring the optionSelected helper above.
func formOutputPointer(t *testing.T, form *huh.Form) uintptr {
	t.Helper()

	f := reflect.ValueOf(form).Elem().FieldByName("output")
	if !f.IsValid() {
		t.Fatalf("huh.Form has no field named %q; huh API may have changed", "output")
	}
	if f.IsNil() {
		return 0
	}

	return f.Elem().Pointer()
}

// TestConfigureWizard asserts the wizard form always routes its transcript
// to stderr. stdout is reserved for the machine-greppable key=value plan
// preview; without the explicit WithOutput, huh's accessible mode defaults
// to stdout, so `dotf plan > plan.txt` would swallow every prompt into the
// redirect and appear hung.
func TestConfigureWizard(t *testing.T) {
	tests := []struct {
		name       string
		accessible bool
	}{
		{name: "accessible mode writes prompts to stderr", accessible: true},
		{name: "tui mode writes to stderr", accessible: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			form := configureWizard(huh.NewForm(huh.NewGroup(huh.NewConfirm())), tt.accessible)

			got := formOutputPointer(t, form)
			want := reflect.ValueOf(os.Stderr).Pointer()
			if got != want {
				t.Errorf("configureWizard(accessible=%v) form output pointer = %#x, want os.Stderr (%#x)", tt.accessible, got, want)
			}
		})
	}
}

func testManifest() *manifest.Manifest {
	return &manifest.Manifest{
		Intents: map[string]manifest.Intent{
			"base": {
				Description: "Core shell + CLI tooling",
				Default:     true,
				Packages:    []string{"git", "zsh", "starship"},
			},
			"dev": {
				Description: "Development toolchains",
				Default:     true,
				Packages:    []string{"git", "go", "rustup"},
			},
			"desktop": {
				Description: "GUI apps and window management",
				Default:     false,
				Packages:    []string{"aerospace", "ghostty"},
			},
		},
	}
}

func TestIntentOptions(t *testing.T) {
	m := testManifest()

	options := IntentOptions(m)

	if len(options) != len(m.Intents) {
		t.Fatalf("IntentOptions() len = %d, want %d", len(options), len(m.Intents))
	}

	// Options must be sorted by intent name (map key), since map iteration
	// order is randomized.
	wantOrder := []string{"base", "desktop", "dev"}
	for i, opt := range options {
		if opt.Value != wantOrder[i] {
			t.Errorf("options[%d].Value = %q, want %q", i, opt.Value, wantOrder[i])
		}
	}

	wantSelected := map[string]bool{
		"base":    true,
		"dev":     true,
		"desktop": false,
	}

	for _, opt := range options {
		want := wantSelected[opt.Value]
		if got := optionSelected(t, opt); got != want {
			t.Errorf("optionSelected(%q) = %v, want %v", opt.Value, got, want)
		}
	}
}

func TestIntentOptions_LabelIncludesDescription(t *testing.T) {
	m := testManifest()

	options := IntentOptions(m)

	for _, opt := range options {
		intent := m.Intents[opt.Value]
		if intent.Description == "" {
			continue
		}
		if opt.Key == opt.Value {
			t.Errorf("options label for %q = %q, want it to include the description %q", opt.Value, opt.Key, intent.Description)
		}
	}
}

func TestIntentOptions_Empty(t *testing.T) {
	m := &manifest.Manifest{Intents: map[string]manifest.Intent{}}

	options := IntentOptions(m)

	if len(options) != 0 {
		t.Fatalf("IntentOptions() len = %d, want 0", len(options))
	}
}

func TestPackageSelectHeight(t *testing.T) {
	makePackages := func(n int) []manifest.Package {
		pkgs := make([]manifest.Package, n)
		for i := range pkgs {
			pkgs[i] = manifest.Package{Name: string(rune('a' + i))}
		}
		return pkgs
	}

	tests := []struct {
		name string
		m    *manifest.Manifest
		want int
	}{
		{
			name: "empty manifest yields just the title/description offset",
			m:    &manifest.Manifest{},
			want: packageSelectYOffset,
		},
		{
			name: "one package",
			m:    &manifest.Manifest{Packages: makePackages(1)},
			want: 1 + packageSelectYOffset,
		},
		{
			name: "more packages than huh's 8-row default cap",
			m:    &manifest.Manifest{Packages: makePackages(12)},
			want: 12 + packageSelectYOffset,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := packageSelectHeight(tt.m); got != tt.want {
				t.Errorf("packageSelectHeight() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestPackageOptions(t *testing.T) {
	m := testManifest()

	tests := []struct {
		name         string
		intents      []string
		offered      []string
		selected     []string
		wantValues   []string
		wantSelected map[string]bool
	}{
		{
			name:       "first visit checks everything",
			intents:    []string{"base", "dev"},
			offered:    nil,
			selected:   nil,
			wantValues: []string{"git", "go", "rustup", "starship", "zsh"},
			wantSelected: map[string]bool{
				"git": true, "go": true, "rustup": true, "starship": true, "zsh": true,
			},
		},
		{
			name:       "deselection survives adding an intent",
			intents:    []string{"base", "dev", "desktop"},
			offered:    []string{"git", "go", "rustup", "starship", "zsh"},
			selected:   []string{"git", "rustup", "starship", "zsh"}, // user unchecked "go"
			wantValues: []string{"aerospace", "ghostty", "git", "go", "rustup", "starship", "zsh"},
			wantSelected: map[string]bool{
				"aerospace": true, // newly offered by "desktop" → checked
				"ghostty":   true, // newly offered by "desktop" → checked
				"git":       true,
				"go":        false, // user's deselection preserved
				"rustup":    true,
				"starship":  true,
				"zsh":       true,
			},
		},
		{
			name:       "deselection survives removing and re-adding overlap",
			intents:    []string{"base"},
			offered:    []string{"git", "go", "rustup", "starship", "zsh"},
			selected:   []string{"go", "rustup", "starship", "zsh"}, // user unchecked "git"
			wantValues: []string{"git", "starship", "zsh"},
			wantSelected: map[string]bool{
				"git":      false, // previously offered, still unchecked
				"starship": true,
				"zsh":      true,
			},
		},
		{
			name:         "no intents yields no options",
			intents:      nil,
			offered:      nil,
			selected:     nil,
			wantValues:   []string{},
			wantSelected: map[string]bool{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			offered := make(map[string]struct{}, len(tt.offered))
			for _, name := range tt.offered {
				offered[name] = struct{}{}
			}

			options := packageOptions(m, tt.intents, Extras{}, platform.Info{}, nil, offered, tt.selected)

			gotValues := make([]string, 0, len(options))
			for _, opt := range options {
				gotValues = append(gotValues, opt.Value)
			}
			if !reflect.DeepEqual(gotValues, tt.wantValues) {
				t.Fatalf("packageOptions() values = %v, want %v", gotValues, tt.wantValues)
			}

			for _, opt := range options {
				want := tt.wantSelected[opt.Value]
				if got := optionSelected(t, opt); got != want {
					t.Errorf("optionSelected(%q) = %v, want %v", opt.Value, got, want)
				}
			}

			// Every returned option must now be recorded as offered so the
			// next evaluation preserves the user's state for it.
			for _, opt := range options {
				if _, ok := offered[opt.Value]; !ok {
					t.Errorf("offered missing %q after packageOptions()", opt.Value)
				}
			}
		})
	}
}

func TestPackagesForIntents(t *testing.T) {
	m := testManifest()

	tests := []struct {
		name     string
		selected []string
		want     []string
	}{
		{
			name:     "single intent",
			selected: []string{"desktop"},
			want:     []string{"aerospace", "ghostty"},
		},
		{
			name:     "overlapping intents dedupe union",
			selected: []string{"base", "dev"},
			want:     []string{"git", "go", "rustup", "starship", "zsh"},
		},
		{
			name:     "unknown intent skipped",
			selected: []string{"base", "does-not-exist"},
			want:     []string{"git", "starship", "zsh"},
		},
		{
			name:     "no selection",
			selected: nil,
			want:     []string{},
		},
		{
			name:     "order independent, still stable sorted",
			selected: []string{"dev", "base"},
			want:     []string{"git", "go", "rustup", "starship", "zsh"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := PackagesForIntents(m, tt.selected)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("PackagesForIntents(%v) = %v, want %v", tt.selected, got, tt.want)
			}
		})
	}
}

// siblingManifest models an app with one manifest entry per install base, as
// the real manifest does for teams-for-linux: an x86_64 and an arm64 RPM on
// redhat, a Homebrew cask on macOS and an AUR package on Arch, all listed in
// the same intent.
// engineApplies is the production applicability check (cmd/dotf's
// wizardApplies) without a runner: Engine.Applicable only reads the manifest
// entry and host info.
func engineApplies() Applies {
	engine := backend.Default(nil, privilege.NewDropper(context.Background()), "", nil)
	return func(pkg manifest.Package, info platform.Info) bool {
		ok, err := engine.Applicable(pkg, info)
		return err != nil || ok
	}
}

func siblingManifest() *manifest.Manifest {
	return &manifest.Manifest{
		Intents: map[string]manifest.Intent{
			"desktop": {Packages: []string{
				"teams", "teams-arm64", "teams-macos", "teams-arch", "ghostty", "unlisted",
			}},
		},
		Packages: []manifest.Package{
			{Name: "teams", Backend: manifest.BackendPkgURL, Format: "rpm", OS: "redhat", Arch: []string{"x86_64"}, RequiresDesktop: true},
			{Name: "teams-arm64", Backend: manifest.BackendPkgURL, Format: "rpm", OS: "redhat", Arch: []string{"arm64"}, RequiresDesktop: true},
			{Name: "teams-macos", Backend: manifest.BackendPkg, OS: "macos", RequiresDesktop: true, Names: map[string]string{"homebrew": "microsoft-teams"}},
			{Name: "teams-arch", Backend: manifest.BackendAUR, OS: "arch", RequiresDesktop: true},
			{Name: "ghostty", Backend: manifest.BackendPkg, RequiresDesktop: true, Names: map[string]string{
				"pacman": "ghostty", "dnf": "ghostty", "homebrew": "ghostty",
			}},
		},
	}
}

func TestForHost(t *testing.T) {
	m := siblingManifest()

	tests := []struct {
		name string
		info platform.Info
		want []string
	}{
		{
			name: "arch x86_64 shows only the AUR variant",
			info: platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64, PkgMgr: platform.PkgMgrPacman, Desktop: true},
			want: []string{"ghostty", "teams-arch", "unlisted"},
		},
		{
			name: "macos arm64 shows only the cask",
			info: platform.Info{OS: platform.OSMacOS, Arch: platform.ArchARM64, Desktop: true, PkgMgr: platform.PkgMgrHomebrew},
			want: []string{"ghostty", "teams-macos", "unlisted"},
		},
		{
			name: "fedora x86_64 shows only the x86_64 RPM",
			info: platform.Info{OS: platform.OSRedHat, Arch: platform.ArchX86_64, PkgMgr: platform.PkgMgrDNF, Desktop: true},
			want: []string{"ghostty", "teams", "unlisted"},
		},
		{
			name: "fedora arm64 shows only the arm64 RPM",
			info: platform.Info{OS: platform.OSRedHat, Arch: platform.ArchARM64, Desktop: true, PkgMgr: platform.PkgMgrDNF},
			want: []string{"ghostty", "teams-arm64", "unlisted"},
		},
		{
			name: "no desktop session hides desktop-only packages",
			info: platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64, PkgMgr: platform.PkgMgrPacman},
			want: []string{"unlisted"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := forHost(m, PackagesForIntents(m, []string{"desktop"}), tt.info, engineApplies())
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("forHost() = %v, want %v", got, tt.want)
			}

			options := packageOptions(m, []string{"desktop"}, Extras{}, tt.info, engineApplies(), map[string]struct{}{}, nil)
			values := make([]string, 0, len(options))
			for _, opt := range options {
				values = append(values, opt.Value)
			}
			if !reflect.DeepEqual(values, tt.want) {
				t.Errorf("packageOptions() values = %v, want %v", values, tt.want)
			}
		})
	}
}

// TestForHost_EmbeddedManifestShowsOneVariantPerApp is the regression
// for the guided apply wizard listing an app once per install base (e.g.
// teams-for-linux, -arm64, -macos, -arch): on every representative desktop host
// the offered list across all intents holds at most one entry per
// base-plus-platform-sibling group.
func TestWizardHost(t *testing.T) {
	detected := platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64, PkgMgr: platform.PkgMgrPacman, Desktop: true}

	tests := []struct {
		name    string
		info    platform.Info
		os      platform.OS
		wantOS  platform.OS
		wantMgr platform.PkgMgr
	}{
		{name: "confirmed OS keeps the probed manager", info: detected, os: platform.OSArch, wantOS: platform.OSArch, wantMgr: platform.PkgMgrPacman},
		{name: "overridden OS takes its native manager", info: detected, os: platform.OSRedHat, wantOS: platform.OSRedHat, wantMgr: platform.PkgMgrDNF},
		{name: "override to macOS uses Homebrew", info: detected, os: platform.OSMacOS, wantOS: platform.OSMacOS, wantMgr: platform.PkgMgrHomebrew},
		{
			name:    "macOS before the brew bootstrap still models Homebrew",
			info:    platform.Info{OS: platform.OSMacOS, Arch: platform.ArchARM64, PkgMgr: platform.PkgMgrUnknown},
			os:      platform.OSMacOS,
			wantOS:  platform.OSMacOS,
			wantMgr: platform.PkgMgrHomebrew,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := WizardHost(tt.info, tt.os)
			if got.OS != tt.wantOS || got.PkgMgr != tt.wantMgr {
				t.Errorf("WizardHost() = %s/%s, want %s/%s", got.OS, got.PkgMgr, tt.wantOS, tt.wantMgr)
			}
			if got.Arch != tt.info.Arch || got.Desktop != tt.info.Desktop {
				t.Errorf("WizardHost() changed arch/desktop: got %s/%v", got.Arch, got.Desktop)
			}
		})
	}
}

func TestForHost_EmbeddedManifestShowsOneVariantPerApp(t *testing.T) {
	sub, err := fs.Sub(dotfiles.ManifestFS, "manifest")
	if err != nil {
		t.Fatalf("fs.Sub() error = %v", err)
	}
	m, err := manifest.LoadFS(sub, "packages.toml")
	if err != nil {
		t.Fatalf("LoadFS(embedded) error = %v", err)
	}

	intents := make([]string, 0, len(m.Intents))
	for name := range m.Intents {
		intents = append(intents, name)
	}

	// baseOf maps a package name to its app: the name minus a platform
	// sibling suffix when the unsuffixed base is itself a manifest package.
	known := make(map[string]bool, len(m.Packages))
	for _, pkg := range m.Packages {
		known[pkg.Name] = true
	}
	baseOf := func(name string) string {
		for _, suffix := range manifest.PlatformSiblingSuffixes {
			if base, ok := strings.CutSuffix(name, suffix); ok && known[base] {
				return base
			}
		}
		return name
	}

	applies := engineApplies()
	hosts := []platform.Info{
		{OS: platform.OSArch, Arch: platform.ArchX86_64, Desktop: true, PkgMgr: platform.PkgMgrPacman},
		{OS: platform.OSArch, Arch: platform.ArchARM64, Desktop: true, PkgMgr: platform.PkgMgrPacman},
		{OS: platform.OSRedHat, Arch: platform.ArchX86_64, Desktop: true, PkgMgr: platform.PkgMgrDNF},
		{OS: platform.OSRedHat, Arch: platform.ArchARM64, Desktop: true, PkgMgr: platform.PkgMgrDNF},
		{OS: platform.OSDebian, Arch: platform.ArchX86_64, Desktop: true, PkgMgr: platform.PkgMgrAPT},
		{OS: platform.OSDebian, Arch: platform.ArchARM64, Desktop: true, PkgMgr: platform.PkgMgrAPT},
		{OS: platform.OSMacOS, Arch: platform.ArchARM64, Desktop: true, PkgMgr: platform.PkgMgrHomebrew},
		{OS: platform.OSMacOS, Arch: platform.ArchX86_64, Desktop: true, PkgMgr: platform.PkgMgrHomebrew},
	}
	for _, host := range hosts {
		t.Run(string(host.OS)+"/"+string(host.Arch), func(t *testing.T) {
			seen := make(map[string]string)
			for _, name := range forHost(m, PackagesForIntents(m, intents), WizardHost(host, host.OS), applies) {
				base := baseOf(name)
				if prev, dup := seen[base]; dup {
					t.Errorf("app %q offered twice: %q and %q", base, prev, name)
				}
				seen[base] = name
			}
		})
	}
}

// TestWizardDefaultSet_EmbeddedPinned pins the guided wizard's pre-ticked set
// against the embedded manifest: the intents IntentOptions checks by default
// (`default = true`), and the packages those intents expand to before per-host
// applicability filtering. Like the headless pin in cmd/dotf, it
// fails on any unannounced change to what the wizard offers checked, so a
// change that means it updates these lists on purpose.
func TestWizardDefaultSet_EmbeddedPinned(t *testing.T) {
	sub, err := fs.Sub(dotfiles.ManifestFS, "manifest")
	if err != nil {
		t.Fatalf("fs.Sub() error = %v", err)
	}
	m, err := manifest.LoadFS(sub, "packages.toml")
	if err != nil {
		t.Fatalf("LoadFS(embedded) error = %v", err)
	}

	var intents []string
	for _, opt := range IntentOptions(m) {
		if optionSelected(t, opt) {
			intents = append(intents, opt.Value)
		}
	}
	// dev is `default = true` so the headless set stays
	// unchanged; the wizard pre-ticks it as a result.
	wantIntents := []string{"base", "dev", "fonts"}
	if !reflect.DeepEqual(intents, wantIntents) {
		t.Errorf("wizard pre-ticked intents = %q, want %q", intents, wantIntents)
	}

	pkgs := PackagesForIntents(m, intents)
	wantPkgs := []string{
		"atuin",
		"bat",
		"black",
		"blesh",
		"delta",
		"direnv",
		"docker-ce",
		"eza",
		"fd",
		"fzf",
		"gh",
		"htop",
		"jetbrains-mono-nerd-font",
		"jq",
		"kate",
		"lazygit",
		"lazygit-bin",
		"ncdu",
		"neovim",
		"ripgrep",
		"ruby",
		"ruby-devel",
		"ruff",
		"starship",
		"tmux",
		"uv",
		"yazi",
		"yazi-bin",
		"yazi-debian-bin",
		"zoxide",
		"zsh-autosuggestions",
		"zsh-autosuggestions-macos",
		"zsh-syntax-highlighting",
		"zsh-syntax-highlighting-macos",
	}
	if !reflect.DeepEqual(pkgs, wantPkgs) {
		t.Errorf("wizard pre-ticked packages = %q, want %q", pkgs, wantPkgs)
	}

	headless := platform.Info{OS: platform.OSArch, Arch: platform.ArchX86_64, PkgMgr: platform.PkgMgrPacman}
	wantHost := []string{
		"atuin",
		"bat",
		"black",
		"blesh",
		"delta",
		"direnv",
		"eza",
		"fd",
		"fzf",
		"gh",
		"htop",
		"jq",
		"lazygit",
		"ncdu",
		"neovim",
		"ripgrep",
		"ruby",
		"ruby-devel",
		"ruff",
		"starship",
		"tmux",
		"uv",
		"yazi",
		"zoxide",
		"zsh-autosuggestions",
		"zsh-syntax-highlighting",
	}
	if got, want := forHost(m, PackagesForIntents(m, intents), headless, engineApplies()), wantHost; !slices.Equal(got, want) {
		t.Errorf("wizard pre-ticked packages on headless Arch = %q, want %q", got, want)
	}
}

func TestForHost_EmbeddedDesktopGates(t *testing.T) {
	m, err := manifest.LoadFS(dotfiles.ManifestFS, "manifest/packages.toml")
	if err != nil {
		t.Fatalf("load embedded manifest: %v", err)
	}

	intents := []string{"dev", "fonts", "gaming"}
	gated := []string{"jetbrains-mono-nerd-font", "kate", "lib32-vulkan-radeon", "vulkan-radeon"}
	applies := engineApplies()
	for _, tt := range []struct {
		name    string
		os      platform.OS
		pkgMgr  platform.PkgMgr
		desktop bool
		want    []string
	}{
		{name: "headless Arch", os: platform.OSArch, pkgMgr: platform.PkgMgrPacman},
		{name: "Arch desktop", os: platform.OSArch, pkgMgr: platform.PkgMgrPacman, desktop: true, want: gated},
		{name: "headless WSL", os: platform.OSWSL, pkgMgr: platform.PkgMgrAPT},
		{name: "WSLg", os: platform.OSWSL, pkgMgr: platform.PkgMgrAPT, desktop: true, want: []string{"jetbrains-mono-nerd-font", "kate"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			host := platform.Info{OS: tt.os, PkgMgr: tt.pkgMgr, Arch: platform.ArchX86_64, Desktop: tt.desktop}
			pkgs := forHost(m, PackagesForIntents(m, intents), host, applies)
			for _, pkg := range gated {
				if got, want := slices.Contains(pkgs, pkg), slices.Contains(tt.want, pkg); got != want {
					t.Errorf("%s applicable = %t, want %t", pkg, got, want)
				}
			}
		})
	}
}

func TestDedupeSorted(t *testing.T) {
	in := []string{"zsh", "bat", "zsh", "atuin", "bat"}
	orig := slices.Clone(in)

	got := dedupeSorted(in)
	want := []string{"atuin", "bat", "zsh"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("dedupeSorted(%v) = %v, want %v", orig, got, want)
	}
	if !reflect.DeepEqual(in, orig) {
		t.Errorf("dedupeSorted mutated input: got %v, want %v", in, orig)
	}
	if empty := dedupeSorted(nil); empty == nil || len(empty) != 0 {
		t.Errorf("dedupeSorted(nil) = %#v, want non-nil empty slice", empty)
	}
}
