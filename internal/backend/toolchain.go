package backend

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// toolchainBackend installs packages via language toolchain managers: cargo,
// npm, go (go install), uv (uv tool, with a pipx fallback) and mise (mise use
// into a dotf-owned conf.d fragment). Every command is a literal argv run as
// the current user; this backend never invokes sudo.
type toolchainBackend struct {
	r exec.Runner
	// home resolves $HOME (os.UserHomeDir); mise runs from it so a project
	// mise.toml in dotf's working directory can never capture the change.
	home func() (string, error)
	// getenv reads the environment (os.Getenv) for the mise config dir.
	getenv func(string) string
}

// newToolchainBackend returns a Backend that provisions toolchain packages via r.
func newToolchainBackend(r exec.Runner) Backend {
	return &toolchainBackend{r: r, home: os.UserHomeDir, getenv: os.Getenv}
}

// UnknownToolError is returned when pkg.Tool is not a supported toolchain manager.
type UnknownToolError struct {
	// Tool is the manifest Package.Tool value that has no registered installer.
	Tool string
}

// Error implements the error interface.
func (e *UnknownToolError) Error() string {
	return fmt.Sprintf("backend: unknown toolchain tool %q", e.Tool)
}

// MissingToolchainError is returned when no executor for a toolchain tool is
// on PATH (e.g. neither uv nor pipx for tool = "uv").
type MissingToolchainError struct {
	// Tool is the manifest Package.Tool value.
	Tool string
	// Tried lists the executables looked up on PATH, in preference order.
	Tried []string
}

// Error implements the error interface.
func (e *MissingToolchainError) Error() string {
	return fmt.Sprintf("backend: no executor for toolchain tool %q on PATH (tried %s)", e.Tool, strings.Join(e.Tried, ", "))
}

// supportedToolchainTools is the set of tools this backend can execute. It must
// cover manifest.ToolchainTools (TestToolchain_CoversManifestTools).
var supportedToolchainTools = map[string]bool{"cargo": true, "npm": true, "go": true, "uv": true, "mise": true}

// toolchainRuntimes maps a mise-provided toolchain executable to the mise
// runtime that ships it, for ensureRuntime. cargo (rustup) and uv (its own
// github-release package) are not mise runtimes.
var toolchainRuntimes = map[string]string{"npm": "node", "go": "go"}

// miseFragmentName is the dotf-owned mise config fragment. It loads before
// config.toml, so a repo pin always wins over it.
const miseFragmentName = "dotf-managed.toml"

// installName returns the identifier passed to the toolchain command: Names[Tool]
// when the manifest supplies one (crate, npm package, Go import path, PyPI
// project, mise tool id), otherwise Name.
func installName(pkg manifest.Package) string {
	if name, ok := pkg.Names[pkg.Tool]; ok && name != "" {
		return name
	}
	return pkg.Name
}

// toolchainCmd is one literal command: argv plus an optional working directory.
type toolchainCmd struct {
	dir  string
	cmd  string
	args []string
}

// command builds the argv for action on pkg. go remove is not a command (see
// removeGoBinary) and is handled by the caller.
func (b *toolchainBackend) command(action Action, pkg manifest.Package) (toolchainCmd, error) {
	name := installName(pkg)
	switch pkg.Tool {
	case "cargo":
		switch action {
		case ActionUpdate:
			return toolchainCmd{cmd: "cargo", args: []string{"install", "--force", name}}, nil
		case ActionRemove:
			return toolchainCmd{cmd: "cargo", args: []string{"uninstall", name}}, nil
		default:
			return toolchainCmd{cmd: "cargo", args: []string{"install", name}}, nil
		}
	case "npm":
		switch action {
		case ActionUpdate:
			return toolchainCmd{cmd: "npm", args: []string{"update", "-g", name}}, nil
		case ActionRemove:
			return toolchainCmd{cmd: "npm", args: []string{"uninstall", "-g", name}}, nil
		default:
			return toolchainCmd{cmd: "npm", args: []string{"install", "-g", name}}, nil
		}
	case "go":
		// Update re-runs the install: a pinned tag reinstalls the pin, no tag
		// moves to latest.
		return toolchainCmd{cmd: "go", args: []string{"install", name + "@" + versionOr(pkg.Tag, "latest")}}, nil
	case "uv":
		return b.uvCommand(action, pkg, name)
	case "mise":
		return b.miseCommand(action, pkg, name)
	default:
		return toolchainCmd{}, &UnknownToolError{Tool: pkg.Tool}
	}
}

// uvCommand builds the uv (or pipx fallback) argv. A pinned update reinstalls
// the exact spec: `uv tool upgrade` is a no-op on a pin, and `pipx upgrade`
// would break it.
func (b *toolchainBackend) uvCommand(action Action, pkg manifest.Package, name string) (toolchainCmd, error) {
	exe, err := b.pythonExecutor()
	if err != nil {
		return toolchainCmd{}, err
	}
	spec := name
	if pkg.Tag != "" {
		spec = name + "==" + pkg.Tag
	}
	uv := exe == "uv"
	var args []string
	switch {
	case action == ActionRemove && uv:
		args = []string{"tool", "uninstall", name}
	case action == ActionRemove:
		args = []string{"uninstall", name}
	case action == ActionUpdate && pkg.Tag == "" && uv:
		args = []string{"tool", "upgrade", name}
	case action == ActionUpdate && pkg.Tag == "":
		args = []string{"upgrade", name}
	case action == ActionUpdate && !uv:
		args = []string{"install", "--force", spec}
	case uv:
		args = []string{"tool", "install", spec}
	default:
		args = []string{"install", spec}
	}
	return toolchainCmd{cmd: exe, args: args}, nil
}

// pythonExecutor picks the PyPI tool installer: uv when on PATH, else pipx,
// else a *MissingToolchainError.
func (b *toolchainBackend) pythonExecutor() (string, error) {
	tried := []string{"uv", "pipx"}
	for _, exe := range tried {
		if _, err := b.r.LookPath(exe); err == nil {
			return exe, nil
		}
	}
	return "", &MissingToolchainError{Tool: "uv", Tried: tried}
}

// miseCommand builds the mise argv. Installs and pinned updates record the tool
// in the dotf-owned fragment (`mise use --path`), never the repo-tracked
// config.toml (`mise use -g` would rewrite it); remove edits only the fragment.
// Every call runs from $HOME.
func (b *toolchainBackend) miseCommand(action Action, pkg manifest.Package, id string) (toolchainCmd, error) {
	home, err := b.home()
	if err != nil {
		return toolchainCmd{}, fmt.Errorf("resolve home directory: %w", err)
	}
	if action == ActionUpdate && pkg.Tag == "" {
		return toolchainCmd{dir: home, cmd: "mise", args: []string{"upgrade", "--yes", id}}, nil
	}
	fragment, err := b.miseFragmentPath(home)
	if err != nil {
		return toolchainCmd{}, err
	}
	if action == ActionRemove {
		return toolchainCmd{dir: home, cmd: "mise", args: []string{"unuse", "--yes", "--path", fragment, id}}, nil
	}
	if err := os.MkdirAll(filepath.Dir(fragment), 0o755); err != nil {
		return toolchainCmd{}, fmt.Errorf("create mise conf.d: %w", err)
	}
	return toolchainCmd{dir: home, cmd: "mise", args: []string{"use", "--yes", "--path", fragment, id + "@" + versionOr(pkg.Tag, "latest")}}, nil
}

// miseFragmentPath returns <mise config dir>/conf.d/dotf-managed.toml, where the
// config dir is $MISE_CONFIG_DIR, else $XDG_CONFIG_HOME/mise, else
// $HOME/.config/mise. Relative env values are ignored.
func (b *toolchainBackend) miseFragmentPath(home string) (string, error) {
	dir := filepath.Join(home, ".config", "mise")
	if v := b.getenv("XDG_CONFIG_HOME"); filepath.IsAbs(v) {
		dir = filepath.Join(v, "mise")
	}
	if v := b.getenv("MISE_CONFIG_DIR"); filepath.IsAbs(v) {
		dir = v
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("mise config dir %q is not absolute", dir)
	}
	return filepath.Join(filepath.Clean(dir), "conf.d", miseFragmentName), nil
}

// versionOr returns tag, or fallback when it is empty.
func versionOr(tag, fallback string) string {
	if tag == "" {
		return fallback
	}
	return tag
}

// goMajorSuffix matches a Go module major-version path element (v2, v3, ...).
var goMajorSuffix = regexp.MustCompile(`^v[0-9]+$`)

// goBareBinary bounds a derived/overridden go binary name to a plain filename.
var goBareBinary = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// goBinaryName returns the executable `go install` produces for pkg: Binary when
// set, else the import path's last element (the one before it when the last is
// a /vN major-version suffix).
func goBinaryName(pkg manifest.Package) (string, error) {
	name := pkg.Binary
	if name == "" {
		parts := strings.Split(installName(pkg), "/")
		name = parts[len(parts)-1]
		if goMajorSuffix.MatchString(name) && len(parts) > 1 {
			name = parts[len(parts)-2]
		}
	}
	if !goBareBinary.MatchString(name) {
		return "", fmt.Errorf("go binary name %q is not a bare filename", name)
	}
	return name, nil
}

// removeGoBinary deletes the binary `go install` placed: <GOBIN>/<binary><GOEXE>,
// with GOBIN falling back to the first GOPATH entry's bin. Go has no uninstall,
// so this is file-scoped: a missing target is already absent (nil), a regular
// file or symlink is removed, and anything else (a directory) is refused.
func (b *toolchainBackend) removeGoBinary(pkg manifest.Package) error {
	bin, err := goBinaryName(pkg)
	if err != nil {
		return err
	}
	out, err := b.r.Output("go", "env", "GOBIN", "GOPATH", "GOEXE")
	if err != nil {
		return fmt.Errorf("go env: %w", err)
	}
	lines := strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")
	for len(lines) < 3 {
		lines = append(lines, "")
	}
	gobin, gopath, goexe := strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1]), strings.TrimSpace(lines[2])
	dir := gobin
	if dir == "" {
		if first := filepath.SplitList(gopath); len(first) > 0 && first[0] != "" {
			dir = filepath.Join(first[0], "bin")
		}
	}
	if dir == "" || !filepath.IsAbs(dir) {
		return fmt.Errorf("go bin dir %q (GOBIN=%q GOPATH=%q) is not an absolute path; nothing removed", dir, gobin, gopath)
	}
	target := filepath.Join(filepath.Clean(dir), bin+goexe)

	fi, err := os.Lstat(target)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("stat %q: %w", target, err)
	case !fi.Mode().IsRegular() && fi.Mode()&os.ModeSymlink == 0:
		return fmt.Errorf("refusing to remove %q: not a regular file or symlink", target)
	}
	if err := os.Remove(target); err != nil {
		return fmt.Errorf("remove %q: %w", target, err)
	}
	return nil
}

// ensureRuntime installs a missing mise-provided toolchain executable (npm ->
// node, go -> go) at the version the mise config requests — `mise install`
// never writes config. It covers a converged host whose mise package never
// re-runs its installer. Best-effort: on failure the real command fails with a
// clear error.
func (b *toolchainBackend) ensureRuntime(tool string) {
	runtime, ok := toolchainRuntimes[tool]
	if !ok {
		return
	}
	if _, err := b.r.LookPath(tool); err == nil {
		return
	}
	if _, err := b.r.LookPath("mise"); err != nil {
		return
	}
	home, err := b.home()
	if err != nil {
		return
	}
	_ = b.r.RunDir(home, "mise", "install", "--yes", runtime)
	_ = b.r.Run("mise", "reshim")
}

// reshim regenerates the mise shims after a toolchain package changes.
//
// When the toolchain manager is itself provided by mise (node/npm are declared
// in mise/config.toml), `npm install -g` drops its executable into the version's
// own bin dir — ~/.local/share/mise/installs/node/<v>/bin — which is NOT on
// PATH. Only the shim directory is, and mise creates a shim per binary at
// reshim time. Without this the package installs successfully yet never resolves
// on PATH, so Installed() keeps reporting it missing and every run reinstalls it.
//
// Best-effort by design: no mise on PATH means nothing to reshim, and a reshim
// failure must not fail an install that already succeeded. `mise reshim` is
// idempotent and harmless for a non-mise toolchain (e.g. rustup's cargo).
func (b *toolchainBackend) reshim() {
	if _, err := b.r.LookPath("mise"); err != nil {
		return
	}
	_ = b.r.Run("mise", "reshim")
}

// perform runs action for pkg, then reshims.
func (b *toolchainBackend) perform(action Action, pkg manifest.Package) error {
	if !supportedToolchainTools[pkg.Tool] {
		return &UnknownToolError{Tool: pkg.Tool}
	}
	b.ensureRuntime(pkg.Tool)

	if pkg.Tool == "go" && action == ActionRemove {
		if err := b.removeGoBinary(pkg); err != nil {
			return fmt.Errorf("toolchain remove %q via go: %w", installName(pkg), err)
		}
		b.reshim()
		return nil
	}

	c, err := b.command(action, pkg)
	if err != nil {
		return err
	}
	if c.dir != "" {
		err = b.r.RunDir(c.dir, c.cmd, c.args...)
	} else {
		err = b.r.Run(c.cmd, c.args...)
	}
	if err != nil {
		return fmt.Errorf("toolchain %s %q via %s: %w", action, installName(pkg), c.cmd, err)
	}
	b.reshim()
	return nil
}

// Install runs the toolchain manager install command for pkg.
func (b *toolchainBackend) Install(pkg manifest.Package, _ platform.Info) error {
	return b.perform(ActionInstall, pkg)
}

// Update updates the toolchain package in place (cargo install --force, npm
// update -g, a go/uv/mise reinstall of the pinned tag, or an upgrade to latest
// when unpinned).
func (b *toolchainBackend) Update(pkg manifest.Package, _ platform.Info) error {
	return b.perform(ActionUpdate, pkg)
}

// Remove removes the toolchain package (cargo uninstall, npm uninstall -g, the
// go-installed binary, uv/pipx uninstall, or mise unuse of the fragment entry).
func (b *toolchainBackend) Remove(pkg manifest.Package, _ platform.Info) error {
	return b.perform(ActionRemove, pkg)
}

// Installed reports whether the package is present. An unknown tool is a typed
// error (surfacing a misconfigured manifest). Otherwise it honors an explicit
// Provides/InstalledWhen probe, falling back to a PATH lookup of pkg.Name — the
// binary name — not installName's install identifier, which can differ (crate
// "ripgrep" installs binary "rg").
func (b *toolchainBackend) Installed(pkg manifest.Package, _ platform.Info) (bool, error) {
	if !supportedToolchainTools[pkg.Tool] {
		return false, &UnknownToolError{Tool: pkg.Tool}
	}
	return probeInstalled(b.r, pkg)
}

var (
	_ Backend = (*toolchainBackend)(nil)
	_ Updater = (*toolchainBackend)(nil)
	_ Remover = (*toolchainBackend)(nil)
)
