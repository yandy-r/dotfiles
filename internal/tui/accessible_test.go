package tui

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// lineReader hands out one line per Read. huh's accessible prompts build a
// fresh bufio.Scanner for every prompt, so a reader that returns all of its
// input at once would let the first prompt swallow every later answer. A
// terminal in line mode delivers one line per read; this mimics that.
type lineReader struct {
	lines []string
}

func newLineReader(answers ...string) *lineReader {
	return &lineReader{lines: answers}
}

func (r *lineReader) Read(p []byte) (int, error) {
	if len(r.lines) == 0 {
		return 0, io.EOF
	}
	line := r.lines[0] + "\n"
	if len(p) < len(line) {
		return 0, io.ErrShortBuffer
	}
	r.lines = r.lines[1:]
	return copy(p, line), nil
}

// TestRunAccessible covers the accessible wizard (ACCESSIBLE set, or `dotf
// plan` piped). huh's accessible runner never evaluates OptionsFunc, so the
// Packages step used to print "Select up to 0 options" and confirm an empty
// set; it must now offer the packages of the chosen intents.
//
// testManifest's intent options are, in order: 1 base (default), 2 desktop,
// 3 dev (default). The answers are: OS (blank keeps the detected OS), intent
// toggles ending in 0, package toggles ending in 0, and the confirmation.
func TestRunAccessible(t *testing.T) {
	info := platform.Info{OS: platform.OSArch, PkgMgr: platform.PkgMgrPacman}

	tests := []struct {
		name         string
		requested    []string
		answers      []string
		applies      Applies
		wantIntents  []string
		wantPackages []string
		wantConfirm  bool
		wantErr      error
		wantOffered  bool
	}{
		{
			name:         "defaults offer and keep every package of the default intents",
			answers:      []string{"", "0", "0", "y"},
			wantIntents:  []string{"base", "dev"},
			wantPackages: []string{"git", "go", "rustup", "starship", "zsh"},
			wantConfirm:  true,
			wantOffered:  true,
		},
		{
			name: "deselecting a package drops it from the selection",
			// Packages are offered sorted: 1 git, 2 go, 3 rustup, 4 starship, 5 zsh.
			answers:      []string{"", "0", "2", "0", "y"},
			wantIntents:  []string{"base", "dev"},
			wantPackages: []string{"git", "rustup", "starship", "zsh"},
			wantConfirm:  true,
			wantOffered:  true,
		},
		{
			name:         "an added intent's packages are offered checked",
			answers:      []string{"", "2", "0", "0", "y"},
			wantIntents:  []string{"base", "desktop", "dev"},
			wantPackages: []string{"aerospace", "ghostty", "git", "go", "rustup", "starship", "zsh"},
			wantConfirm:  true,
			wantOffered:  true,
		},
		{
			name:         "requested intents are checked alongside defaults",
			requested:    []string{"desktop", "desktop", "base"},
			answers:      []string{"", "0", "0", "y"},
			wantIntents:  []string{"base", "desktop", "dev"},
			wantPackages: []string{"aerospace", "ghostty", "git", "go", "rustup", "starship", "zsh"},
			wantConfirm:  true,
			wantOffered:  true,
		},
		{
			name:         "a requested intent can be unchecked",
			requested:    []string{"desktop"},
			answers:      []string{"", "2", "0", "0", "y"},
			wantIntents:  []string{"base", "dev"},
			wantPackages: []string{"git", "go", "rustup", "starship", "zsh"},
			wantConfirm:  true,
			wantOffered:  true,
		},
		{
			name:         "applicability narrows the offered packages",
			answers:      []string{"", "0", "0", "y"},
			applies:      func(pkg manifest.Package, _ platform.Info) bool { return pkg.Name != "rustup" },
			wantIntents:  []string{"base", "dev"},
			wantPackages: []string{"git", "go", "starship", "zsh"},
			wantConfirm:  true,
			wantOffered:  true,
		},
		{
			name:         "no intents skips the packages step",
			answers:      []string{"", "1", "3", "0", "y"},
			wantIntents:  []string{},
			wantPackages: []string{},
			wantConfirm:  true,
		},
		{
			name:         "declining the confirmation is reported",
			answers:      []string{"", "0", "0", "n"},
			wantIntents:  []string{"base", "dev"},
			wantPackages: []string{"git", "go", "rustup", "starship", "zsh"},
			wantConfirm:  false,
			wantOffered:  true,
		},
		{
			name:    "intents with nothing installable refuse",
			answers: []string{"", "0"},
			applies: func(manifest.Package, platform.Info) bool { return false },
			wantErr: ErrNoPackageOptions,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := testManifest()
			if tt.applies != nil {
				// applies is only consulted for names with a manifest entry.
				for _, name := range []string{"git", "zsh", "starship", "go", "rustup", "aerospace", "ghostty"} {
					m.Packages = append(m.Packages, manifest.Package{Name: name})
				}
			}

			var out bytes.Buffer
			sel, err := runAccessible(m, info, tt.applies, Extras{}, newLineReader(tt.answers...), &out, tt.requested...)

			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("runAccessible error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("runAccessible error = %v\ntranscript:\n%s", err, out.String())
			}

			if sel.OS != info.OS {
				t.Errorf("OS = %q, want %q", sel.OS, info.OS)
			}
			if !reflect.DeepEqual(sel.Intents, tt.wantIntents) {
				t.Errorf("Intents = %v, want %v", sel.Intents, tt.wantIntents)
			}
			if !reflect.DeepEqual(sel.Packages, tt.wantPackages) {
				t.Errorf("Packages = %v, want %v\ntranscript:\n%s", sel.Packages, tt.wantPackages, out.String())
			}
			if sel.Confirmed != tt.wantConfirm {
				t.Errorf("Confirmed = %v, want %v", sel.Confirmed, tt.wantConfirm)
			}

			transcript := out.String()
			if strings.Contains(transcript, "Select up to 0 options") {
				t.Errorf("transcript offers an empty package list:\n%s", transcript)
			}
			if got := strings.Contains(transcript, "Packages"); got != tt.wantOffered {
				t.Errorf("transcript shows the Packages step = %v, want %v:\n%s", got, tt.wantOffered, transcript)
			}
		})
	}
}

// TestRunAccessible_OSOverrideResolvesHostPackages asserts the Packages step
// is evaluated against the OS confirmed in the first step, not the detected
// one, matching the TUI path's WizardHost wiring.
func TestRunAccessible_OSOverrideResolvesHostPackages(t *testing.T) {
	m := testManifest()
	m.Packages = []manifest.Package{{Name: "rustup", OS: "macos"}}
	applies := func(pkg manifest.Package, info platform.Info) bool {
		return pkg.OS == "" || pkg.OS == string(info.OS)
	}

	// osOptions lists knownOSValues in order; macOS is option 1.
	var out bytes.Buffer
	sel, err := runAccessible(m, platform.Info{OS: platform.OSArch}, applies, Extras{}, newLineReader("1", "0", "0", "y"), &out)
	if err != nil {
		t.Fatalf("runAccessible error = %v", err)
	}
	if sel.OS != platform.OSMacOS {
		t.Fatalf("OS = %q, want %q", sel.OS, platform.OSMacOS)
	}
	want := []string{"git", "go", "rustup", "starship", "zsh"}
	if !reflect.DeepEqual(sel.Packages, want) {
		t.Errorf("Packages = %v, want %v", sel.Packages, want)
	}
}
