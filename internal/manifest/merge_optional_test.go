package manifest_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

// optionalBase is a base manifest whose dev intent has a and b automatic and
// c and d optional.
func optionalBase() *manifest.Manifest {
	return &manifest.Manifest{
		Packages: []manifest.Package{pkgPkg("a"), pkgPkg("b"), pkgPkg("c"), pkgPkg("d")},
		Intents: map[string]manifest.Intent{"dev": {
			Description: "dev",
			Packages:    []string{"a", "b"},
			Optional:    []string{"c", "d"},
		}},
	}
}

func intentOverlay(name string, in manifest.Intent) manifest.Layer {
	return overlayLayer(name, &manifest.Manifest{Intents: map[string]manifest.Intent{"dev": in}})
}

func assertLists(t *testing.T, got manifest.Intent, packages, optional []string) {
	t.Helper()
	if !reflect.DeepEqual(got.Packages, packages) || !reflect.DeepEqual(got.Optional, optional) {
		t.Errorf("dev = packages %v optional %v, want packages %v optional %v", got.Packages, got.Optional, packages, optional)
	}
}

func TestMerge_OverlayPromotesOptionalSilently(t *testing.T) {
	base := optionalBase()
	merged, collisions, err := manifest.Merge(base, intentOverlay("mine.toml", manifest.Intent{Packages: []string{"c"}}))
	if err != nil {
		t.Fatalf("Merge() error = %v", err)
	}
	assertLists(t, merged.Intents["dev"], []string{"a", "b", "c"}, []string{"d"})
	if len(collisions) != 0 {
		t.Errorf("collisions = %+v, want none: promotion is silent", collisions)
	}
	assertLists(t, base.Intents["dev"], []string{"a", "b"}, []string{"c", "d"})
}

func TestMerge_OverlayDemotesAutomaticWithCollision(t *testing.T) {
	base := optionalBase()
	merged, collisions, err := manifest.Merge(base, intentOverlay("mine.toml", manifest.Intent{Optional: []string{"a"}}))
	if err != nil {
		t.Fatalf("Merge() error = %v", err)
	}
	assertLists(t, merged.Intents["dev"], []string{"b"}, []string{"c", "d", "a"})
	want := []manifest.Collision{{Kind: "intent", Key: "dev", Won: "mine.toml", Shadowed: "base", Member: "a"}}
	if !reflect.DeepEqual(collisions, want) {
		t.Errorf("collisions = %+v, want %+v", collisions, want)
	}
	if msg := collisions[0].String(); !strings.Contains(msg, `"a" optional in intent "dev"`) || !strings.Contains(msg, "mine.toml") {
		t.Errorf("String() = %q, want it to name the package, intent and overlay", msg)
	}
	assertLists(t, base.Intents["dev"], []string{"a", "b"}, []string{"c", "d"})
}

func TestMerge_OverlayDuplicateDemotionReportedOnce(t *testing.T) {
	_, collisions, err := manifest.Merge(optionalBase(), intentOverlay("mine.toml", manifest.Intent{Optional: []string{"a", "a"}}))
	if err != nil {
		t.Fatalf("Merge() error = %v", err)
	}
	if len(collisions) != 1 {
		t.Errorf("collisions = %+v, want one demotion of a", collisions)
	}
}

func TestMerge_OverlayAlreadyOptionalIsNotADemotion(t *testing.T) {
	merged, collisions, err := manifest.Merge(optionalBase(), intentOverlay("mine.toml", manifest.Intent{Optional: []string{"c"}}))
	if err != nil {
		t.Fatalf("Merge() error = %v", err)
	}
	assertLists(t, merged.Intents["dev"], []string{"a", "b"}, []string{"c", "d"})
	if len(collisions) != 0 {
		t.Errorf("collisions = %+v, want none", collisions)
	}
}

func TestMerge_OverlayLastLayerWins(t *testing.T) {
	// 10-promote makes c automatic; 20-demote puts it back. The demotion
	// names the layer that promoted it.
	merged, collisions, err := manifest.Merge(optionalBase(),
		intentOverlay("10-promote.toml", manifest.Intent{Packages: []string{"c"}}),
		intentOverlay("20-demote.toml", manifest.Intent{Optional: []string{"c"}}),
	)
	if err != nil {
		t.Fatalf("Merge() error = %v", err)
	}
	assertLists(t, merged.Intents["dev"], []string{"a", "b"}, []string{"d", "c"})
	want := []manifest.Collision{{Kind: "intent", Key: "dev", Won: "20-demote.toml", Shadowed: "10-promote.toml", Member: "c"}}
	if !reflect.DeepEqual(collisions, want) {
		t.Errorf("collisions = %+v, want %+v", collisions, want)
	}

	// Reversed: demote a, then promote it again. The promotion wins, silently.
	merged, collisions, err = manifest.Merge(optionalBase(),
		intentOverlay("10-demote.toml", manifest.Intent{Optional: []string{"a"}}),
		intentOverlay("20-promote.toml", manifest.Intent{Packages: []string{"a"}}),
	)
	if err != nil {
		t.Fatalf("Merge() error = %v", err)
	}
	assertLists(t, merged.Intents["dev"], []string{"b", "a"}, []string{"c", "d"})
	if len(collisions) != 1 || collisions[0].Won != "10-demote.toml" {
		t.Errorf("collisions = %+v, want only the first layer's demotion", collisions)
	}
}

func TestMerge_OverlayFragmentBothListsErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		intent string
	}{
		{name: "existing intent", intent: "dev"},
		{name: "new intent", intent: "extra"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layer := overlayLayer("bad.toml", &manifest.Manifest{Intents: map[string]manifest.Intent{
				tc.intent: {Packages: []string{"c"}, Optional: []string{"c"}},
			}})
			_, _, err := manifest.Merge(optionalBase(), layer)
			if err == nil {
				t.Fatal("Merge() error = nil, want a both-lists error")
			}
			for _, want := range []string{"bad.toml", tc.intent, `"c"`, "both packages and optional"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not mention %s", err, want)
				}
			}
		})
	}
}

func TestMerge_OverlayDefaultStaysORed(t *testing.T) {
	base := optionalBase()
	in := base.Intents["dev"]
	in.Default = true
	base.Intents["dev"] = in

	merged, _, err := manifest.Merge(base, intentOverlay("mine.toml", manifest.Intent{Default: false, Optional: []string{"a"}}))
	if err != nil {
		t.Fatalf("Merge() error = %v", err)
	}
	if !merged.Intents["dev"].Default {
		t.Error("dev default = false, want true: an overlay cannot clear Default")
	}

	base.Intents["dev"] = optionalBase().Intents["dev"]
	merged, _, err = manifest.Merge(base, intentOverlay("mine.toml", manifest.Intent{Default: true}))
	if err != nil {
		t.Fatalf("Merge() error = %v", err)
	}
	if !merged.Intents["dev"].Default {
		t.Error("dev default = false, want true: an overlay may set Default")
	}
}
