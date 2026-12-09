package backend

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/manifest"
)

// systemPkgFake returns a fake runner whose package databases report the
// given packages installed: pacman (-Q), dpkg (status "installed") and rpm
// (-q). Every other query fails, and an unregistered manager tool is absent.
func systemPkgFake(pacman, apt, rpm []string) *exectest.Fake {
	f := exectest.NewFake()
	if pacman != nil {
		f.AddPath("pacman", "/usr/bin/pacman")
	}
	for _, n := range pacman {
		f.AddCommand("pacman", []string{"-Q", n}, []byte(n+" 1.0-1\n"), nil)
	}
	if apt != nil {
		f.AddPath("dpkg-query", "/usr/bin/dpkg-query")
	}
	for _, n := range apt {
		cmd, args := dpkgInstalledQuery(n)
		f.AddCommand(cmd, args, []byte("installed"), nil)
	}
	if rpm != nil {
		f.AddPath("rpm", "/usr/bin/rpm")
	}
	for _, n := range rpm {
		f.AddCommand("rpm", []string{"-q", n}, []byte(n+"-1.0-1.x86_64\n"), nil)
	}
	return f
}

func TestSystemPkgProvider(t *testing.T) {
	r := systemPkgFake([]string{"oh-my-pi"}, []string{"python3-x"}, []string{})
	// A removed-but-not-purged dpkg package is not installed.
	cmd, args := dpkgInstalledQuery("old-pkg")
	r.AddCommand(cmd, args, []byte("config-files"), nil)
	for _, tt := range []struct {
		name     string
		sysPkg   map[string]string
		ok       bool
		wantDesc string
	}{
		{"installed", map[string]string{"pacman": "oh-my-pi"}, true, `pacman package "oh-my-pi"`},
		{"apt installed", map[string]string{"apt": "python3-x"}, true, `apt package "python3-x"`},
		{"apt config-files only", map[string]string{"apt": "old-pkg"}, false, ""},
		{"other manager", map[string]string{"dnf": "python3-x"}, false, ""},
		{"absent", map[string]string{"pacman": "claude-code"}, false, ""},
		{"unknown manager", map[string]string{"brew": "oh-my-pi"}, false, ""},
		{"none", nil, false, ""},
		{"sorted managers", map[string]string{"pacman": "oh-my-pi", "apt": "python3-x"}, true, `apt package "python3-x"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			desc, ok := SystemPkgProvider(r, manifest.Package{Name: "p", SystemPkg: tt.sysPkg})
			if ok != tt.ok || desc != tt.wantDesc {
				t.Errorf("SystemPkgProvider = (%q, %v), want (%q, %v)", desc, ok, tt.wantDesc, tt.ok)
			}
		})
	}
}

// A manager whose query tool is not on PATH counts as not installed and is
// never run; a nil runner probes nothing.
func TestSystemPkgProvider_MissingToolAndNilRunner(t *testing.T) {
	f := exectest.NewFake()
	f.AddCommand("pacman", []string{"-Q", "oh-my-pi"}, []byte("oh-my-pi 1.0-1\n"), nil)
	pkg := manifest.Package{Name: "omp", SystemPkg: map[string]string{"pacman": "oh-my-pi"}}
	if _, ok := SystemPkgProvider(f, pkg); ok {
		t.Error("pacman absent from PATH must not count as installed")
	}
	if calls := f.CallsSnapshot(); len(calls) != 0 {
		t.Errorf("query ran without the tool on PATH: %+v", calls)
	}
	if _, ok := SystemPkgProvider(nil, pkg); ok {
		t.Error("nil runner must probe nothing")
	}
}

func TestSystemProvider_MiseWinsThenPkg(t *testing.T) {
	conf := t.TempDir()
	t.Setenv(SystemMiseConfDirEnv, conf)
	r := systemPkgFake([]string{"oh-my-pi"}, nil, nil)
	pkg := manifest.Package{Name: "omp", SystemMise: "oh-my-pi", SystemPkg: map[string]string{"pacman": "oh-my-pi"}}

	src, ok := SystemProvider(r, pkg)
	if !ok || src != `the system pacman package "oh-my-pi"` {
		t.Fatalf("pkg only: SystemProvider = (%q, %v)", src, ok)
	}

	writeFile(t, filepath.Join(conf, "tools.toml"), "[tools]\noh-my-pi = \"latest\"\n", 0o644)
	src, ok = SystemProvider(r, pkg)
	want := `the system mise config ` + filepath.Join(conf, "tools.toml") + ` (tool "oh-my-pi")`
	if !ok || src != want {
		t.Fatalf("mise+pkg: SystemProvider = (%q, %v), want %q", src, ok, want)
	}

	t.Setenv(SystemMiseConfDirEnv, filepath.Join(conf, "absent"))
	if _, ok := SystemProvider(exectest.NewFake(), pkg); ok {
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
