package omarchythemes

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	dexec "github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/gitpin"
)

// hostRunner runs env/git for real and answers `omarchy theme set|refresh`
// like Omarchy does for what this package reads: set writes the folder name to
// the current-theme file. Each omarchy call is recorded. Any other command
// fails the test, so code under test cannot reach for something the fake does
// not model.
type hostRunner struct {
	dexec.Runner
	t       *testing.T
	e       *Engine
	calls   []string
	failSet bool // `theme set` and `theme refresh` fail, as without a desktop session
	// hook, when set, sees every command before it runs (git with its env
	// prefix); an error fails the command.
	hook func(cmd string) error
}

func (h *hostRunner) Output(name string, args ...string) ([]byte, error) {
	cmd := strings.Join(append([]string{name}, args...), " ")
	if h.hook != nil {
		if err := h.hook(cmd); err != nil {
			return nil, err
		}
	}
	if name == "env" {
		return h.Runner.Output(name, args...)
	}
	h.t.Helper()
	if name != "omarchy" {
		h.t.Fatalf("unexpected command: %s", cmd)
	}
	h.calls = append(h.calls, cmd)
	switch {
	case len(args) == 3 && args[0] == "theme" && args[1] == "set":
		if h.failSet {
			return nil, errors.New("no desktop session")
		}
		if err := os.MkdirAll(filepath.Dir(h.e.CurrentFile), 0o755); err != nil {
			return nil, err
		}
		return nil, os.WriteFile(h.e.CurrentFile, []byte(args[2]+"\n"), 0o644)
	case cmd == "omarchy theme refresh":
		if h.failSet {
			return nil, errors.New("no desktop session")
		}
		return nil, nil
	}
	h.t.Fatalf("unexpected command: %s", cmd)
	return nil, nil
}

func (h *hostRunner) Run(name string, args ...string) error {
	_, err := h.Output(name, args...)
	return err
}

// newHost returns an engine over a temp home, repo and Omarchy install with
// the built-in themes tokyo-night and nord, plus the runner standing in for
// Omarchy. Git ignores the developer's configuration and the engine's
// CheckURL accepts local paths.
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
	for _, name := range gitpin.LocationVars {
		t.Setenv(name, "") // restores the original value afterwards
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}

	home, repo, omarchyPath := t.TempDir(), t.TempDir(), t.TempDir()
	for _, b := range []string{"tokyo-night", "nord"} {
		if err := os.MkdirAll(filepath.Join(omarchyPath, "themes", b), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h := &hostRunner{Runner: dexec.New(), t: t}
	e := New(h, repo, home, omarchyPath)
	e.CheckURL = func(string) error { return nil }
	h.e = e
	return e, h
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

// upstream creates a local theme repository with three commits, each changing
// colors.toml, and returns its path (used as the theme URL) and the commits
// oldest first.
func upstream(t *testing.T, name string) (url string, commits []string) {
	t.Helper()
	url = filepath.Join(t.TempDir(), "omarchy-"+name+"-theme")
	if err := os.MkdirAll(url, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, url, "init", "-q", "-b", "main")
	for n := 1; n <= 3; n++ {
		commits = append(commits, addCommit(t, url, n))
	}
	return url, commits
}

// addCommit makes one more commit in the repository at dir.
func addCommit(t *testing.T, dir string, n int) string {
	t.Helper()
	colors := fmt.Sprintf("accent = \"#%06x\"\n", n)
	if err := os.WriteFile(filepath.Join(dir, "colors.toml"), []byte(colors), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "colors.toml")
	gitIn(t, dir, "commit", "-q", "-m", fmt.Sprintf("commit %d", n))
	return gitIn(t, dir, "rev-parse", "HEAD")
}

// install clones url into the themes folder as name, then resets to commit.
func install(t *testing.T, e *Engine, name, url, commit string) {
	t.Helper()
	if err := os.MkdirAll(e.ThemesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := e.themeDir(name)
	if out, err := exec.Command("git", "clone", "-q", url, dir).CombinedOutput(); err != nil {
		t.Fatalf("clone %s: %v\n%s", url, err, out)
	}
	gitIn(t, dir, "reset", "-q", "--hard", commit)
}

// writeList writes l as the repo's theme list.
func writeList(t *testing.T, e *Engine, l List) {
	t.Helper()
	l.Version = listVersion
	data, err := l.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(e.ListPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.ListPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// setCurrent records name as the theme in use, as `omarchy theme set` does.
func setCurrent(t *testing.T, e *Engine, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(e.CurrentFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.CurrentFile, []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readCurrent(t *testing.T, e *Engine) string {
	t.Helper()
	name, err := e.currentHere()
	if err != nil {
		t.Fatal(err)
	}
	return name
}

func headOf(t *testing.T, e *Engine, name string) string {
	t.Helper()
	return gitIn(t, e.themeDir(name), "rev-parse", "HEAD")
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}
