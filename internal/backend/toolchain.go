package backend

import (
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	toml "github.com/pelletier/go-toml/v2"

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
	// repoRoot is the dotfiles checkout; its mise/config.toml supplies the
	// go/node pin when the user's mise config is not linked yet (first apply).
	repoRoot string
	// receipts records the installed version of go/uv/mise packages (the
	// manifest tag), so status/diff/--update can tell current from outdated.
	receipts receiptStore
	// miseLinkPending is set by `dotf apply` (Engine.ExpectMiseLink) when its
	// symlink phase, which runs after packages, will link ~/.config/mise to
	// <repoRoot>/mise. Off by default: a standalone `dotf install` never links.
	miseLinkPending bool
	// readGoBuildInfo reads embedded Go module metadata from an installed
	// binary for version-verified adoption; nil uses debug/buildinfo.ReadFile.
	readGoBuildInfo func(path string) (pkgPath, version string, replaced bool, err error)
}

// ExpectMiseLink tells the toolchain backend that this run's symlink phase
// will create the ~/.config/mise -> <repoRoot>/mise link after the packages
// phase, so a tool = "mise" fragment written while ~/.config/mise does not
// exist yet goes into the repo's mise dir, where the link makes it live. Only
// `dotf apply` calls it; without it the fragment goes into ~/.config/mise.
func (e *Engine) ExpectMiseLink() {
	if tb, ok := e.backends[manifest.BackendToolchain].(*toolchainBackend); ok {
		tb.miseLinkPending = true
	}
}

// newToolchainBackend returns a Backend that provisions toolchain packages via
// r. repoRoot may be empty (no repo mise pin fallback).
func newToolchainBackend(r exec.Runner, repoRoot string) Backend {
	// A relative root (e.g. DOTFILES_ROOT=.) would send the mise fragment and
	// pin lookups relative to $HOME; resolve it, or drop it if that fails.
	if repoRoot != "" {
		if abs, err := filepath.Abs(repoRoot); err == nil {
			repoRoot = abs
		} else {
			repoRoot = ""
		}
	}
	return &toolchainBackend{r: r, home: os.UserHomeDir, getenv: os.Getenv, repoRoot: repoRoot}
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

// versionedToolchainTools are the tools that install the manifest tag as an
// exact version, so a receipt of that tag is meaningful (cargo/npm reject tag).
var versionedToolchainTools = map[string]bool{"go": true, "uv": true, "mise": true}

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
// removeGoBinary) and is handled by the caller. force adds the tool's own
// --force to a uv, pipx or mise install or update; the other tools ignore it.
func (b *toolchainBackend) command(action Action, pkg manifest.Package, force bool) (toolchainCmd, error) {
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
		return b.uvCommand(action, pkg, name, force)
	case "mise":
		return b.miseCommand(action, pkg, name, force)
	default:
		return toolchainCmd{}, &UnknownToolError{Tool: pkg.Tool}
	}
}

// uvCommand builds the uv (or pipx fallback) argv. Every update is a forced
// reinstall: a pinned one reinstalls the exact spec (`uv tool upgrade` is a
// no-op on a pin, `pipx upgrade` would break it), and an unpinned one uses
// `install --force <name>`, which moves a previously pinned tool to latest
// (plain `uv tool install <name>` keeps the installed pin; `uv tool upgrade`
// honors the old receipt). force makes an install a forced reinstall too.
func (b *toolchainBackend) uvCommand(action Action, pkg manifest.Package, name string, force bool) (toolchainCmd, error) {
	exe, err := b.pythonExecutor()
	if err != nil {
		return toolchainCmd{}, err
	}
	spec := name
	if pkg.Tag != "" {
		spec = name + "==" + pkg.Tag
	}
	uv := exe == "uv"
	reinstall := force || action == ActionUpdate
	var args []string
	switch {
	case action == ActionRemove && uv:
		args = []string{"tool", "uninstall", name}
	case action == ActionRemove:
		args = []string{"uninstall", name}
	case reinstall && uv:
		args = []string{"tool", "install", "--force", spec}
	case reinstall:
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

// miseCommand builds the mise argv. Installs and updates record the tool in the
// dotf-owned fragment (`mise use --path <id>@<tag|latest>`), never the
// repo-tracked config.toml (`mise use -g` would rewrite it); an unpinned update
// rewrites the entry as @latest because `mise upgrade` keeps a previously
// pinned version. force adds --force, which reinstalls a version mise already
// has. Remove edits only the fragment. Every call runs from $HOME.
func (b *toolchainBackend) miseCommand(action Action, pkg manifest.Package, id string, force bool) (toolchainCmd, error) {
	home, err := b.home()
	if err != nil {
		return toolchainCmd{}, fmt.Errorf("resolve home directory: %w", err)
	}
	fragment, redirected, err := b.miseFragment(home)
	if err != nil {
		return toolchainCmd{}, err
	}
	if redirected && action != ActionRemove {
		_, _ = fmt.Fprintf(os.Stderr, "dotf: note: ~/.config/mise is not linked yet; writing %s, which the link phase makes live\n", fragment)
	}
	if action == ActionRemove {
		args := []string{"unuse", "--yes", "--path", fragment, id}
		if _, provided := SystemMiseProvider(pkg); provided {
			// The system config's copy shares the installs dir; dropping
			// dotf's fragment entry must never prune its installs.
			args = append(args, "--no-prune")
		}
		return toolchainCmd{dir: home, cmd: "mise", args: args}, nil
	}
	if err := os.MkdirAll(filepath.Dir(fragment), 0o755); err != nil {
		return toolchainCmd{}, fmt.Errorf("create mise conf.d: %w", err)
	}
	args := []string{"use", "--yes"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, "--path", fragment, id+"@"+versionOr(pkg.Tag, "latest"))
	return toolchainCmd{dir: home, cmd: "mise", args: args}, nil
}

// miseConfigDir returns the mise config dir (see the package-level
// miseConfigDir for the precedence), or an error when it cannot be resolved
// to an absolute path.
func (b *toolchainBackend) miseConfigDir(home string) (string, error) {
	dir := miseConfigDir(b.getenv, home)
	if dir == "" {
		return "", fmt.Errorf("mise config dir for home %q is not absolute", home)
	}
	return dir, nil
}

// miseFragment returns <dir>/conf.d/dotf-managed.toml for the mise config
// dir. One exception, only during `dotf apply` (miseLinkPending): when that
// dir is $HOME/.config/mise and does not exist yet, the apply's symlink phase
// (which runs after packages) will link it to <repoRoot>/mise, and would
// otherwise move a freshly created real directory — and the fragment with it —
// into a backup. The fragment is then written to
// <repoRoot>/mise/conf.d/dotf-managed.toml (gitignored), which is live once
// the link exists. A standalone `dotf install` never links, so it always
// writes under the real mise config dir (created as needed), which mise loads
// as global config. An existing dir is used as is. The bool reports whether
// the fragment was redirected into the repo. A dangling ~/.config/mise symlink
// is treated like an absent dir (the apply link phase replaces it); outside
// apply it is an error, since mise could not load a fragment under it and
// MkdirAll would fail obscurely.
func (b *toolchainBackend) miseFragment(home string) (string, bool, error) {
	dir, err := b.miseConfigDir(home)
	if err != nil {
		return "", false, err
	}
	if dir == filepath.Join(filepath.Clean(home), ".config", "mise") {
		_, lerr := os.Lstat(dir)
		_, serr := os.Stat(dir)
		absent := errors.Is(lerr, os.ErrNotExist)
		dangling := lerr == nil && serr != nil
		if absent || dangling {
			if b.miseLinkPending && filepath.IsAbs(b.repoRoot) {
				repoMise := filepath.Join(b.repoRoot, "mise")
				if fi, err := os.Stat(repoMise); err == nil && fi.IsDir() {
					return filepath.Join(repoMise, "conf.d", miseFragmentName), true, nil
				}
			}
			if dangling {
				return "", false, fmt.Errorf("mise config dir %s is a dangling symlink; run `dotf link` or remove it", dir)
			}
		}
	}
	return filepath.Join(dir, "conf.d", miseFragmentName), false, nil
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
//
// A missing target while pkg.Name still resolves on PATH (an AUR/Homebrew or
// legacy-installer copy, which is what made Installed() true) is an error, not
// a silent "removed": dotf did not put that binary there and leaves it alone.
func (b *toolchainBackend) removeGoBinary(pkg manifest.Package, via []string) error {
	bin, err := goBinaryName(pkg)
	if err != nil {
		return err
	}
	goEnv := []string{"env", "GOBIN", "GOPATH", "GOEXE"}
	var out []byte
	if via != nil {
		out, err = b.r.Output(via[0], append(append(append([]string(nil), via[1:]...), "go"), goEnv...)...)
	} else {
		out, err = b.r.Output("go", goEnv...)
	}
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
		if p, lerr := b.r.LookPath(pkg.Name); lerr == nil {
			return fmt.Errorf("%q at %s was not installed by go install (no %s); dotf left it alone", pkg.Name, p, target)
		}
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

// prepareRuntime makes a mise-provided toolchain executable (npm -> node,
// go -> go) usable before the command runs, and returns the full argv prefix
// to run it through mise (the prefix's first element is the command), or nil
// to run it directly.
//
// When the user's mise config (<mise config dir>/config.toml) does not exist
// yet — a first `dotf apply` provisions packages before the symlink phase
// links ~/.config/mise into the repo — a bare `mise install go` would install
// an unpinned latest, and the go/npm shim would still fail with "No version is
// set". So the runtime is pinned from the repo's mise/config.toml instead:
// `mise install --yes go@<pin>`, then the command runs as
// `[env MISE_GO_SET_GOBIN=false] mise exec go@<pin> -- go …`. Nothing writes
// mise config.
//
// Otherwise, a runtime missing from PATH is installed at the version the mise
// config requests (`mise install --yes go|node`, never writing config), which
// covers a converged host whose mise package never re-runs its installer.
// Best-effort: on failure the real command fails with a clear error.
func (b *toolchainBackend) prepareRuntime(tool string) []string {
	runtime, ok := toolchainRuntimes[tool]
	if !ok {
		return nil
	}
	if _, err := b.r.LookPath("mise"); err != nil {
		return nil
	}
	home, err := b.home()
	if err != nil {
		return nil
	}
	if spec, ok := b.repoRuntimePin(home, runtime); ok {
		_ = b.r.RunDir(home, "mise", "install", "--yes", spec)
		via := []string{"mise", "exec", spec, "--"}
		if runtime == "go" {
			// The repo config's `go_set_gobin = false` is not loaded yet, and
			// mise would otherwise point GOBIN at the go version's own bin dir:
			// `go install` would land there and `go env` (for remove) would
			// agree on it, but it is off PATH and lost on the next Go upgrade.
			// Without it go uses $GOBIN or $(go env GOPATH)/bin, as linked.
			via = append([]string{"env", "MISE_GO_SET_GOBIN=false"}, via...)
		}
		return via
	}
	if _, err := b.r.LookPath(tool); err == nil {
		return nil
	}
	_ = b.r.RunDir(home, "mise", "install", "--yes", runtime)
	_ = b.r.Run("mise", "reshim")
	return nil
}

// repoRuntimePin returns "<runtime>@<version>" from <repoRoot>/mise/config.toml
// [tools] when the user's mise config.toml is absent (not linked yet). ok is
// false when the user config exists, there is no repo root, or the repo does
// not pin runtime to a plain version string.
func (b *toolchainBackend) repoRuntimePin(home, runtime string) (string, bool) {
	if !filepath.IsAbs(b.repoRoot) {
		return "", false
	}
	dir, err := b.miseConfigDir(home)
	if err != nil {
		return "", false
	}
	userConfig := filepath.Join(dir, "config.toml")
	if _, err := os.Stat(userConfig); err == nil {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(b.repoRoot, "mise", "config.toml"))
	if err != nil {
		return "", false
	}
	var cfg struct {
		Tools map[string]any `toml:"tools"`
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return "", false
	}
	version, _ := cfg.Tools[runtime].(string)
	if !miseVersionPattern.MatchString(version) {
		return "", false
	}
	return runtime + "@" + version, true
}

// miseVersionPattern bounds a repo mise pin to a plain version token.
var miseVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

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

// perform runs action for pkg without a tool-level force.
func (b *toolchainBackend) perform(action Action, pkg manifest.Package) error {
	return b.run(action, pkg, false)
}

// performForced implements forcer: it runs an install or update with the tool's
// own --force (see command).
func (b *toolchainBackend) performForced(action Action, pkg manifest.Package, _ platform.Info) error {
	return b.run(action, pkg, true)
}

// run runs action for pkg, then reshims.
func (b *toolchainBackend) run(action Action, pkg manifest.Package, force bool) error {
	if !supportedToolchainTools[pkg.Tool] {
		return &UnknownToolError{Tool: pkg.Tool}
	}
	via := b.prepareRuntime(pkg.Tool)

	if pkg.Tool == "go" && action == ActionRemove {
		if err := b.removeGoBinary(pkg, via); err != nil {
			return fmt.Errorf("toolchain remove %q via go: %w", installName(pkg), err)
		}
		b.reshim()
		return b.receipts.forget(pkg.Name)
	}

	c, err := b.command(action, pkg, force)
	if err != nil {
		return err
	}
	tool := c.cmd
	if via != nil {
		home, _ := b.home()
		c = toolchainCmd{dir: home, cmd: via[0], args: append(append(append([]string(nil), via[1:]...), c.cmd), c.args...)}
	}
	if c.dir != "" {
		err = b.r.RunDir(c.dir, c.cmd, c.args...)
	} else {
		err = b.r.Run(c.cmd, c.args...)
	}
	if err != nil {
		return fmt.Errorf("toolchain %s %q via %s: %w", action, installName(pkg), tool, err)
	}
	b.reshim()
	if action == ActionRemove && versionedToolchainTools[pkg.Tool] {
		// A later distro/brew copy must not read as current off a stale receipt.
		return b.receipts.forget(pkg.Name)
	}
	if action != ActionRemove && versionedToolchainTools[pkg.Tool] {
		// Version "" records an unpinned (latest) install, so a pin added
		// later reads as outdated rather than current.
		return b.receipts.record(Receipt{Package: pkg.Name, Backend: manifest.BackendToolchain, Version: pkg.Tag})
	}
	return nil
}

// state is the version-aware installed state. A go/uv/mise package pinned to
// an exact version (manifest.IsExactToolchainVersion) compares its install
// receipt with the manifest tag (current/outdated; a receipt-less install from
// before receipts is unknown). Where the tool put
// the binary is not probed (GOBIN, uv's tool bin dir and mise shims are
// tool-owned), so the location is unknown and no copy reads as foreign.
// cargo/npm, unpinned packages and moving selectors have no version to
// compare: installed or missing, as before receipts.
func (b *toolchainBackend) state(pkg manifest.Package, info platform.Info) (PackageState, error) {
	installed, err := b.Installed(pkg, info)
	if err != nil || !installed {
		return PackageState{State: StateMissing}, err
	}
	if !manifest.IsExactToolchainVersion(pkg.Tool, pkg.Tag) {
		// No tag, or a moving selector ("latest", a go query, a mise prefix
		// like "20"): the receipt cannot say whether a newer match exists.
		return PackageState{State: StateInstalled}, nil
	}
	return b.receipts.state(pkg, receiptPin{Version: pkg.Tag}, locUnknown), nil
}

// Install runs the toolchain manager install command for pkg.
func (b *toolchainBackend) Install(pkg manifest.Package, _ platform.Info) error {
	return b.perform(ActionInstall, pkg)
}

// Update updates the toolchain package in place (cargo install --force, npm
// update -g, or a go/uv/mise reinstall of the pinned tag — latest when
// unpinned). A forced dispatch goes through performForced instead.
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

func (b *toolchainBackend) canAdopt(pkg manifest.Package, _ platform.Info) bool {
	return manifest.IsExactToolchainVersion(pkg.Tool, pkg.Tag)
}

func (b *toolchainBackend) adopt(pkg manifest.Package, info platform.Info) (AdoptResult, error) {
	if !b.canAdopt(pkg, info) {
		return AdoptResult{}, &ActionUnsupportedError{Action: ActionAdopt, Backend: manifest.BackendToolchain, Package: pkg.Name}
	}
	matched, reason, err := b.verifyInstalledVersion(pkg)
	if err != nil {
		return AdoptResult{}, err
	}
	if !matched {
		return AdoptResult{Status: AdoptMismatch, Reason: reason}, nil
	}
	if err := b.receipts.write(Receipt{Package: pkg.Name, Backend: manifest.BackendToolchain, Version: pkg.Tag}); err != nil {
		return AdoptResult{}, err
	}
	return AdoptResult{Status: AdoptAdopted}, nil
}

func (b *toolchainBackend) updateOrAdopt(pkg manifest.Package, info platform.Info) (bool, error) {
	if b.canAdopt(pkg, info) {
		if matched, _, err := b.verifyInstalledVersion(pkg); err == nil && matched {
			if err := b.receipts.write(Receipt{Package: pkg.Name, Backend: manifest.BackendToolchain, Version: pkg.Tag}); err != nil {
				return false, err
			}
			return true, nil
		}
	}
	return false, b.Update(pkg, info)
}

func (b *toolchainBackend) verifyInstalledVersion(pkg manifest.Package) (matched bool, reason string, err error) {
	switch pkg.Tool {
	case "mise":
		return b.verifyMiseVersion(pkg)
	case "uv":
		return b.verifyUVVersion(pkg)
	case "go":
		return b.verifyGoVersion(pkg)
	default:
		return false, "", &ActionUnsupportedError{Action: ActionAdopt, Backend: manifest.BackendToolchain, Package: pkg.Name}
	}
}

func (b *toolchainBackend) verifyMiseVersion(pkg manifest.Package) (bool, string, error) {
	if _, err := b.r.LookPath("mise"); err != nil {
		return false, "mise not found on PATH to verify version", nil
	}
	home, err := b.home()
	if err != nil {
		return false, "", fmt.Errorf("resolve home directory: %w", err)
	}
	id := installName(pkg)
	out, err := b.r.Output("mise", "-C", home, "ls", "--installed", "--current", "--json", id)
	if err != nil {
		return false, fmt.Sprintf("mise could not verify installed version of %q", id), nil
	}
	type miseEntry struct {
		Version   string `json:"version"`
		Installed bool   `json:"installed"`
		Active    bool   `json:"active"`
	}
	var entries []miseEntry
	if err := json.Unmarshal(out, &entries); err != nil {
		// Older mise builds may wrap entries in a map keyed by tool id.
		var byTool map[string][]miseEntry
		if err2 := json.Unmarshal(out, &byTool); err2 != nil {
			return false, fmt.Sprintf("could not parse mise ls output for %q", id), nil
		}
		for _, list := range byTool {
			entries = append(entries, list...)
		}
	}
	wantVer := strings.TrimPrefix(pkg.Tag, "v")
	var foundVersions []string
	for _, e := range entries {
		if e.Installed && e.Active {
			if strings.TrimPrefix(e.Version, "v") == wantVer {
				return true, "", nil
			}
			foundVersions = append(foundVersions, e.Version)
		}
	}
	if len(foundVersions) > 0 {
		return false, fmt.Sprintf("mise active version for %q is %s, want %s", id, strings.Join(foundVersions, ","), pkg.Tag), nil
	}
	return false, fmt.Sprintf("mise has no active installed version for %q matching %s", id, pkg.Tag), nil
}

// pyPkgNorm collapses PEP 503 separators (-, _, .) to a single hyphen.
var pyPkgNorm = regexp.MustCompile(`[-_.]+`)

func normalizePyPkg(name string) string {
	return pyPkgNorm.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-")
}

func (b *toolchainBackend) verifyUVVersion(pkg manifest.Package) (bool, string, error) {
	wantName := normalizePyPkg(installName(pkg))
	wantVer := strings.TrimPrefix(pkg.Tag, "v")

	_, hasUV := b.r.LookPath("uv")
	_, hasPipx := b.r.LookPath("pipx")
	if hasUV != nil && hasPipx != nil {
		return false, "neither uv nor pipx found on PATH to verify version", nil
	}

	var uvReason string
	if hasUV == nil {
		matched, canFallback, reason := b.verifyInUV(pkg, wantName, wantVer)
		if matched {
			return true, "", nil
		}
		if !canFallback || hasPipx != nil {
			return false, reason, nil
		}
		uvReason = reason
	}

	matched, found, pipxReason := b.verifyInPipx(pkg, wantName, wantVer)
	if matched {
		return true, "", nil
	}
	if found || uvReason == "" {
		return false, pipxReason, nil
	}
	return false, uvReason, nil
}

// verifyInUV checks `uv tool list` for wantName at wantVer. canFallback is true
// only when `uv tool list` succeeded and does not list wantName — a failed uv
// listing fails closed rather than falling back to pipx.
func (b *toolchainBackend) verifyInUV(pkg manifest.Package, wantName, wantVer string) (matched, canFallback bool, reason string) {
	out, err := b.r.Output("uv", "tool", "list")
	if err != nil {
		return false, false, fmt.Sprintf("uv tool list failed while verifying %q", pkg.Name)
	}
	for _, raw := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
		if raw == "" || strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t") || strings.HasPrefix(raw, "-") {
			continue
		}
		fields := strings.Fields(raw)
		if len(fields) < 2 {
			continue
		}
		if normalizePyPkg(fields[0]) == wantName {
			gotVer := strings.TrimPrefix(fields[1], "v")
			if gotVer == wantVer {
				return true, false, ""
			}
			return false, false, fmt.Sprintf("uv has %s %s installed, want %s", fields[0], gotVer, pkg.Tag)
		}
	}
	return false, true, fmt.Sprintf("uv tool list does not contain %q", installName(pkg))
}

func (b *toolchainBackend) verifyInPipx(pkg manifest.Package, wantName, wantVer string) (matched, found bool, reason string) {
	out, err := b.r.Output("pipx", "list", "--json")
	if err != nil {
		return false, false, fmt.Sprintf("pipx list failed while verifying %q", pkg.Name)
	}
	var payload struct {
		Venvs map[string]struct {
			Metadata struct {
				MainPackage struct {
					PackageVersion string `json:"package_version"`
				} `json:"main_package"`
			} `json:"metadata"`
		} `json:"venvs"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		return false, false, fmt.Sprintf("could not parse pipx list output for %q", pkg.Name)
	}
	for name, venv := range payload.Venvs {
		if normalizePyPkg(name) == wantName {
			gotVer := strings.TrimPrefix(venv.Metadata.MainPackage.PackageVersion, "v")
			if gotVer == wantVer {
				return true, true, ""
			}
			return false, true, fmt.Sprintf("pipx has %s %s installed, want %s", name, gotVer, pkg.Tag)
		}
	}
	return false, false, fmt.Sprintf("pipx list does not contain %q", installName(pkg))
}

func (b *toolchainBackend) verifyGoVersion(pkg manifest.Package) (bool, string, error) {
	bin, err := goBinaryName(pkg)
	if err != nil {
		return false, err.Error(), nil
	}
	binPath := b.locateGoBinary(bin)
	if binPath == "" {
		return false, fmt.Sprintf("go binary %q not found", bin), nil
	}
	reader := b.readGoBuildInfo
	if reader == nil {
		reader = defaultReadGoBuildInfo
	}
	pkgPath, ver, replaced, err := reader(binPath)
	if err != nil {
		return false, fmt.Sprintf("could not read Go build info from %s", binPath), nil
	}
	wantPath := installName(pkg)
	if !replaced && ver == pkg.Tag && pkgPath == wantPath {
		return true, "", nil
	}
	return false, fmt.Sprintf("installed Go binary %s is %s@%s, want %s@%s", binPath, pkgPath, ver, wantPath, pkg.Tag), nil
}

// locateGoBinary prefers the real Go install directory (GOBIN or GOPATH/bin)
// over PATH so a mise shim cannot shadow the compiled binary, falling back to
// LookPath when go is not on PATH or the binary is elsewhere.
func (b *toolchainBackend) locateGoBinary(bin string) string {
	if _, err := b.r.LookPath("go"); err == nil {
		if out, err := b.r.Output("go", "env", "GOBIN", "GOPATH", "GOEXE"); err == nil {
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
			if dir != "" && filepath.IsAbs(dir) {
				candidate := filepath.Join(filepath.Clean(dir), bin+goexe)
				if fi, err := os.Stat(candidate); err == nil && fi.Mode().IsRegular() {
					return candidate
				}
			}
		}
	}
	if p, err := b.r.LookPath(bin); err == nil {
		return p
	}
	return ""
}

func defaultReadGoBuildInfo(path string) (pkgPath, version string, replaced bool, err error) {
	bi, err := buildinfo.ReadFile(path)
	if err != nil {
		return "", "", false, err
	}
	return bi.Path, bi.Main.Version, bi.Main.Replace != nil, nil
}

var (
	_ Backend      = (*toolchainBackend)(nil)
	_ Updater      = (*toolchainBackend)(nil)
	_ Remover      = (*toolchainBackend)(nil)
	_ adopter      = (*toolchainBackend)(nil)
	_ adoptUpdater = (*toolchainBackend)(nil)
	_ stateProber  = (*toolchainBackend)(nil)
	_ forcer       = (*toolchainBackend)(nil)
)
