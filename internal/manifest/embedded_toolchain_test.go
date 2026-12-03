package manifest_test

import (
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

// TestEmbeddedManifest_PythonTools pins uv and ruff as single cross-platform,
// checksum-verified github-releases, black as a pinned uv tool, and the dev
// intent carrying each exactly once with the old OS siblings gone.
func TestEmbeddedManifest_PythonTools(t *testing.T) {
	m := loadEmbeddedManifest(t)
	pkgs := byName(m)

	for _, name := range []string{"uv", "ruff"} {
		p, ok := pkgs[name]
		if !ok {
			t.Fatalf("%s missing", name)
		}
		if p.Backend != manifest.BackendGitHubRelease || p.OS != "" || p.Repo != "astral-sh/"+name || p.Tag == "" ||
			p.ChecksumsAsset != "sha256.sum" || p.Binary != name || p.Match == nil || p.Match.Libc != "gnu" {
			t.Errorf("%s = %+v, want ungated github-release astral-sh/%s with tag, sha256.sum, binary, libc gnu", name, p, name)
		}
	}
	black := pkgs["black"]
	if black.Backend != manifest.BackendToolchain || black.Tool != "uv" || black.OS != "" || black.Tag == "" {
		t.Errorf("black = %+v, want ungated toolchain/uv with tag", black)
	}
	for _, gone := range []string{"ruff-bin", "ruff-macos", "black-macos"} {
		if _, ok := pkgs[gone]; ok {
			t.Errorf("%s still defined", gone)
		}
	}
	dev := m.Intents["dev"].Members()
	for _, name := range []string{"uv", "black", "ruff"} {
		if n := countOf(dev, name); n != 1 {
			t.Errorf("dev intent lists %q %d times, want 1", name, n)
		}
	}
}

func countOf(list []string, s string) int {
	n := 0
	for _, v := range list {
		if v == s {
			n++
		}
	}
	return n
}

// TestEmbeddedManifest_FabricViaGo pins fabric to a tag-pinned go install with
// no custom-script probe left over.
func TestEmbeddedManifest_FabricViaGo(t *testing.T) {
	p := byName(loadEmbeddedManifest(t))["fabric"]
	if p.Backend != manifest.BackendToolchain || p.Tool != "go" ||
		p.Names["go"] != "github.com/danielmiessler/fabric/cmd/fabric" || p.Tag == "" {
		t.Errorf("fabric = %+v, want toolchain/go with names.go and a tag", p)
	}
	if len(p.ProvidesAny) != 0 || p.Script != "" || len(p.Actions) != 0 {
		t.Errorf("fabric keeps custom-script fields: provides_any=%v script=%q actions=%v", p.ProvidesAny, p.Script, p.Actions)
	}
}
