package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/omarchythemes"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// themesRunner runs env/git for real and answers `omarchy theme set|refresh`
// (set writes the current-theme file, as Omarchy does). Every other command
// fails, and every call is recorded.
type themesRunner struct {
	real    exec.Runner
	current string // the current-theme file `theme set` writes

	mu    sync.Mutex
	calls []string
}

func (r *themesRunner) record(name string, args []string) {
	r.mu.Lock()
	r.calls = append(r.calls, strings.Join(append([]string{name}, args...), " "))
	r.mu.Unlock()
}

func (r *themesRunner) omarchyCalls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, c := range r.calls {
		if strings.HasPrefix(c, "omarchy ") {
			out = append(out, c)
		}
	}
	return out
}

func (r *themesRunner) Output(name string, args ...string) ([]byte, error) {
	r.record(name, args)
	switch {
	case name == "env":
		return r.real.Output(name, args...)
	case name == "omarchy" && len(args) == 3 && args[0] == "theme" && args[1] == "set":
		if err := os.MkdirAll(filepath.Dir(r.current), 0o755); err != nil {
			return nil, err
		}
		return nil, os.WriteFile(r.current, []byte(args[2]+"\n"), 0o644)
	case name == "omarchy" && len(args) == 2 && args[0] == "theme" && args[1] == "refresh":
		return nil, nil
	}
	return nil, errors.New("themesRunner: unexpected command " + name)
}

func (r *themesRunner) LookPath(string) (string, error) { return "", errors.New("not found") }

func (r *themesRunner) Run(name string, args ...string) error {
	_, err := r.Output(name, args...)
	return err
}

func (r *themesRunner) RunDir(dir, name string, args ...string) error {
	r.record(name, args)
	if name == "env" {
		return r.real.RunDir(dir, name, args...)
	}
	return errors.New("themesRunner: unexpected command " + name)
}

// themesEnv is one themes test: a temp HOME, repo root and Omarchy install
// with the built-in theme nord, and an upstream theme repository.
type themesEnv struct {
	t       *testing.T
	home    string
	root    string
	builtin string
	url     string   // the upstream repository of the git theme "eva"
	commits []string // its commits, oldest first
}

func newThemesEnv(t *testing.T) *themesEnv {
	t.Helper()
	pe := newPluginsEnv(t) // HOME, DOTFILES_ROOT, git location vars, Omarchy detection
	omarchyPath := t.TempDir()
	if err := os.MkdirAll(filepath.Join(omarchyPath, "themes", "nord"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OMARCHY_PATH", omarchyPath)
	e := &themesEnv{t: t, home: pe.home, root: pe.root, builtin: filepath.Join(omarchyPath, "themes")}

	e.url = filepath.Join(t.TempDir(), "omarchy-eva-theme")
	if err := os.MkdirAll(e.url, 0o755); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, e.url, "init", "-q", "-b", "main")
	for i := 0; i < 2; i++ {
		if err := os.WriteFile(filepath.Join(e.url, "colors.toml"), []byte{byte('a' + i)}, 0o644); err != nil {
			t.Fatal(err)
		}
		gitCmd(t, e.url, "add", ".")
		gitCmd(t, e.url, "commit", "-q", "-m", "c")
		e.commits = append(e.commits, gitCmd(t, e.url, "rev-parse", "HEAD"))
	}
	return e
}

func (e *themesEnv) runner() *themesRunner {
	return &themesRunner{real: exec.New(), current: e.currentFile()}
}

func (e *themesEnv) listPath() string { return filepath.Join(e.root, "omarchy", "themes.json") }
func (e *themesEnv) themesDir() string {
	return filepath.Join(e.home, ".config", "omarchy", "themes")
}
func (e *themesEnv) currentFile() string {
	return filepath.Join(e.home, ".local", "state", "omarchy", "current", "theme.name")
}

func (e *themesEnv) setCurrent(name string) {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Dir(e.currentFile()), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(e.currentFile(), []byte(name+"\n"), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *themesEnv) current() string {
	e.t.Helper()
	data, _ := os.ReadFile(e.currentFile())
	return strings.TrimSpace(string(data))
}

// writeList writes the repo's theme list with the given current theme.
func (e *themesEnv) writeList(current string, themes ...omarchythemes.Theme) {
	e.t.Helper()
	data, err := omarchythemes.List{Version: 1, Current: current, Themes: themes}.Encode()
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

// installEva clones the upstream into the themes folder at commit i, with an
// https origin so the production URL check accepts it.
func (e *themesEnv) installEva(i int) string {
	e.t.Helper()
	dir := filepath.Join(e.themesDir(), "eva")
	if err := os.MkdirAll(e.themesDir(), 0o755); err != nil {
		e.t.Fatal(err)
	}
	gitCmd(e.t, e.themesDir(), "clone", "-q", e.url, dir)
	gitCmd(e.t, dir, "reset", "-q", "--hard", e.commits[i])
	gitCmd(e.t, dir, "remote", "set-url", "origin", testThemeURL)
	return dir
}

const testThemeURL = "https://example.com/acme/omarchy-eva-theme.git"

func (e *themesEnv) eva(i int) omarchythemes.Theme {
	return omarchythemes.Theme{Name: "eva", URL: testThemeURL, Commit: e.commits[i]}
}

func runThemes(t *testing.T, r exec.Runner, args ...string) (int, string, string) {
	t.Helper()
	return omarchyRunRaw(t, r, append([]string{omarchyGroupThemes}, args...)...)
}

func TestOmarchyThemes_Usage(t *testing.T) {
	e := newThemesEnv(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"themes"}, "omarchy themes requires a verb; available: export, apply, status"},
		{[]string{"themes", "bogus"}, `unknown omarchy themes verb "bogus"`},
		{[]string{"themes", "status", "extra"}, "omarchy themes status takes no arguments, got 1"},
		{[]string{"themes", "apply", "extra"}, "takes no arguments"},
		{[]string{"themes", "status", "--dry-run"}, `--dry-run does not apply to "dotf omarchy themes status"`},
		{[]string{"themes", "export", "--set-current"}, `--set-current does not apply`},
		{[]string{"themes", "export", "--yes"}, `--yes does not apply`},
		{[]string{"themes", "export", "--force"}, `--force does not apply`},
		{[]string{"themes", "apply", "--prune"}, `--prune does not apply`},
		{[]string{"themes", "apply", "--path", "x"}, `--path does not apply`},
		{[]string{"plugins", "apply", "--set-current"}, `--set-current does not apply to "dotf omarchy plugins apply"`},
		{[]string{"ss", "status", "--set-current"}, `--set-current does not apply`},
		{nil, "available: screenshot (ss), plugins, themes"},
	} {
		code, _, errs := omarchyRunRaw(t, e.runner(), tc.args...)
		if code != 2 || !strings.Contains(errs, tc.want) {
			t.Errorf("omarchy %v = %d %q, want 2 + %q", tc.args, code, errs, tc.want)
		}
	}
}

func TestOmarchyThemes_NotOmarchyAndNoRoot(t *testing.T) {
	omarchyTestEnv(t, false)
	code, out, errs := runThemes(t, &themesRunner{real: exec.New()}, "status", "--json")
	if code != 1 || !strings.Contains(errs, "not an Omarchy host") || !strings.Contains(out, `"group": "themes"`) {
		t.Errorf("not omarchy: %d %q %q", code, out, errs)
	}

	newThemesEnv(t)
	t.Setenv("DOTFILES_ROOT", "")
	t.Chdir(t.TempDir())
	if code, _, errs := runThemes(t, &themesRunner{real: exec.New()}, "status"); code != 1 || !strings.Contains(errs, "repo root") {
		t.Errorf("no root: %d %q", code, errs)
	}
}

func TestOmarchyThemes_StatusNoList(t *testing.T) {
	e := newThemesEnv(t)
	code, out, errs := runThemes(t, e.runner(), "status")
	if code != 0 || !strings.Contains(out, "omarchy.themes.configured=false") || !strings.Contains(errs, "themes export") {
		t.Errorf("status: %d %q %q", code, out, errs)
	}
}

func TestOmarchyThemes_StatusOutput(t *testing.T) {
	e := newThemesEnv(t)
	e.installEva(0)
	e.setCurrent("nord")
	e.writeList("eva", e.eva(1), omarchythemes.Theme{Name: "nord", Builtin: true})

	code, out, errs := runThemes(t, e.runner(), "status")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	for _, want := range []string{
		"omarchy.themes.configured=true",
		"omarchy.theme=eva source=git state=behind",
		"omarchy.theme=nord source=builtin state=ok",
		"omarchy.themes.current=eva",
		"omarchy.themes.current.here=nord",
		"omarchy.themes.drift.count=2",
	} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	for _, want := range []string{"2 drift item(s)", "to fix: run `dotf omarchy themes apply`", "--set-current"} {
		if !strings.Contains(errs, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errs)
		}
	}

	code, out, _ = runThemes(t, e.runner(), "status", "--json")
	var doc struct {
		Group          string `json:"group"`
		Configured     bool   `json:"configured"`
		CurrentDrifted bool   `json:"current_drifted"`
		DriftCount     int    `json:"drift_count"`
		Themes         []struct {
			State   string `json:"state"`
			Drifted bool   `json:"drifted"`
		} `json:"themes"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != 0 {
		t.Fatalf("json: %v %d\n%s", err, code, out)
	}
	if doc.Group != "themes" || !doc.Configured || !doc.CurrentDrifted || doc.DriftCount != 2 || len(doc.Themes) != 2 || !doc.Themes[0].Drifted {
		t.Errorf("doc = %+v", doc)
	}
}

func TestOmarchyThemes_ApplyNoList(t *testing.T) {
	e := newThemesEnv(t)
	if code, _, errs := runThemes(t, e.runner(), "apply", "--yes"); code != 1 || !strings.Contains(errs, "themes export") {
		t.Errorf("%d %q", code, errs)
	}
}

func TestOmarchyThemes_ApplyRefusesWithoutYes(t *testing.T) {
	e := newThemesEnv(t)
	dir := e.installEva(0)
	e.writeList("", e.eva(1))
	r := e.runner()
	code, out, errs := runThemes(t, r, "apply")
	if code != 1 || !strings.Contains(errs, "without --yes") || !strings.Contains(errs, "omarchy.theme.plan=eva source=git url="+testThemeURL) {
		t.Errorf("%d %q %q", code, out, errs)
	}
	if head := gitCmd(t, dir, "rev-parse", "HEAD"); head != e.commits[0] {
		t.Error("apply moved the theme without confirmation")
	}
}

func TestOmarchyThemes_ApplyDryRun(t *testing.T) {
	e := newThemesEnv(t)
	dir := e.installEva(0)
	e.setCurrent("nord")
	e.writeList("eva", e.eva(1), omarchythemes.Theme{Name: "nord", Builtin: true}, omarchythemes.Theme{Name: "gone", Builtin: true})
	r := e.runner()
	code, out, errs := runThemes(t, r, "apply", "--dry-run", "--set-current")
	if code != 1 || !strings.HasPrefix(out, "dry-run=true\n") {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	for _, want := range []string{
		"omarchy.theme.plan=eva source=git url=" + testThemeURL + " commit=" + e.commits[1] + " action=update",
		"omarchy.theme.plan=nord source=builtin action=none",
		"omarchy.theme.plan=gone source=builtin action=refuse",
		"omarchy.themes.current.plan=eva here=nord action=set",
	} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errs, "1 theme(s) cannot be applied: gone") || !strings.Contains(errs, "switches the desktop from nord to eva") {
		t.Errorf("stderr:\n%s", errs)
	}
	if gitCmd(t, dir, "rev-parse", "HEAD") != e.commits[0] || e.current() != "nord" || len(r.omarchyCalls()) != 0 {
		t.Error("a dry run changed something")
	}
}

func TestOmarchyThemes_ApplyYes(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCurr   string
		wantCalls  string
		wantResult string
	}{
		{"without --set-current", []string{"apply", "--yes"}, "nord", "",
			"omarchy.themes.current.result=eva action=skip ok=true"},
		{"with --set-current", []string{"apply", "--yes", "--set-current"}, "eva", "omarchy theme set eva",
			"omarchy.themes.current.result=eva action=set ok=true"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newThemesEnv(t)
			dir := e.installEva(0)
			e.setCurrent("nord")
			e.writeList("eva", e.eva(1), omarchythemes.Theme{Name: "nord", Builtin: true})
			r := e.runner()
			code, out, errs := runThemes(t, r, tt.args...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, errs)
			}
			for _, want := range []string{"omarchy.theme.result=eva action=update ok=true", tt.wantResult, "omarchy.themes.failed=0"} {
				if !strings.Contains(out, want+"\n") {
					t.Errorf("stdout lacks %q:\n%s", want, out)
				}
			}
			if gitCmd(t, dir, "rev-parse", "HEAD") != e.commits[1] {
				t.Error("eva not at its pin")
			}
			if e.current() != tt.wantCurr || strings.Join(r.omarchyCalls(), ";") != tt.wantCalls {
				t.Errorf("current %q, calls %v", e.current(), r.omarchyCalls())
			}

			// Run again: nothing left to do, no prompt needed.
			code, _, errs = runThemes(t, r, "apply")
			if tt.wantCurr == "eva" && (code != 0 || !strings.Contains(errs, "already up to date")) {
				t.Errorf("second run: %d %q", code, errs)
			}
		})
	}
}

func TestOmarchyThemes_ApplyFailureExits1(t *testing.T) {
	e := newThemesEnv(t)
	dir := e.installEva(0)
	if err := os.WriteFile(filepath.Join(dir, "colors.toml"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.writeList("", e.eva(1))
	code, out, errs := runThemes(t, e.runner(), "apply", "--yes", "--force")
	if code != 1 || !strings.Contains(out, "omarchy.theme.result=eva action=refuse ok=false") || !strings.Contains(errs, "local changes") {
		t.Errorf("%d %q %q", code, out, errs)
	}
}

func TestOmarchyThemes_Export(t *testing.T) {
	e := newThemesEnv(t)
	dir := e.installEva(1)
	gitCmd(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD") // pushed
	if err := os.MkdirAll(filepath.Join(e.themesDir(), "mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.setCurrent("nord")

	code, out, errs := runThemes(t, e.runner(), "export", "--dry-run")
	if code != 0 || !strings.HasPrefix(out, "dry-run=true\n") || !strings.Contains(out, `"current": "nord"`) {
		t.Fatalf("dry run: %d %q %q", code, out, errs)
	}
	if _, err := os.Stat(e.listPath()); err == nil {
		t.Fatal("dry run wrote the list")
	}

	code, out, errs = runThemes(t, e.runner(), "export")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	for _, want := range []string{"omarchy.themes.count=2", "omarchy.themes.current=nord", "omarchy.themes.changed=true", "omarchy.themes.local=mine"} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errs, "not recorded, no git source: mine") || !strings.Contains(errs, "commit it") {
		t.Errorf("stderr:\n%s", errs)
	}
	l, _, err := omarchythemes.LoadList(e.listPath(), nil)
	if err != nil || len(l.Themes) != 2 || l.Themes[0].Commit != e.commits[1] || !l.Themes[1].Builtin {
		t.Errorf("list = %+v, %v", l, err)
	}

	// Clean afterwards.
	code, out, _ = runThemes(t, e.runner(), "status")
	if code != 0 || !strings.Contains(out, "omarchy.themes.drift.count=0") {
		t.Errorf("status after export: %d\n%s", code, out)
	}
}

func TestOmarchyThemes_ExportRefusalJSON(t *testing.T) {
	e := newThemesEnv(t)
	// Its commit is on no branch of origin, and the fetch to check again fails.
	dir := e.installEva(1)
	gitCmd(t, dir, "update-ref", "-d", "refs/remotes/origin/main")
	gitCmd(t, dir, "remote", "set-url", "origin", "https://127.0.0.1:1/x.git")
	code, out, errs := runThemes(t, e.runner(), "export", "--json")
	var doc struct {
		Error string `json:"error"`
	}
	if code != 1 || json.Unmarshal([]byte(out), &doc) != nil || !strings.Contains(doc.Error, "export refused") || !strings.Contains(errs, "theme eva") {
		t.Errorf("%d %q %q", code, out, errs)
	}
}

func TestOmarchyThemes_HelpAndCompletion(t *testing.T) {
	var out strings.Builder
	if code := runHelp([]string{"omarchy"}, &out, &out); code != 0 {
		t.Fatalf("help exit %d", code)
	}
	for _, want := range []string{"themes", "--set-current", "omarchy/themes.json", "dotf omarchy themes apply --set-current"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help lacks %q", want)
		}
	}
	sub := completionOmarchySub()
	if strings.Join(sub["themes"], " ") != "export apply status" {
		t.Errorf("completion verbs for themes = %v", sub["themes"])
	}
}

func TestCheckOmarchyThemes(t *testing.T) {
	tests := []struct {
		name       string
		omarchy    bool
		noList     bool
		setup      func(e *themesEnv)
		wantRows   int
		wantStatus checkStatus
		wantDetail string
	}{
		{"off omarchy", false, false, nil, 0, "", ""},
		{"no list", true, true, nil, 0, "", ""},
		{"clean", true, false, func(e *themesEnv) { e.installEva(1); e.setCurrent("eva") }, 1, checkOK, "1 theme; current eva"},
		{"behind", true, false, func(e *themesEnv) { e.installEva(0); e.setCurrent("eva") }, 1, checkWarn, "1 of 1 listed theme(s) differ"},
		{"other current", true, false, func(e *themesEnv) { e.installEva(1); e.setCurrent("nord") }, 1, checkWarn, "current theme is nord, the list has eva"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newThemesEnv(t)
			if !tt.noList {
				e.writeList("eva", e.eva(1))
			}
			if tt.setup != nil {
				tt.setup(e)
			}
			eng := omarchyThemesEngine(e.runner(), e.root, e.home, filepath.Dir(e.builtin))
			rows := checkOmarchyThemes(platform.Info{Omarchy: tt.omarchy}, eng)
			if len(rows) != tt.wantRows {
				t.Fatalf("rows = %+v", rows)
			}
			if tt.wantRows == 0 {
				return
			}
			if rows[0].Status != tt.wantStatus || !strings.Contains(rows[0].Detail, tt.wantDetail) || rows[0].Name != "themes" {
				t.Errorf("row = %+v", rows[0])
			}
			if tt.wantStatus == checkWarn && rows[0].Remedy == "" {
				t.Error("a warning without a remedy")
			}
		})
	}
	if rows := checkOmarchyThemes(platform.Info{Omarchy: true}, nil); rows != nil {
		t.Errorf("nil engine: %+v", rows)
	}
}
