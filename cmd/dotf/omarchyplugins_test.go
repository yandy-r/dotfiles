package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/omarchyplugins"
	"github.com/yandy-r/dotfiles/internal/platform"
)

const (
	testPluginURL  = "https://example.com/acme/widget.git"
	testPluginURL2 = "https://example.com/acme/gadget.git"
	// A commit no checkout has.
	unknownCommit = "0123456789abcdef0123456789abcdef01234567"
)

// pluginsRunner runs env/git for real and answers `omarchy plugin list --json`
// from a canned document; the shell is "not running" when shell is empty. Every
// other command fails, and every call is recorded, so a test can prove that
// nothing cloned, installed or enabled.
type pluginsRunner struct {
	real  exec.Runner
	shell string
	// afterEnable, when set, is what the shell answers once a plugin was enabled.
	afterEnable string

	mu    sync.Mutex
	calls []string
}

func newPluginsRunner(shell string) *pluginsRunner {
	return &pluginsRunner{real: exec.New(), shell: shell}
}

func (p *pluginsRunner) record(name string, args []string) {
	p.mu.Lock()
	p.calls = append(p.calls, strings.Join(append([]string{name}, args...), " "))
	p.mu.Unlock()
}

func (p *pluginsRunner) called(substr string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.calls {
		if strings.Contains(c, substr) {
			return true
		}
	}
	return false
}

func (p *pluginsRunner) Output(name string, args ...string) ([]byte, error) {
	p.record(name, args)
	switch {
	case name == "env":
		return p.real.Output(name, args...)
	case name == "omarchy" && len(args) >= 2 && args[0] == "plugin" && args[1] == "list":
		if p.shell == "" {
			return nil, errors.New("the shell is not running")
		}
		return []byte(p.shell), nil
	case name == "omarchy" && len(args) >= 2 && args[0] == "plugin" && args[1] == "validate":
		return nil, nil
	case name == "omarchy" && len(args) >= 2 && args[0] == "plugin" && args[1] == "enable" && p.afterEnable != "":
		p.shell = p.afterEnable
		return nil, nil
	}
	return nil, errors.New("pluginsRunner: unexpected command " + name)
}

func (p *pluginsRunner) LookPath(string) (string, error) { return "", errors.New("not found") }

func (p *pluginsRunner) Run(name string, args ...string) error {
	p.record(name, args)
	if name == "env" {
		return p.real.Run(name, args...)
	}
	return errors.New("pluginsRunner: unexpected command " + name)
}

func (p *pluginsRunner) RunDir(dir, name string, args ...string) error {
	p.record(name, args)
	if name == "env" {
		return p.real.RunDir(dir, name, args...)
	}
	return errors.New("pluginsRunner: unexpected command " + name)
}

// pluginsEnv is one plugins test: a temp HOME, a temp repo root, and the
// plugin folder under HOME/.config/omarchy.
type pluginsEnv struct {
	t    *testing.T
	home string
	root string
}

func newPluginsEnv(t *testing.T) *pluginsEnv {
	t.Helper()
	if _, err := osexec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	// A git hook sets these, and they win over git -C.
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_COMMON_DIR", "GIT_NAMESPACE"} {
		t.Setenv(name, "") // restores the original value afterwards
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	p := omarchyTestEnv(t, true)
	root := t.TempDir()
	t.Setenv("DOTFILES_ROOT", root)
	return &pluginsEnv{t: t, home: p.Home, root: root}
}

func (e *pluginsEnv) listPath() string { return filepath.Join(e.root, "omarchy", "plugins.json") }

func (e *pluginsEnv) pluginsDir() string {
	return filepath.Join(e.home, ".config", "omarchy", "plugins")
}

func (e *pluginsEnv) writeList(plugins ...omarchyplugins.Plugin) {
	e.t.Helper()
	data, err := omarchyplugins.List{Version: 1, Plugins: plugins}.Encode()
	if err != nil {
		e.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(e.listPath()), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(e.listPath(), data, 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := osexec.Command("git", append([]string{"-C", dir,
		"-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// install creates a checkout of plugin id with origin url and one commit, and
// returns the commit hash. Its HEAD is recorded as pushed, so export accepts it.
func (e *pluginsEnv) install(id, url string) string {
	e.t.Helper()
	dir := filepath.Join(e.pluginsDir(), id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		e.t.Fatal(err)
	}
	gitCmd(e.t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"id":"`+id+`"}`), 0o644); err != nil {
		e.t.Fatal(err)
	}
	gitCmd(e.t, dir, "add", ".")
	gitCmd(e.t, dir, "commit", "-q", "-m", "first")
	gitCmd(e.t, dir, "remote", "add", "origin", url)
	gitCmd(e.t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	return gitCmd(e.t, dir, "rev-parse", "HEAD")
}

// commit adds one more commit to the checkout of id and returns its hash.
func (e *pluginsEnv) commit(id string) string {
	e.t.Helper()
	dir := filepath.Join(e.pluginsDir(), id)
	if err := os.WriteFile(filepath.Join(dir, "more.txt"), []byte("more"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	gitCmd(e.t, dir, "add", ".")
	gitCmd(e.t, dir, "commit", "-q", "-m", "more")
	return gitCmd(e.t, dir, "rev-parse", "HEAD")
}

func (e *pluginsEnv) head(id string) string {
	e.t.Helper()
	return gitCmd(e.t, filepath.Join(e.pluginsDir(), id), "rev-parse", "HEAD")
}

func shellJSON(entries ...string) string { return "[" + strings.Join(entries, ",") + "]" }

func shellEntry(id string, enabled bool) string {
	state := "false"
	if enabled {
		state = "true"
	}
	return `{"id":"` + id + `","kinds":["widget"],"enabled":` + state + `}`
}

// runPlugins runs `dotf omarchy plugins <args>` with a non-terminal stdout.
func runPlugins(t *testing.T, r exec.Runner, args ...string) (int, string, string) {
	t.Helper()
	return omarchyRunRaw(t, r, append([]string{omarchyGroupPlugins}, args...)...)
}

func TestOmarchyPlugins_Usage(t *testing.T) {
	newPluginsEnv(t)
	for _, args := range [][]string{
		{"plugins"},
		{"plugins", "bogus"},
		{"plugins", "status", "extra"},
		{"plugins", "apply", "extra"},
		{"plugins", "export", "extra"},
		{"plugins", "status", "--dry-run"},
		{"plugins", "status", "--prune"},
		{"plugins", "status", "--yes"},
		{"plugins", "status", "--force"},
		{"plugins", "apply", "--prune"},
		{"plugins", "export", "--yes"},
		{"plugins", "export", "--force"},
		{"plugins", "apply", "--path", "x"},
		{"plugins", "apply", "--video-path", "x"},
		{"plugins", "apply", "--no-reload"},
		{"plugins", "apply", "--uninstall"},
		{"plugins", "export", "--reset"},
		{"plugins", "status", "--bogus-flag"},
		{"screenshot", "use", "satty", "--force"},
		{"screenshot", "use", "satty", "--prune"},
		{"ss", "status", "--force"},
	} {
		if code, _, _ := omarchyRunRaw(t, newPluginsRunner(""), args...); code != 2 {
			t.Errorf("omarchy %v exit = %d, want 2", args, code)
		}
	}
}

func TestOmarchyPlugins_GroupErrors(t *testing.T) {
	newPluginsEnv(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "requires a group; available: screenshot (ss), plugins"},
		{[]string{"plugins"}, "omarchy plugins requires a verb; available: export, apply, status"},
		{[]string{"plugins", "bogus"}, `unknown omarchy plugins verb "bogus"; available: export, apply, status`},
		{[]string{"plugins", "status", "extra"}, "omarchy plugins status takes no arguments, got 1"},
		{[]string{"plugins", "status", "--dry-run"}, `--dry-run does not apply to "dotf omarchy plugins status"`},
		{[]string{"screenshot", "use", "satty", "--force"}, `--force does not apply to "dotf omarchy screenshot use"`},
	} {
		code, _, errs := omarchyRunRaw(t, newPluginsRunner(""), tc.args...)
		if code != 2 || !strings.Contains(errs, tc.want) {
			t.Errorf("omarchy %v = %d %q, want 2 + %q", tc.args, code, errs, tc.want)
		}
	}
}

func TestOmarchyPlugins_NotOmarchy(t *testing.T) {
	omarchyTestEnv(t, false)
	t.Setenv("DOTFILES_ROOT", t.TempDir())
	code, _, errs := runPlugins(t, newPluginsRunner(""), "status")
	if code != 1 || !strings.Contains(errs, "not an Omarchy host") {
		t.Errorf("status = %d %q, want 1 + not an Omarchy host", code, errs)
	}
	for _, verb := range omarchyPluginsVerbs {
		code, out, _ := runPlugins(t, newPluginsRunner(""), verb, "--json")
		var doc map[string]any
		if code != 1 || json.Unmarshal([]byte(out), &doc) != nil || doc["error"] == nil {
			t.Errorf("%s --json on non-Omarchy = %d %q, want an error object", verb, code, out)
		}
		if doc["group"] != "plugins" || doc["verb"] != verb {
			t.Errorf("%s --json doc = %v, want group=plugins verb=%s", verb, doc, verb)
		}
		if _, leaked := doc["install"]; leaked {
			t.Errorf("%s --json error doc has screenshot fields: %v", verb, doc)
		}
	}
}

func TestOmarchyPlugins_NoRepoRoot(t *testing.T) {
	newPluginsEnv(t)
	t.Setenv("DOTFILES_ROOT", "")
	t.Chdir(t.TempDir())
	code, _, errs := runPlugins(t, newPluginsRunner(""), "status")
	if code != 1 || !strings.Contains(errs, "could not locate the dotfiles repo root (set DOTFILES_ROOT)") {
		t.Errorf("status without a repo = %d %q", code, errs)
	}
}

func TestOmarchyPlugins_StatusOutput(t *testing.T) {
	e := newPluginsEnv(t)
	e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: unknownCommit, Enabled: true})
	// A git checkout the list does not know about.
	if err := os.MkdirAll(filepath.Join(e.pluginsDir(), "zeta", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, out, errs := runPlugins(t, newPluginsRunner(""), "status")
	if code != 0 {
		t.Fatalf("status = %d\n%s\n%s", code, out, errs)
	}
	for _, want := range []string{
		"omarchy.plugins.list=" + e.listPath() + "\n",
		"omarchy.plugins.configured=true\n",
		"omarchy.plugin=alpha.widget state=missing enabled=unknown\n",
		"omarchy.plugin.unlisted=zeta\n",
		"omarchy.plugins.drift.count=1\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errs, "zeta") || !strings.Contains(errs, "dotf omarchy plugins export") {
		t.Errorf("status stderr does not point at the unlisted plugin:\n%s", errs)
	}
}

func TestOmarchyPlugins_StatusEnabledAndDrift(t *testing.T) {
	e := newPluginsEnv(t)
	head := e.install("alpha.widget", testPluginURL)
	e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: head, Enabled: true})
	// At its pin but the shell has it off: drift.
	code, out, _ := runPlugins(t, newPluginsRunner(shellJSON(shellEntry("alpha.widget", false))), "status")
	if code != 0 || !strings.Contains(out, "omarchy.plugin=alpha.widget state=ok enabled=false\n") ||
		!strings.Contains(out, "omarchy.plugins.drift.count=1\n") {
		t.Errorf("disabled plugin = %d\n%s", code, out)
	}
	// On: no drift.
	code, out, errs := runPlugins(t, newPluginsRunner(shellJSON(shellEntry("alpha.widget", true))), "status")
	if code != 0 || !strings.Contains(out, "omarchy.plugin=alpha.widget state=ok enabled=true\n") ||
		!strings.Contains(out, "omarchy.plugins.drift.count=0\n") {
		t.Errorf("enabled plugin = %d\n%s", code, out)
	}
	if strings.Contains(errs, "drift") {
		t.Errorf("clean status warned about drift: %s", errs)
	}
}

func TestOmarchyPlugins_StatusDiffers(t *testing.T) {
	e := newPluginsEnv(t)
	e.install("alpha.widget", testPluginURL)
	e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: unknownCommit})
	code, out, errs := runPlugins(t, newPluginsRunner(""), "status")
	if code != 0 || !strings.Contains(out, "omarchy.plugin=alpha.widget state=differs enabled=unknown\n") {
		t.Fatalf("status = %d\n%s\n%s", code, out, errs)
	}
	if !strings.Contains(errs, "alpha.widget differs") {
		t.Errorf("stderr does not explain differs:\n%s", errs)
	}
}

// TestOmarchyPlugins_Remedies: status and doctor name the same fix for each kind
// of difference, once, and never one that apply or export would refuse.
func TestOmarchyPlugins_Remedies(t *testing.T) {
	const (
		apply  = "`dotf omarchy plugins apply`"
		export = "`dotf omarchy plugins export`"
		force  = "`dotf omarchy plugins apply --force`"
		look   = "will not touch"
	)
	listed := func(id, commit string) omarchyplugins.Plugin {
		return omarchyplugins.Plugin{ID: id, URL: testPluginURL, Commit: commit}
	}
	// Each kind puts one plugin, named after the kind, in that condition.
	kinds := []struct {
		name  string
		want  string
		setup func(e *pluginsEnv, id string) []omarchyplugins.Plugin
	}{
		{"missing", apply, func(_ *pluginsEnv, id string) []omarchyplugins.Plugin {
			return []omarchyplugins.Plugin{listed(id, unknownCommit)}
		}},
		{"behind", apply, func(e *pluginsEnv, id string) []omarchyplugins.Plugin {
			old := e.install(id, testPluginURL)
			pin := e.commit(id)
			gitCmd(e.t, filepath.Join(e.pluginsDir(), id), "reset", "-q", "--hard", old)
			return []omarchyplugins.Plugin{listed(id, pin)}
		}},
		{"differs", apply, func(e *pluginsEnv, id string) []omarchyplugins.Plugin {
			e.install(id, testPluginURL)
			return []omarchyplugins.Plugin{listed(id, unknownCommit)}
		}},
		{"off", apply, func(e *pluginsEnv, id string) []omarchyplugins.Plugin {
			p := listed(id, e.install(id, testPluginURL))
			p.Enabled = true
			return []omarchyplugins.Plugin{p}
		}},
		{"ahead", export, func(e *pluginsEnv, id string) []omarchyplugins.Plugin {
			pin := e.install(id, testPluginURL)
			e.commit(id)
			return []omarchyplugins.Plugin{listed(id, pin)}
		}},
		{"unlisted", export, func(e *pluginsEnv, id string) []omarchyplugins.Plugin {
			e.install(id, testPluginURL)
			return nil
		}},
		{"diverged", force, func(e *pluginsEnv, id string) []omarchyplugins.Plugin {
			old := e.install(id, testPluginURL)
			pin := e.commit(id)
			dir := filepath.Join(e.pluginsDir(), id)
			gitCmd(e.t, dir, "reset", "-q", "--hard", old)
			gitCmd(e.t, dir, "commit", "-q", "--allow-empty", "-m", "mine")
			return []omarchyplugins.Plugin{listed(id, pin)}
		}},
		{"modified", look, func(e *pluginsEnv, id string) []omarchyplugins.Plugin {
			p := listed(id, e.install(id, testPluginURL))
			if err := os.WriteFile(filepath.Join(e.pluginsDir(), id, "scratch"), nil, 0o644); err != nil {
				e.t.Fatal(err)
			}
			return []omarchyplugins.Plugin{p}
		}},
		{"wrong-url", look, func(e *pluginsEnv, id string) []omarchyplugins.Plugin {
			return []omarchyplugins.Plugin{listed(id, e.install(id, testPluginURL2))}
		}},
		{"not-git", look, func(e *pluginsEnv, id string) []omarchyplugins.Plugin {
			if err := os.MkdirAll(filepath.Join(e.pluginsDir(), id), 0o755); err != nil {
				e.t.Fatal(err)
			}
			return []omarchyplugins.Plugin{listed(id, unknownCommit)}
		}},
	}
	check := func(t *testing.T, e *pluginsEnv, wants map[string]bool, folders []string) {
		t.Helper()
		shell := shellJSON(shellEntry("off", false))
		code, _, errs := runPlugins(t, newPluginsRunner(shell), "status")
		if code != 0 {
			t.Errorf("status = %d, want 0", code)
		}
		rows := checkOmarchyPlugins(platform.Info{Omarchy: true}, e.engine(shell))
		if len(rows) != 1 || rows[0].Status != checkWarn {
			t.Fatalf("doctor rows = %+v, want one warning", rows)
		}
		for where, text := range map[string]string{"status": errs, "doctor": rows[0].Remedy} {
			for _, remedy := range []string{apply, export, force, look} {
				want := 0
				if wants[remedy] {
					want = 1
				}
				if got := strings.Count(text, remedy); got != want {
					t.Errorf("%s gives %s %d times, want %d:\n%s", where, remedy, got, want, text)
				}
			}
			for _, dir := range folders {
				if !strings.Contains(text, dir) {
					t.Errorf("%s does not name %s:\n%s", where, dir, text)
				}
			}
			if wants[force] && !strings.Contains(text, "drops local commits") {
				t.Errorf("%s does not say what --force drops:\n%s", where, text)
			}
		}
	}

	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			e := newPluginsEnv(t)
			e.writeList(k.setup(e, k.name)...)
			var folders []string
			if k.want == look {
				folders = []string{filepath.Join(e.pluginsDir(), k.name)}
			}
			check(t, e, map[string]bool{k.want: true}, folders)
		})
	}
	t.Run("all at once", func(t *testing.T) {
		e := newPluginsEnv(t)
		var list []omarchyplugins.Plugin
		var folders []string
		for _, k := range kinds {
			list = append(list, k.setup(e, k.name)...)
			if k.want == look {
				folders = append(folders, filepath.Join(e.pluginsDir(), k.name))
			}
		}
		e.writeList(list...)
		check(t, e, map[string]bool{apply: true, export: true, force: true, look: true}, folders)
	})
}

func TestOmarchyPlugins_StatusNoList(t *testing.T) {
	newPluginsEnv(t)
	code, out, errs := runPlugins(t, newPluginsRunner(""), "status")
	if code != 0 || !strings.Contains(out, "omarchy.plugins.configured=false\n") ||
		!strings.Contains(out, "omarchy.plugins.drift.count=0\n") {
		t.Errorf("status without a list = %d\n%s\n%s", code, out, errs)
	}
}

func TestOmarchyPlugins_StatusCountsDriftOnly(t *testing.T) {
	e := newPluginsEnv(t)
	head := e.install("alpha.widget", testPluginURL)
	e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: head})
	e.install("zeta", testPluginURL2) // installed, not listed
	code, out, _ := runPlugins(t, newPluginsRunner(""), "status")
	if code != 0 || !strings.Contains(out, "omarchy.plugin.unlisted=zeta\n") ||
		!strings.Contains(out, "omarchy.plugins.drift.count=0\n") {
		t.Errorf("unlisted plugins must not count as drift:\n%s", out)
	}
}

func TestOmarchyPlugins_ApplyNoList(t *testing.T) {
	newPluginsEnv(t)
	code, out, errs := runPlugins(t, newPluginsRunner(""), "apply", "--yes")
	if code != 1 || !strings.Contains(errs, "dotf omarchy plugins export") {
		t.Errorf("apply without a list = %d %q %q", code, out, errs)
	}
}

func TestOmarchyPlugins_ApplyRefusesWithoutYes(t *testing.T) {
	e := newPluginsEnv(t)
	e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: unknownCommit})
	r := newPluginsRunner("")
	code, out, errs := runPlugins(t, r, "apply")
	if code != 1 || !strings.Contains(errs, "--yes") || out != "" {
		t.Fatalf("apply without --yes = %d %q %q", code, out, errs)
	}
	if !strings.Contains(errs, "alpha.widget") || !strings.Contains(errs, testPluginURL) || !strings.Contains(errs, "install") {
		t.Errorf("the plan was not shown before the refusal:\n%s", errs)
	}
	if r.called("clone") {
		t.Errorf("cloned without consent: %v", r.calls)
	}
	if _, err := os.Stat(e.pluginsDir()); !os.IsNotExist(err) {
		t.Errorf("plugins folder created without consent: %v", err)
	}
}

func TestOmarchyPlugins_ApplyRefusalJSON(t *testing.T) {
	e := newPluginsEnv(t)
	e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: unknownCommit})
	code, out, _ := runPlugins(t, newPluginsRunner(""), "apply", "--json")
	var doc map[string]any
	if code != 1 || json.Unmarshal([]byte(out), &doc) != nil {
		t.Fatalf("apply --json without --yes = %d %q", code, out)
	}
	if msg, _ := doc["error"].(string); !strings.Contains(msg, "--yes") {
		t.Errorf("error = %v, want one naming --yes", doc["error"])
	}
	if plan, ok := doc["plan"].([]any); !ok || len(plan) != 1 {
		t.Errorf("plan = %v, want the one step", doc["plan"])
	}
	if outcomes, ok := doc["outcomes"].([]any); !ok || len(outcomes) != 0 {
		t.Errorf("outcomes = %v, want []", doc["outcomes"])
	}
}

func TestOmarchyPlugins_ApplyDryRun(t *testing.T) {
	e := newPluginsEnv(t)
	e.writeList(
		omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: unknownCommit, Enabled: true},
		omarchyplugins.Plugin{ID: "beta.widget", URL: testPluginURL2, Commit: strings.Repeat("ab", 20)},
	)
	r := newPluginsRunner("")
	code, out, errs := runPlugins(t, r, "apply", "--dry-run")
	if code != 0 {
		t.Fatalf("dry-run = %d\n%s\n%s", code, out, errs)
	}
	if !strings.HasPrefix(out, "dry-run=true\n") {
		t.Errorf("dry-run=true is not the first line:\n%s", out)
	}
	for _, want := range []string{
		"omarchy.plugin.plan=alpha.widget url=" + testPluginURL + " commit=" + unknownCommit + " action=install",
		"omarchy.plugin.plan=beta.widget url=" + testPluginURL2 + " commit=" + strings.Repeat("ab", 20) + " action=install",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run output lacks %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(e.pluginsDir()); !os.IsNotExist(err) {
		t.Errorf("dry-run created the plugins folder: %v", err)
	}
	if r.called("clone") || r.called("fetch") {
		t.Errorf("dry-run ran %v", r.calls)
	}
}

func TestOmarchyPlugins_ApplyDryRunRefuseExits1(t *testing.T) {
	e := newPluginsEnv(t)
	if err := os.MkdirAll(filepath.Join(e.pluginsDir(), "alpha.widget"), 0o755); err != nil { // not a checkout
		t.Fatal(err)
	}
	e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: unknownCommit})
	code, out, errs := runPlugins(t, newPluginsRunner(""), "apply", "--dry-run")
	if code != 1 || !strings.HasPrefix(out, "dry-run=true\n") || !strings.Contains(out, "action=refuse") ||
		!strings.Contains(errs, "alpha.widget") {
		t.Errorf("dry-run with a refused plugin = %d\n%s\n%s", code, out, errs)
	}
}

func TestOmarchyPlugins_ApplyNothingToDo(t *testing.T) {
	e := newPluginsEnv(t)
	head := e.install("alpha.widget", testPluginURL)
	e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: head, Enabled: true})
	r := newPluginsRunner(shellJSON(shellEntry("alpha.widget", true)))
	code, out, errs := runPlugins(t, r, "apply")
	if code != 0 {
		t.Fatalf("apply with nothing to do = %d\n%s\n%s", code, out, errs)
	}
	if !strings.Contains(out, "omarchy.plugin.result=alpha.widget action=none enabled_now=false ok=true\n") {
		t.Errorf("result line missing:\n%s", out)
	}
	if strings.Contains(errs, "--yes") || strings.Contains(errs, "[y/N]") {
		t.Errorf("prompted with nothing to do:\n%s", errs)
	}
	if !strings.Contains(errs, "up to date") {
		t.Errorf("no up-to-date note:\n%s", errs)
	}

	// An empty list is nothing to do too.
	e.writeList()
	if code, _, errs := runPlugins(t, newPluginsRunner(""), "apply"); code != 0 {
		t.Errorf("apply with an empty list = %d %s", code, errs)
	}
}

func TestOmarchyPlugins_ApplyOnlyEnables(t *testing.T) {
	e := newPluginsEnv(t)
	head := e.install("alpha.widget", testPluginURL)
	e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: head, Enabled: true})
	r := newPluginsRunner(`[{"id":"alpha.widget","kinds":[],"enabled":false}]`)
	r.afterEnable = `[{"id":"alpha.widget","kinds":[],"enabled":true}]`
	code, out, errs := runPlugins(t, r, "apply", "--yes")
	if code != 0 || !strings.Contains(out, "omarchy.plugin.result=alpha.widget action=none enabled_now=true ok=true\n") {
		t.Fatalf("apply = %d\n%s\n%s", code, out, errs)
	}
	if strings.Contains(errs, "up to date") {
		t.Errorf("claims nothing happened after enabling a plugin:\n%s", errs)
	}
}

// failingWriter is a stdout nobody can write to, such as a closed pipe.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("stdout is gone") }

func TestOmarchyPlugins_ApplyOutputFailureExits1(t *testing.T) {
	for _, args := range [][]string{{"plugins", "apply"}, {"plugins", "apply", "--json"}} {
		e := newPluginsEnv(t)
		pin := e.install("alpha.widget", testPluginURL)
		e.commit("alpha.widget") // ahead: kept, with a warning, which alone exits 0
		e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: pin})
		var errb bytes.Buffer
		code := runOmarchy(args, failingWriter{}, &errb, strings.NewReader(""), newPluginsRunner(""))
		if code != 1 || !strings.Contains(errb.String(), "stdout is gone") {
			t.Errorf("%v with an unwritable stdout = %d, want 1 and the reason:\n%s", args, code, errb.String())
		}
		if !strings.Contains(errb.String(), "newer than its pin") {
			t.Errorf("%v lost the plugin diagnostics:\n%s", args, errb.String())
		}
	}
}

// The ok row must not claim more than was checked.
func TestDoctorOmarchyPlugins_EnablementUnknown(t *testing.T) {
	e := newPluginsEnv(t)
	on := omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: e.install("alpha.widget", testPluginURL), Enabled: true}
	off := omarchyplugins.Plugin{ID: "beta.widget", URL: testPluginURL2, Commit: e.install("beta.widget", testPluginURL2)}
	for _, tc := range []struct {
		name, shell string
		list        []omarchyplugins.Plugin
		want        string
	}{
		{"no shell", "", []omarchyplugins.Plugin{on, off}, "2 plugins; not checked whether alpha.widget is enabled: the Omarchy shell is not running"},
		{"unknown to the shell", shellJSON(), []omarchyplugins.Plugin{on, off}, "2 plugins; not checked whether alpha.widget is enabled: the Omarchy shell does not list it"},
		{"known", shellJSON(shellEntry("alpha.widget", true)), []omarchyplugins.Plugin{on, off}, "2 plugins"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e.writeList(tc.list...)
			rows := checkOmarchyPlugins(platform.Info{Omarchy: true}, e.engine(tc.shell))
			if len(rows) != 1 || rows[0].Status != checkOK || rows[0].Detail != tc.want {
				t.Errorf("rows = %+v, want ok with %q", rows, tc.want)
			}
		})
	}
}

func TestOmarchyPlugins_ApplyKeepNeedsNoPrompt(t *testing.T) {
	e := newPluginsEnv(t)
	pin := e.install("alpha.widget", testPluginURL)
	ahead := e.commit("alpha.widget")
	e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: pin})
	code, out, errs := runPlugins(t, newPluginsRunner(""), "apply")
	if code != 0 || !strings.Contains(out, "action=keep") || !strings.Contains(errs, "newer than its pin") {
		t.Errorf("apply of an ahead plugin = %d\n%s\n%s", code, out, errs)
	}
	// --force makes it a change. The dry run shows the HEAD it would leave.
	planLine := "omarchy.plugin.plan=alpha.widget url=" + testPluginURL + " commit=" + pin + " action=reset head=" + ahead + "\n"
	code, out, errs = runPlugins(t, newPluginsRunner(""), "apply", "--force", "--dry-run")
	if code != 0 || !strings.Contains(out, planLine) || !strings.Contains(errs, "reset --hard "+ahead) {
		t.Errorf("apply --force --dry-run = %d\n%s\n%s", code, out, errs)
	}
	_, out, _ = runPlugins(t, newPluginsRunner(""), "apply", "--force", "--dry-run", "--json")
	var doc struct {
		Plan []struct {
			Head string `json:"head"`
		} `json:"plan"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || len(doc.Plan) != 1 || doc.Plan[0].Head != ahead {
		t.Errorf("apply --force --dry-run --json lacks head %s (%v):\n%s", ahead, err, out)
	}
	// A real run needs consent.
	code, _, errs = runPlugins(t, newPluginsRunner(""), "apply", "--force")
	if code != 1 || !strings.Contains(errs, "--yes") {
		t.Errorf("apply --force without --yes = %d %s", code, errs)
	}
	// With --yes the checkout goes back to the pin.
	code, out, errs = runPlugins(t, newPluginsRunner(""), "apply", "--force", "--yes")
	if code != 0 || e.head("alpha.widget") != pin || !strings.Contains(out, "action=reset") {
		t.Errorf("apply --force --yes = %d (head %s, pin %s)\n%s\n%s", code, e.head("alpha.widget"), pin, out, errs)
	}
	// The plan is shown before it runs, with the way back.
	if !strings.Contains(errs, planLine) || !strings.Contains(errs, "reset --hard "+ahead) {
		t.Errorf("no plan with the old HEAD on stderr:\n%s", errs)
	}
}

func TestOmarchyPlugins_ApplyFailureExits1(t *testing.T) {
	e := newPluginsEnv(t)
	head := e.install("good.widget", testPluginURL2)
	if err := os.MkdirAll(filepath.Join(e.pluginsDir(), "bad.widget"), 0o755); err != nil { // no .git
		t.Fatal(err)
	}
	e.writeList(
		omarchyplugins.Plugin{ID: "bad.widget", URL: testPluginURL, Commit: unknownCommit},
		omarchyplugins.Plugin{ID: "good.widget", URL: testPluginURL2, Commit: head},
	)
	code, out, errs := runPlugins(t, newPluginsRunner(""), "apply")
	if code != 1 {
		t.Fatalf("apply with a refused plugin = %d\n%s\n%s", code, out, errs)
	}
	if !strings.Contains(errs, "bad.widget") {
		t.Errorf("stderr does not name the failed plugin:\n%s", errs)
	}
	// The refusal did not stop the rest: both are reported.
	for _, want := range []string{
		"omarchy.plugin.result=bad.widget action=refuse enabled_now=false ok=false\n",
		"omarchy.plugin.result=good.widget action=none enabled_now=false ok=true\n",
		"omarchy.plugins.failed=1\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestOmarchyPlugins_ApplyNoShellWarns(t *testing.T) {
	e := newPluginsEnv(t)
	head := e.install("alpha.widget", testPluginURL)
	e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: head, Enabled: true})
	code, _, errs := runPlugins(t, newPluginsRunner(""), "apply")
	if code != 0 || !strings.Contains(errs, "warning") || !strings.Contains(errs, "shell is not running") {
		t.Errorf("apply without a shell = %d, want 0 with a warning:\n%s", code, errs)
	}
}

// pluginsConfirmRun runs `plugins apply --force` against an ahead checkout with
// stdout on /dev/null (a character device, which stdoutIsTTY accepts) and the
// given stdin answer.
func pluginsConfirmRun(t *testing.T, answer string) (code int, e *pluginsEnv, pin string, errs string) {
	t.Helper()
	e = newPluginsEnv(t)
	pin = e.install("alpha.widget", testPluginURL)
	e.commit("alpha.widget")
	e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: pin})
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = devNull.Close() })
	if !stdoutIsTTY(devNull) {
		t.Skipf("%s is not a character device here", os.DevNull)
	}
	var errb bytes.Buffer
	code = runOmarchy([]string{"plugins", "apply", "--force"}, devNull, &errb, strings.NewReader(answer), newPluginsRunner(""))
	return code, e, pin, errb.String()
}

// The plan may only enable or reset, so the prompt must not say "install".
func TestOmarchyPlugins_ConfirmPrompt(t *testing.T) {
	const want = "apply these plugin changes? Plugins run unsandboxed in the Omarchy shell. [y/N] "
	if omarchyPluginsConfirmPrompt != want {
		t.Errorf("prompt = %q, want %q", omarchyPluginsConfirmPrompt, want)
	}
}

func TestOmarchyPlugins_ApplyConfirmYes(t *testing.T) {
	code, e, pin, errs := pluginsConfirmRun(t, "y\n")
	if code != 0 || e.head("alpha.widget") != pin {
		t.Errorf("confirmed apply = %d, head %s want %s\n%s", code, e.head("alpha.widget"), pin, errs)
	}
}

func TestOmarchyPlugins_ApplyConfirmNo(t *testing.T) {
	code, e, pin, errs := pluginsConfirmRun(t, "n\n")
	if code != 1 || !strings.Contains(errs, "not confirmed") {
		t.Errorf("declined apply = %d %q, want 1 + not confirmed", code, errs)
	}
	if e.head("alpha.widget") == pin {
		t.Errorf("declined apply still reset the checkout")
	}
}

func TestOmarchyPlugins_ExportOutput(t *testing.T) {
	e := newPluginsEnv(t)
	head := e.install("alpha.widget", testPluginURL)
	r := newPluginsRunner(shellJSON(shellEntry("alpha.widget", true)))

	// Dry run: the lines, then the would-be list; nothing written.
	code, out, errs := runPlugins(t, r, "export", "--dry-run")
	if code != 0 {
		t.Fatalf("export --dry-run = %d\n%s\n%s", code, out, errs)
	}
	for _, want := range []string{
		"dry-run=true\n",
		"omarchy.plugins.list=" + e.listPath() + "\n",
		"omarchy.plugins.count=1\n",
		"omarchy.plugins.changed=true\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run output lacks %q:\n%s", want, out)
		}
	}
	if i, j := strings.Index(out, "omarchy.plugins.changed="), strings.Index(out, `"version"`); j < i {
		t.Errorf("the list does not come after the lines:\n%s", out)
	}
	if !strings.Contains(out, `"commit": "`+head+`"`) {
		t.Errorf("dry-run does not print the would-be list:\n%s", out)
	}
	if _, err := os.Stat(e.listPath()); !os.IsNotExist(err) {
		t.Errorf("dry-run wrote the list: %v", err)
	}
	if strings.Contains(errs, "commit") {
		t.Errorf("dry-run reminded to commit:\n%s", errs)
	}

	// Real export writes the file and reminds.
	code, out, errs = runPlugins(t, r, "export")
	if code != 0 || !strings.Contains(out, "omarchy.plugins.changed=true\n") || strings.Contains(out, `"version"`) {
		t.Fatalf("export = %d\n%s\n%s", code, out, errs)
	}
	if !strings.Contains(errs, "commit") || !strings.Contains(errs, e.listPath()) {
		t.Errorf("no reminder to commit the list:\n%s", errs)
	}
	l, exists, err := omarchyplugins.LoadList(e.listPath(), nil)
	if err != nil || !exists || len(l.Plugins) != 1 || l.Plugins[0].Commit != head || !l.Plugins[0].Enabled {
		t.Errorf("written list = %+v (exists %t, err %v)", l, exists, err)
	}

	// A second export changes nothing and does not remind.
	code, out, errs = runPlugins(t, r, "export")
	if code != 0 || !strings.Contains(out, "omarchy.plugins.changed=false\n") || strings.Contains(errs, "commit it") {
		t.Errorf("repeat export = %d\n%s\n%s", code, out, errs)
	}
}

func TestOmarchyPlugins_ExportPrune(t *testing.T) {
	e := newPluginsEnv(t)
	e.install("alpha.widget", testPluginURL)
	e.writeList(omarchyplugins.Plugin{ID: "gone.widget", URL: testPluginURL2, Commit: unknownCommit})
	r := newPluginsRunner(shellJSON(shellEntry("alpha.widget", true)))

	code, _, errs := runPlugins(t, r, "export")
	if code != 1 || !strings.Contains(errs, "--prune") || !strings.Contains(errs, "gone.widget") {
		t.Fatalf("export without --prune = %d %q", code, errs)
	}
	code, out, errs := runPlugins(t, r, "export", "--prune")
	if code != 0 || !strings.Contains(out, "omarchy.plugins.dropped=gone.widget\n") ||
		!strings.Contains(out, "omarchy.plugins.count=1\n") {
		t.Errorf("export --prune = %d\n%s\n%s", code, out, errs)
	}
}

func TestOmarchyPlugins_ExportNeedsShell(t *testing.T) {
	e := newPluginsEnv(t)
	e.install("alpha.widget", testPluginURL)
	code, out, errs := runPlugins(t, newPluginsRunner(""), "export")
	if code != 1 || out != "" || !strings.Contains(errs, "shell is not running") {
		t.Errorf("export without a shell = %d %q %q", code, out, errs)
	}
}

func TestOmarchyPlugins_ExportRefusalKeepsLines(t *testing.T) {
	e := newPluginsEnv(t)
	e.install("alpha.widget", testPluginURL)
	if err := os.WriteFile(filepath.Join(e.pluginsDir(), "alpha.widget", "dirty.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errs := runPlugins(t, newPluginsRunner(shellJSON(shellEntry("alpha.widget", true))), "export")
	if code != 1 || out != "" || !strings.Contains(errs, "export refused") || !strings.Contains(errs, "local changes") {
		t.Errorf("export of a dirty plugin = %d %q %q", code, out, errs)
	}
	// The multi-line error is printed whole.
	if strings.Count(errs, "\n") < 2 {
		t.Errorf("the multi-line error was flattened: %q", errs)
	}
}

// TestOmarchyPlugins_JSON: every verb prints exactly one JSON document, and
// the lists in it are [] rather than null.
func TestOmarchyPlugins_JSON(t *testing.T) {
	e := newPluginsEnv(t)
	e.writeList() // nothing listed

	decode := func(t *testing.T, out string) map[string]any {
		t.Helper()
		dec := json.NewDecoder(strings.NewReader(out))
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			t.Fatalf("stdout is not a JSON document: %v\n%s", err, out)
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			t.Fatalf("stdout holds more than one document:\n%s", out)
		}
		return doc
	}
	wantArrays := func(t *testing.T, doc map[string]any, keys ...string) {
		t.Helper()
		for _, k := range keys {
			if arr, ok := doc[k].([]any); !ok || len(arr) != 0 {
				t.Errorf("%s = %#v, want []", k, doc[k])
			}
		}
	}

	code, out, errs := runPlugins(t, newPluginsRunner(""), "status", "--json")
	if code != 0 {
		t.Fatalf("status --json = %d %s", code, errs)
	}
	doc := decode(t, out)
	wantArrays(t, doc, "plugins", "unlisted")
	if doc["command"] != "omarchy" || doc["group"] != "plugins" || doc["verb"] != "status" ||
		doc["configured"] != true || doc["drift_count"] != float64(0) {
		t.Errorf("status doc = %v", doc)
	}

	code, out, errs = runPlugins(t, newPluginsRunner(""), "apply", "--json")
	if code != 0 {
		t.Fatalf("apply --json = %d %s", code, errs)
	}
	doc = decode(t, out)
	wantArrays(t, doc, "plan", "outcomes")

	code, out, errs = runPlugins(t, newPluginsRunner(""), "apply", "--json", "--dry-run")
	if code != 0 {
		t.Fatalf("apply --json --dry-run = %d %s", code, errs)
	}
	doc = decode(t, out)
	wantArrays(t, doc, "plan", "outcomes")
	if doc["dry_run"] != true {
		t.Errorf("dry-run doc = %v", doc)
	}

	code, out, errs = runPlugins(t, newPluginsRunner(shellJSON()), "export", "--json", "--dry-run")
	if code != 0 {
		t.Fatalf("export --json = %d %s", code, errs)
	}
	doc = decode(t, out)
	wantArrays(t, doc, "plugins", "dropped")
	if doc["count"] != float64(0) || doc["list_path"] != e.listPath() {
		t.Errorf("export doc = %v", doc)
	}

	// A failure is still one document, with an error.
	code, out, _ = runPlugins(t, newPluginsRunner(""), "export", "--json")
	doc = decode(t, out)
	if code != 1 || doc["error"] == nil {
		t.Errorf("failed export --json = %d %v", code, doc)
	}
}

func TestOmarchyPlugins_JSONWithPlugins(t *testing.T) {
	e := newPluginsEnv(t)
	head := e.install("alpha.widget", testPluginURL)
	e.writeList(
		omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: head, Enabled: true},
		omarchyplugins.Plugin{ID: "beta.widget", URL: testPluginURL2, Commit: unknownCommit},
	)
	code, out, _ := runPlugins(t, newPluginsRunner(shellJSON(shellEntry("alpha.widget", false))), "status", "--json")
	var doc struct {
		Plugins []struct {
			Plugin  omarchyplugins.Plugin `json:"plugin"`
			State   string                `json:"state"`
			Enabled *bool                 `json:"enabled"`
			Drifted bool                  `json:"drifted"`
		} `json:"plugins"`
		DriftCount int `json:"drift_count"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &doc) != nil || len(doc.Plugins) != 2 {
		t.Fatalf("status --json = %d %q", code, out)
	}
	if p := doc.Plugins[0]; p.Plugin.ID != "alpha.widget" || p.State != "ok" || p.Enabled == nil || *p.Enabled || !p.Drifted {
		t.Errorf("alpha = %+v", p)
	}
	if p := doc.Plugins[1]; p.State != "missing" || p.Enabled != nil || !p.Drifted {
		t.Errorf("beta = %+v", p)
	}
	if doc.DriftCount != 2 {
		t.Errorf("drift_count = %d, want 2", doc.DriftCount)
	}
}

// TestOmarchyPlugins_MultiLineErrorsStayOffKeyValueLines: an outcome's error or
// warning can span lines; it goes to stderr whole and never into a key=value
// line.
func TestOmarchyPlugins_MultiLineErrorsStayOffKeyValueLines(t *testing.T) {
	var out, errb bytes.Buffer
	env := omarchyEnv{stdout: &out, stderr: &errb, o: &omarchyOpts{}, group: omarchyGroupPlugins, verb: "apply"}
	outcomes := []omarchyplugins.Outcome{
		{ID: "a.widget", Action: omarchyplugins.ActionRefuse, Error: "line one\n  line two"},
		{ID: "b.widget", Action: omarchyplugins.ActionNone, Enabled: true, Warning: "warn one\nwarn two"},
	}
	doc := omarchyPluginsApplyDoc{Outcomes: outcomes, Failed: len(omarchyPluginsFailed(outcomes))}
	if err := omarchyPluginsEmit(env, doc, omarchyPluginsResultLines(doc)); err != nil {
		t.Fatal(err)
	}
	omarchyPluginsWriteNotes(env, outcomes)
	if !strings.Contains(out.String(), "omarchy.plugins.failed=1\n") {
		t.Errorf("no failure count:\n%s", out.String())
	}
	for _, line := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		if !strings.HasPrefix(line, "omarchy.") || strings.Contains(line, "line") || strings.Contains(line, "warn") {
			t.Errorf("stdout line %q carries error text", line)
		}
	}
	for _, want := range []string{"plugin a.widget: line one\n  line two", "warning: plugin b.widget: warn one\nwarn two"} {
		if !strings.Contains(errb.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, errb.String())
		}
	}
}

// TestOmarchyPlugins_HelpAndCompletions: the group is in the help text and in
// every generated completion script, with its verbs and the new flags.
func TestOmarchyPlugins_HelpAndCompletions(t *testing.T) {
	var help *commandHelp
	for i := range helpRegistry {
		if helpRegistry[i].name == "omarchy" {
			help = &helpRegistry[i]
		}
	}
	if help == nil {
		t.Fatal("no omarchy help entry")
	}
	for _, want := range []string{"plugins export", "plugins apply", "plugins status", "unsandboxed", "--prune", "--force"} {
		if !strings.Contains(help.long, want) {
			t.Errorf("omarchy help lacks %q", want)
		}
	}
	for _, verb := range omarchyPluginsVerbs {
		found := false
		for _, ex := range help.examples {
			found = found || strings.HasPrefix(ex, "dotf omarchy plugins "+verb)
		}
		if !found {
			t.Errorf("omarchy help has no example for plugins %s", verb)
		}
	}

	m := buildCompletionModel()
	verbs := strings.Join(omarchyPluginsVerbs, " ")
	bash := generateCompletion("bash", m)
	if !strings.Contains(bash, `plugins) COMPREPLY=( $(compgen -W "`+verbs+`"`) {
		t.Errorf("bash completion lacks the plugins verbs (%q)", verbs)
	}
	for _, flag := range []string{"--prune", "--force"} {
		if !strings.Contains(bash, flag) {
			t.Errorf("bash completion lacks %s", flag)
		}
	}
	if zsh := generateCompletion("zsh", m); !strings.Contains(zsh, "(plugins) compadd -- "+verbs) {
		t.Errorf("zsh completion lacks the plugins verbs (%q)", verbs)
	}
	if fish := generateCompletion("fish", m); !strings.Contains(fish, "-a '"+verbs+"' -d 'verb'") {
		t.Errorf("fish completion lacks the plugins verbs (%q)", verbs)
	}
}

// ---- doctor ----------------------------------------------------------------

func (e *pluginsEnv) engine(shell string) *omarchyplugins.Engine {
	return omarchyplugins.New(newPluginsRunner(shell), e.root, e.home)
}

func TestCheckOmarchyPlugins(t *testing.T) {
	omarchyHost := platform.Info{Omarchy: true}
	one := func(t *testing.T, rows []doctorCheck) doctorCheck {
		t.Helper()
		if len(rows) != 1 || rows[0].Category != "omarchy" || rows[0].Name != "plugins" {
			t.Fatalf("rows = %+v, want one omarchy.plugins row", rows)
		}
		if rows[0].Status == checkFail {
			t.Errorf("omarchy.plugins failed; it must only ever warn: %+v", rows[0])
		}
		return rows[0]
	}

	t.Run("absent off Omarchy, without an engine and without a list", func(t *testing.T) {
		e := newPluginsEnv(t)
		e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: unknownCommit})
		if rows := checkOmarchyPlugins(platform.Info{OS: platform.OSArch}, e.engine("")); rows != nil {
			t.Errorf("non-Omarchy host emitted %+v", rows)
		}
		if rows := checkOmarchyPlugins(omarchyHost, nil); rows != nil {
			t.Errorf("unknown repo root emitted %+v", rows)
		}
		if err := os.Remove(e.listPath()); err != nil {
			t.Fatal(err)
		}
		r := newPluginsRunner("")
		if rows := checkOmarchyPlugins(omarchyHost, omarchyplugins.New(r, e.root, e.home)); rows != nil {
			t.Errorf("no list emitted %+v", rows)
		}
		if len(r.calls) != 0 {
			t.Errorf("no list, yet commands ran: %v", r.calls)
		}
	})

	t.Run("ok when every plugin is at its pin", func(t *testing.T) {
		e := newPluginsEnv(t)
		var list []omarchyplugins.Plugin
		for _, id := range []string{"a.one", "b.two", "c.three"} {
			list = append(list, omarchyplugins.Plugin{ID: id, URL: testPluginURL, Commit: e.install(id, testPluginURL), Enabled: true})
		}
		e.writeList(list...)
		row := one(t, checkOmarchyPlugins(omarchyHost, e.engine(shellJSON(
			shellEntry("a.one", true), shellEntry("b.two", true), shellEntry("c.three", true)))))
		if row.Status != checkOK || !strings.Contains(row.Detail, "3 plugins") {
			t.Errorf("row = %+v, want ok with 3 plugins", row)
		}
	})

	t.Run("one plugin is singular", func(t *testing.T) {
		e := newPluginsEnv(t)
		e.writeList(omarchyplugins.Plugin{ID: "a.one", URL: testPluginURL, Commit: e.install("a.one", testPluginURL)})
		row := one(t, checkOmarchyPlugins(omarchyHost, e.engine("")))
		if row.Status != checkOK || row.Detail != "1 plugin" {
			t.Errorf("row = %+v, want ok with 1 plugin", row)
		}
	})

	t.Run("warn and apply for a missing plugin", func(t *testing.T) {
		e := newPluginsEnv(t)
		e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: unknownCommit})
		row := one(t, checkOmarchyPlugins(omarchyHost, e.engine("")))
		if row.Status != checkWarn || !strings.Contains(row.Remedy, "dotf omarchy plugins apply") {
			t.Errorf("row = %+v, want a warning with the apply remedy", row)
		}
		if len(row.Items) != 1 || row.Items[0].Name != "alpha.widget" || row.Items[0].Kind != "omarchy" {
			t.Errorf("items = %+v, want alpha.widget", row.Items)
		}
	})

	t.Run("warn and apply for a plugin the shell has off", func(t *testing.T) {
		e := newPluginsEnv(t)
		head := e.install("alpha.widget", testPluginURL)
		e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: head, Enabled: true})
		row := one(t, checkOmarchyPlugins(omarchyHost, e.engine(shellJSON(shellEntry("alpha.widget", false)))))
		if row.Status != checkWarn || !strings.Contains(row.Remedy, "dotf omarchy plugins apply") {
			t.Errorf("row = %+v, want a warning with the apply remedy", row)
		}
	})

	t.Run("warn and export for an unlisted plugin", func(t *testing.T) {
		e := newPluginsEnv(t)
		e.writeList(omarchyplugins.Plugin{ID: "a.one", URL: testPluginURL, Commit: e.install("a.one", testPluginURL)})
		e.install("zeta", testPluginURL2)
		row := one(t, checkOmarchyPlugins(omarchyHost, e.engine("")))
		if row.Status != checkWarn || !strings.Contains(row.Remedy, "dotf omarchy plugins export") ||
			strings.Contains(row.Remedy, "apply") {
			t.Errorf("row = %+v, want a warning with the export remedy only", row)
		}
		if !strings.Contains(row.Detail, "zeta") {
			t.Errorf("detail %q does not name the unlisted plugin", row.Detail)
		}
	})

	t.Run("warn and export for a plugin ahead of its pin", func(t *testing.T) {
		e := newPluginsEnv(t)
		pin := e.install("a.one", testPluginURL)
		e.commit("a.one")
		e.writeList(omarchyplugins.Plugin{ID: "a.one", URL: testPluginURL, Commit: pin})
		row := one(t, checkOmarchyPlugins(omarchyHost, e.engine("")))
		if row.Status != checkWarn || !strings.Contains(row.Remedy, "dotf omarchy plugins export") ||
			strings.Contains(row.Remedy, "apply") {
			t.Errorf("row = %+v, want a warning with the export remedy only", row)
		}
	})

	t.Run("warn with the error for an unreadable list", func(t *testing.T) {
		e := newPluginsEnv(t)
		if err := os.MkdirAll(filepath.Dir(e.listPath()), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.listPath(), []byte("{not json"), 0o644); err != nil {
			t.Fatal(err)
		}
		row := one(t, checkOmarchyPlugins(omarchyHost, e.engine("")))
		if row.Status != checkWarn || row.Detail == "" || row.Remedy == "" {
			t.Errorf("row = %+v, want a warning with a detail and a remedy", row)
		}
	})

	t.Run("never fetches or changes anything", func(t *testing.T) {
		e := newPluginsEnv(t)
		e.writeList(omarchyplugins.Plugin{ID: "alpha.widget", URL: testPluginURL, Commit: unknownCommit})
		e.install("alpha.widget", testPluginURL)
		r := newPluginsRunner("")
		checkOmarchyPlugins(omarchyHost, omarchyplugins.New(r, e.root, e.home))
		for _, bad := range []string{" fetch", " clone", " pull", " reset", " checkout", " merge", "plugin enable", "plugin add"} {
			if r.called(bad) {
				t.Errorf("doctor ran %q: %v", bad, r.calls)
			}
		}
	})
}
