package symlink

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/platform"
)

var omarchyInfo = platform.Info{OS: platform.OSArch, Omarchy: true}

// TestPlan_OmarchyLinksOverlayOnly runs on any CI host (no os-release
// dependency): on Omarchy, --hyprland plans the file-level overlay and the bar
// plugins, and none of the standalone desktop set.
func TestPlan_OmarchyLinksOverlayOnly(t *testing.T) {
	repoRoot, home := t.TempDir(), t.TempDir()
	buildFullSourceTree(t, repoRoot)

	plan, err := NewEngine(repoRoot, home).Plan(DefaultTable(), omarchyInfo, Options{ManageHyprland: true, DryRun: true})
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	created := createdDests(plan)
	for _, spec := range DefaultTable() {
		switch spec.Facet {
		case FacetOmarchy:
			if !created[spec.Dest] {
				t.Errorf("overlay dest %q not planned on Omarchy", spec.Dest)
			}
		case FacetHyprland, FacetArchDesktop:
			if created[spec.Dest] {
				t.Errorf("standalone dest %q planned on Omarchy, want skipped", spec.Dest)
			}
		}
	}
}

// TestPlan_OmarchyLegacyHyprlandLinks: an old ~/.config/hypr -> $REPO/hypr dir
// link fails with actionable remediation instead of a bare DestInRepoError.
func TestPlan_OmarchyLegacyHyprlandLinks(t *testing.T) {
	repoRoot, home := t.TempDir(), t.TempDir()
	buildFullSourceTree(t, repoRoot)
	mkSymlink(t, filepath.Join(repoRoot, "hypr"), filepath.Join(home, ".config", "hypr"))
	mkSymlink(t, filepath.Join(repoRoot, "waybar"), filepath.Join(home, ".config", "waybar"))

	_, err := NewEngine(repoRoot, home).Plan(DefaultTable(), omarchyInfo, Options{ManageHyprland: true, DryRun: true})
	var legacy *LegacyHyprlandLinksError
	if !errors.As(err, &legacy) {
		t.Fatalf("Plan() error = %v, want *LegacyHyprlandLinksError", err)
	}
	if got := strings.Join(legacy.Dests, ","); got != ".config/hypr,.config/waybar" {
		t.Errorf("Dests = %q, want .config/hypr,.config/waybar", got)
	}
	if !strings.Contains(err.Error(), "dotf unlink --restore .config/hypr .config/waybar") {
		t.Errorf("Error() = %q, want the unlink --restore remediation", err.Error())
	}

	// Without --hyprland the check does not run.
	if _, err := NewEngine(repoRoot, home).Plan(DefaultTable(), omarchyInfo, Options{DryRun: true}); err != nil {
		t.Errorf("Plan() without --hyprland error = %v, want nil", err)
	}
}

// TestTable_OmarchyOverlayCoversRepo keeps the table and the repo in step:
// every omarchy/hypr/*.lua and omarchy/plugins/* has a FacetOmarchy entry, so a
// new overlay file cannot be required by hyprland.lua but never linked.
func TestTable_OmarchyOverlayCoversRepo(t *testing.T) {
	root := filepath.Join("..", "..")
	table := map[string]string{}
	for _, spec := range DefaultTable() {
		if spec.Facet == FacetOmarchy {
			table[spec.Src] = spec.Dest
		}
	}

	files, err := filepath.Glob(filepath.Join(root, "omarchy", "hypr", "*.lua"))
	if err != nil || len(files) == 0 {
		t.Fatalf("glob omarchy/hypr/*.lua = %v, %v", files, err)
	}
	for _, f := range files {
		src := "omarchy/hypr/" + filepath.Base(f)
		if want := ".config/hypr/" + filepath.Base(f); table[src] != want {
			t.Errorf("table[%q] = %q, want %q", src, table[src], want)
		}
	}

	plugins, err := os.ReadDir(filepath.Join(root, "omarchy", "plugins"))
	if err != nil {
		t.Fatalf("ReadDir(omarchy/plugins) error = %v", err)
	}
	for _, p := range plugins {
		if !p.IsDir() {
			continue
		}
		src := "omarchy/plugins/" + p.Name()
		if want := ".config/omarchy/plugins/dotfiles." + p.Name(); table[src] != want {
			t.Errorf("table[%q] = %q, want %q", src, table[src], want)
		}
	}

	// The shared hypr/lib dir (loaded by omarchy/hypr/*.lua as hypr.lib.*).
	if want := ".config/hypr/lib"; table["hypr/lib"] != want {
		t.Errorf("table[%q] = %q, want %q", "hypr/lib", table["hypr/lib"], want)
	}

	if n := len(files) + len(plugins) + 1; n != len(table) {
		t.Errorf("FacetOmarchy entries = %d, repo overlay items = %d", len(table), n)
	}
}
