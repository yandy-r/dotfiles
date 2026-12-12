package omarchythemes

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/gitpin"
)

// DefaultOmarchyPath is where Omarchy is installed when OMARCHY_PATH is unset.
const DefaultOmarchyPath = "/usr/share/omarchy"

// stagePrefix names the hidden folders installs are prepared in. They sit next
// to the themes folder, not in it: `omarchy theme list` shows every folder in
// it, hidden ones too. The parent is the same, so the final rename stays on one
// filesystem.
const stagePrefix = ".dotf-theme-stage-"

// Engine compares the theme list with a host and changes the host to match.
// Every subprocess goes through R, so tests can stand in for git and Omarchy.
type Engine struct {
	R exec.Runner
	// ListPath is <repo>/omarchy/themes.json.
	ListPath string
	// ThemesDir holds the user's themes, $HOME/.config/omarchy/themes: Omarchy
	// ignores XDG_CONFIG_HOME for themes, so this does too.
	ThemesDir string
	// StageDir is where installs are prepared: ThemesDir's parent.
	StageDir string
	// BuiltinDir holds the themes that ship with Omarchy, $OMARCHY_PATH/themes.
	BuiltinDir string
	// CurrentFile names the theme in use: Omarchy writes its folder name there.
	CurrentFile string
	// CheckURL vets list URLs; tests loosen it to clone local repositories.
	CheckURL URLCheck
}

// New returns an engine for the repo at repoRoot, the home directory home and
// the Omarchy install at omarchyPath (DefaultOmarchyPath when empty).
func New(r exec.Runner, repoRoot, home, omarchyPath string) *Engine {
	if omarchyPath == "" {
		omarchyPath = DefaultOmarchyPath
	}
	omarchyDir := filepath.Join(home, ".config", "omarchy")
	return &Engine{
		R:           r,
		ListPath:    filepath.Join(repoRoot, "omarchy", "themes.json"),
		ThemesDir:   filepath.Join(omarchyDir, "themes"),
		StageDir:    omarchyDir,
		BuiltinDir:  filepath.Join(omarchyPath, "themes"),
		CurrentFile: filepath.Join(home, ".local", "state", "omarchy", "current", "theme.name"),
		CheckURL:    gitpin.CheckURL,
	}
}

func (e *Engine) g() gitpin.Git { return gitpin.Git{R: e.R} }

func (e *Engine) git(dir string, args ...string) (string, error) {
	return e.g().Run(dir, args...)
}

// omarchy runs an Omarchy command for its effect; an error carries its stderr.
func (e *Engine) omarchy(args ...string) error {
	if _, err := e.R.Output("omarchy", args...); err != nil {
		return gitpin.CommandError(strings.Join(append([]string{"omarchy"}, args...), " "), err)
	}
	return nil
}

func (e *Engine) themeDir(name string) string { return filepath.Join(e.ThemesDir, name) }

// currentHere is the folder name of the theme in use, or empty when Omarchy
// has not recorded one.
func (e *Engine) currentHere() (string, error) {
	data, err := os.ReadFile(e.CurrentFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the current theme: %w", err)
	}
	return strings.TrimSpace(string(data)), nil
}

// builtinAvailable reports whether this Omarchy ships the built-in theme name.
func (e *Engine) builtinAvailable(name string) (bool, error) {
	info, err := os.Stat(filepath.Join(e.BuiltinDir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.IsDir(), nil
}

// userThemes lists the folders in the themes folder, sorted, split into git
// checkouts and the rest (symlinks and folders without .git: someone's own
// themes). Hidden entries are skipped.
func (e *Engine) userThemes() (gitNames, local []string, err error) {
	entries, err := os.ReadDir(e.ThemesDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, ent := range entries { // ReadDir sorts by name
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if ent.Type()&fs.ModeSymlink != 0 {
			local = append(local, name)
			continue
		}
		if !ent.IsDir() {
			continue
		}
		if _, err := os.Lstat(filepath.Join(e.ThemesDir, name, ".git")); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				local = append(local, name)
				continue
			}
			return nil, nil, err
		}
		gitNames = append(gitNames, name)
	}
	return gitNames, local, nil
}
