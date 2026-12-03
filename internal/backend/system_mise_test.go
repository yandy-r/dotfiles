package backend

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func TestSystemMiseProvider(t *testing.T) {
	conf := t.TempDir()
	t.Setenv(SystemMiseConfDirEnv, conf)
	writeFile(t, filepath.Join(conf, "a-broken.toml"), "[tools\nnot toml", 0o644)
	writeFile(t, filepath.Join(conf, "omarchy-tools.toml"), `[settings]
claude-like = true

[tools]
claude = { version = "latest", lazy = true }
oh-my-pi = "latest"
"npm:@kilocode/cli" = { version = "latest" }
`, 0o644)
	writeFile(t, filepath.Join(conf, "notes.txt"), "[tools]\ncodex = \"latest\"\n", 0o644)

	for _, tt := range []struct {
		tool string
		ok   bool
	}{
		{"claude", true},
		{"oh-my-pi", true},
		{"npm:@kilocode/cli", true},
		{"claude-like", false}, // a [settings] key is not a tool
		{"codex", false},       // only *.toml files are config
		{"", false},            // no system_mise: never deferred
	} {
		path, ok := SystemMiseProvider(manifest.Package{Name: "p", SystemMise: tt.tool})
		if ok != tt.ok {
			t.Errorf("SystemMiseProvider(%q) ok = %v, want %v", tt.tool, ok, tt.ok)
		}
		if ok && path != filepath.Join(conf, "omarchy-tools.toml") {
			t.Errorf("SystemMiseProvider(%q) path = %q", tt.tool, path)
		}
	}

	t.Setenv(SystemMiseConfDirEnv, filepath.Join(conf, "absent"))
	if _, ok := SystemMiseProvider(manifest.Package{SystemMise: "claude"}); ok {
		t.Error("a missing conf.d must provide nothing")
	}
}

func TestSystemMiseLeftovers(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("MISE_CONFIG_DIR", "")

	localBin := filepath.Join(home, ".local", "bin")
	shims := filepath.Join(home, ".local", "share", "mise", "shims")
	wrappers := filepath.Join(home, ".local", "share", "mise", "command-wrappers", "bin")
	other := filepath.Join(root, "other")
	writeFile(t, filepath.Join(shims, "claude"), "#!/bin/sh\n", 0o755)
	writeFile(t, filepath.Join(wrappers, "claude"), "#!/bin/sh\n", 0o755)
	writeFile(t, filepath.Join(localBin, "claude"), "#!/bin/sh\n", 0o755)
	writeFile(t, filepath.Join(other, "omp"), "not executable", 0o644)
	// A symlink outside mise that resolves into mise is still the system copy.
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(shims, "claude"), filepath.Join(other, "claude")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", wrappers+string(os.PathListSeparator)+shims+string(os.PathListSeparator)+localBin+string(os.PathListSeparator)+other)

	if got, want := SystemMiseLeftovers(manifest.Package{Name: "claude", Provides: []string{"claude"}}), []string{filepath.Join(localBin, "claude")}; !reflect.DeepEqual(got, want) {
		t.Errorf("claude leftovers = %v, want %v", got, want)
	}
	if got := SystemMiseLeftovers(manifest.Package{Name: "omp", Provides: []string{"omp"}}); len(got) != 0 {
		t.Errorf("non-executable omp counted as a leftover: %v", got)
	}

	// installed_when paths are the evidence for packages that probe a path.
	writeFile(t, filepath.Join(home, ".local", "bin", "agy"), "#!/bin/sh\n", 0o755)
	agy := manifest.Package{Name: "agy", InstalledWhen: &manifest.Probe{Path: "~/.local/bin/agy"}}
	if got, want := SystemMiseLeftovers(agy), []string{filepath.Join(localBin, "agy")}; !reflect.DeepEqual(got, want) {
		t.Errorf("agy leftovers = %v, want %v", got, want)
	}
	muse := manifest.Package{Name: "muse-code", InstalledWhen: &manifest.Probe{Path: "~/.local/bin/muse"}}
	if got := SystemMiseLeftovers(muse); len(got) != 0 {
		t.Errorf("absent muse counted as a leftover: %v", got)
	}

	// A mise toolchain package's leftover is dotf's own conf.d fragment entry.
	grok := manifest.Package{Name: "grok-build", Backend: manifest.BackendToolchain, Tool: "mise", Names: map[string]string{"mise": "grok"}, Provides: []string{"grok"}}
	if got := SystemMiseLeftovers(grok); len(got) != 0 {
		t.Errorf("grok without a fragment entry counted as a leftover: %v", got)
	}
	frag := filepath.Join(home, ".config", "mise", "conf.d", miseFragmentName)
	writeFile(t, frag, "[tools]\ngrok = \"latest\"\n", 0o644)
	if got, want := SystemMiseLeftovers(grok), []string{frag}; !reflect.DeepEqual(got, want) {
		t.Errorf("grok leftovers = %v, want %v", got, want)
	}
}
