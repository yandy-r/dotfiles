package manifest_test

import (
	"slices"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

// TestEmbeddedManifest_ShellToolsInstallable pins the tools the shell config
// aliases that dotf install must be able to provide.
func TestEmbeddedManifest_ShellToolsInstallable(t *testing.T) {
	m := loadEmbeddedManifest(t)
	pkgs := byName(m)

	for _, name := range []string{"htop", "ncdu", "tealdeer"} {
		p := pkgs[name]
		if p.Backend != manifest.BackendPkg {
			t.Errorf("%s backend = %q, want pkg", name, p.Backend)
		}
		for _, mgr := range []string{"pacman", "apt", "dnf", "homebrew", "zypper"} {
			if p.Names[mgr] != name {
				t.Errorf("%s names[%s] = %q, want %q", name, mgr, p.Names[mgr], name)
			}
		}
		if !slices.Contains(m.Intents["dev"].Packages, name) {
			t.Errorf("intent dev is missing %s", name)
		}
	}

	b := pkgs["branchlet"]
	if b.Backend != manifest.BackendToolchain || b.Tool != "npm" {
		t.Errorf("branchlet = %+v, want toolchain/npm", b)
	}
	if !slices.Contains(m.Intents["git-tools"].Packages, "branchlet") {
		t.Error("intent git-tools is missing branchlet")
	}
}
