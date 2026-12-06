package backend

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

func TestSystemPkgProvider(t *testing.T) {
	t.Setenv(SystemPkgInstalledEnv, "oh-my-pi, apt:python3-x")
	for _, tt := range []struct {
		name     string
		sysPkg   map[string]string
		ok       bool
		wantDesc string
	}{
		{"installed", map[string]string{"pacman": "oh-my-pi"}, true, `pacman package "oh-my-pi"`},
		{"manager-qualified", map[string]string{"apt": "python3-x"}, true, `apt package "python3-x"`},
		{"qualifier mismatch", map[string]string{"dnf": "python3-x"}, false, ""},
		{"absent", map[string]string{"pacman": "claude-code"}, false, ""},
		{"none", nil, false, ""},
		{"sorted managers", map[string]string{"pacman": "oh-my-pi", "apt": "python3-x"}, true, `apt package "python3-x"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			desc, ok := SystemPkgProvider(manifest.Package{Name: "p", SystemPkg: tt.sysPkg})
			if ok != tt.ok || desc != tt.wantDesc {
				t.Errorf("SystemPkgProvider = (%q, %v), want (%q, %v)", desc, ok, tt.wantDesc, tt.ok)
			}
		})
	}
}

func TestSystemProvider_MiseWinsThenPkg(t *testing.T) {
	conf := t.TempDir()
	t.Setenv(SystemMiseConfDirEnv, conf)
	t.Setenv(SystemPkgInstalledEnv, "oh-my-pi")
	pkg := manifest.Package{Name: "omp", SystemMise: "oh-my-pi", SystemPkg: map[string]string{"pacman": "oh-my-pi"}}

	src, ok := SystemProvider(pkg)
	if !ok || src != `the system pacman package "oh-my-pi"` {
		t.Fatalf("pkg only: SystemProvider = (%q, %v)", src, ok)
	}

	writeFile(t, filepath.Join(conf, "tools.toml"), "[tools]\noh-my-pi = \"latest\"\n", 0o644)
	src, ok = SystemProvider(pkg)
	want := `the system mise config ` + filepath.Join(conf, "tools.toml") + ` (tool "oh-my-pi")`
	if !ok || src != want {
		t.Fatalf("mise+pkg: SystemProvider = (%q, %v), want %q", src, ok, want)
	}

	t.Setenv(SystemMiseConfDirEnv, filepath.Join(conf, "absent"))
	t.Setenv(SystemPkgInstalledEnv, "")
	if _, ok := SystemProvider(pkg); ok {
		t.Error("nothing installed must provide nothing")
	}
}

// Omarchy's per-account agent wrappers exec the system copy; they are never a
// dotf leftover.
func TestSystemMiseLeftovers_SkipsOmarchyAgentWrappers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	wrappers := filepath.Join(home, ".local", "state", "omarchy", "agent-accounts", "bin")
	localBin := filepath.Join(home, ".local", "bin")
	writeFile(t, filepath.Join(wrappers, "claude"), "#!/bin/bash\nexec omarchy-agent-account-exec claude \"$@\"\n", 0o755)
	t.Setenv("PATH", wrappers+string(os.PathListSeparator)+localBin)

	pkg := manifest.Package{Name: "claude", Backend: manifest.BackendCustomScript, Provides: []string{"claude"}}
	if got := SystemMiseLeftovers(pkg); len(got) != 0 {
		t.Errorf("leftovers = %v, want none (wrapper only)", got)
	}
	writeFile(t, filepath.Join(localBin, "claude"), "#!/bin/sh\n", 0o755)
	if got := SystemMiseLeftovers(pkg); len(got) != 1 || got[0] != filepath.Join(localBin, "claude") {
		t.Errorf("leftovers = %v, want only %s", got, filepath.Join(localBin, "claude"))
	}
}

// dotf's old manual copies in /usr/local/bin (install-claude.sh) are leftovers.
func TestSystemMiseLeftovers_LocalSystemBin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Join(home, ".local", "bin"))
	local := t.TempDir()
	old := localSystemBinDir
	localSystemBinDir = local
	t.Cleanup(func() { localSystemBinDir = old })

	pkg := manifest.Package{Name: "claude", Backend: manifest.BackendCustomScript, Provides: []string{"claude"}}
	if got := SystemMiseLeftovers(pkg); len(got) != 0 {
		t.Fatalf("leftovers = %v, want none", got)
	}
	writeFile(t, filepath.Join(local, "claude"), "#!/bin/sh\n", 0o755)
	if got := SystemMiseLeftovers(pkg); len(got) != 1 || got[0] != filepath.Join(local, "claude") {
		t.Errorf("leftovers = %v, want %s", got, filepath.Join(local, "claude"))
	}
}

// With a native-package provider, an npm global under a mise Node is dotf's
// leftover; with a system mise provider it is the system copy.
func TestSystemMiseLeftovers_MiseNodeNpmGlobal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Join(home, ".local", "bin"))
	data := filepath.Join(home, "mise-data")
	t.Setenv("MISE_DATA_DIR", data)
	npmBin := filepath.Join(data, "installs", "node", "26.12.0", "bin", "claude")
	writeFile(t, npmBin, "#!/bin/sh\n", 0o755)
	old := localSystemBinDir
	localSystemBinDir = t.TempDir()
	t.Cleanup(func() { localSystemBinDir = old })

	pkg := manifest.Package{Name: "claude", Backend: manifest.BackendCustomScript, Provides: []string{"claude"}, SystemMise: "claude"}
	if got := SystemMiseLeftovers(pkg); len(got) != 1 || got[0] != npmBin {
		t.Errorf("native provider: leftovers = %v, want %s", got, npmBin)
	}

	conf := t.TempDir()
	t.Setenv(SystemMiseConfDirEnv, conf)
	writeFile(t, filepath.Join(conf, "tools.toml"), "[tools]\nclaude = \"latest\"\n", 0o644)
	if got := SystemMiseLeftovers(pkg); len(got) != 0 {
		t.Errorf("system mise provider: leftovers = %v, want none", got)
	}
}
