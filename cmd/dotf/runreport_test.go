package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/backend"
	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/exec/exectest"
)

// jsonDoc mirrors the documented envelope independently of runReport, so a
// renamed or dropped field fails here.
type jsonDoc struct {
	Command  string         `json:"command"`
	OK       *bool          `json:"ok"`
	DryRun   bool           `json:"dry_run"`
	Intents  []string       `json:"intents"`
	Phases   []jsonPhase    `json:"phases"`
	Failures []jsonFailure  `json:"failures"`
	Platform map[string]any `json:"platform"`
}

type jsonPhase struct {
	Name      string           `json:"name"`
	OK        bool             `json:"ok"`
	Skipped   bool             `json:"skipped"`
	BackupDir string           `json:"backup_dir"`
	Items     []map[string]any `json:"items"`
}

type jsonFailure struct {
	Step  string `json:"step"`
	Error string `json:"error"`
}

type cmdFunc func([]string, io.Writer, io.Writer, exec.Runner) int

// runJSON runs cmd with --json and decodes its stdout, which must be exactly
// one document whose ok matches the exit code.
func runJSON(t *testing.T, cmd cmdFunc, wantCode int, r exec.Runner, args ...string) jsonDoc {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := cmd(append([]string{"--json"}, args...), &stdout, &stderr, r)
	if code != wantCode {
		t.Fatalf("code = %d, want %d; stderr=%q", code, wantCode, stderr.String())
	}
	var doc jsonDoc
	dec := json.NewDecoder(&stdout)
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("stdout is not JSON: %v", err)
	}
	if rest, _ := io.ReadAll(dec.Buffered()); strings.TrimSpace(string(rest)) != "" || stdout.Len() != 0 {
		t.Errorf("trailing stdout after the document: %q%q", rest, stdout.String())
	}
	if doc.OK == nil || *doc.OK != (code == 0) {
		t.Errorf("ok = %v, want %v", doc.OK, code == 0)
	}
	if doc.Phases == nil || doc.Failures == nil {
		t.Errorf("phases and failures must be arrays, got %+v", doc)
	}
	if (len(doc.Failures) == 0) != (code == 0) {
		t.Errorf("failures = %+v with exit code %d", doc.Failures, code)
	}
	for _, p := range doc.Phases {
		if p.Items == nil {
			t.Errorf("phase %q: items must be an array", p.Name)
		}
	}
	return doc
}

func (d jsonDoc) phase(t *testing.T, name string) jsonPhase {
	t.Helper()
	for _, p := range d.Phases {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("no phase %q in %v", name, d.phaseNames())
	return jsonPhase{}
}

func (d jsonDoc) phaseNames() []string {
	var names []string
	for _, p := range d.Phases {
		names = append(names, p.Name)
	}
	return names
}

func (p jsonPhase) item(t *testing.T, name string) map[string]any {
	t.Helper()
	for _, it := range p.Items {
		if it["name"] == name {
			return it
		}
	}
	t.Fatalf("phase %q has no item %q: %v", p.Name, name, p.Items)
	return nil
}

func wantFields(t *testing.T, item map[string]any, want map[string]string) {
	t.Helper()
	for k, v := range want {
		if got := fmt.Sprint(item[k]); got != v {
			t.Errorf("%v: %s = %q, want %q", item["name"], k, got, v)
		}
	}
}

func setRepoAndHome(t *testing.T) (repoRoot, home string) {
	t.Helper()
	repoRoot, home = t.TempDir(), t.TempDir()
	t.Setenv("DOTFILES_ROOT", repoRoot)
	t.Setenv("HOME", home)
	return repoRoot, home
}

func TestApplyJSON_DryRunFullPlan(t *testing.T) {
	repoRoot, _ := setRepoAndHome(t)
	writeRepoFile(t, repoRoot, "bash/bashrc", "x\n")
	path := writeTestManifest(t, applyLocalePkgManifest)

	f := newApplyFake(t)
	doc := runJSON(t, runApply, 0, f, "--manifest", path, "--dry-run", "--plasma", "--t3")

	if doc.Command != "apply" || !doc.DryRun || len(doc.Intents) == 0 {
		t.Errorf("header = %+v", doc)
	}
	if got, want := doc.phaseNames(), []string{"sysconfig", "packages", "symlinks", "plasma", "t3"}; !slices.Equal(got, want) {
		t.Errorf("phases = %v, want %v", got, want)
	}
	loc := doc.phase(t, "sysconfig").item(t, "locale")
	if loc["want"] == nil || loc["action"] != "apply" {
		t.Errorf("locale item = %v, want action apply with a want value", loc)
	}
	wantFields(t, doc.phase(t, "packages").item(t, "rg"), map[string]string{"action": "install", "backend": "toolchain"})
	wantFields(t, doc.phase(t, "symlinks").item(t, ".bashrc"), map[string]string{"action": "create", "src": "bash/bashrc"})
	// Neither the plasma snapshot nor T3 Code exists here.
	if !doc.phase(t, "plasma").Skipped || !doc.phase(t, "t3").Skipped {
		t.Errorf("plasma and t3 must be marked skipped: %+v", doc.Phases)
	}
	assertNoSudoCalls(t, f)
}

func TestApplyJSON_FailuresAndPhaseVerdicts(t *testing.T) {
	repoRoot, home := setRepoAndHome(t)
	writeRepoFile(t, repoRoot, "bash/bashrc", "x\n")
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := writeTestManifest(t, applyLocalePkgManifest)
	f := newApplyFake(t)
	f.RunErrors[exectest.CommandKey("sudo", "localectl", "set-locale", setLocaleLang(f))] = os.ErrPermission
	f.RunErrors[exectest.CommandKey("cargo", "install", "rg")] = os.ErrPermission

	doc := runJSON(t, runApply, 1, f, "--manifest", path, "--headless")

	if got, want := doc.phaseNames(), []string{"directories", "sysconfig", "packages", "symlinks"}; !slices.Equal(got, want) {
		t.Errorf("phases = %v, want %v", got, want)
	}
	var steps []string
	for _, fl := range doc.Failures {
		steps = append(steps, fl.Step)
		if fl.Error == "" {
			t.Errorf("failure %q has no error", fl.Step)
		}
	}
	if want := []string{"sysconfig:locale", "packages:rg"}; !slices.Equal(steps, want) {
		t.Errorf("failures = %v, want %v", steps, want)
	}
	if doc.phase(t, "sysconfig").OK || doc.phase(t, "packages").OK || !doc.phase(t, "symlinks").OK {
		t.Errorf("phase verdicts wrong: %+v", doc.Phases)
	}
	// Fedora installs a langpack first, so the domain can have an ok step too.
	if !slices.ContainsFunc(doc.phase(t, "sysconfig").Items, func(it map[string]any) bool {
		return it["name"] == "locale" && it["status"] == "failed" && it["error"] != nil
	}) {
		t.Errorf("no failed locale step: %+v", doc.phase(t, "sysconfig").Items)
	}
	wantFields(t, doc.phase(t, "packages").item(t, "rg"), map[string]string{"status": "failed"})
	if doc.phase(t, "symlinks").BackupDir == "" {
		t.Error("symlinks phase must name the backup dir")
	}
}

// Every early exit still answers with the document, with the stderr diagnostic
// as the failure.
func TestJSON_EarlyExits(t *testing.T) {
	setRepoAndHome(t)
	pkgs := writeTestManifest(t, applyToolchainManifest)
	mods := writeTestManifest(t, testModuleManifest)
	host := []string{"--hostname", "web01"}
	tests := []struct {
		name    string
		cmd     cmdFunc
		args    []string
		code    int
		command string
		want    string
	}{
		{"apply without headless", runApply, []string{"--manifest", pkgs}, 3, "apply", "refusing to apply without --headless"},
		{"apply unknown intent", runApply, []string{"--manifest", pkgs, "--dry-run", "--intent", "nope"}, 2, "apply", `unknown intent "nope"`},
		{"install unknown package", runInstall, []string{"--manifest", pkgs, "nope"}, 2, "install", `unknown package "nope"`},
		{"sysconfig without yes", runSysconfig, append(host, "--manifest", writeSysconfigManifest(t)), 1, "sysconfig", "without --yes"},
		{"setup without yes", runSetup, []string{"--manifest", mods, "--no-user-config", "fingerprint"}, 1, "setup", "without --yes"},
		{"setup unknown module", runSetup, []string{"--manifest", mods, "--no-user-config", "nope"}, 2, "setup", `unknown module "nope"`},
		{"apply stray argument", runApply, []string{"extra"}, 2, "apply", "takes no arguments"},
		{"sysconfig stray argument", runSysconfig, []string{"extra"}, 2, "sysconfig", "takes no arguments"},
		{"link conflicting flags", runLink, []string{"--backup", "--no-backup"}, 2, "link", "--backup cannot be combined"},
		{"platform env", runPlatform, []string{"--env"}, 2, "platform", "--env cannot be combined"},
		{"link missing source", runLink, []string{"--dry-run"}, 1, "link", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.command == "link" {
				t.Setenv("DOTFILES_ROOT", filepath.Join(t.TempDir(), "absent"))
			}
			doc := runJSON(t, tt.cmd, tt.code, newApplyFake(t), tt.args...)
			if doc.Command != tt.command || len(doc.Failures) != 1 {
				t.Fatalf("doc = %+v, want one failure of %s", doc, tt.command)
			}
			fl := doc.Failures[0]
			if fl.Step != tt.command || !strings.Contains(fl.Error, tt.want) || strings.HasPrefix(fl.Error, "dotf:") {
				t.Errorf("failure = %+v, want step %q containing %q", fl, tt.command, tt.want)
			}
		})
	}
}

func TestInstallJSON(t *testing.T) {
	setRepoAndHome(t)
	path := writeTestManifest(t, applyToolchainManifest)

	doc := runJSON(t, runInstall, 0, newApplyFake(t), "--manifest", path, "--dry-run", "rg")
	if !doc.DryRun {
		t.Error("dry_run missing")
	}
	wantFields(t, doc.phase(t, "packages").item(t, "rg"), map[string]string{"action": "install"})

	f := newApplyFake(t)
	f.RunErrors[exectest.CommandKey("cargo", "install", "rg")] = os.ErrPermission
	doc = runJSON(t, runInstall, 1, f, "--manifest", path, "rg", "fd")
	p := doc.phase(t, "packages")
	wantFields(t, p.item(t, "rg"), map[string]string{"status": "failed"})
	wantFields(t, p.item(t, "fd"), map[string]string{"status": "ok"})
	if len(doc.Failures) != 1 || doc.Failures[0].Step != "packages:rg" {
		t.Errorf("failures = %+v", doc.Failures)
	}
}

func TestLinkJSON(t *testing.T) {
	repoRoot, home := setRepoAndHome(t)
	seedRepoFile(t, repoRoot, "bash/bashrc", "# bashrc\n")
	stale := filepath.Join(home, ".gone")
	if err := os.Symlink(filepath.Join(repoRoot, "bash/gone"), stale); err != nil {
		t.Fatal(err)
	}

	doc := runJSON(t, runLink, 0, exectest.NewFake(), "--dry-run", "--prune")
	if got, want := doc.phaseNames(), []string{"prune", "symlinks", "validate"}; !slices.Equal(got, want) {
		t.Errorf("dry-run phases = %v, want %v", got, want)
	}
	if _, err := os.Lstat(stale); err != nil {
		t.Errorf("dry run removed the stale link: %v", err)
	}

	doc = runJSON(t, runLink, 0, exectest.NewFake(), "--prune")
	wantFields(t, doc.phase(t, "prune").item(t, ".gone"), map[string]string{"action": "remove"})
	wantFields(t, doc.phase(t, "symlinks").item(t, ".bashrc"), map[string]string{"action": "create"})
}

func TestLinkJSON_BrokenLink(t *testing.T) {
	repoRoot, home := setRepoAndHome(t)
	seedRepoFile(t, repoRoot, "zsh/zshrc", "x\n")
	// A real file whose source is missing stays in place and is reported.
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc := runJSON(t, runLink, 1, exectest.NewFake())
	p := doc.phase(t, "validate")
	wantFields(t, p.item(t, ".bashrc"), map[string]string{"status": "broken"})
	if p.OK || !doc.phase(t, "symlinks").OK || len(doc.Failures) != 1 || doc.Failures[0].Step != "validate:.bashrc" {
		t.Errorf("doc = %+v", doc)
	}
}

// The opt-in merges, executed: rows, key detail and backup dirs.
func TestApplyJSON_PlasmaAndT3(t *testing.T) {
	const repo, live = `{"defaultAutoPull":true}`, `{"deviceHosts":["h"]}`
	run := func(t *testing.T, ps string, code int) jsonDoc {
		home, r := t3Env(t, repo, live, ps)
		t.Setenv("XDG_CONFIG_HOME", "")
		r.AddCommand("uname", []string{"-s"}, []byte("Linux\n"), nil)
		r.AddCommand("uname", []string{"-m"}, []byte("x86_64\n"), nil)
		writeUnder(t, filepath.Join(os.Getenv("DOTFILES_ROOT"), "plasma", "files"), "kiorc", repoKiorc)
		writeUnder(t, filepath.Join(home, ".config"), "kiorc", "[Other]\na=b\n")
		path := writeTestManifest(t, applyToolchainManifest)
		return runJSON(t, runApply, code, r, "--manifest", path, "--headless", "--plasma", "--t3")
	}

	doc := run(t, "t3\n", 0)
	p := doc.phase(t, "plasma")
	if p.BackupDir == "" || p.Skipped {
		t.Errorf("plasma phase = %+v, want a backup dir", p)
	}
	if _, err := os.Stat(filepath.Join(p.BackupDir, "kiorc")); err != nil {
		t.Errorf("backup_dir does not hold the copy: %v", err)
	}
	if !slices.ContainsFunc(p.Items, func(it map[string]any) bool { return it["name"] == "kiorc" && it["keys"] != nil }) {
		t.Errorf("plasma items lack the merged keys: %v", p.Items)
	}
	p = doc.phase(t, "t3")
	if it := p.item(t, "settings.json"); it["action"] != "merge" || it["changes"] == nil || p.BackupDir == "" {
		t.Errorf("t3 phase = %+v", p)
	}

	// A refused merge is a failure, not a skip.
	doc = run(t, "t3code\n", 1)
	if p = doc.phase(t, "t3"); p.OK || p.Skipped {
		t.Errorf("t3 phase = %+v, want a failed phase", p)
	}
}

func TestPackageResultItems_ActionNoneWhenUntouched(t *testing.T) {
	items := packageResultItems(backend.ActionUpdate, []installResult{
		{name: "a", status: "updated"},
		{name: "b", status: "failed", err: os.ErrPermission},
		{name: "c", status: "not-applicable", reason: "why"},
		{name: "d", status: "foreign", err: os.ErrExist},
	})
	want := []phaseItem{
		{Name: "a", Action: "update", Status: "updated"},
		{Name: "b", Action: "update", Status: "failed", Error: os.ErrPermission.Error()},
		{Name: "c", Action: "none", Status: "not-applicable", Reason: "why"},
		{Name: "d", Action: "none", Status: "foreign", Reason: os.ErrExist.Error()},
	}
	if !reflect.DeepEqual(items, want) {
		t.Errorf("items = %+v, want %+v", items, want)
	}
}

func TestSysconfigJSON(t *testing.T) {
	path := writeSysconfigManifest(t)

	f := newApplyFake(t)
	doc := runJSON(t, runSysconfig, 0, f, "--manifest", path, "--hostname", "web01", "--dry-run")
	host := doc.phase(t, "sysconfig").item(t, "hostname")
	wantFields(t, host, map[string]string{"action": "apply", "want": "web01"})
	assertNoSudoCalls(t, f)

	doc = runJSON(t, runSysconfig, 0, newApplyFake(t), "--manifest", path, "--hostname", "web01", "--yes")
	wantFields(t, doc.phase(t, "sysconfig").item(t, "hostname"), map[string]string{"status": "ok"})

	// Converged: nothing to apply.
	doc = runJSON(t, runSysconfig, 0, newApplyFake(t), "--manifest", path)
	wantFields(t, doc.phase(t, "sysconfig").item(t, "hostname"), map[string]string{"action": "none", "status": "skipped"})
}

func TestSetupJSON(t *testing.T) {
	repoRoot, _ := setRepoAndHome(t)
	writeScript(t, repoRoot, "bin/first.sh")
	path := writeTestManifest(t, `[[module]]
name = "two"
steps = [{ custom-script = "bin/first.sh" }, { sysconfig = "firewall" }]
`)
	base := []string{"--manifest", path, "--no-user-config", "two"}

	doc := runJSON(t, runSetup, 0, exectest.NewFake(), append(base, "--dry-run")...)
	wantFields(t, doc.phase(t, "two").item(t, "bin/first.sh"), map[string]string{"kind": "custom-script", "action": "run"})

	doc = runJSON(t, runSetup, 1, exectest.NewFake(), append(base, "--yes")...)
	p := doc.phase(t, "two")
	wantFields(t, p.item(t, "bin/first.sh"), map[string]string{"status": "ok"})
	wantFields(t, p.item(t, "firewall"), map[string]string{"status": "failed"})
	if len(doc.Failures) != 1 || doc.Failures[0].Step != "two:2" || p.OK {
		t.Errorf("failures = %+v, phase ok = %v", doc.Failures, p.OK)
	}
}

func TestPlatformJSON(t *testing.T) {
	doc := runJSON(t, runPlatform, 0, newApplyFake(t))
	for _, key := range []string{
		"os", "arch", "pkg", "container", "distro", "codename", "version_id",
		"ubuntu_codename", "base_distro", "base_codename", "desktop", "omarchy",
	} {
		if _, ok := doc.Platform[key]; !ok {
			t.Errorf("platform lacks %q: %v", key, doc.Platform)
		}
	}
}

// chattyRunner is the real runner for one command and a Fake for the rest.
type chattyRunner struct{ *exectest.Fake }

func (chattyRunner) Run(string, ...string) error {
	return exec.New().Run("echo", "child output")
}

// A package manager writes to the process's stdout, not to runX's writer: with
// --json that output must go to stderr, and without it the stream is unchanged.
func TestJSON_ChildOutputStaysOffStdout(t *testing.T) {
	setRepoAndHome(t)
	path := writeTestManifest(t, applyToolchainManifest)
	run := func(args ...string) (string, string) {
		out, errOut, code := captureOutput(t, func() int {
			return runInstall(append([]string{"--manifest", path, "rg"}, args...), os.Stdout, os.Stderr, chattyRunner{newApplyFake(t)})
		})
		if code != 0 {
			t.Fatalf("code = %d; stderr=%q", code, errOut)
		}
		return out, errOut
	}

	out, errOut := run("--json")
	if !json.Valid([]byte(out)) {
		t.Errorf("stdout is not one JSON document: %q", out)
	}
	if !strings.Contains(errOut, "child output") {
		t.Errorf("stderr = %q, want the child's output", errOut)
	}
	if out, _ = run(); !strings.Contains(out, "child output") {
		t.Errorf("without --json stdout = %q, want the child's output", out)
	}
}
