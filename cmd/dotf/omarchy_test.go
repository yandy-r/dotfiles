package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/omarchy"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// omarchyTestEnv points HOME and the XDG dirs at a temp dir, fakes an Omarchy
// host (or not), and clears the Hyprland session so nothing live reloads.
func omarchyTestEnv(t *testing.T, isOmarchy bool) omarchy.Paths {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("SUDO_USER", "") // runOmarchy refuses root-with-SUDO_USER
	detect, getenv := omarchyDetect, omarchyGetenv
	t.Cleanup(func() { omarchyDetect, omarchyGetenv = detect, getenv })
	omarchyDetect = func(exec.Runner) bool { return isOmarchy }
	omarchyGetenv = func(string) string { return "" }
	return omarchy.NewPaths(home, filepath.Join(home, ".config"), filepath.Join(home, ".local", "share"))
}

// omarchyRun runs `dotf omarchy screenshot <args>`.
func omarchyRun(t *testing.T, r exec.Runner, args ...string) (int, string, string) {
	t.Helper()
	return omarchyRunRaw(t, r, append([]string{omarchyGroupScreenshot}, args...)...)
}

// omarchyRunRaw runs `dotf omarchy <args>` with no group prepended.
func omarchyRunRaw(t *testing.T, r exec.Runner, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := runOmarchy(args, &out, &errb, strings.NewReader(""), r)
	return code, out.String(), errb.String()
}

// fakeInstalled registers pacman -Q results: every package in have is
// installed, every other package of the satty tool is not.
func fakeInstalled(f *exectest.Fake, have ...string) {
	t, _ := omarchy.LookupTool("satty")
	for _, pkg := range t.Packages {
		var err error
		if !contains(have, pkg) {
			err = errors.New("error: package '" + pkg + "' was not found")
		}
		f.AddCommand("pacman", []string{"-Q", pkg}, []byte(pkg+" 1.0\n"), err)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func allSattyPkgs() []string {
	t, _ := omarchy.LookupTool("satty")
	return t.Packages
}

func TestOmarchy_Usage(t *testing.T) {
	omarchyTestEnv(t, true)
	for _, args := range [][]string{
		{},
		{"bogus"},
		{"use"},
		{"use", "spectacle"},
		{"use", "omarchy"},
		{"use", "satty", "extra"},
		{"use", "satty", "--uninstall"},
		{"use", "satty", "--reset"},
		{"restore", "video"},
		{"restore", "screenshot"},
		{"restore", "--path", "/x"},
		{"path", "/a", "/b"},
		{"path", "--reset", "/a"},
		{"path", "--reset", "--video-path", "/v"},
		{"path", "--yes", "/a"},
		{"path", "--dry-run"},
		{"path", ""},
		{"path", "  "},
		{"path", "--video-path", ""},
		{"use", "satty", "--path", ""},
		{"use", "satty", "--video-path", " "},
		{"status", "extra"},
		{"status", "--dry-run"},
		{"status", "--bogus-flag"},
	} {
		if code, _, _ := omarchyRun(t, exectest.NewFake(), args...); code != 2 {
			t.Errorf("omarchy %v exit = %d, want 2", args, code)
		}
	}
}

// TestOmarchy_Groups covers the group level: a missing or unknown group, a
// group with no verb, the pre-group spelling's pointer to its new home, and
// the ss alias dispatching like screenshot.
func TestOmarchy_Groups(t *testing.T) {
	omarchyTestEnv(t, true)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "requires a group; available: screenshot (ss)"},
		{[]string{"bogus"}, `unknown omarchy group "bogus"`},
		{[]string{"screenshot"}, "omarchy screenshot requires a verb; available: use, restore, path, status"},
		{[]string{"ss", "bogus"}, `unknown omarchy screenshot verb "bogus"`},
		// The deprecated spelling with a usage error: warning, then the error.
		{[]string{"use", "spectacle"}, `unknown tool "spectacle"`},
	} {
		code, _, errs := omarchyRunRaw(t, exectest.NewFake(), tc.args...)
		if code != 2 || !strings.Contains(errs, tc.want) {
			t.Errorf("omarchy %v = %d %q, want 2 + %q", tc.args, code, errs, tc.want)
		}
	}
	p := omarchyTestEnv(t, true)
	code, out, errs := omarchyRunRaw(t, exectest.NewFake(), "ss", "status", "--json")
	var doc map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &doc) != nil {
		t.Fatalf("ss status --json = %d %q %q", code, out, errs)
	}
	if doc["group"] != omarchyGroupScreenshot || doc["verb"] != "status" || doc["state"] != p.State {
		t.Errorf("ss status --json = %v, want group=screenshot verb=status", doc)
	}
}

// TestOmarchy_LegacySpelling asserts the deprecated pre-group spelling still
// runs as the screenshot group, warning with the new command on stderr.
func TestOmarchy_LegacySpelling(t *testing.T) {
	for _, tc := range []struct {
		args []string
		warn string
	}{
		{[]string{"use", "satty", "--dry-run", "--path", "/x"}, "use: dotf omarchy screenshot use satty --dry-run --path /x\n"},
		{[]string{"status"}, "use: dotf omarchy screenshot status\n"},
		{[]string{"restore", "all", "--dry-run"}, "use: dotf omarchy screenshot restore --dry-run\n"},
		{[]string{"restore", "--dry-run", "screenshot"}, "use: dotf omarchy screenshot restore --dry-run\n"},
		{[]string{"path", "/tmp/a b", "--dry-run"}, "use: dotf omarchy screenshot path '/tmp/a b' --dry-run\n"},
	} {
		omarchyTestEnv(t, true)
		f := exectest.NewFake()
		fakeInstalled(f)
		code, out, errs := omarchyRunRaw(t, f, tc.args...)
		if code != 0 || !strings.Contains(errs, "deprecated; "+tc.warn) {
			t.Errorf("omarchy %v = %d %q, want 0 + warning %q", tc.args, code, errs, tc.warn)
		}
		if tc.args[0] != "status" && !strings.HasPrefix(out, "dry-run=true\n") {
			t.Errorf("omarchy %v stdout = %q, want a dry-run plan", tc.args, out)
		}
	}
}

func TestOmarchy_NonOmarchyHost(t *testing.T) {
	omarchyTestEnv(t, false)
	for _, args := range [][]string{{"status"}, {"use", "satty", "--dry-run"}, {"path"}} {
		code, _, errs := omarchyRun(t, exectest.NewFake(), args...)
		if code != 1 || !strings.Contains(errs, "not an Omarchy host") {
			t.Errorf("%v = %d %q, want 1 + not an Omarchy host", args, code, errs)
		}
	}
	code, out, _ := omarchyRun(t, exectest.NewFake(), "status", "--json")
	var doc map[string]any
	if code != 1 || json.Unmarshal([]byte(out), &doc) != nil || doc["error"] == nil {
		t.Errorf("status --json on non-Omarchy = %d %q, want an error envelope", code, out)
	}
}

func TestOmarchy_DryRunWritesNothing(t *testing.T) {
	p := omarchyTestEnv(t, true)
	f := exectest.NewFake()
	fakeInstalled(f, "grim", "jq")
	code, out, errs := omarchyRun(t, f, "use", "satty", "--dry-run", "--path", "~/Shots")
	if code != 0 {
		t.Fatalf("dry-run = %d\n%s\n%s", code, out, errs)
	}
	for _, want := range []string{
		"dry-run=true\n",
		"omarchy.screenshot.tool=satty\n",
		"omarchy.screenshot.dir=" + filepath.Join(p.Home, "Shots") + "\n",
		"omarchy.install=satty,slurp,wl-clipboard\n",
		"omarchy.changed=" + p.HyprFile + "\n",
		"omarchy.changed=" + p.MenuFile + "\n",
		"omarchy.reload=skipped\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run output lacks %q:\n%s", want, out)
		}
	}
	if !strings.HasPrefix(out, "dry-run=true\n") {
		t.Errorf("dry-run=true not first:\n%s", out)
	}
	entries, _ := os.ReadDir(p.Home)
	if len(entries) != 0 {
		t.Errorf("dry-run wrote into HOME: %v", entries)
	}
	for _, c := range f.CallsSnapshot() {
		if c.Name != "pacman" || c.Args[0] != "-Q" {
			t.Errorf("dry-run ran %s %v", c.Name, c.Args)
		}
	}
}

func TestOmarchy_InstallGating(t *testing.T) {
	omarchyTestEnv(t, true)
	f := exectest.NewFake()
	fakeInstalled(f, "grim", "slurp", "jq")

	code, out, errs := omarchyRun(t, f, "use", "satty")
	if code != 1 || !strings.Contains(errs, "refusing to install satty wl-clipboard without --yes") || out != "" {
		t.Fatalf("non-TTY without --yes = %d %q %q", code, out, errs)
	}
	for _, c := range f.CallsSnapshot() {
		if c.Name == "sudo" {
			t.Fatalf("ran sudo without consent: %v", c.Args)
		}
	}

	code, _, errs = omarchyRun(t, f, "use", "satty", "--yes", "--no-reload")
	if code != 0 {
		t.Fatalf("--yes = %d %s", code, errs)
	}
	var sudo []string
	for _, c := range f.CallsSnapshot() {
		if c.Name == "sudo" {
			sudo = c.Args
		}
	}
	want := []string{"pacman", "-S", "--needed", "--noconfirm", "satty", "wl-clipboard"}
	if !reflect.DeepEqual(sudo, want) {
		t.Errorf("install = sudo %v, want %v", sudo, want)
	}
}

func TestOmarchy_InstallFailureWritesNothing(t *testing.T) {
	p := omarchyTestEnv(t, true)
	f := exectest.NewFake()
	fakeInstalled(f)
	f.RunErrors[exectest.CommandKey("sudo", append([]string{"pacman", "-S", "--needed", "--noconfirm"}, allSattyPkgs()...)...)] = errors.New("exit status 1")
	if code, _, errs := omarchyRun(t, f, "use", "satty", "--yes"); code != 1 || !strings.Contains(errs, "install") {
		t.Fatalf("failed install = %d %s", code, errs)
	}
	if _, err := os.Stat(p.State); !os.IsNotExist(err) {
		t.Errorf("state written after a failed install: %v", err)
	}
}

func TestOmarchy_UseRestoreRoundTrip(t *testing.T) {
	p := omarchyTestEnv(t, true)
	menu := "{\n  // my comment\n  \"about\": {\"label\": \"x\"},\n}\n"
	if err := os.MkdirAll(filepath.Dir(p.MenuFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.MenuFile, []byte(menu), 0o644); err != nil {
		t.Fatal(err)
	}
	f := exectest.NewFake()
	fakeInstalled(f, allSattyPkgs()...)

	code, out, errs := omarchyRun(t, f, "use", "satty", "--path", "~/Drop box/Shots", "--no-reload")
	if code != 0 {
		t.Fatalf("use = %d\n%s\n%s", code, out, errs)
	}
	shots := filepath.Join(p.Home, "Drop box", "Shots")
	script := p.ScriptPath(omarchy.Tools[0])
	for _, want := range []string{"omarchy.changed=" + p.State, "omarchy.changed=" + p.HyprFile,
		"omarchy.changed=" + script, "omarchy.changed=" + p.MenuFile, "omarchy.mkdir=" + shots, "omarchy.reload=skipped"} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("use output lacks %q:\n%s", want, out)
		}
	}
	if fi, err := os.Stat(shots); err != nil || !fi.IsDir() {
		t.Errorf("screenshot dir not created: %v", err)
	}
	lua, _ := os.ReadFile(p.HyprFile)
	if !strings.Contains(string(lua), `o.rebind("PRINT"`) || !strings.Contains(string(lua), shots) {
		t.Errorf("generated lua:\n%s", lua)
	}
	gotMenu, _ := os.ReadFile(p.MenuFile)
	if !strings.Contains(string(gotMenu), omarchy.MenuBlockStart) || !strings.Contains(string(gotMenu), "// my comment") {
		t.Errorf("menu:\n%s", gotMenu)
	}
	for _, c := range f.CallsSnapshot() {
		if c.Name == "sudo" {
			t.Errorf("installed packages that were present: %v", c.Args)
		}
	}

	// Re-run is a no-op.
	code, out, errs = omarchyRun(t, f, "use", "satty", "--no-reload")
	if code != 0 || strings.Contains(out, "omarchy.changed=") || !strings.Contains(errs, "already up to date") {
		t.Errorf("re-run = %d\n%s\n%s", code, out, errs)
	}
	if !strings.Contains(out, "omarchy.screenshot.dir="+shots+"\n") {
		t.Errorf("use without --path did not keep the stored dir:\n%s", out)
	}

	// Restore with --uninstall removes satty only.
	code, out, errs = omarchyRun(t, f, "restore", "--uninstall", "--yes", "--no-reload")
	if code != 0 {
		t.Fatalf("restore = %d\n%s\n%s", code, out, errs)
	}
	if !strings.Contains(out, "omarchy.screenshot.tool=omarchy\n") || !strings.Contains(out, "omarchy.removed="+script+"\n") ||
		!strings.Contains(out, "omarchy.uninstall=satty\n") {
		t.Errorf("restore output:\n%s", out)
	}
	if gotMenu, _ := os.ReadFile(p.MenuFile); string(gotMenu) != menu {
		t.Errorf("menu not restored byte-for-byte:\n%q", gotMenu)
	}
	lua, _ = os.ReadFile(p.HyprFile)
	if strings.Contains(string(lua), "o.rebind") || !strings.Contains(string(lua), `hl.env("OMARCHY_SCREENSHOT_DIR", "`+shots+`")`) {
		t.Errorf("restored lua:\n%s", lua)
	}
	last := f.CallsSnapshot()[len(f.CallsSnapshot())-1]
	if last.Name != "sudo" || !reflect.DeepEqual(last.Args, []string{"pacman", "-Rns", "--noconfirm", "satty"}) {
		t.Errorf("uninstall call = %s %v", last.Name, last.Args)
	}
}

func TestOmarchy_PathChangesDirsNotTool(t *testing.T) {
	p := omarchyTestEnv(t, true)
	f := exectest.NewFake()
	fakeInstalled(f, allSattyPkgs()...)
	if code, _, errs := omarchyRun(t, f, "use", "satty", "--no-reload"); code != 0 {
		t.Fatalf("use: %s", errs)
	}
	code, out, errs := omarchyRun(t, f, "path", "~/Dropbox/Screenshots", "--video-path", "~/Dropbox/Recordings", "--no-reload")
	if code != 0 {
		t.Fatalf("path = %d %s", code, errs)
	}
	st, _, _ := omarchy.LoadState(p.State, p.Home)
	want := omarchy.State{ScreenshotTool: "satty", ScreenshotDir: filepath.Join(p.Home, "Dropbox", "Screenshots"),
		RecordingDir: filepath.Join(p.Home, "Dropbox", "Recordings")}
	if st != want {
		t.Errorf("state = %+v, want %+v", st, want)
	}
	if strings.Contains(out, "omarchy.changed="+p.MenuFile) {
		t.Errorf("path rewrote the menu:\n%s", out)
	}

	// Printing.
	code, out, _ = omarchyRun(t, f, "path")
	if code != 0 || !strings.Contains(out, "omarchy.recording.dir="+want.RecordingDir+"\n") {
		t.Errorf("path print = %d\n%s", code, out)
	}

	// Reset.
	if code, _, errs := omarchyRun(t, f, "path", "--reset", "--no-reload"); code != 0 {
		t.Fatalf("reset: %s", errs)
	}
	st, _, _ = omarchy.LoadState(p.State, p.Home)
	def := omarchy.DefaultState(p.Home)
	if st.ScreenshotTool != "satty" || st.ScreenshotDir != def.ScreenshotDir || st.RecordingDir != def.RecordingDir {
		t.Errorf("after reset: %+v", st)
	}
}

func TestOmarchy_StatusDrift(t *testing.T) {
	p := omarchyTestEnv(t, true)
	f := exectest.NewFake()
	code, out, _ := omarchyRun(t, f, "status")
	if code != 0 || !strings.Contains(out, "configured=false") || !strings.Contains(out, "omarchy.drift.count=0\n") {
		t.Fatalf("unconfigured status = %d\n%s", code, out)
	}

	fakeInstalled(f, allSattyPkgs()...)
	if code, _, errs := omarchyRun(t, f, "use", "satty", "--no-reload"); code != 0 {
		t.Fatalf("use: %s", errs)
	}
	if err := os.Remove(p.ScriptPath(omarchy.Tools[0])); err != nil {
		t.Fatal(err)
	}
	code, out, _ = omarchyRun(t, f, "status", "--json")
	var doc omarchyStatusJSON
	if code != 0 || json.Unmarshal([]byte(out), &doc) != nil {
		t.Fatalf("status --json = %d %q", code, out)
	}
	items := map[string]bool{}
	for _, d := range doc.Drift {
		items[d.Item] = true
	}
	if !doc.Configured || doc.Tool != "satty" || !items["script"] || !items["hook"] || len(doc.Drift) != 2 {
		t.Errorf("status doc = %+v", doc)
	}

	rows := checkOmarchy(platform.Info{Omarchy: true}, p, func(string) bool { return true })
	if len(rows) != 1 || rows[0].Status != checkWarn || len(rows[0].Items) != 2 {
		t.Errorf("doctor rows = %+v", rows)
	}
}

func TestCheckOmarchy(t *testing.T) {
	p := omarchyTestEnv(t, true)
	if rows := checkOmarchy(platform.Info{OS: platform.OSArch}, p, nil); rows != nil {
		t.Errorf("non-Omarchy host emitted %+v", rows)
	}
	rows := checkOmarchy(platform.Info{Omarchy: true}, p, nil)
	if len(rows) != 1 || rows[0].Status != checkOK || rows[0].Category != "omarchy" || rows[0].Name != "capture" {
		t.Errorf("unconfigured = %+v", rows)
	}

	st := omarchy.DefaultState(p.Home)
	st.ScreenshotTool = "satty"
	plan, _ := omarchy.Render(st, p)
	if _, err := plan.Apply(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Bindings, []byte(`require("default.hypr.require_optional").module("`+omarchy.HyprModule+`")`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rows = checkOmarchy(platform.Info{Omarchy: true}, p, func(string) bool { return true })
	if len(rows) != 1 || rows[0].Status != checkOK {
		t.Errorf("converged = %+v", rows)
	}
	rows = checkOmarchy(platform.Info{Omarchy: true}, p, func(pkg string) bool { return pkg != "satty" })
	if len(rows) != 1 || rows[0].Status != checkWarn || rows[0].Remedy != "run `dotf omarchy screenshot use satty`" {
		t.Errorf("missing package = %+v", rows)
	}

	if err := os.WriteFile(p.State, []byte("SCREENSHOT_TOOL='bogus'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rows = checkOmarchy(platform.Info{Omarchy: true}, p, nil)
	if len(rows) != 1 || rows[0].Status != checkWarn {
		t.Errorf("bad state = %+v", rows)
	}
}

func TestOmarchy_ReloadSteps(t *testing.T) {
	p := omarchyTestEnv(t, true)
	omarchyGetenv = func(k string) string {
		if k == "HYPRLAND_INSTANCE_SIGNATURE" {
			return "sig"
		}
		return ""
	}
	f := exectest.NewFake()
	fakeInstalled(f, allSattyPkgs()...)
	for _, n := range []string{"hyprctl", "dbus-update-activation-environment", "env", "omarchy-menu", "omarchy-restart-shell"} {
		f.AddPath(n, "/usr/bin/"+n)
	}
	f.AddCommand("hyprctl", []string{"reload"}, []byte("ok"), nil)
	f.AddCommand("omarchy-menu", []string{"refresh"}, nil, nil)
	f.AddCommand("omarchy-restart-shell", nil, nil, nil)
	shots := filepath.Join(p.Home, "S")
	envArgs := []string{
		"OMARCHY_SCREENSHOT_DIR=" + shots, "OMASNAP_SCREENSHOT_DIR=" + shots,
		"OMARCHY_SCREENRECORD_DIR=" + omarchy.DefaultRecordingDir(p.Home),
		"dbus-update-activation-environment", "--systemd",
		"OMARCHY_SCREENSHOT_DIR", "OMASNAP_SCREENSHOT_DIR", "OMARCHY_SCREENRECORD_DIR",
	}
	f.AddCommand("env", envArgs, nil, nil)

	code, out, errs := omarchyRun(t, f, "use", "satty", "--path", shots)
	if code != 0 || !strings.Contains(out, "omarchy.reload=ok\n") {
		t.Fatalf("use = %d\n%s\n%s", code, out, errs)
	}
	var ran []string
	for _, c := range f.CallsSnapshot() {
		if c.Name != "pacman" {
			ran = append(ran, c.Name)
		}
	}
	want := []string{"hyprctl", "env", "omarchy-menu", "omarchy-restart-shell"}
	if !reflect.DeepEqual(ran, want) {
		t.Errorf("reload steps = %v, want %v", ran, want)
	}

	// A failing step warns and reports failed, but the command succeeds.
	f.AddCommand("hyprctl", []string{"reload"}, nil, errors.New("boom"))
	code, out, errs = omarchyRun(t, f, "path", filepath.Join(p.Home, "T"))
	if code != 0 || !strings.Contains(out, "omarchy.reload=failed\n") || !strings.Contains(errs, "warning: hyprctl reload") {
		t.Errorf("failed reload = %d\n%s\n%s", code, out, errs)
	}
}

func TestSetOmarchyFlags_Parses(t *testing.T) {
	fs := flag.NewFlagSet("omarchy", flag.ContinueOnError)
	o := setOmarchyFlags(fs)
	if err := fs.Parse([]string{"--path", "/a", "--video-path", "/v", "--dry-run", "--yes", "--no-reload",
		"--uninstall", "--reset", "--json"}); err != nil {
		t.Fatal(err)
	}
	if o.path != "/a" || o.videoPath != "/v" || !o.dryRun || !o.yes || !o.noReload || !o.uninstall || !o.reset || !o.jsonOut {
		t.Errorf("parsed %+v", o)
	}
}

// Package changes are reported as work done, not "already up to date", and a
// --json run keeps stdout a single JSON document.
func TestOmarchy_PackageOnlyRun(t *testing.T) {
	omarchyTestEnv(t, true)
	f := exectest.NewFake()
	fakeInstalled(f) // nothing installed, and it stays that way in the fake
	if code, _, errs := omarchyRun(t, f, "use", "satty", "--yes", "--no-reload"); code != 0 {
		t.Fatalf("first use = %d %s", code, errs)
	}
	code, out, errs := omarchyRun(t, f, "use", "satty", "--yes", "--no-reload", "--json")
	var doc omarchyResult
	if code != 0 || json.Unmarshal([]byte(out), &doc) != nil {
		t.Fatalf("second use --json = %d %q %s", code, out, errs)
	}
	if len(doc.Install) == 0 || len(doc.Changed) != 0 || strings.Contains(errs, "already up to date") {
		t.Errorf("package-only run: install=%v changed=%v stderr=%q", doc.Install, doc.Changed, errs)
	}
}

// The drift hint never suggests `use omarchy`, which is not a tool.
func TestOmarchy_StatusHintAfterRestore(t *testing.T) {
	p := omarchyTestEnv(t, true)
	f := exectest.NewFake()
	fakeInstalled(f)
	if code, _, errs := omarchyRun(t, f, "path", filepath.Join(p.Home, "S"), "--no-reload"); code != 0 {
		t.Fatalf("path = %d %s", code, errs)
	}
	code, out, errs := omarchyRun(t, f, "status")
	if code != 0 || !strings.Contains(out, "omarchy.drift=") {
		t.Fatalf("status = %d\n%s\n%s (want drift)", code, out, errs)
	}
	if strings.Contains(errs, "use omarchy") || !strings.Contains(errs, "dotf omarchy screenshot restore") {
		t.Errorf("drift hint = %q", errs)
	}
}

// A run after a --no-reload one applies the configured state live even though
// every file is already current, restarting the shell when the session's
// directories are stale.
func TestOmarchy_ReloadAfterNoReload(t *testing.T) {
	p := omarchyTestEnv(t, true)
	f := exectest.NewFake()
	fakeInstalled(f, allSattyPkgs()...)
	shots := filepath.Join(p.Home, "S")
	if code, _, errs := omarchyRun(t, f, "path", shots, "--no-reload"); code != 0 {
		t.Fatalf("path --no-reload = %d %s", code, errs)
	}
	omarchyGetenv = func(k string) string {
		if k == "HYPRLAND_INSTANCE_SIGNATURE" {
			return "sig"
		}
		return ""
	}
	for _, n := range []string{"hyprctl", "omarchy-restart-shell", "systemctl"} {
		f.AddPath(n, "/usr/bin/"+n)
	}
	f.AddCommand("hyprctl", []string{"reload"}, nil, nil)
	f.AddCommand("omarchy-restart-shell", nil, nil, nil)
	f.AddCommand("systemctl", []string{"--user", "show-environment"},
		[]byte("OMARCHY_SCREENSHOT_DIR=/old\nOMARCHY_SCREENRECORD_DIR=/old\n"), nil)

	before := len(f.CallsSnapshot())
	code, out, errs := omarchyRun(t, f, "path", shots)
	if code != 0 || !strings.Contains(out, "omarchy.reload=ok\n") {
		t.Fatalf("path = %d\n%s\n%s", code, out, errs)
	}
	var ran []string
	for _, c := range f.CallsSnapshot()[before:] {
		if c.Name != "pacman" {
			ran = append(ran, c.Name)
		}
	}
	if want := []string{"systemctl", "hyprctl", "omarchy-restart-shell"}; !reflect.DeepEqual(ran, want) {
		t.Errorf("steps = %v, want %v", ran, want)
	}

	// Once the session matches, no shell restart.
	rec := omarchy.DefaultRecordingDir(p.Home)
	f.AddCommand("systemctl", []string{"--user", "show-environment"}, []byte(
		"OMARCHY_SCREENSHOT_DIR="+shots+"\nOMASNAP_SCREENSHOT_DIR="+shots+"\nOMARCHY_SCREENRECORD_DIR="+rec+"\n"), nil)
	before = len(f.CallsSnapshot())
	if code, _, errs := omarchyRun(t, f, "path", shots); code != 0 {
		t.Fatalf("path = %d %s", code, errs)
	}
	for _, c := range f.CallsSnapshot()[before:] {
		if c.Name == "omarchy-restart-shell" {
			t.Error("restarted the shell with a current session environment")
		}
	}
}

func TestSystemdUnquote(t *testing.T) {
	for in, want := range map[string]string{
		"/a":            "/a",
		`$'/a b'`:       "/a b",
		`$'/it\'s \\x'`: `/it's \x`,
		"$'":            "$'",
	} {
		if got := systemdUnquote(in); got != want {
			t.Errorf("systemdUnquote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOmarchy_RestoreRecoversFromBadState(t *testing.T) {
	p := omarchyTestEnv(t, true)
	if err := os.MkdirAll(filepath.Dir(p.State), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.State, []byte("SCREENSHOT_TOOL='nope'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := omarchyRun(t, exectest.NewFake(), "restore", "--no-reload")
	if code != 0 || !strings.Contains(stderr, "using defaults") {
		t.Fatalf("restore: code=%d stderr=%s", code, stderr)
	}
	st, _, err := omarchy.LoadState(p.State, p.Home)
	if err != nil || st.ScreenshotTool != omarchy.ToolOmarchy {
		t.Fatalf("state not repaired: %+v %v", st, err)
	}
	if code, _, _ := omarchyRun(t, exectest.NewFake(), "path", filepath.Join(p.Home, "x"), "--no-reload"); code != 0 {
		t.Fatalf("path after repair: %d", code)
	}
}

func TestOmarchy_UseWarnsWithoutHook(t *testing.T) {
	omarchyTestEnv(t, true)
	f := exectest.NewFake()
	fakeInstalled(f, "satty", "grim", "slurp", "wl-clipboard", "jq")
	code, stdout, stderr := omarchyRun(t, f, "use", "satty", "--no-reload")
	if code != 0 || !strings.Contains(stdout, "omarchy.hook=missing") || !strings.Contains(stderr, "dotf link --hyprland") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
}

func TestOmarchy_JSONRefusalIsJSON(t *testing.T) {
	omarchyTestEnv(t, true)
	f := exectest.NewFake()
	fakeInstalled(f) // nothing installed
	code, stdout, _ := omarchyRun(t, f, "use", "satty", "--json", "--no-reload")
	var doc map[string]any
	if code != 1 || json.Unmarshal([]byte(stdout), &doc) != nil || doc["error"] == nil {
		t.Fatalf("code=%d stdout=%q", code, stdout)
	}
}
