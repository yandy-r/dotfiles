package manifest_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// arm64SiblingSuffix names the arch-gated twin of a base package; `--only
// <base>` selects both and relies on the arch gates to leave exactly one
// applicable per host.
const arm64SiblingSuffix = "-arm64"

// TestEmbeddedManifest_Arm64SiblingsMirrorBase pins the contract every
// "<base>-arm64" entry depends on: it is gated to arm64 alone, its base excludes
// arm64 (so the two are never both applicable), and the pair shares one OS gate
// and the same (intent, list) memberships (so `--intent <name>` never drops
// the app on one arch).
func TestEmbeddedManifest_Arm64SiblingsMirrorBase(t *testing.T) {
	m := loadEmbeddedManifest(t)

	byName := make(map[string]manifest.Package, len(m.Packages))
	for _, pkg := range m.Packages {
		byName[pkg.Name] = pkg
	}
	arm64 := string(platform.ArchARM64)
	pairs := 0
	for _, sibling := range m.Packages {
		baseName, ok := strings.CutSuffix(sibling.Name, arm64SiblingSuffix)
		if !ok {
			continue
		}
		base, ok := byName[baseName]
		if !ok {
			t.Errorf("%s: no base package %q; an %q suffix is reserved for arch siblings", sibling.Name, baseName, arm64SiblingSuffix)
			continue
		}
		pairs++

		if !slices.Equal(sibling.Arch, []string{arm64}) {
			t.Errorf("%s: arch = %v, want [%s]", sibling.Name, sibling.Arch, arm64)
		}
		if len(base.Arch) == 0 || slices.Contains(base.Arch, arm64) {
			t.Errorf("%s: arch = %v, want a non-empty gate excluding %s (its %s sibling owns that arch)",
				base.Name, base.Arch, arm64, sibling.Name)
		}
		if sibling.OS != base.OS {
			t.Errorf("%s: os = %q, want %q to match %s", sibling.Name, sibling.OS, base.OS, base.Name)
		}
		if got, want := membershipsOf(m, sibling.Name), membershipsOf(m, base.Name); !slices.Equal(got, want) {
			t.Errorf("%s: listed in %s, want %s to match %s", sibling.Name, formatMemberships(got), formatMemberships(want), base.Name)
		}
	}
	if pairs == 0 {
		t.Fatalf("embedded manifest declares no %q sibling pairs; the contract test is vacuous", arm64SiblingSuffix)
	}
}

// irregularVariants maps platform variants whose names do not follow a
// PlatformSiblingSuffixes, "-aur" or "lib32-" pattern to the app they install.
// `--only <app>` does not expand to these names, so nothing but this table ties
// them to their app.
var irregularVariants = map[string]string{
	"lazygit-bin":     "lazygit",
	"yazi-bin":        "yazi",
	"yazi-debian-bin": "yazi",
	"lutris-pkg":      "lutris",
}

// membership is one place a package is listed: an intent and the list in it
// ("packages" for automatic, "optional").
type membership struct{ intent, list string }

// membershipsOf returns every (intent, list) pair that lists name, sorted.
func membershipsOf(m *manifest.Manifest, name string) []membership {
	var out []membership
	for intent, def := range m.Intents {
		if slices.Contains(def.Packages, name) {
			out = append(out, membership{intent, "packages"})
		}
		if slices.Contains(def.Optional, name) {
			out = append(out, membership{intent, "optional"})
		}
	}
	slices.SortFunc(out, func(a, b membership) int {
		if c := strings.Compare(a.intent, b.intent); c != 0 {
			return c
		}
		return strings.Compare(a.list, b.list)
	})
	return out
}

// variantApp returns the app a platform variant installs, and false when name
// is not a variant. Only names whose app is a defined package count, so a
// suffix that is part of an ordinary name is not mistaken for a variant.
func variantApp(name string, defined map[string]bool) (string, bool) {
	if app, ok := irregularVariants[name]; ok {
		return app, true
	}
	if app, ok := strings.CutSuffix(name, "-aur"); ok {
		return app, true
	}
	if app, ok := strings.CutPrefix(name, "lib32-"); ok {
		return app, true
	}
	for _, suffix := range manifest.PlatformSiblingSuffixes {
		if app, ok := strings.CutSuffix(name, suffix); ok && defined[app] {
			return app, true
		}
	}
	return "", false
}

// variantGroups maps each app to its variants, from the given package list.
func variantGroups(pkgs []manifest.Package) (map[string][]string, []string) {
	defined := make(map[string]bool, len(pkgs))
	for _, p := range pkgs {
		defined[p.Name] = true
	}
	groups := map[string][]string{}
	var orphans []string
	for _, p := range pkgs {
		app, ok := variantApp(p.Name, defined)
		if !ok {
			continue
		}
		if !defined[app] {
			orphans = append(orphans, p.Name)
			continue
		}
		groups[app] = append(groups[app], p.Name)
	}
	return groups, orphans
}

// checkVariantLists returns one message per variant whose (intent, list)
// memberships differ from its app's.
func checkVariantLists(m *manifest.Manifest) []string {
	groups, orphans := variantGroups(m.Packages)
	var errs []string
	for _, name := range orphans {
		errs = append(errs, name+": variant of an app the manifest does not define")
	}
	apps := make([]string, 0, len(groups))
	for app := range groups {
		apps = append(apps, app)
	}
	slices.Sort(apps)
	for _, app := range apps {
		want := membershipsOf(m, app)
		for _, variant := range groups[app] {
			if got := membershipsOf(m, variant); !slices.Equal(got, want) {
				errs = append(errs, variant+": listed in "+formatMemberships(got)+
					", want "+formatMemberships(want)+" to match "+app)
			}
		}
	}
	return errs
}

func formatMemberships(ms []membership) string {
	parts := make([]string, len(ms))
	for i, m := range ms {
		parts[i] = m.intent + "." + m.list
	}
	return "[" + strings.Join(parts, " ") + "]"
}

// TestEmbeddedManifest_VariantsShareLists pins that every platform variant of
// an app sits in the same intents AND the same list (packages or optional) as
// the app. If one variant stayed automatic while the others became optional,
// one platform would keep installing the app.
func TestEmbeddedManifest_VariantsShareLists(t *testing.T) {
	m := loadEmbeddedManifest(t)
	for _, msg := range checkVariantLists(m) {
		t.Error(msg)
	}

	groups, _ := variantGroups(m.Packages)
	covered := map[string]bool{}
	for _, variants := range groups {
		for _, v := range variants {
			covered[v] = true
		}
	}
	required := []string{"lazygit-bin", "yazi-bin", "yazi-debian-bin", "lutris-pkg"}
	for _, p := range m.Packages {
		if strings.HasSuffix(p.Name, "-aur") || strings.HasPrefix(p.Name, "lib32-") {
			required = append(required, p.Name)
		}
	}
	for _, name := range required {
		if !covered[name] {
			t.Errorf("%s: not covered by the variant check", name)
		}
	}
	for name := range irregularVariants {
		if !slices.ContainsFunc(m.Packages, func(p manifest.Package) bool { return p.Name == name }) {
			t.Errorf("irregularVariants lists %q, which the manifest does not define; drop it", name)
		}
	}
}

// TestVariantLists_MovingOneVariantFails moves each covered variant, alone, to
// the other list of each intent that lists it, and checks the contract catches
// it. It runs against a copy of the embedded manifest.
func TestVariantLists_MovingOneVariantFails(t *testing.T) {
	m := loadEmbeddedManifest(t)
	groups, _ := variantGroups(m.Packages)
	moved := 0
	for app, variants := range groups {
		for _, variant := range append([]string{app}, variants...) {
			for intent := range m.Intents {
				mm := cloneIntents(m)
				def := mm.Intents[intent]
				switch {
				case slices.Contains(def.Packages, variant):
					def.Packages = slices.DeleteFunc(def.Packages, func(s string) bool { return s == variant })
					def.Optional = append(def.Optional, variant)
				case slices.Contains(def.Optional, variant):
					def.Optional = slices.DeleteFunc(def.Optional, func(s string) bool { return s == variant })
					def.Packages = append(def.Packages, variant)
				default:
					continue
				}
				mm.Intents[intent] = def
				moved++
				if len(checkVariantLists(mm)) == 0 {
					t.Errorf("moving %s alone in %s was not caught", variant, intent)
				}
			}
		}
	}
	if moved == 0 {
		t.Fatal("no variant is listed in any intent; the test is vacuous")
	}
}

// cloneIntents copies m with its own intent lists, so a test can move one name.
func cloneIntents(m *manifest.Manifest) *manifest.Manifest {
	out := *m
	out.Intents = make(map[string]manifest.Intent, len(m.Intents))
	for name, in := range m.Intents {
		in.Packages = slices.Clone(in.Packages)
		in.Optional = slices.Clone(in.Optional)
		out.Intents[name] = in
	}
	return &out
}
