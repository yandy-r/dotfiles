package omarchyplugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/yandy-r/dotfiles/internal/exec"
)

// Engine compares the plugin list with a host, and (in later layers) changes
// the host to match. Every subprocess goes through R, so tests can stand in
// for git and for the Omarchy shell.
type Engine struct {
	R exec.Runner
	// ListPath is <repo>/omarchy/plugins.json.
	ListPath string
	// PluginsDir and ShellJSON are under $HOME/.config/omarchy: Omarchy ignores
	// XDG_CONFIG_HOME for plugins, so this does too.
	PluginsDir string
	ShellJSON  string
	// CheckURL vets list URLs; tests loosen it to clone local repositories.
	CheckURL URLCheck
	// Sleep waits between polls of the shell; tests make it a no-op.
	Sleep func(time.Duration)
}

// New returns an engine for the repo at repoRoot and the home directory home.
func New(r exec.Runner, repoRoot, home string) *Engine {
	omarchyDir := filepath.Join(home, ".config", "omarchy")
	return &Engine{
		R:          r,
		ListPath:   filepath.Join(repoRoot, "omarchy", "plugins.json"),
		PluginsDir: filepath.Join(omarchyDir, "plugins"),
		ShellJSON:  filepath.Join(omarchyDir, "shell.json"),
		CheckURL:   CheckURL,
		Sleep:      time.Sleep,
	}
}

// gitLocationVars point git at a repository and win over -C. git sets them for
// its hooks, so dotf can inherit them.
var gitLocationVars = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_COMMON_DIR", "GIT_NAMESPACE"}

// git runs git in dir and returns its trimmed stdout. It never prompts: a
// credential or host-key question fails instead of hanging. It works on the
// repository in dir whatever the environment says. The error wraps
// the runner's (so exitCode still works) and carries git's stderr.
func (e *Engine) git(dir string, args ...string) (string, error) {
	out, err := e.gitRaw(dir, args...)
	return strings.TrimSpace(out), err
}

// gitRaw is git with stdout untouched, for -z lists: a file name may start
// with a space.
func (e *Engine) gitRaw(dir string, args ...string) (string, error) {
	var full []string
	for _, name := range gitLocationVars {
		full = append(full, "-u", name)
	}
	full = append(full, "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -oBatchMode=yes", "git", "-C", dir)
	full = append(full, args...)
	out, err := e.R.Output("env", full...)
	if err != nil {
		verb := "command"
		for _, a := range args {
			if !strings.HasPrefix(a, "-") {
				verb = a
				break
			}
		}
		return "", commandError("git "+verb, err)
	}
	return string(out), nil
}

// omarchy runs an Omarchy command for its effect; an error carries its stderr.
func (e *Engine) omarchy(name string, args ...string) error {
	if _, err := e.R.Output(name, args...); err != nil {
		return commandError(strings.Join(append([]string{name}, args...), " "), err)
	}
	return nil
}

// commandError wraps a runner error with what was run and, when the command
// said why it failed, its stderr.
func commandError(what string, err error) error {
	var ee *osexec.ExitError
	if errors.As(err, &ee) {
		if msg := strings.TrimSpace(string(ee.Stderr)); msg != "" {
			return fmt.Errorf("%s: %w: %s", what, err, msg)
		}
	}
	return fmt.Errorf("%s: %w", what, err)
}

// exitCode is the exit status of a failed command, or -1 when err is not
// about a command that ran and exited (it never started, for example).
func exitCode(err error) int {
	var ee *osexec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// livePlugin is what the running shell reports about one plugin.
type livePlugin struct {
	ID      string   `json:"id"`
	Kinds   []string `json:"kinds"`
	Enabled bool     `json:"enabled"`
}

// live asks the running shell for its plugins, keyed by id. It reports false
// when the shell cannot be asked, which is the normal state over SSH.
func (e *Engine) live() (map[string]livePlugin, bool) {
	out, err := e.R.Output("omarchy", "plugin", "list", "--json")
	if err != nil {
		return nil, false
	}
	var plugins []livePlugin
	if err := json.Unmarshal(out, &plugins); err != nil {
		return nil, false
	}
	m := make(map[string]livePlugin, len(plugins))
	for _, p := range plugins {
		m[p.ID] = p
	}
	return m, true
}

// layout reads the bar layout from shell.json: for each section, the ids of
// its widgets in order. Entries are objects with an "id" or plain id strings;
// anything else, including a null or empty id, is skipped. A missing file or no layout is empty, not an error.
func (e *Engine) layout() (map[string][]string, error) {
	data, err := os.ReadFile(e.ShellJSON)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string][]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", e.ShellJSON, err)
	}
	var doc struct {
		Bar struct {
			Layout map[string][]json.RawMessage `json:"layout"`
		} `json:"bar"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", e.ShellJSON, err)
	}
	out := make(map[string][]string, len(doc.Bar.Layout))
	for section, entries := range doc.Bar.Layout {
		ids := make([]string, 0, len(entries))
		for _, raw := range entries {
			var s string
			if json.Unmarshal(raw, &s) == nil { // JSON null also lands here, as ""
				if s != "" {
					ids = append(ids, s)
				}
				continue
			}
			var obj struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(raw, &obj) == nil && obj.ID != "" {
				ids = append(ids, obj.ID)
			}
		}
		out[section] = ids
	}
	return out, nil
}
