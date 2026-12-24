package backend

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// newTestToolchainBackend returns a toolchain backend whose $HOME and mise
// config dir live under t.TempDir(), so no test touches the real ~/.config/mise.
func newTestToolchainBackend(t *testing.T, r exec.Runner) *toolchainBackend {
	t.Helper()
	home := t.TempDir()
	env := map[string]string{"MISE_CONFIG_DIR": filepath.Join(home, "mise-config")}
	return &toolchainBackend{
		r:      r,
		home:   func() (string, error) { return home, nil },
		getenv: func(k string) string { return env[k] },
	}
}

func fabricPkg(tag string) manifest.Package {
	return manifest.Package{
		Name:    "fabric",
		Backend: manifest.BackendToolchain,
		Tool:    "go",
		Names:   map[string]string{"go": "github.com/danielmiessler/fabric/cmd/fabric"},
		Tag:     tag,
	}
}

func uvPkg(tag string) manifest.Package {
	return manifest.Package{Name: "black", Backend: manifest.BackendToolchain, Tool: "uv", Tag: tag}
}

func misePkg(tag string) manifest.Package {
	return manifest.Package{Name: "shellcheck", Backend: manifest.BackendToolchain, Tool: "mise", Tag: tag}
}

// firstNonReshim returns the first recorded call that is not a mise reshim, i.e.
// the action's own command.
func firstNonReshim(calls []exectest.FakeCall) (exectest.FakeCall, bool) {
	for _, c := range calls {
		if c.Name == "mise" && len(c.Args) == 1 && c.Args[0] == "reshim" {
			continue
		}
		return c, true
	}
	return exectest.FakeCall{}, false
}

// TestToolchain_NewTools_Argv pins the install/update/remove argv for the go, uv
// and mise tools, including the tag-pinned and unpinned update forms and that
// every mise call runs from $HOME against the dotf-owned fragment — never -g /
// config.toml — and nothing ever runs sudo.
func TestToolchain_NewTools_Argv(t *testing.T) {
	t.Parallel()

	const fragmentSuffix = "mise-config/conf.d/dotf-managed.toml"
	tests := []struct {
		name     string
		action   Action
		pkg      manifest.Package
		wantCmd  string
		wantArgs []string // "<F>" stands for the fragment path
		wantHome bool
	}{
		{"go install tag", ActionInstall, fabricPkg("v1.4.585"), "go", []string{"install", "github.com/danielmiessler/fabric/cmd/fabric@v1.4.585"}, false},
		{"go install latest", ActionInstall, fabricPkg(""), "go", []string{"install", "github.com/danielmiessler/fabric/cmd/fabric@latest"}, false},
		{"go update reinstalls", ActionUpdate, fabricPkg("v1.4.585"), "go", []string{"install", "github.com/danielmiessler/fabric/cmd/fabric@v1.4.585"}, false},
		{"uv install tag", ActionInstall, uvPkg("26.10.1"), "uv", []string{"tool", "install", "black==26.10.1"}, false},
		{"uv install latest", ActionInstall, uvPkg(""), "uv", []string{"tool", "install", "black"}, false},
		{"uv update tag reinstalls pin", ActionUpdate, uvPkg("26.10.1"), "uv", []string{"tool", "install", "--force", "black==26.10.1"}, false},
		{"uv update latest force-reinstalls", ActionUpdate, uvPkg(""), "uv", []string{"tool", "install", "--force", "black"}, false},
		{"uv remove", ActionRemove, uvPkg("26.10.1"), "uv", []string{"tool", "uninstall", "black"}, false},
		{"mise install tag", ActionInstall, misePkg("0.10.0"), "mise", []string{"use", "--yes", "--path", "<F>", "shellcheck@0.10.0"}, true},
		{"mise install latest", ActionInstall, misePkg(""), "mise", []string{"use", "--yes", "--path", "<F>", "shellcheck@latest"}, true},
		{"mise update tag", ActionUpdate, misePkg("0.10.0"), "mise", []string{"use", "--yes", "--path", "<F>", "shellcheck@0.10.0"}, true},
		{"mise update latest rewrites @latest", ActionUpdate, misePkg(""), "mise", []string{"use", "--yes", "--path", "<F>", "shellcheck@latest"}, true},
		{"mise remove", ActionRemove, misePkg("0.10.0"), "mise", []string{"unuse", "--yes", "--path", "<F>", "shellcheck"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fake := exectest.NewFake()
			for _, exe := range []string{"go", "uv", "pipx", "mise"} {
				fake.AddPath(exe, "/usr/bin/"+exe)
			}
			b := newTestToolchainBackend(t, fake)
			home, _ := b.home()

			if err := b.perform(tt.action, tt.pkg); err != nil {
				t.Fatalf("perform(%s) error = %v", tt.action, err)
			}
			calls := fake.CallsSnapshot()
			got, ok := firstNonReshim(calls)
			if !ok {
				t.Fatalf("no command recorded: %+v", calls)
			}
			want := append([]string(nil), tt.wantArgs...)
			for i, a := range want {
				if a == "<F>" {
					want[i] = filepath.Join(home, fragmentSuffix)
				}
			}
			if got.Name != tt.wantCmd || !stringSliceEqual(got.Args, want) {
				t.Errorf("command = %s %v, want %s %v", got.Name, got.Args, tt.wantCmd, want)
			}
			if tt.wantHome && got.Dir != home {
				t.Errorf("command dir = %q, want $HOME %q", got.Dir, home)
			}
			for _, c := range calls {
				if c.Name == "sudo" {
					t.Fatal("invoked sudo, want user-only")
				}
				for _, a := range c.Args {
					if a == "-g" || a == "--global" || strings.HasSuffix(a, "config.toml") {
						t.Errorf("call %s %v targets the global mise config", c.Name, c.Args)
					}
				}
			}
			last := calls[len(calls)-1]
			if last.Name != "mise" || !stringSliceEqual(last.Args, []string{"reshim"}) {
				t.Errorf("last call = %+v, want mise reshim", last)
			}
			if tt.pkg.Tool == "mise" && tt.action == ActionInstall {
				if fi, err := os.Stat(filepath.Dir(filepath.Join(home, fragmentSuffix))); err != nil || !fi.IsDir() {
					t.Errorf("conf.d not created: %v", err)
				}
			}
		})
	}
}

// TestToolchain_MiseFragmentPath covers the config-dir precedence:
// MISE_CONFIG_DIR, then XDG_CONFIG_HOME/mise, then $HOME/.config/mise.
func TestToolchain_MiseFragmentPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"home default", nil, "/h/.config/mise/conf.d/dotf-managed.toml"},
		{"xdg", map[string]string{"XDG_CONFIG_HOME": "/x"}, "/x/mise/conf.d/dotf-managed.toml"},
		{"mise config dir wins", map[string]string{"XDG_CONFIG_HOME": "/x", "MISE_CONFIG_DIR": "/m"}, "/m/conf.d/dotf-managed.toml"},
		{"relative env ignored", map[string]string{"MISE_CONFIG_DIR": "rel"}, "/h/.config/mise/conf.d/dotf-managed.toml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b := &toolchainBackend{getenv: func(k string) string { return tt.env[k] }}
			got, _, err := b.miseFragment("/h")
			if err != nil || got != tt.want {
				t.Errorf("miseFragment() = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

// TestToolchain_UV_PipxFallback pins the pipx argv used when uv is absent,
// including the --force reinstall every update uses (a pinned update stays on
// its pin; an unpinned one moves to latest).
func TestToolchain_UV_PipxFallback(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		action Action
		tag    string
		want   []string
	}{
		{"install", ActionInstall, "26.10.1", []string{"install", "black==26.10.1"}},
		{"update tag", ActionUpdate, "26.10.1", []string{"install", "--force", "black==26.10.1"}},
		{"update latest", ActionUpdate, "", []string{"install", "--force", "black"}},
		{"remove", ActionRemove, "26.10.1", []string{"uninstall", "black"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake := exectest.NewFake()
			fake.AddPath("pipx", "/usr/bin/pipx")
			b := newTestToolchainBackend(t, fake)
			if err := b.perform(tt.action, uvPkg(tt.tag)); err != nil {
				t.Fatalf("perform() error = %v", err)
			}
			calls := fake.CallsSnapshot()
			if len(calls) != 1 || calls[0].Name != "pipx" || !stringSliceEqual(calls[0].Args, tt.want) {
				t.Errorf("calls = %+v, want one pipx %v", calls, tt.want)
			}
		})
	}
}

// TestEngine_PerformForced_Argv pins that dotf's --force reaches uv, pipx and
// mise as their own --force on install and update, and that a remove or a tool
// outside that set keeps its plain argv.
func TestEngine_PerformForced_Argv(t *testing.T) {
	t.Parallel()

	npm := manifest.Package{Name: "vercel", Backend: manifest.BackendToolchain, Tool: "npm"}
	tests := []struct {
		name   string
		exe    string
		action Action
		pkg    manifest.Package
		want   []string // "<F>" stands for the mise fragment path
	}{
		{"uv install tag", "uv", ActionInstall, uvPkg("26.10.1"), []string{"tool", "install", "--force", "black==26.10.1"}},
		{"uv install latest", "uv", ActionInstall, uvPkg(""), []string{"tool", "install", "--force", "black"}},
		{"uv update", "uv", ActionUpdate, uvPkg("26.10.1"), []string{"tool", "install", "--force", "black==26.10.1"}},
		{"uv remove", "uv", ActionRemove, uvPkg("26.10.1"), []string{"tool", "uninstall", "black"}},
		{"pipx install tag", "pipx", ActionInstall, uvPkg("26.10.1"), []string{"install", "--force", "black==26.10.1"}},
		{"pipx install latest", "pipx", ActionInstall, uvPkg(""), []string{"install", "--force", "black"}},
		{"pipx update", "pipx", ActionUpdate, uvPkg("26.10.1"), []string{"install", "--force", "black==26.10.1"}},
		{"mise install tag", "mise", ActionInstall, misePkg("0.10.0"), []string{"use", "--yes", "--force", "--path", "<F>", "shellcheck@0.10.0"}},
		{"mise install latest", "mise", ActionInstall, misePkg(""), []string{"use", "--yes", "--force", "--path", "<F>", "shellcheck@latest"}},
		{"mise update", "mise", ActionUpdate, misePkg("0.10.0"), []string{"use", "--yes", "--force", "--path", "<F>", "shellcheck@0.10.0"}},
		{"mise remove", "mise", ActionRemove, misePkg("0.10.0"), []string{"unuse", "--yes", "--path", "<F>", "shellcheck"}},
		{"npm install", "npm", ActionInstall, npm, []string{"install", "-g", "vercel"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake := exectest.NewFake()
			fake.AddPath(tt.exe, "/usr/bin/"+tt.exe)
			b := newTestToolchainBackend(t, fake)
			home, _ := b.home()
			engine := NewEngine(map[manifest.Backend]Backend{manifest.BackendToolchain: b})

			if err := engine.PerformForced(tt.action, tt.pkg, platform.Info{OS: platform.OSArch}); err != nil {
				t.Fatalf("PerformForced() error = %v", err)
			}
			want := slices.Clone(tt.want)
			if i := slices.Index(want, "<F>"); i >= 0 {
				want[i] = filepath.Join(home, "mise-config/conf.d/dotf-managed.toml")
			}
			got, _ := firstNonReshim(fake.CallsSnapshot())
			if got.Name != tt.exe || !slices.Equal(got.Args, want) {
				t.Errorf("command = %s %v, want %s %v", got.Name, got.Args, tt.exe, want)
			}
		})
	}
}

// TestEngine_PerformForced_HostGate: like Perform, an off-platform package is a
// no-op.
func TestEngine_PerformForced_HostGate(t *testing.T) {
	t.Parallel()
	fake := exectest.NewFake()
	fake.AddPath("uv", "/usr/bin/uv")
	engine := NewEngine(map[manifest.Backend]Backend{manifest.BackendToolchain: newTestToolchainBackend(t, fake)})
	pkg := uvPkg("26.10.1")
	pkg.OS = "macos"
	if err := engine.PerformForced(ActionInstall, pkg, platform.Info{OS: platform.OSArch}); err != nil {
		t.Fatalf("PerformForced() error = %v", err)
	}
	if calls := fake.CallsSnapshot(); len(calls) != 0 {
		t.Errorf("calls = %+v, want none", calls)
	}
}

// TestToolchain_UV_PrefersUVOverPipx: with both on PATH, uv runs.
func TestToolchain_UV_PrefersUVOverPipx(t *testing.T) {
	t.Parallel()
	fake := exectest.NewFake()
	fake.AddPath("uv", "/usr/bin/uv")
	fake.AddPath("pipx", "/usr/bin/pipx")
	b := newTestToolchainBackend(t, fake)
	if err := b.Install(uvPkg(""), platform.Info{}); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if calls := fake.CallsSnapshot(); len(calls) != 1 || calls[0].Name != "uv" {
		t.Errorf("calls = %+v, want a single uv call", calls)
	}
}

// TestToolchain_UV_NoExecutor: neither uv nor pipx on PATH is a typed error
// with no command run.
func TestToolchain_UV_NoExecutor(t *testing.T) {
	t.Parallel()
	fake := exectest.NewFake()
	fake.AddPath("mise", "/usr/bin/mise") // mise is never a uv fallback
	b := newTestToolchainBackend(t, fake)
	err := b.Install(uvPkg("26.10.1"), platform.Info{})
	var missing *MissingToolchainError
	if !errors.As(err, &missing) || missing.Tool != "uv" || !stringSliceEqual(missing.Tried, []string{"uv", "pipx"}) {
		t.Fatalf("Install() error = %v, want *MissingToolchainError{uv, [uv pipx]}", err)
	}
	if calls := fake.CallsSnapshot(); len(calls) != 0 {
		t.Errorf("calls = %+v, want none", calls)
	}
}

// TestToolchain_EnsureRuntime: a missing mise-provided go/npm is installed from
// the mise config (never written) before the main command; a present one, and
// cargo, never trigger it.
func TestToolchain_EnsureRuntime(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		pkg         manifest.Package
		present     bool
		wantRuntime string // "" = no mise install expected
	}{
		{"go missing", fabricPkg(""), false, "go"},
		{"go present", fabricPkg(""), true, ""},
		{"npm missing", manifest.Package{Name: "vercel", Tool: "npm"}, false, "node"},
		{"cargo never", manifest.Package{Name: "rg", Tool: "cargo"}, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake := exectest.NewFake()
			fake.AddPath("mise", "/usr/bin/mise")
			if tt.present {
				fake.AddPath(tt.pkg.Tool, "/usr/bin/"+tt.pkg.Tool)
			}
			b := newTestToolchainBackend(t, fake)
			home, _ := b.home()
			if err := b.Install(tt.pkg, platform.Info{}); err != nil {
				t.Fatalf("Install() error = %v", err)
			}
			calls := fake.CallsSnapshot()
			var installed string
			for i, c := range calls {
				if c.Name == "mise" && len(c.Args) == 3 && c.Args[0] == "install" {
					installed = c.Args[2]
					if c.Dir != home || c.Args[1] != "--yes" {
						t.Errorf("mise install call = %+v, want --yes from $HOME", c)
					}
					if i+2 >= len(calls) || calls[i+2].Name != tt.pkg.Tool {
						t.Errorf("mise install did not precede %s: %+v", tt.pkg.Tool, calls)
					}
				}
			}
			if installed != tt.wantRuntime {
				t.Errorf("mise install runtime = %q, want %q (calls %+v)", installed, tt.wantRuntime, calls)
			}
		})
	}
}

// TestToolchain_Remove_Go covers the file-scoped go remove: GOBIN, the GOPATH
// fallback (first entry), a missing binary, a directory refusal, a relative
// GOBIN refusal, the /vN suffix, the binary override and GOEXE.
func TestToolchain_Remove_Go(t *testing.T) {
	t.Parallel()

	type setup struct {
		envOut   func(dir string) string
		pkg      manifest.Package
		create   string // relative path under dir to create as a file ("" = none)
		mkdir    string // relative path under dir to create as a directory
		wantGone string
		wantErr  bool
		foreign  bool // pkg.Name resolves on PATH outside GOBIN
	}
	modV2 := manifest.Package{Name: "tool", Tool: "go", Names: map[string]string{"go": "example.com/org/tool/v2"}}
	tests := map[string]setup{
		"gobin": {
			envOut: func(d string) string { return d + "/gobin\n/unused\n\n" },
			pkg:    fabricPkg(""), create: "gobin/fabric", wantGone: "gobin/fabric",
		},
		"gopath fallback first entry": {
			envOut: func(d string) string { return "\n" + d + "/gp1" + string(os.PathListSeparator) + d + "/gp2\n\n" },
			pkg:    fabricPkg(""), create: "gp1/bin/fabric", wantGone: "gp1/bin/fabric",
		},
		"missing is nil": {
			envOut: func(d string) string { return d + "/gobin\n\n\n" },
			pkg:    fabricPkg(""),
		},
		"missing but foreign copy on PATH refused": {
			envOut: func(d string) string { return d + "/gobin\n\n\n" },
			pkg:    fabricPkg(""), foreign: true, wantErr: true,
		},
		"directory refused": {
			envOut: func(d string) string { return d + "/gobin\n\n\n" },
			pkg:    fabricPkg(""), mkdir: "gobin/fabric", wantErr: true,
		},
		"relative gobin refused": {
			envOut: func(string) string { return "rel/bin\n\n\n" },
			pkg:    fabricPkg(""), wantErr: true,
		},
		"major version suffix": {
			envOut: func(d string) string { return d + "/gobin\n\n\n" },
			pkg:    modV2, create: "gobin/tool", wantGone: "gobin/tool",
		},
		"binary override and goexe": {
			envOut: func(d string) string { return d + "/gobin\n\n.exe\n" },
			pkg: func() manifest.Package {
				p := fabricPkg("")
				p.Binary = "fab"
				return p
			}(), create: "gobin/fab.exe", wantGone: "gobin/fab.exe",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for _, p := range []string{tt.create, tt.mkdir} {
				if p == "" {
					continue
				}
				if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tt.create != "" {
				if err := os.WriteFile(filepath.Join(dir, tt.create), []byte("x"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tt.mkdir != "" {
				if err := os.Mkdir(filepath.Join(dir, tt.mkdir), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			fake := exectest.NewFake()
			fake.AddPath("go", "/usr/bin/go")
			if tt.foreign {
				fake.AddPath("fabric", "/usr/bin/fabric")
			}
			fake.AddCommand("go", []string{"env", "GOBIN", "GOPATH", "GOEXE"}, []byte(tt.envOut(dir)), nil)
			b := newTestToolchainBackend(t, fake)

			err := b.Remove(tt.pkg, platform.Info{})
			if (err != nil) != tt.wantErr {
				t.Fatalf("Remove() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.foreign && !strings.Contains(err.Error(), "/usr/bin/fabric was not installed by go install") {
				t.Errorf("Remove() error = %v, want it to name the foreign copy", err)
			}
			if tt.wantGone != "" {
				if _, statErr := os.Lstat(filepath.Join(dir, tt.wantGone)); !errors.Is(statErr, os.ErrNotExist) {
					t.Errorf("%s still exists (stat err %v)", tt.wantGone, statErr)
				}
			}
			if tt.mkdir != "" {
				if _, statErr := os.Stat(filepath.Join(dir, tt.mkdir)); statErr != nil {
					t.Errorf("directory %s was removed", tt.mkdir)
				}
			}
			for _, c := range fake.CallsSnapshot() {
				if c.Name == "go" && len(c.Args) > 0 && c.Args[0] != "env" {
					t.Errorf("unexpected go call %v (go has no uninstall)", c.Args)
				}
			}
		})
	}
}

// TestToolchain_Installed_NewTools: go/uv/mise packages probe pkg.Name (or an
// explicit provides) on PATH.
func TestToolchain_Installed_NewTools(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		pkg   manifest.Package
		found []string
		want  bool
	}{
		{"go found", fabricPkg(""), []string{"fabric"}, true},
		{"go missing", fabricPkg(""), nil, false},
		{"uv found", uvPkg(""), []string{"black"}, true},
		{"mise missing", misePkg(""), []string{"mise"}, false},
		{"provides overrides", func() manifest.Package { p := uvPkg(""); p.Provides = []string{"blackd"}; return p }(), []string{"black"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake := exectest.NewFake()
			for _, f := range tt.found {
				fake.AddPath(f, "/bin/"+f)
			}
			got, err := newTestToolchainBackend(t, fake).Installed(tt.pkg, platform.Info{})
			if err != nil || got != tt.want {
				t.Errorf("Installed() = %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

// TestToolchain_RepoRuntimePin: when the user's mise config.toml is not linked
// yet (first apply), go/npm are pinned from the repo's mise/config.toml and the
// command runs through `mise exec <runtime>@<pin> --`; once the user config
// exists, the plain command runs.
func TestToolchain_RepoRuntimePin(t *testing.T) {
	t.Parallel()

	for _, linked := range []bool{false, true} {
		t.Run(map[bool]string{false: "unlinked", true: "linked"}[linked], func(t *testing.T) {
			t.Parallel()
			repo := t.TempDir()
			if err := os.MkdirAll(filepath.Join(repo, "mise"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, "mise", "config.toml"), []byte("[tools]\ngo = \"1.26\"\nnode = \"26.12.0\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			fake := exectest.NewFake()
			fake.AddPath("mise", "/usr/bin/mise")
			fake.AddPath("go", "/home/u/.local/share/mise/shims/go")
			b := newTestToolchainBackend(t, fake)
			b.repoRoot = repo
			home, _ := b.home()
			if linked {
				cfg := filepath.Join(home, "mise-config", "config.toml")
				if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(cfg, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			if err := b.Install(fabricPkg("v1.4.585"), platform.Info{}); err != nil {
				t.Fatalf("Install() error = %v", err)
			}
			calls := fake.CallsSnapshot()
			goArgs := []string{"install", "github.com/danielmiessler/fabric/cmd/fabric@v1.4.585"}
			var want []exectest.FakeCall
			if linked {
				want = []exectest.FakeCall{{Name: "go", Args: goArgs}, {Name: "mise", Args: []string{"reshim"}}}
			} else {
				want = []exectest.FakeCall{
					{Dir: home, Name: "mise", Args: []string{"install", "--yes", "go@1.26"}},
					{Dir: home, Name: "env", Args: append([]string{"MISE_GO_SET_GOBIN=false", "mise", "exec", "go@1.26", "--", "go"}, goArgs...)},
					{Name: "mise", Args: []string{"reshim"}},
				}
			}
			if len(calls) != len(want) {
				t.Fatalf("calls = %+v, want %+v", calls, want)
			}
			for i := range want {
				if calls[i].Dir != want[i].Dir || calls[i].Name != want[i].Name || !stringSliceEqual(calls[i].Args, want[i].Args) {
					t.Errorf("call %d = %+v, want %+v", i, calls[i], want[i])
				}
			}
		})
	}
}

// TestToolchain_ReceiptsAndState: a go/uv/mise install or update records the
// manifest tag (or "" when unpinned) and remove does not; cargo/npm never do.
// State compares the receipt with the tag: current, outdated after a bump,
// unknown without a receipt, presence-only for unpinned or cargo/npm.
func TestToolchain_ReceiptsAndState(t *testing.T) {
	t.Parallel()

	fake := exectest.NewFake()
	for _, exe := range []string{"go", "uv", "black", "fabric", "rg", "cargo"} {
		fake.AddPath(exe, "/usr/bin/"+exe)
	}
	b := newTestToolchainBackend(t, fake)
	b.receipts = tempReceipts(t)
	info := platform.Info{}

	stateOf := func(pkg manifest.Package) PackageState {
		t.Helper()
		ps, err := b.state(pkg, info)
		if err != nil {
			t.Fatalf("state(%s) error = %v", pkg.Name, err)
		}
		return ps
	}

	if got := stateOf(uvPkg("26.10.1")).State; got != StateUnknown {
		t.Errorf("receipt-less pinned state = %q, want unknown", got)
	}
	if err := b.Install(uvPkg("26.10.1"), info); err != nil {
		t.Fatal(err)
	}
	if ps := stateOf(uvPkg("26.10.1")); ps.State != StateCurrent || ps.Have != "26.10.1" {
		t.Errorf("after install state = %+v, want current at 26.10.1", ps)
	}
	if ps := stateOf(uvPkg("26.11.0")); ps.State != StateOutdated || ps.Want != "26.11.0" {
		t.Errorf("after bump state = %+v, want outdated", ps)
	}
	if err := b.Update(uvPkg("26.11.0"), info); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(uvPkg("26.11.0")).State; got != StateCurrent {
		t.Errorf("after update state = %q, want current", got)
	}
	if got := stateOf(uvPkg("")).State; got != StateInstalled {
		t.Errorf("unpinned state = %q, want installed (no version to compare)", got)
	}

	// An unpinned install records "", so a later pin reads as outdated.
	if err := b.Install(fabricPkg(""), info); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(fabricPkg("v1.4.585")).State; got != StateOutdated {
		t.Errorf("pin added after unpinned install = %q, want outdated", got)
	}

	rg := manifest.Package{Name: "rg", Backend: manifest.BackendToolchain, Tool: "cargo"}
	if err := b.Install(rg, info); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := b.receipts.read("rg"); ok {
		t.Error("cargo install wrote a receipt, want none")
	}
	if got := stateOf(rg).State; got != StateInstalled {
		t.Errorf("cargo state = %q, want installed", got)
	}
	if got := stateOf(manifest.Package{Name: "absent", Backend: manifest.BackendToolchain, Tool: "uv", Tag: "1.0"}).State; got != StateMissing {
		t.Errorf("absent state = %q, want missing", got)
	}
}

// TestToolchain_RepoRuntimePin_GoInstallRemoveAgree: on the unlinked first-run
// path, go install and go remove's `go env` run through the same
// `env MISE_GO_SET_GOBIN=false mise exec go@<pin> --` prefix, so mise never
// points GOBIN at its version dir for one and not the other: remove looks in
// the directory install used.
func TestToolchain_RepoRuntimePin_GoInstallRemoveAgree(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "mise"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "mise", "config.toml"), []byte("[tools]\ngo = \"1.26\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gobin := filepath.Join(t.TempDir(), "go", "bin")
	if err := os.MkdirAll(gobin, 0o755); err != nil {
		t.Fatal(err)
	}
	prefix := []string{"MISE_GO_SET_GOBIN=false", "mise", "exec", "go@1.26", "--", "go"}
	fake := exectest.NewFake()
	fake.AddPath("mise", "/usr/bin/mise")
	fake.AddCommand("env", append(append([]string(nil), prefix...), "env", "GOBIN", "GOPATH", "GOEXE"), []byte("\n"+filepath.Dir(gobin)+"\n\n"), nil)
	b := newTestToolchainBackend(t, fake)
	b.repoRoot = repo
	b.receipts = tempReceipts(t)

	if err := b.Install(fabricPkg(""), platform.Info{}); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	// Simulate what `go install` did with mise's GOBIN override disabled.
	if err := os.WriteFile(filepath.Join(gobin, "fabric"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := b.Remove(fabricPkg(""), platform.Info{}); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(gobin, "fabric")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("fabric still in %s after remove (err %v)", gobin, err)
	}

	var installPrefix, envPrefix []string
	for _, c := range fake.CallsSnapshot() {
		if c.Name != "env" {
			continue
		}
		switch {
		case slices.Contains(c.Args, "install"):
			installPrefix = c.Args[:len(prefix)]
		case slices.Contains(c.Args, "GOBIN"):
			envPrefix = c.Args[:len(prefix)]
		}
	}
	if !stringSliceEqual(installPrefix, prefix) || !stringSliceEqual(envPrefix, prefix) {
		t.Errorf("install prefix %v, go env prefix %v; both want %v", installPrefix, envPrefix, prefix)
	}
}

// TestToolchain_MiseFragmentPath_FirstApply: during `dotf apply` (link
// pending) a missing or dangling ~/.config/mise sends the fragment into the
// repo's mise dir, which the link phase makes live. A standalone install (no
// link pending) writes under ~/.config/mise, and refuses a dangling link. An
// existing dir and an explicit MISE_CONFIG_DIR are used as is.
func TestToolchain_MiseFragmentPath_FirstApply(t *testing.T) {
	t.Parallel()

	frag := func(dir string) string { return filepath.Join(dir, "conf.d", miseFragmentName) }
	homeFrag := func(home, _ string) string { return frag(filepath.Join(home, ".config", "mise")) }
	repoFrag := func(_, repo string) string { return frag(filepath.Join(repo, "mise")) }
	mkdir := func(t *testing.T, home, _ string) {
		if err := os.Mkdir(filepath.Join(home, ".config", "mise"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	linkTo := func(target func(home, repo string) string) func(t *testing.T, home, repo string) {
		return func(t *testing.T, home, repo string) {
			if err := os.Symlink(target(home, repo), filepath.Join(home, ".config", "mise")); err != nil {
				t.Fatal(err)
			}
		}
	}
	repoLink := linkTo(func(_, repo string) string { return filepath.Join(repo, "mise") })
	dangling := linkTo(func(home, _ string) string { return filepath.Join(home, "gone") })

	tests := []struct {
		name    string
		prepare func(t *testing.T, home, repo string)
		env     func(home string) map[string]string
		pending bool
		noRepo  bool
		want    func(home, repo string) string // nil = error expected
	}{
		{"apply: absent goes to repo", nil, nil, true, false, repoFrag},
		{"apply: dangling goes to repo", dangling, nil, true, false, repoFrag},
		{"apply: absent without repo root stays home", nil, nil, true, true, homeFrag},
		{"apply: real dir kept", mkdir, nil, true, false, homeFrag},
		{"apply: repo link kept", repoLink, nil, true, false, homeFrag},
		{"install: absent stays home", nil, nil, false, false, homeFrag},
		{"install: dangling is an error", dangling, nil, false, false, nil},
		{"explicit MISE_CONFIG_DIR kept", nil, func(home string) map[string]string {
			return map[string]string{"MISE_CONFIG_DIR": filepath.Join(home, "custom")}
		}, true, false, func(home, _ string) string { return frag(filepath.Join(home, "custom")) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home, repo := t.TempDir(), t.TempDir()
			if err := os.MkdirAll(filepath.Join(repo, "mise"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(home, ".config"), 0o755); err != nil {
				t.Fatal(err)
			}
			if tt.prepare != nil {
				tt.prepare(t, home, repo)
			}
			env := map[string]string{}
			if tt.env != nil {
				env = tt.env(home)
			}
			b := &toolchainBackend{getenv: func(k string) string { return env[k] }, repoRoot: repo, miseLinkPending: tt.pending}
			if tt.noRepo {
				b.repoRoot = ""
			}
			got, _, err := b.miseFragment(home)
			if tt.want == nil {
				if err == nil || !strings.Contains(err.Error(), "dangling symlink") {
					t.Errorf("miseFragment() = %q, %v; want a dangling-symlink error", got, err)
				}
				return
			}
			if err != nil || got != tt.want(home, repo) {
				t.Errorf("miseFragment() = %q, %v; want %q", got, err, tt.want(home, repo))
			}
		})
	}
}

// TestToolchain_StandaloneMiseInstall_WritesGlobalFragment: `dotf install` of
// a tool = "mise" package with no ~/.config/mise writes the fragment under
// ~/.config/mise (creating conf.d), never into the repo; `dotf apply`'s
// ExpectMiseLink redirects the same install into the repo.
func TestToolchain_StandaloneMiseInstall_WritesGlobalFragment(t *testing.T) {
	t.Parallel()

	for _, apply := range []bool{false, true} {
		home, repo := t.TempDir(), t.TempDir()
		if err := os.MkdirAll(filepath.Join(repo, "mise"), 0o755); err != nil {
			t.Fatal(err)
		}
		fake := exectest.NewFake()
		fake.AddPath("mise", "/usr/bin/mise")
		tb := newToolchainBackend(fake, repo).(*toolchainBackend)
		tb.home = func() (string, error) { return home, nil }
		tb.getenv = func(string) string { return "" }
		tb.receipts = tempReceipts(t)
		if apply {
			NewEngine(map[manifest.Backend]Backend{manifest.BackendToolchain: tb}).ExpectMiseLink()
		}
		if err := tb.Install(misePkg("0.10.0"), platform.Info{}); err != nil {
			t.Fatalf("Install(apply=%v) error = %v", apply, err)
		}
		wantDir := filepath.Join(home, ".config", "mise", "conf.d")
		if apply {
			wantDir = filepath.Join(repo, "mise", "conf.d")
		}
		c, _ := firstNonReshim(fake.CallsSnapshot())
		if want := filepath.Join(wantDir, miseFragmentName); !slices.Contains(c.Args, want) {
			t.Errorf("apply=%v: mise call %v, want fragment %s", apply, c.Args, want)
		}
		if fi, err := os.Stat(wantDir); err != nil || !fi.IsDir() {
			t.Errorf("apply=%v: %s not created (%v)", apply, wantDir, err)
		}
	}
}

// TestToolchain_RelativeRepoRootResolved: a relative repo root is made
// absolute, so it never resolves against $HOME.
func TestToolchain_RelativeRepoRootResolved(t *testing.T) {
	t.Parallel()
	tb := newToolchainBackend(exectest.NewFake(), "rel/repo").(*toolchainBackend)
	if !filepath.IsAbs(tb.repoRoot) || !strings.HasSuffix(tb.repoRoot, filepath.Join("rel", "repo")) {
		t.Errorf("repoRoot = %q, want an absolute path ending in rel/repo", tb.repoRoot)
	}
	tb.repoRoot = "rel/repo" // a relative root that slipped through is ignored
	if _, ok := tb.repoRuntimePin(t.TempDir(), "go"); ok {
		t.Error("repoRuntimePin() ok with a relative repo root, want ignored")
	}
}

// TestToolchain_RemoveForgetsReceipt: removing a versioned package deletes its
// receipt, so a later foreign copy is no longer read as current.
func TestToolchain_RemoveForgetsReceipt(t *testing.T) {
	t.Parallel()
	fake := exectest.NewFake()
	fake.AddPath("uv", "/usr/bin/uv")
	fake.AddPath("black", "/usr/bin/black") // e.g. a later distro copy
	b := newTestToolchainBackend(t, fake)
	b.receipts = tempReceipts(t)
	pkg := uvPkg("26.10.1")

	if err := b.Install(pkg, platform.Info{}); err != nil {
		t.Fatal(err)
	}
	if ps, _ := b.state(pkg, platform.Info{}); ps.State != StateCurrent {
		t.Fatalf("after install state = %q, want current", ps.State)
	}
	if err := b.Remove(pkg, platform.Info{}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := b.receipts.read(pkg.Name); ok {
		t.Error("receipt still present after remove")
	}
	if ps, _ := b.state(pkg, platform.Info{}); ps.State == StateCurrent {
		t.Errorf("after remove state = %q, want not current", ps.State)
	}
	if err := b.Remove(pkg, platform.Info{}); err != nil { // missing receipt is fine
		t.Errorf("second Remove() error = %v", err)
	}
}

// TestToolchain_State_MovingSelectors: a receipt matching a moving selector
// ("latest", a mise prefix like "20") is never "current" — the state stays
// presence-only so --update always dispatches; an exact pin is current.
func TestToolchain_State_MovingSelectors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		pkg  manifest.Package
		want InstallState
	}{
		{misePkg("latest"), StateInstalled},
		{misePkg("20"), StateInstalled},
		{fabricPkg("latest"), StateInstalled},
		{misePkg("0.10.0"), StateCurrent},
		{fabricPkg("v1.4.585"), StateCurrent},
	}
	for _, tt := range tests {
		fake := exectest.NewFake()
		for _, exe := range []string{"go", "mise", tt.pkg.Name} {
			fake.AddPath(exe, "/usr/bin/"+exe)
		}
		b := newTestToolchainBackend(t, fake)
		b.receipts = tempReceipts(t)
		if err := b.Install(tt.pkg, platform.Info{}); err != nil {
			t.Fatalf("Install(%s@%s) error = %v", tt.pkg.Name, tt.pkg.Tag, err)
		}
		ps, err := b.state(tt.pkg, platform.Info{})
		if err != nil || ps.State != tt.want {
			t.Errorf("state(%s tag %q) = %+v, %v; want %q", tt.pkg.Name, tt.pkg.Tag, ps, err, tt.want)
		}
	}
}
