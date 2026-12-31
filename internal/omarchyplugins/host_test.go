package omarchyplugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	dexec "github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/gitpin"
)

// hostRunner runs env/git for real and answers omarchy and omarchy-shell from
// an in-memory shell, recording each such call as one space-joined string. Any
// other command, or an omarchy subcommand it does not know, fails the test, so
// code under test cannot reach for something the fake does not model.
type hostRunner struct {
	dexec.Runner
	t          *testing.T
	pluginsDir string
	calls      []string
	shellUp    bool
	live       map[string]livePlugin
	invalid    map[string]bool // plugin ids `omarchy plugin validate` rejects
	scanDelay  int             // `plugin list` calls before a scanned plugin shows up
	ignorePut  bool            // `bar put` exits 0 without placing, as it does when the shell never settles
	// hook, when set, sees every command before it runs (git with its env
	// prefix); an error fails the command.
	hook func(cmd string) error

	scanPending bool
	scanWait    int
}

func isShellTool(name string) bool { return name == "omarchy" || name == "omarchy-shell" }

func (h *hostRunner) LookPath(name string) (string, error) {
	if isShellTool(name) {
		return "/usr/bin/" + name, nil
	}
	return h.Runner.LookPath(name)
}

func (h *hostRunner) Output(name string, args ...string) ([]byte, error) {
	if h.hook != nil {
		if err := h.hook(strings.Join(append([]string{name}, args...), " ")); err != nil {
			return nil, err
		}
	}
	if name == "env" {
		return h.Runner.Output(name, args...)
	}
	return h.answer(name, args...)
}

func (h *hostRunner) Run(name string, args ...string) error {
	if name == "env" {
		return h.Runner.Run(name, args...)
	}
	_, err := h.answer(name, args...)
	return err
}

func (h *hostRunner) RunDir(dir, name string, args ...string) error {
	if name == "env" {
		return h.Runner.RunDir(dir, name, args...)
	}
	_, err := h.answer(name, args...)
	return err
}

func (h *hostRunner) answer(name string, args ...string) ([]byte, error) {
	h.t.Helper()
	cmd := strings.Join(append([]string{name}, args...), " ")
	if !isShellTool(name) {
		h.t.Fatalf("unexpected command: %s", cmd)
	}
	h.calls = append(h.calls, cmd)
	if len(args) == 3 && args[0] == "plugin" && args[1] == "validate" { // needs no shell
		id, err := manifestID(args[2])
		if err != nil {
			return nil, err
		}
		if h.invalid[id] {
			return nil, fmt.Errorf("plugin %s is invalid", id)
		}
		return nil, nil
	}
	if !h.shellUp {
		return nil, errors.New("the shell is not running")
	}
	switch {
	case cmd == "omarchy plugin list --json":
		if h.scanPending {
			if h.scanWait == 0 {
				h.scan()
				h.scanPending = false
			} else {
				h.scanWait--
			}
		}
		out := make([]livePlugin, 0, len(h.live))
		for _, id := range sortedKeys(h.live) {
			out = append(out, h.live[id])
		}
		return json.Marshal(out)
	case len(args) == 3 && args[0] == "plugin" && args[1] == "enable":
		return nil, h.enable(args[2])
	case len(args) >= 3 && args[0] == "bar" && args[1] == "put":
		if h.ignorePut {
			return nil, nil
		}
		return nil, h.enable(args[2])
	case cmd == "omarchy-shell shell rescanPlugins":
		h.scanPending, h.scanWait = true, h.scanDelay
		return nil, nil
	case cmd == "omarchy-shell shell reloadPlugins":
		return nil, nil
	}
	h.t.Fatalf("unexpected command: %s", cmd)
	return nil, nil
}

func (h *hostRunner) enable(id string) error {
	p, ok := h.live[id]
	if !ok {
		return fmt.Errorf("unknown plugin %s", id)
	}
	p.Enabled = true
	h.live[id] = p
	return nil
}

// scan adds the plugins found in the plugins folder to live, disabled.
func (h *hostRunner) scan() {
	entries, _ := os.ReadDir(h.pluginsDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if _, known := h.live[e.Name()]; known {
			continue
		}
		m, err := readManifest(filepath.Join(h.pluginsDir, e.Name()))
		if err != nil {
			continue
		}
		h.live[e.Name()] = livePlugin{ID: e.Name(), Kinds: m.Kinds}
	}
}

// fakeManifest is the part of a manifest the fake shell looks at.
type fakeManifest struct {
	ID    string   `json:"id"`
	Kinds []string `json:"kinds"`
}

func readManifest(dir string) (fakeManifest, error) {
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return fakeManifest{}, err
	}
	var m fakeManifest
	return m, json.Unmarshal(data, &m)
}

func manifestID(dir string) (string, error) {
	m, err := readManifest(dir)
	return m.ID, err
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// newHost returns an engine over a temp home and repo whose git ignores the
// developer's configuration, plus the runner answering for the shell. The
// engine's CheckURL accepts local paths and its Sleep does nothing.
func newHost(t *testing.T) (*Engine, *hostRunner) {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	const gitCfg = "[user]\n\tname = Test\n\temail = test@example.test\n" +
		"[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n"
	if err := os.WriteFile(cfg, []byte(gitCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	clearGitLocation(t)

	home, repo := t.TempDir(), t.TempDir()
	h := &hostRunner{
		Runner:  dexec.New(),
		t:       t,
		shellUp: true,
		live:    map[string]livePlugin{},
		invalid: map[string]bool{},
	}
	e := New(h, repo, home)
	e.CheckURL = func(string) error { return nil }
	e.Sleep = func(time.Duration) {}
	h.pluginsDir = e.PluginsDir
	return e, h
}

// clearGitLocation unsets the variables that point git at a repository for the
// rest of the test: git sets them for hooks, and they win over -C.
func clearGitLocation(t *testing.T) {
	t.Helper()
	for _, name := range gitpin.LocationVars {
		t.Setenv(name, "") // restores the original value afterwards
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

// gitIn runs git for real in dir and returns trimmed stdout.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

// addCommit makes one more commit in the upstream repository at url.
func addCommit(t *testing.T, url, id string, n int) string {
	t.Helper()
	manifest := fmt.Sprintf(`{"schemaVersion": 1, "id": %q, "name": "%s %d", "kinds": ["bar-widget"]}`+"\n", id, id, n)
	if err := os.WriteFile(filepath.Join(url, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, url, "add", "manifest.json")
	gitIn(t, url, "commit", "-q", "-m", fmt.Sprintf("commit %d", n))
	return gitIn(t, url, "rev-parse", "HEAD")
}

// upstream creates a local repository with three commits, each carrying a
// valid manifest, and returns its path (used as the plugin URL) and the
// commits oldest first.
func upstream(t *testing.T, id string, kinds ...string) (url string, commits []string) {
	t.Helper()
	url = filepath.Join(t.TempDir(), "upstream-"+id)
	if err := os.MkdirAll(url, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, url, "init", "-q", "-b", "main")
	if len(kinds) == 0 {
		kinds = []string{"bar-widget"}
	}
	for n := 1; n <= 3; n++ {
		manifest := map[string]any{"schemaVersion": 1, "id": id, "name": fmt.Sprintf("%s %d", id, n), "kinds": kinds}
		data, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(url, "manifest.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, url, "add", "manifest.json")
		gitIn(t, url, "commit", "-q", "-m", fmt.Sprintf("commit %d", n))
		commits = append(commits, gitIn(t, url, "rev-parse", "HEAD"))
	}
	return url, commits
}

// install clones url into the plugins folder as id, then resets to commit.
func install(t *testing.T, e *Engine, id, url, commit string) {
	t.Helper()
	if err := os.MkdirAll(e.PluginsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.PluginsDir, id)
	cmd := exec.Command("git", "clone", "-q", url, dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("clone %s: %v\n%s", url, err, out)
	}
	gitIn(t, dir, "reset", "-q", "--hard", commit)
}
