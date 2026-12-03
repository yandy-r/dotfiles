package main

import (
	"flag"
	"reflect"
	"slices"
	"testing"

	dotfiles "github.com/yandy-r/dotfiles"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/tui"
)

// mapGetenv returns a getenv closure backed by env, so parity tests never touch
// the process environment.
func mapGetenv(env map[string]string) func(string) string {
	return func(key string) string { return env[key] }
}

// TestResolveApplyOptions exercises the flag/env parity matrix: each field is
// set once by its flag and once by its env equivalent, and the pass-through and
// homebrew tristate fields are checked.
func TestResolveApplyOptions(t *testing.T) {
	tests := []struct {
		name  string
		flags applyFlags
		env   map[string]string
		want  applyOptions
	}{
		{
			name:  "force flag implies headless",
			flags: applyFlags{Force: true},
			want:  applyOptions{Headless: true, Force: true},
		},
		{
			name: "non_interactive env implies headless only",
			env:  map[string]string{"NON_INTERACTIVE": "true"},
			want: applyOptions{Headless: true},
		},
		{
			name: "force_install env implies headless and force",
			env:  map[string]string{"FORCE_INSTALL": "true"},
			want: applyOptions{Headless: true, Force: true},
		},
		{
			name:  "headless flag alone",
			flags: applyFlags{Headless: true},
			want:  applyOptions{Headless: true},
		},
		{
			name:  "gaming flag",
			flags: applyFlags{Gaming: true},
			want:  applyOptions{Gaming: true},
		},
		{
			name: "gaming env",
			env:  map[string]string{"ENABLE_GAMING": "true"},
			want: applyOptions{Gaming: true},
		},
		{
			name:  "hyprland flag",
			flags: applyFlags{Hyprland: true},
			want:  applyOptions{Hyprland: true},
		},
		{
			name: "hyprland env",
			env:  map[string]string{"HYPRLAND": "true"},
			want: applyOptions{Hyprland: true},
		},
		{
			// --linux-desktop/LINUX_DESKTOP are the deprecated aliases: they
			// resolve into the same Hyprland field.
			name:  "linux-desktop flag",
			flags: applyFlags{LinuxDesktop: true},
			want:  applyOptions{Hyprland: true},
		},
		{
			name: "linux-desktop env",
			env:  map[string]string{"LINUX_DESKTOP": "true"},
			want: applyOptions{Hyprland: true},
		},
		{
			name:  "snapper flag",
			flags: applyFlags{Snapper: true},
			want:  applyOptions{Snapper: true},
		},
		{
			name: "snapper env",
			env:  map[string]string{"SNAPPER": "true"},
			want: applyOptions{Snapper: true},
		},
		{
			name:  "plasma flag",
			flags: applyFlags{Plasma: true},
			want:  applyOptions{Plasma: true},
		},
		{
			// The twin is the UNPREFIXED PLASMA: every apply twin is unprefixed
			// (a bootstrap.sh contract), and a one-off DOTF_ prefix here would
			// break resolveApplyOptions' uniform getenv(NAME) shape.
			name: "plasma env",
			env:  map[string]string{"PLASMA": "true"},
			want: applyOptions{Plasma: true},
		},
		{
			name:  "plasma flag and env together",
			flags: applyFlags{Plasma: true},
			env:   map[string]string{"PLASMA": "true"},
			want:  applyOptions{Plasma: true},
		},
		{
			name:  "homebrew false tristate",
			flags: applyFlags{Homebrew: "false"},
			want:  applyOptions{Homebrew: "false"},
		},
		{
			name:  "homebrew absent stays empty",
			flags: applyFlags{},
			want:  applyOptions{Homebrew: ""},
		},
		{
			name:  "dryrun and manifest pass through",
			flags: applyFlags{DryRun: true, Manifest: "/etc/manifest.toml"},
			want:  applyOptions{DryRun: true, Manifest: "/etc/manifest.toml"},
		},
		{
			name:  "no-user-config flag",
			flags: applyFlags{NoUserConfig: true},
			want:  applyOptions{NoUserConfig: true},
		},
		{
			name: "no-user-config env",
			env:  map[string]string{"DOTF_NO_USER_CONFIG": "true"},
			want: applyOptions{NoUserConfig: true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveApplyOptions(tt.flags, mapGetenv(tt.env))
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("resolveApplyOptions() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestResolveApplyOptions_Precedence verifies flag > env is a logical OR: a flag
// set with its env unset stays on, and the env alone flips the field on.
func TestResolveApplyOptions_Precedence(t *testing.T) {
	// Flag on, env explicitly empty: still on.
	got := resolveApplyOptions(applyFlags{Gaming: true}, mapGetenv(map[string]string{"ENABLE_GAMING": ""}))
	if !got.Gaming {
		t.Errorf("Gaming = false with --gaming and ENABLE_GAMING empty, want true")
	}

	// Env alone: on.
	got = resolveApplyOptions(applyFlags{}, mapGetenv(map[string]string{"ENABLE_GAMING": "true"}))
	if !got.Gaming {
		t.Errorf("Gaming = false with ENABLE_GAMING=true and no flag, want true")
	}

	// Neither: off.
	got = resolveApplyOptions(applyFlags{}, mapGetenv(nil))
	if got.Gaming {
		t.Errorf("Gaming = true with no flag and no env, want false")
	}
}

// TestResolveApplyOptions_TruthinessLock locks the bootstrap contract that only
// the exact string "true" is truthy; "1", "yes", "TRUE", etc. must not flip.
func TestResolveApplyOptions_TruthinessLock(t *testing.T) {
	for _, v := range []string{"1", "yes", "TRUE", "True", "on", "y", ""} {
		t.Run("value="+v, func(t *testing.T) {
			env := map[string]string{
				"ENABLE_GAMING":       v,
				"NON_INTERACTIVE":     v,
				"FORCE_INSTALL":       v,
				"HYPRLAND":            v,
				"LINUX_DESKTOP":       v,
				"SNAPPER":             v,
				"PLASMA":              v,
				"DOTF_NO_USER_CONFIG": v,
			}
			got := resolveApplyOptions(applyFlags{}, mapGetenv(env))
			if got.Gaming || got.Headless || got.Force || got.Hyprland || got.Snapper || got.Plasma || got.NoUserConfig {
				t.Errorf("non-\"true\" value %q flipped a field: %+v", v, got)
			}
		})
	}
}

func testIntentsManifest() *manifest.Manifest {
	return &manifest.Manifest{
		Intents: map[string]manifest.Intent{
			"base":      {Default: true},
			"dev":       {Default: true},
			"gaming":    {},
			"runtimes":  {},
			"ai":        {},
			"cloud":     {},
			"git-tools": {},
		},
	}
}

func TestApplyRequestedIntents(t *testing.T) {
	tests := []struct {
		name string
		args []string
		env  map[string]string
		want []string
	}{
		{name: "no requests"},
		{name: "repeatable intent flag", args: []string{"--intent", "ai", "--intent", "cloud"}, want: []string{"ai", "cloud"}},
		{name: "gaming flag", args: []string{"--gaming"}, want: []string{"gaming"}},
		{name: "gaming env", env: map[string]string{"ENABLE_GAMING": "true"}, want: []string{"gaming"}},
		{name: "gaming env requires true", env: map[string]string{"ENABLE_GAMING": "1"}},
		{name: "intent and gaming flags combine", args: []string{"--intent", "ai", "--gaming"}, want: []string{"ai", "gaming"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := flag.NewFlagSet("apply", flag.ContinueOnError)
			flags := setApplyFlags(fs)
			if err := fs.Parse(tt.args); err != nil {
				t.Fatal(err)
			}

			opts := resolveApplyOptions(*flags, mapGetenv(tt.env))
			if got := opts.requestedIntents(); !slices.Equal(got, tt.want) {
				t.Errorf("requestedIntents() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestResolveIntents covers the headless intent set: the sorted
// `default = true` intents, gaming appended when flagged, explicit --intent
// narrowing, and order-preserving dedupe.
func TestResolveIntents(t *testing.T) {
	m := testIntentsManifest()

	tests := []struct {
		name string
		opts applyOptions
		want []string
	}{
		{
			name: "default is the sorted default = true intents; default = false intents excluded",
			opts: applyOptions{},
			want: []string{"base", "dev"},
		},
		{
			name: "provisioning-parity bundle opted in via --intent",
			opts: applyOptions{Intents: []string{"runtimes"}},
			want: []string{"runtimes"},
		},
		{
			name: "gaming appended when flagged",
			opts: applyOptions{Gaming: true},
			want: []string{"base", "dev", "gaming"},
		},
		{
			name: "explicit intents narrow and skip manifest scan",
			opts: applyOptions{Intents: []string{"custom"}},
			want: []string{"custom"},
		},
		{
			name: "explicit intents plus gaming flag",
			opts: applyOptions{Intents: []string{"custom"}, Gaming: true},
			want: []string{"custom", "gaming"},
		},
		{
			name: "dedupe preserves first-seen order",
			opts: applyOptions{Intents: []string{"base", "gaming"}, Gaming: true},
			want: []string{"base", "gaming"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveIntents(m, tt.opts)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("resolveIntents() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestResolveIntents_EmbeddedOptInExcluded: against the real embedded manifest,
// the headless default set (no --intent) must never pull in the opt-in tool
// bundles. resolveIntents reads the manifest's `default`, so flipping one of
// these to `default = true` would silently install that intent on every host.
func TestResolveIntents_EmbeddedOptInExcluded(t *testing.T) {
	m, err := manifest.LoadFS(dotfiles.ManifestFS, "manifest/packages.toml")
	if err != nil {
		t.Fatalf("load embedded manifest: %v", err)
	}
	got := resolveIntents(m, applyOptions{})
	for _, name := range []string{"k8s", "cloud", "ai", "runtimes", "git-tools", "system", "desktop", "gaming"} {
		if _, ok := m.Intents[name]; !ok {
			t.Fatalf("intent %q missing from embedded manifest", name)
		}
		if slices.Contains(got, name) {
			t.Errorf("headless default intents = %v, want opt-in %q excluded", got, name)
		}
	}
}

// TestHeadlessDefaultSet_EmbeddedPinned pins the exact headless default set
// (`dotf apply --headless` with no --intent and no feature flags) resolved
// from the embedded manifest: the intents, and the union of packages those
// intents expand to before any per-host applicability filtering. It exists so
// the default install set can never change unnoticed (YAN-2742): a manifest
// `default` edit that adds or drops a default intent or package fails here,
// and the change that means it updates these lists on purpose.
func TestHeadlessDefaultSet_EmbeddedPinned(t *testing.T) {
	m, err := manifest.LoadFS(dotfiles.ManifestFS, "manifest/packages.toml")
	if err != nil {
		t.Fatalf("load embedded manifest: %v", err)
	}

	intents := resolveIntents(m, applyOptions{})
	wantIntents := []string{"base", "dev", "fonts"}
	if !reflect.DeepEqual(intents, wantIntents) {
		t.Errorf("headless default intents = %q, want %q", intents, wantIntents)
	}

	var pkgs []string
	for _, pkg := range packagesForIntents(m, intents) {
		pkgs = append(pkgs, pkg.Name)
	}
	slices.Sort(pkgs)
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
		"herdr",
		"herdr-macos",
		"jetbrains-mono-nerd-font",
		"jq",
		"kate",
		"lazygit",
		"lazygit-bin",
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
		t.Errorf("headless default packages =\n%q\nwant\n%q", pkgs, wantPkgs)
	}
}

// TestBaseIntent_EmbeddedPinned pins what `dotf apply --headless --intent base`
// resolves from the embedded manifest. base must carry delta, neovim and gh
// because the linked gitconfig uses them as pager, editor and GitHub credential
// helper (YAN-2744): a base-only host without them breaks `git diff`, commit
// messages and GitHub HTTPS.
func TestBaseIntent_EmbeddedPinned(t *testing.T) {
	m, err := manifest.LoadFS(dotfiles.ManifestFS, "manifest/packages.toml")
	if err != nil {
		t.Fatalf("load embedded manifest: %v", err)
	}

	intents := resolveIntents(m, applyOptions{Intents: []string{"base"}})
	if want := []string{"base"}; !reflect.DeepEqual(intents, want) {
		t.Fatalf("--intent base intents = %q, want %q", intents, want)
	}

	var pkgs []string
	for _, pkg := range packagesForIntents(m, intents) {
		pkgs = append(pkgs, pkg.Name)
	}
	slices.Sort(pkgs)
	wantPkgs := []string{"delta", "gh", "neovim", "ripgrep", "starship"}
	if !reflect.DeepEqual(pkgs, wantPkgs) {
		t.Errorf("--intent base packages = %q, want %q", pkgs, wantPkgs)
	}
}

// wizardPreticked returns the intents the guided wizard pre-ticks for m with
// nothing requested, read from huh.Option's unexported "selected" field (huh
// has no public getter; tui_test.go's optionSelected does the same).
func wizardPreticked(t *testing.T, m *manifest.Manifest) []string {
	t.Helper()
	var names []string
	for _, opt := range tui.IntentOptions(m) {
		f := reflect.ValueOf(opt).FieldByName("selected")
		if !f.IsValid() {
			t.Fatalf("huh.Option[string] has no field named %q; huh API may have changed", "selected")
		}
		if f.Bool() {
			names = append(names, opt.Value)
		}
	}
	return names
}

// TestHeadlessAndWizardDefaults_Agree: headless apply and the guided wizard
// both derive their default set from the manifest's `default` field
// (YAN-2743), so with no --intent and no requests they must name the same
// intents — on the embedded manifest and on one whose defaults differ.
func TestHeadlessAndWizardDefaults_Agree(t *testing.T) {
	embedded, err := manifest.LoadFS(dotfiles.ManifestFS, "manifest/packages.toml")
	if err != nil {
		t.Fatalf("load embedded manifest: %v", err)
	}
	for name, m := range map[string]*manifest.Manifest{
		"embedded":  embedded,
		"synthetic": testIntentsManifest(),
	} {
		t.Run(name, func(t *testing.T) {
			headless := resolveIntents(m, applyOptions{})
			wizard := wizardPreticked(t, m)
			if !slices.Equal(headless, wizard) {
				t.Errorf("headless default intents = %q, wizard pre-ticked = %q; want equal", headless, wizard)
			}
		})
	}
}

// TestResolveIntents_OverlayDefaults: an overlay that sets `default = true` on
// a shipped intent promotes it into the headless set, and a new overlay intent
// with `default = false` is not installed headlessly (YAN-2743).
func TestResolveIntents_OverlayDefaults(t *testing.T) {
	base, err := manifest.LoadFS(dotfiles.ManifestFS, "manifest/packages.toml")
	if err != nil {
		t.Fatalf("load embedded manifest: %v", err)
	}
	overlay := &manifest.Manifest{
		Intents: map[string]manifest.Intent{
			"k8s":        {Default: true},
			"my-extras":  {Description: "user extras", Default: false, Packages: []string{"jq"}},
			"my-default": {Description: "user default", Default: true, Packages: []string{"jq"}},
		},
	}
	merged, _, err := manifest.Merge(base, manifest.Layer{Name: "overlay.toml", Manifest: overlay})
	if err != nil {
		t.Fatalf("Merge() error = %v", err)
	}

	got := resolveIntents(merged, applyOptions{})
	want := []string{"base", "dev", "fonts", "k8s", "my-default"}
	if !slices.Equal(got, want) {
		t.Errorf("headless default intents with overlay = %q, want %q", got, want)
	}
	if slices.Contains(got, "my-extras") {
		t.Errorf("headless default intents = %q, want default = false overlay intent excluded", got)
	}
	if wizard := wizardPreticked(t, merged); !slices.Equal(got, wizard) {
		t.Errorf("wizard pre-ticked with overlay = %q, want headless set %q", wizard, got)
	}
}
