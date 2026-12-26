package manifest_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

// providerFixture defines every toolchain provider package so a fixture can
// declare any tool without tripping the missing-provider check.
const providerFixture = `
[[package]]
name = "mise"
backend = "custom-script"
script = "bin/install-mise.sh"
class = "rolling"
justification = "test"

[[package]]
name = "rust"
backend = "custom-script"
script = "bin/install-rust.sh"
class = "rolling"
justification = "test"

[[package]]
name = "uv"
backend = "github-release"
repo = "astral-sh/uv"
tag = "0.13.10"
checksums_asset = "sha256.sum"
`

func parseWithProviders(t *testing.T, body string) (*manifest.Manifest, error) {
	t.Helper()
	return manifest.Parse(strings.NewReader(providerFixture + body))
}

func TestValidate_ToolchainTools(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		wantErr string // "" = valid
	}{
		{"go ok", `[[package]]
name = "fabric"
backend = "toolchain"
tool = "go"
names = { go = "github.com/danielmiessler/fabric/cmd/fabric" }
tag = "v1.4.585"
binary = "fabric"`, ""},
		{"go requires names.go", `[[package]]
name = "fabric"
backend = "toolchain"
tool = "go"`, "requires names.go"},
		{"go bad module path", `[[package]]
name = "fabric"
backend = "toolchain"
tool = "go"
names = { go = "github.com/x/fabric@v1" }`, "not a Go package import path"},
		{"go host leading dot", `[[package]]
name = "fabric"
backend = "toolchain"
tool = "go"
names = { go = ".github.com/x/fabric" }`, "not a Go package import path"},
		{"go dot-dot element", `[[package]]
name = "fabric"
backend = "toolchain"
tool = "go"
names = { go = "github.com/x/../fabric" }`, "not a Go package import path"},
		{"go triple-dot element", `[[package]]
name = "fabric"
backend = "toolchain"
tool = "go"
names = { go = "github.com/x/..." }`, "not a Go package import path"},
		{"go derived binary not bare", `[[package]]
name = "fabric"
backend = "toolchain"
tool = "go"
names = { go = "github.com/x/-fabric" }`, "derived from names.go is not a bare executable filename"},
		{"go derived binary override ok", `[[package]]
name = "fabric"
backend = "toolchain"
tool = "go"
names = { go = "github.com/x/~fabric" }
binary = "fabric"`, ""},
		{"go major suffix ok", `[[package]]
name = "tool"
backend = "toolchain"
tool = "go"
names = { go = "example.com/org/tool/v2" }`, ""},
		{"uv tag latest rejected", `[[package]]
name = "black"
backend = "toolchain"
tool = "uv"
tag = "latest"`, `uv tag "latest" is not a version`},
		{"mise tag latest ok", `[[package]]
name = "shellcheck"
backend = "toolchain"
tool = "mise"
tag = "latest"`, ""},
		{"tag leading dash", `[[package]]
name = "black"
backend = "toolchain"
tool = "uv"
tag = "-e"`, "plain version token"},
		{"tag with space", `[[package]]
name = "black"
backend = "toolchain"
tool = "uv"
tag = "1.0 ; x"`, "plain version token"},
		{"tag on cargo rejected", `[[package]]
name = "rg"
backend = "toolchain"
tool = "cargo"
tag = "1.0"`, `tag is not supported for toolchain tool "cargo"`},
		{"tag on npm rejected", `[[package]]
name = "vercel"
backend = "toolchain"
tool = "npm"
tag = "1.0"`, `tag is not supported for toolchain tool "npm"`},
		{"uv specifier rejected", `[[package]]
name = "black"
backend = "toolchain"
tool = "uv"
names = { uv = "black[d]" }`, "not a bare PyPI project name"},
		{"mise qualified ok", `[[package]]
name = "ruff"
backend = "toolchain"
tool = "mise"
names = { mise = "aqua:astral-sh/ruff" }
tag = "0.17.6"`, ""},
		{"mise version in id rejected", `[[package]]
name = "ruff"
backend = "toolchain"
tool = "mise"
names = { mise = "ruff@1" }`, "is not a registry name"},
		{"binary only for go", `[[package]]
name = "black"
backend = "toolchain"
tool = "uv"
binary = "black"`, "binary is only valid for toolchain tool go"},
		{"names keys accept new tools", `[[package]]
name = "black"
backend = "toolchain"
tool = "uv"
names = { uv = "black", mise = "black", go = "example.com/x/black" }`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseWithProviders(t, tt.body)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("Parse() error = %v, want nil", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("Parse() error = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestToolchainProviders_CoverKnownTools(t *testing.T) {
	for _, tool := range manifest.ToolchainTools() {
		if _, ok := manifest.ToolchainProvider(tool); !ok {
			t.Errorf("toolchain tool %q has no provider", tool)
		}
	}
	want := map[string]string{"cargo": "rust", "uv": "uv", "npm": "mise", "go": "mise", "mise": "mise"}
	for tool, provider := range want {
		if got, _ := manifest.ToolchainProvider(tool); got != provider {
			t.Errorf("ToolchainProvider(%q) = %q, want %q", tool, got, provider)
		}
	}
	if _, ok := manifest.ToolchainProvider("pip"); ok {
		t.Error("ToolchainProvider(pip) ok = true, want false")
	}
}

func byName(m *manifest.Manifest) map[string]manifest.Package {
	out := make(map[string]manifest.Package, len(m.Packages))
	for _, p := range m.Packages {
		out[p.Name] = p
	}
	return out
}

// TestImplicitRequires_Parse: each toolchain package gets its provider appended
// once, explicit requires keep their order, non-toolchain packages are
// untouched, and a missing provider fails closed with a provider-specific error.
func TestImplicitRequires_Parse(t *testing.T) {
	m, err := parseWithProviders(t, `
[[package]]
name = "x"
backend = "pkg"
names = { apt = "x" }

[[package]]
name = "vercel"
backend = "toolchain"
tool = "npm"

[[package]]
name = "rg"
backend = "toolchain"
tool = "cargo"

[[package]]
name = "black"
backend = "toolchain"
tool = "uv"

[[package]]
name = "fabric"
backend = "toolchain"
tool = "go"
names = { go = "github.com/danielmiessler/fabric/cmd/fabric" }

[[package]]
name = "sc"
backend = "toolchain"
tool = "mise"
requires = ["x"]

[[package]]
name = "dup"
backend = "toolchain"
tool = "npm"
requires = ["mise", "x"]
`)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	want := map[string][]string{
		"vercel": {"mise"},
		"rg":     {"rust"},
		"black":  {"uv"},
		"fabric": {"mise"},
		"sc":     {"x", "mise"},
		"dup":    {"mise", "x"},
		"x":      nil,
		"uv":     nil,
		"mise":   nil,
	}
	got := byName(m)
	for name, req := range want {
		if !slices.Equal(got[name].Requires, req) {
			t.Errorf("%s.Requires = %v, want %v", name, got[name].Requires, req)
		}
	}

	_, err = manifest.Parse(strings.NewReader(`
[[package]]
name = "vercel"
backend = "toolchain"
tool = "npm"
`))
	if err == nil || !strings.Contains(err.Error(), `toolchain tool "npm" requires provider package "mise", which the manifest does not define`) {
		t.Fatalf("Parse(missing provider) error = %v, want provider-specific error", err)
	}
}

// TestImplicitRequires_Merge: an overlay-defined toolchain package gets its
// implicit provider through Merge, and the base's slices are not mutated.
func TestImplicitRequires_Merge(t *testing.T) {
	base, err := parseWithProviders(t, `
[[package]]
name = "rg"
backend = "toolchain"
tool = "cargo"
`)
	if err != nil {
		t.Fatalf("Parse(base) error = %v", err)
	}
	overlay := &manifest.Manifest{Packages: []manifest.Package{
		{Name: "railway", Backend: manifest.BackendToolchain, Tool: "npm"},
	}}
	merged, _, err := manifest.Merge(base, manifest.Layer{Name: "overlay.toml", Manifest: overlay})
	if err != nil {
		t.Fatalf("Merge() error = %v", err)
	}
	got := byName(merged)
	if !slices.Equal(got["railway"].Requires, []string{"mise"}) {
		t.Errorf("railway.Requires = %v, want [mise]", got["railway"].Requires)
	}
	if !slices.Equal(got["rg"].Requires, []string{"rust"}) {
		t.Errorf("rg.Requires = %v, want [rust] (idempotent)", got["rg"].Requires)
	}
	if len(overlay.Packages[0].Requires) != 0 {
		t.Errorf("overlay input mutated: %v", overlay.Packages[0].Requires)
	}
}

// TestEmbeddedManifest_ToolchainProvidersResolve: every toolchain package in
// the shipped manifest has a defined provider package and requires it.
func TestEmbeddedManifest_ToolchainProvidersResolve(t *testing.T) {
	m := loadEmbeddedManifest(t)
	pkgs := byName(m)
	seen := 0
	for _, p := range m.Packages {
		if p.Backend != manifest.BackendToolchain {
			continue
		}
		seen++
		provider, ok := manifest.ToolchainProvider(p.Tool)
		if !ok {
			t.Errorf("%s: tool %q has no provider", p.Name, p.Tool)
			continue
		}
		if _, ok := pkgs[provider]; !ok {
			t.Errorf("%s: provider package %q not defined", p.Name, provider)
		}
		if !slices.Contains(p.Requires, provider) {
			t.Errorf("%s: requires %v, want to contain %q", p.Name, p.Requires, provider)
		}
	}
	if seen == 0 {
		t.Fatal("no toolchain packages in the embedded manifest")
	}
}

// miseShadowed returns the tool = "mise" packages whose mise id is also a key
// of the repo config's [tools]. mise/config.toml loads after the dotf conf.d
// fragment and wins on conflict, so such a package would be silently
// overridden by the repo pin.
func miseShadowed(pkgs []manifest.Package, tools map[string]any) []string {
	var out []string
	for _, p := range pkgs {
		if p.Backend != manifest.BackendToolchain || p.Tool != "mise" {
			continue
		}
		id := p.Name
		if v := p.Names["mise"]; v != "" {
			id = v
		}
		if _, ok := tools[id]; ok {
			out = append(out, p.Name)
		}
	}
	return out
}

func repoMiseTools(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "mise", "config.toml"))
	if err != nil {
		t.Fatalf("read mise/config.toml: %v", err)
	}
	var cfg struct {
		Tools map[string]any `toml:"tools"`
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse mise/config.toml: %v", err)
	}
	if len(cfg.Tools) == 0 {
		t.Fatal("mise/config.toml has no [tools]; the shadow check would be vacuous")
	}
	return cfg.Tools
}

// npmDoubleOwned returns the tool = "npm" packages whose command (each of
// provides, or the package name) is also a key of the repo config's [tools].
// mise installs every repo pin on every host, so such a command would have two
// installers with independent versions, and shim order would decide which one
// runs (this happened with railway and stripe).
func npmDoubleOwned(pkgs []manifest.Package, tools map[string]any) []string {
	var out []string
	for _, p := range pkgs {
		if p.Backend != manifest.BackendToolchain || p.Tool != "npm" {
			continue
		}
		cmds := p.Provides
		if len(cmds) == 0 {
			cmds = []string{p.Name}
		}
		for _, c := range cmds {
			if _, ok := tools[c]; ok {
				out = append(out, p.Name)
				break
			}
		}
	}
	return out
}

// TestNpmDoubleOwned_Detects proves the check against the real repo config: an
// npm package whose command is pinned there (shellcheck) is flagged, through
// its name or through provides, and one that is not pinned is not.
func TestNpmDoubleOwned_Detects(t *testing.T) {
	pkgs := []manifest.Package{
		{Name: "shellcheck", Backend: manifest.BackendToolchain, Tool: "npm"},
		{Name: "sc-wrapper", Backend: manifest.BackendToolchain, Tool: "npm", Provides: []string{"x", "shellcheck"}},
		{Name: "not-pinned-anywhere", Backend: manifest.BackendToolchain, Tool: "npm"},
		{Name: "shellcheck-mise", Backend: manifest.BackendToolchain, Tool: "mise", Names: map[string]string{"mise": "shellcheck"}},
	}
	if got := npmDoubleOwned(pkgs, repoMiseTools(t)); !slices.Equal(got, []string{"shellcheck", "sc-wrapper"}) {
		t.Errorf("npmDoubleOwned() = %v, want [shellcheck sc-wrapper]", got)
	}
}

// TestNpmToolPackages_NotAlsoPinnedInRepoConfig: no shipped tool = "npm"
// package may install a command that mise/config.toml [tools] also installs.
// Known exceptions are listed with the issue that removes them; once that
// issue lands, the entry must go too.
func TestNpmToolPackages_NotAlsoPinnedInRepoConfig(t *testing.T) {
	known := map[string]string{
		"lefthook": "YAN-2761",
	}
	got := npmDoubleOwned(loadEmbeddedManifest(t).Packages, repoMiseTools(t))
	var unexpected []string
	for _, name := range got {
		if _, ok := known[name]; !ok {
			unexpected = append(unexpected, name)
		}
	}
	if len(unexpected) != 0 {
		t.Errorf("npm packages %v install a command that mise/config.toml [tools] also pins; keep one owner", unexpected)
	}
	for name, issue := range known {
		if !slices.Contains(got, name) {
			t.Errorf("%s is no longer double-owned; drop its exception (%s)", name, issue)
		}
	}
}

// TestMiseShadowed_Detects proves the check against the real repo config: a
// mise-tool package pinned there (shellcheck) is flagged, one keyed through
// names.mise is matched by its id, and an unpinned one is not.
func TestMiseShadowed_Detects(t *testing.T) {
	m, err := parseWithProviders(t, `
[[package]]
name = "shellcheck"
backend = "toolchain"
tool = "mise"

[[package]]
name = "gl"
backend = "toolchain"
tool = "mise"
names = { mise = "golangci-lint" }

[[package]]
name = "not-pinned-anywhere"
backend = "toolchain"
tool = "mise"
`)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if got := miseShadowed(m.Packages, repoMiseTools(t)); !slices.Equal(got, []string{"shellcheck", "gl"}) {
		t.Errorf("miseShadowed() = %v, want [shellcheck gl]", got)
	}
}

// TestMiseToolPackages_NotShadowedByRepoConfig: no shipped tool = "mise"
// package may duplicate a repo mise pin (see miseShadowed).
func TestMiseToolPackages_NotShadowedByRepoConfig(t *testing.T) {
	if got := miseShadowed(loadEmbeddedManifest(t).Packages, repoMiseTools(t)); len(got) != 0 {
		t.Errorf("mise-tool packages %v are also pinned in mise/config.toml [tools]; the repo pin would shadow them", got)
	}
}

func TestIsExactToolchainVersion(t *testing.T) {
	tests := []struct {
		tool, tag string
		want      bool
	}{
		{"go", "v1.4.585", true},
		{"go", "v2.0.0-rc.1", true},
		{"go", "latest", false},
		{"go", "v1", false},
		{"go", "v1.4", false},
		{"go", "master", false},
		{"go", "", false},
		{"mise", "0.10.0", true},
		{"mise", "v1.2.3-rc1", true},
		{"mise", "latest", false},
		{"mise", "20", false},
		{"mise", "1.2", false},
		{"uv", "26.10.1", true},
		{"uv", "26.10", true}, // ==26.10 is an exact PEP 440 match
		{"uv", "", false},
		{"cargo", "1.0.0", false},
	}
	for _, tt := range tests {
		if got := manifest.IsExactToolchainVersion(tt.tool, tt.tag); got != tt.want {
			t.Errorf("IsExactToolchainVersion(%q, %q) = %v, want %v", tt.tool, tt.tag, got, tt.want)
		}
	}
}
