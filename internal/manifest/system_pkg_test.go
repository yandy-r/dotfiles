package manifest_test

import (
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

// Omarchy now ships its agent CLIs as pacman packages from its own repo; each
// agent CLI must defer to the exact package name Omarchy uses.
func TestEmbeddedManifest_SystemPkgAgents(t *testing.T) {
	want := map[string]string{
		"claude":     "claude-code",
		"codex":      "openai-codex",
		"opencode":   "opencode",
		"omp":        "oh-my-pi",
		"agy":        "antigravity-cli",
		"muse-code":  "muse-code",
		"grok-build": "grok-cli",
	}
	m := loadEmbeddedManifest(t)
	for _, p := range m.Packages {
		if name, ok := want[p.Name]; ok {
			if got := p.SystemPkg["pacman"]; got != name {
				t.Errorf("%s system_pkg.pacman = %q, want %q", p.Name, got, name)
			}
			delete(want, p.Name)
		}
	}
	for name := range want {
		t.Errorf("package %q missing from the embedded manifest", name)
	}
}

func TestValidate_SystemPkg(t *testing.T) {
	for _, tt := range []struct {
		value, wantErr string
	}{
		{value: `{ pacman = "oh-my-pi" }`},
		{value: `{ apt = "python3-debugpy", dnf = "gcc-c++" }`},
		{value: `{ brew = "x" }`, wantErr: `system_pkg key "brew" must be one of`},
		{value: `{ pacman = "bad name" }`, wantErr: `system_pkg.pacman "bad name" must be a package name`},
		{value: `{ pacman = "-Syu" }`, wantErr: "must be a package name"},
		{value: `{ pacman = "" }`, wantErr: "must be a package name"},
	} {
		t.Run(tt.value, func(t *testing.T) {
			data := "[[package]]\nname = \"tool\"\nbackend = \"custom-script\"\nscript = \"bin/install-tool.sh\"\nclass = \"rolling\"\njustification = \"test\"\nsystem_pkg = " + tt.value + "\n"
			_, err := manifest.Parse(strings.NewReader(data))
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Parse() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Parse() error = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

// A native-package backend's remove would uninstall the package itself, which
// may be the system package system_pkg names: the combination is rejected.
func TestValidate_SystemPkgRejectsNativeBackends(t *testing.T) {
	data := "[[package]]\nname = \"tool\"\nbackend = \"pkg\"\nnames = { pacman = \"tool\" }\nsystem_pkg = { pacman = \"tool\" }\n"
	_, err := manifest.Parse(strings.NewReader(data))
	if err == nil || !strings.Contains(err.Error(), "system_pkg is not allowed on the pkg backend") {
		t.Fatalf("Parse() error = %v, want the native-backend rejection", err)
	}
}
