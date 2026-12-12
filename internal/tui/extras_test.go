package tui

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// extrasManifest is testManifest with optional members on dev and desktop.
func extrasManifest() *manifest.Manifest {
	m := testManifest()
	dev := m.Intents["dev"]
	dev.Optional = []string{"delve"}
	m.Intents["dev"] = dev
	desktop := m.Intents["desktop"]
	desktop.Optional = []string{"gimp"}
	m.Intents["desktop"] = desktop
	return m
}

// checkedNames returns the option values and which of them arrive checked.
func checkedNames(t *testing.T, m *manifest.Manifest, intents []string, extras Extras, applies Applies) (offered, checked []string) {
	t.Helper()
	for _, opt := range packageOptions(m, intents, extras, platform.Info{}, applies, make(map[string]struct{}), nil) {
		offered = append(offered, opt.Value)
		if optionSelected(t, opt) {
			checked = append(checked, opt.Value)
		}
	}
	return offered, checked
}

func TestPackageOptions_Extras(t *testing.T) {
	tests := []struct {
		name    string
		intents []string
		extras  Extras
		applies Applies
		want    []string
	}{
		{
			name:    "no extras offers only automatic members",
			intents: []string{"dev"},
			want:    []string{"git", "go", "rustup"},
		},
		{
			name:    "all ticks the selected intents' optional members",
			intents: []string{"dev"},
			extras:  Extras{All: true},
			want:    []string{"delve", "git", "go", "rustup"},
		},
		{
			name:    "all ignores optional members of unselected intents",
			intents: []string{"base"},
			extras:  Extras{All: true},
			want:    []string{"git", "starship", "zsh"},
		},
		{
			name:    "with adds a package outside the selected intents",
			intents: []string{"base"},
			extras:  Extras{With: []string{"gimp"}},
			want:    []string{"gimp", "git", "starship", "zsh"},
		},
		{
			name:   "with is offered with no intent selected",
			extras: Extras{With: []string{"gimp"}},
			want:   []string{"gimp"},
		},
		{
			name:    "with and all together dedupe",
			intents: []string{"dev"},
			extras:  Extras{With: []string{"delve", "git"}, All: true},
			want:    []string{"delve", "git", "go", "rustup"},
		},
		{
			name:    "extras are narrowed to the host",
			intents: []string{"dev"},
			extras:  Extras{With: []string{"gimp"}, All: true},
			applies: func(pkg manifest.Package, _ platform.Info) bool { return pkg.Name != "gimp" },
			want:    []string{"delve", "git", "go", "rustup"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := extrasManifest()
			if tt.applies != nil {
				for _, name := range []string{"gimp", "delve"} {
					m.Packages = append(m.Packages, manifest.Package{Name: name})
				}
			}
			offered, checked := checkedNames(t, m, tt.intents, tt.extras, tt.applies)
			if !reflect.DeepEqual(offered, tt.want) {
				t.Errorf("offered = %v, want %v", offered, tt.want)
			}
			if !reflect.DeepEqual(checked, tt.want) {
				t.Errorf("checked = %v, want every offered package %v", checked, tt.want)
			}
		})
	}
}

// TestPackageOptions_ZeroExtrasMatchesPackageOptions pins the exported
// PackageOptions to the zero Extras.
func TestPackageOptions_ZeroExtrasMatchesPackageOptions(t *testing.T) {
	m := extrasManifest()
	intents := []string{"base", "dev", "desktop"}
	got := PackageOptions(m, intents, platform.Info{}, nil, make(map[string]struct{}), nil)
	want := packageOptions(m, intents, Extras{}, platform.Info{}, nil, make(map[string]struct{}), nil)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("PackageOptions = %v, want %v", got, want)
	}
}

// TestRunAccessible_Extras asserts --with/--all packages are shown in the
// Packages step and kept when the user confirms, and can be unticked there.
func TestRunAccessible_Extras(t *testing.T) {
	tests := []struct {
		name    string
		extras  Extras
		answers []string
		want    []string
	}{
		{
			name:    "all and with are shown ticked and confirmed",
			extras:  Extras{With: []string{"gimp"}, All: true},
			answers: []string{"", "0", "0", "y"},
			want:    []string{"delve", "gimp", "git", "go", "rustup", "starship", "zsh"},
		},
		{
			// Offered sorted: 1 delve, 2 gimp, 3 git, ...
			name:    "a with package can be unticked before confirming",
			extras:  Extras{With: []string{"gimp"}, All: true},
			answers: []string{"", "0", "2", "0", "y"},
			want:    []string{"delve", "git", "go", "rustup", "starship", "zsh"},
		},
		{
			name:    "with alone is offered when no intent is selected",
			extras:  Extras{With: []string{"gimp"}},
			answers: []string{"", "1", "3", "0", "0", "y"},
			want:    []string{"gimp"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			sel, err := runAccessible(extrasManifest(), platform.Info{OS: platform.OSArch}, nil, tt.extras, newLineReader(tt.answers...), &out)
			if err != nil {
				t.Fatalf("runAccessible error = %v\ntranscript:\n%s", err, out.String())
			}
			if !sel.Confirmed {
				t.Fatalf("Confirmed = false, want true")
			}
			if !reflect.DeepEqual(sel.Packages, tt.want) {
				t.Errorf("Packages = %v, want %v\ntranscript:\n%s", sel.Packages, tt.want, out.String())
			}
		})
	}
}
