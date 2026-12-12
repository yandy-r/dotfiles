package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dotfiles "github.com/yandy-r/dotfiles"
	"github.com/yandy-r/dotfiles/internal/backend"
	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// systemMiseConf points system_mise detection at a temp conf.d declaring tools.
func systemMiseConf(t *testing.T, tools ...string) string {
	t.Helper()
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString("[tools]\n")
	for _, tool := range tools {
		b.WriteString(`"` + tool + `" = { version = "latest" }` + "\n")
	}
	path := filepath.Join(dir, "omarchy-tools.toml")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(backend.SystemMiseConfDirEnv, dir)
	return path
}

// A package the system mise config provides is skipped for install and
// update without dispatching its installer and without an error (apply's
// failure collector must not count it), while remove still runs so a leftover
// dotf copy can be cleaned up.
func TestPerformPackage_SystemMiseProvided(t *testing.T) {
	src := systemMiseConf(t, "oh-my-pi")
	pkg := manifest.Package{
		Name: "omp", Backend: manifest.BackendCustomScript, Script: "bin/install-omp.sh",
		Provides: []string{"omp"}, Actions: []string{"update", "remove"}, SystemMise: "oh-my-pi",
	}

	for _, action := range []backend.Action{backend.ActionInstall, backend.ActionUpdate} {
		fake := exectest.NewFake()
		engine := testDriftEngine(t, fake)
		res := performPackage(engine, action, pkg, archInfo(), true)
		if res.status != "system-provided" || res.err != nil {
			t.Fatalf("%v: status=%q err=%v, want system-provided and no error", action, res.status, res.err)
		}
		if !strings.Contains(res.reason, src) || !strings.Contains(res.reason, `"oh-my-pi"`) {
			t.Errorf("%v: reason %q must name the config and tool", action, res.reason)
		}
		if calls := fake.CallsSnapshot(); len(calls) != 0 {
			t.Errorf("%v: installer dispatched: %+v", action, calls)
		}
	}

	// Remove is not gated: absent → already-absent (it reaches the probe).
	// The leftover probe scans PATH directories under HOME, so pin both to an
	// empty temp tree: a host with omp installed must not leak in (YAN-3049).
	home := t.TempDir()
	t.Setenv("HOME", home)
	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", localBin)
	fake := exectest.NewFake()
	res := performPackage(testDriftEngine(t, fake), backend.ActionRemove, pkg, archInfo(), false)
	if res.status != "already-absent" {
		t.Errorf("remove status = %q, want already-absent", res.status)
	}

	// A dotf leftover on that PATH is removed.
	if err := os.WriteFile(filepath.Join(localBin, "omp"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fake = exectest.NewFake()
	res = performPackage(testDriftEngine(t, fake), backend.ActionRemove, pkg, archInfo(), false)
	if res.status != "removed" || res.err != nil {
		t.Errorf("remove with leftover: status=%q err=%v, want removed", res.status, res.err)
	}

	// Without the tool in the system config the package installs as before.
	systemMiseConf(t, "claude")
	fake = exectest.NewFake()
	res = performPackage(testDriftEngine(t, fake), backend.ActionInstall, pkg, archInfo(), false)
	if res.status == "system-provided" {
		t.Errorf("status = system-provided for a tool the system config does not declare")
	}
}

// An installed system_pkg native package defers install/update exactly like a
// system mise config, naming the package in the reason.
func TestPerformPackage_SystemPkgProvided(t *testing.T) {
	pkg := manifest.Package{
		Name: "omp", Backend: manifest.BackendCustomScript, Script: "bin/install-omp.sh",
		Provides: []string{"omp"}, Actions: []string{"update", "remove"},
		SystemPkg: map[string]string{"pacman": "oh-my-pi"},
	}
	for _, action := range []backend.Action{backend.ActionInstall, backend.ActionUpdate} {
		fake := exectest.NewFake()
		fake.AddPath("pacman", "/usr/bin/pacman")
		fake.AddCommand("pacman", []string{"-Q", "oh-my-pi"}, []byte("oh-my-pi 1.0-1\n"), nil)
		res := performPackage(testDriftEngine(t, fake), action, pkg, archInfo(), true)
		if res.status != "system-provided" || res.err != nil {
			t.Fatalf("%v: status=%q err=%v, want system-provided and no error", action, res.status, res.err)
		}
		if want := `provided by the system pacman package "oh-my-pi"`; !strings.Contains(res.reason, want) {
			t.Errorf("%v: reason %q, want containing %q", action, res.reason, want)
		}
		for _, c := range fake.CallsSnapshot() {
			if c.Name != "pacman" {
				t.Errorf("%v: installer dispatched: %+v", action, c)
			}
		}
	}

	// pacman absent from PATH: the system package counts as not installed.
	fake := exectest.NewFake()
	res := performPackage(testDriftEngine(t, fake), backend.ActionInstall, pkg, archInfo(), false)
	if res.status == "system-provided" {
		t.Errorf("status = system-provided without the system package installed")
	}
}

func TestPrintInstallSummary_SystemProvided(t *testing.T) {
	var stderr bytes.Buffer
	printInstallSummary(&stderr, []installResult{
		{name: "omp", backend: manifest.BackendCustomScript, status: "system-provided", reason: "provided by the system mise config /etc/mise/conf.d/x.toml (tool \"oh-my-pi\")"},
		{name: "fabric", backend: manifest.BackendToolchain, status: "ok"},
	})
	out := stderr.String()
	if !strings.Contains(out, "total=2 succeeded=1 already-installed=0 skipped=1 not-applicable=0 failed=0") {
		t.Errorf("summary counts wrong:\n%s", out)
	}
	if !strings.Contains(out, `dotf: omp: skipped (system-provided): provided by the system mise config /etc/mise/conf.d/x.toml (tool "oh-my-pi")`) {
		t.Errorf("missing system-provided note:\n%s", out)
	}
	if code := installExitCode([]installResult{{name: "omp", status: "system-provided"}}); code != 0 {
		t.Errorf("installExitCode = %d, want 0", code)
	}
}

func TestCheckSystemMise(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("MISE_CONFIG_DIR", "")
	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", localBin)
	m := &manifest.Manifest{Packages: []manifest.Package{
		{Name: "claude", Backend: manifest.BackendCustomScript, Script: "bin/install-claude.sh", Provides: []string{"claude"}, SystemMise: "claude"},
		{Name: "agy", Backend: manifest.BackendCustomScript, Script: "bin/install-agy.sh", InstalledWhen: &manifest.Probe{Path: "~/.local/bin/agy"}, SystemMise: "antigravity-cli"},
		{Name: "rg", Backend: manifest.BackendCustomScript, Script: "bin/install-rg.sh"},
	}}
	engine := testDriftEngine(t, exectest.NewFake())

	// No system config declares anything: no row at all.
	systemMiseConf(t)
	if checks := checkSystemMise(m, engine, archInfo()); len(checks) != 0 {
		t.Fatalf("checks without a system config = %+v, want none", checks)
	}

	systemMiseConf(t, "claude", "antigravity-cli")
	checks := checkSystemMise(m, engine, archInfo())
	if len(checks) != 1 || checks[0].Status != checkOK {
		t.Fatalf("checks without leftovers = %+v, want one ok", checks)
	}

	if err := os.WriteFile(filepath.Join(localBin, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	checks = checkSystemMise(m, engine, archInfo())
	if len(checks) != 1 || checks[0].Status != checkWarn {
		t.Fatalf("checks with a leftover = %+v, want one warn", checks)
	}
	c := checks[0]
	if c.Remedy != "remove the duplicate dotf copies (the system copy stays): dotf install --remove claude" {
		t.Errorf("remedy = %q", c.Remedy)
	}
	if len(c.Items) != 1 || c.Items[0].Dest != filepath.Join(localBin, "claude") || doctorItemLine(c.Items[0]) != "claude: duplicate "+filepath.Join(localBin, "claude") {
		t.Errorf("items = %+v", c.Items)
	}

	// A provided package never counts as drift, even when its probe misses.
	missing, _, _, err := missingPackages(m, engine, archInfo())
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range missing {
		if it.Name == "claude" || it.Name == "agy" {
			t.Errorf("system-provided %s reported as drift", it.Name)
		}
	}
}

// Obsidian and LocalSend are native packages on Arch/Omarchy: the AppImage
// routes must hand those hosts to the distro sibling so `--intent desktop`
// never adds a second launcher beside Omarchy's preinstalled app.
func TestDesktopRoutes_OmarchyNativeApps(t *testing.T) {
	m, err := manifest.LoadFS(dotfiles.ManifestFS, "manifest/packages.toml")
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]manifest.Package{}
	for _, p := range m.Packages {
		byName[p.Name] = p
	}
	arch := archInfo()
	arch.Desktop = true
	omarchy := arch
	omarchy.Omarchy = true
	fedora := platform.Info{OS: platform.OSRedHat, Arch: platform.ArchX86_64, PkgMgr: platform.PkgMgrDNF, Desktop: true}

	for _, tt := range []struct {
		pkg                   string
		arch, omarchy, fedora bool
	}{
		{"obsidian", false, false, true},
		{"obsidian-arch", true, true, false},
		{"localsend", true, false, true},
		{"localsend-omarchy", false, true, false},
	} {
		p, ok := byName[tt.pkg]
		if !ok {
			t.Fatalf("package %q missing", tt.pkg)
		}
		for _, host := range []struct {
			name string
			info platform.Info
			want bool
		}{{"arch", arch, tt.arch}, {"omarchy", omarchy, tt.omarchy}, {"fedora", fedora, tt.fedora}} {
			if got := backend.HostAllows(p, host.info); got != host.want {
				t.Errorf("%s on %s: HostAllows = %v, want %v", tt.pkg, host.name, got, host.want)
			}
		}
	}
}

// Remove of a system-provided package dispatches only when dotf's own copy is
// left over; the system copy on PATH never makes it look installed.
func TestPerformPackage_SystemMiseRemoveUsesLeftovers(t *testing.T) {
	systemMiseConf(t, "grok")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("MISE_CONFIG_DIR", "")
	pkg := manifest.Package{Name: "grok-build", Backend: manifest.BackendToolchain, Tool: "mise",
		Names: map[string]string{"mise": "grok"}, Provides: []string{"grok"}, SystemMise: "grok"}

	fake := exectest.NewFake()
	fake.AddPath("mise", "/usr/bin/mise")
	fake.AddPath("grok", filepath.Join(home, ".local/share/mise/shims/grok")) // the system copy
	res := performPackage(testDriftEngine(t, fake), backend.ActionRemove, pkg, archInfo(), false)
	if res.status != "already-absent" || len(fake.CallsSnapshot()) != 0 {
		t.Fatalf("no leftover: status=%q calls=%+v, want already-absent and no dispatch", res.status, fake.CallsSnapshot())
	}

	frag := filepath.Join(home, ".config", "mise", "conf.d", "dotf-managed.toml")
	if err := os.MkdirAll(filepath.Dir(frag), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(frag, []byte("[tools]\ngrok = \"latest\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res = performPackage(testDriftEngine(t, fake), backend.ActionRemove, pkg, archInfo(), false)
	if res.status != "removed" {
		t.Fatalf("leftover fragment: status=%q err=%v, want removed", res.status, res.err)
	}
	var unuse []string
	for _, c := range fake.CallsSnapshot() {
		if c.Name == "mise" && len(c.Args) > 0 && c.Args[0] == "unuse" {
			unuse = c.Args
		}
	}
	if len(unuse) == 0 || unuse[len(unuse)-1] != "--no-prune" {
		t.Errorf("mise unuse argv = %v, want --no-prune", unuse)
	}
}

func TestDriftReport_SystemProvidedIsNotDrift(t *testing.T) {
	systemMiseConf(t, "antigravity-cli")
	t.Setenv("HOME", t.TempDir())
	m := &manifest.Manifest{Packages: []manifest.Package{{
		Name: "agy", Backend: manifest.BackendCustomScript, Script: "bin/install-agy.sh",
		InstalledWhen: &manifest.Probe{Path: "~/.local/bin/agy"}, SystemMise: "antigravity-cli",
		Class: manifest.ClassRolling, Justification: "x",
	}}}
	engine := testDriftEngine(t, exectest.NewFake())

	var out bytes.Buffer
	n, err := driftReport(&out, m, engine, archInfo(), true, false, false)
	if err != nil || n != 0 || strings.Contains(out.String(), "agy") {
		t.Fatalf("diff: drift=%d err=%v out=%q, want no drift", n, err, out.String())
	}
	out.Reset()
	if _, err := driftReport(&out, m, engine, archInfo(), false, false, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "package=agy backend=custom-script system-provided=true") {
		t.Errorf("status = %q, want a system-provided row", out.String())
	}
}

func TestPrintInstallDryRun_SystemProvided(t *testing.T) {
	systemMiseConf(t, "oh-my-pi")
	pkgs := []manifest.Package{
		{Name: "omp", Backend: manifest.BackendCustomScript, SystemMise: "oh-my-pi"},
		{Name: "fabric", Backend: manifest.BackendToolchain},
	}
	var out bytes.Buffer
	if err := printInstallDryRun(&out, testDriftEngine(t, exectest.NewFake()), backend.ActionUpdate, pkgs, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "skip.system-provided=omp\n") {
		t.Errorf("dry-run = %q, want skip.system-provided=omp", out.String())
	}
	out.Reset()
	if err := printInstallDryRun(&out, testDriftEngine(t, exectest.NewFake()), backend.ActionRemove, pkgs, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "skip.system-provided") {
		t.Errorf("remove dry-run must not skip system-provided: %q", out.String())
	}
}
