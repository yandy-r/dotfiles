package manifest_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

// optionalManifest is a synthetic manifest with one pkg-backend package per
// name, plus the given intents block.
func optionalManifest(intents string, names ...string) string {
	var b strings.Builder
	b.WriteString(intents)
	for _, n := range names {
		b.WriteString("\n[[package]]\nname = \"" + n + "\"\nbackend = \"pkg\"\n")
	}
	return b.String()
}

func TestIntentMembers(t *testing.T) {
	in := manifest.Intent{Packages: []string{"a", "b"}, Optional: []string{"c"}}
	got := in.Members()
	if strings.Join(got, ",") != "a,b,c" {
		t.Fatalf("Members() = %v, want [a b c]", got)
	}
	got[0] = "x"
	_ = append(got, "y")
	if in.Packages[0] != "a" {
		t.Fatalf("Members() aliases Packages: %v", in.Packages)
	}
	if n := len((manifest.Intent{}).Members()); n != 0 {
		t.Fatalf("empty intent Members() len = %d, want 0", n)
	}
}

func TestParse_IntentOptionalDecodesAndValidates(t *testing.T) {
	doc := optionalManifest(`
[intents.desktop]
description = "desktop apps"
packages = ["ghostty"]
optional = ["gimp", "gimp-macos"]
`, "ghostty", "gimp", "gimp-macos")
	m, err := manifest.Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	in := m.Intents["desktop"]
	if strings.Join(in.Packages, ",") != "ghostty" || strings.Join(in.Optional, ",") != "gimp,gimp-macos" {
		t.Fatalf("decoded intent = %+v", in)
	}
}

func TestParse_AutomaticMayRequireOptional(t *testing.T) {
	doc := `
[intents.dev]
packages = ["app"]
optional = ["runtime"]

[[package]]
name = "app"
backend = "pkg"
requires = ["runtime"]

[[package]]
name = "runtime"
backend = "pkg"
`
	if _, err := manifest.Parse(strings.NewReader(doc)); err != nil {
		t.Fatalf("Parse: %v", err)
	}
}

func TestParse_IntentListErrors(t *testing.T) {
	tests := []struct {
		name    string
		intents string
		want    string
	}{
		{
			name:    "overlap",
			intents: "[intents.dev]\npackages = [\"a\"]\noptional = [\"a\"]\n",
			want:    `lists package "a" in both packages and optional`,
		},
		{
			name:    "duplicate in packages",
			intents: "[intents.dev]\npackages = [\"a\", \"a\"]\n",
			want:    `lists package "a" twice in packages`,
		},
		{
			name:    "duplicate in optional",
			intents: "[intents.dev]\noptional = [\"b\", \"b\"]\n",
			want:    `lists package "b" twice in optional`,
		},
		{
			name:    "unknown in optional",
			intents: "[intents.dev]\noptional = [\"nope\"]\n",
			want:    `references unknown package "nope"`,
		},
		{
			name:    "unknown in packages",
			intents: "[intents.dev]\npackages = [\"nope\"]\n",
			want:    `references unknown package "nope"`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := manifest.Parse(strings.NewReader(optionalManifest(tc.intents, "a", "b")))
			if err == nil {
				t.Fatal("Parse: want error, got nil")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
			var ve *manifest.ValidationError
			if !errors.As(err, &ve) || ve.Intent != "dev" {
				t.Fatalf("want a ValidationError for intent dev, got %v", err)
			}
		})
	}
}

func TestParse_UnknownIntentKeyRejected(t *testing.T) {
	doc := optionalManifest("[intents.dev]\npackages = [\"a\"]\nextras = [\"a\"]\n", "a")
	_, err := manifest.Parse(strings.NewReader(doc))
	if err == nil || !strings.Contains(err.Error(), "strict mode") {
		t.Fatalf("Parse: want an strict unknown-field error, got %v", err)
	}
}

func TestMerge_CloneIntentCopiesOptional(t *testing.T) {
	base := &manifest.Manifest{
		Intents:  map[string]manifest.Intent{"dev": {Packages: []string{"a"}, Optional: []string{"b"}}},
		Packages: []manifest.Package{{Name: "a", Backend: "pkg"}, {Name: "b", Backend: "pkg"}, {Name: "c", Backend: "pkg"}},
	}
	overlay := &manifest.Manifest{
		Intents: map[string]manifest.Intent{
			"dev":   {Optional: []string{"c"}},
			"extra": {Optional: []string{"c"}},
		},
	}
	merged, _, err := manifest.Merge(base, manifest.Layer{Name: "ov.toml", Manifest: overlay})
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if got := strings.Join(merged.Intents["dev"].Optional, ","); got != "b,c" {
		t.Fatalf("merged dev optional = %q, want b,c", got)
	}
	if got := strings.Join(base.Intents["dev"].Optional, ","); got != "b" {
		t.Fatalf("base dev optional mutated: %q", got)
	}
	overlay.Intents["extra"].Optional[0] = "mutated"
	if got := merged.Intents["extra"].Optional[0]; got != "c" {
		t.Fatalf("new intent aliases overlay Optional: %q", got)
	}
}
