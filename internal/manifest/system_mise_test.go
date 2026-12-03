package manifest_test

import (
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

// The agent CLIs Omarchy's /etc/mise/conf.d/omarchy-tools.toml provides must
// defer to it under the exact mise tool key that config uses.
func TestEmbeddedManifest_SystemMiseAgents(t *testing.T) {
	want := map[string]string{
		"claude":     "claude",
		"codex":      "codex",
		"opencode":   "opencode",
		"omp":        "oh-my-pi",
		"agy":        "antigravity-cli",
		"muse-code":  "muse",
		"grok-build": "grok",
	}
	m := loadEmbeddedManifest(t)
	for _, p := range m.Packages {
		if tool, ok := want[p.Name]; ok {
			if p.SystemMise != tool {
				t.Errorf("%s system_mise = %q, want %q", p.Name, p.SystemMise, tool)
			}
			delete(want, p.Name)
		}
	}
	for name := range want {
		t.Errorf("package %q missing from the embedded manifest", name)
	}
}

func TestValidate_SystemMise(t *testing.T) {
	for _, tt := range []struct {
		key, wantErr string
	}{
		{key: "oh-my-pi"},
		{key: "npm:@kilocode/cli"},
		{key: "http:devin"},
		{key: "bad key", wantErr: `system_mise "bad key" must be a mise tool key`},
		{key: `a"b`, wantErr: "must be a mise tool key"},
		{key: "=x", wantErr: "must be a mise tool key"},
	} {
		t.Run(tt.key, func(t *testing.T) {
			data := "[[package]]\nname = \"tool\"\nbackend = \"pkg\"\nnames = { pacman = \"tool\" }\nsystem_mise = '" + tt.key + "'\n"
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
