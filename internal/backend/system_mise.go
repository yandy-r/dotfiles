package backend

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

// SystemMiseConfDirEnv overrides the system mise conf.d directory scanned for
// system_mise deferral. The custom-script installers (install-agy.sh,
// install-muse-code.sh, install-omp.sh, ...) honor the same variable, so dotf
// and the scripts always agree on what the system provides.
const SystemMiseConfDirEnv = "DOTF_SYSTEM_MISE_CONF_DIR"

const (
	defaultSystemMiseConfDir = "/etc/mise/conf.d"
	defaultSystemMiseConfig  = "/etc/mise/config.toml"
)

// SystemMiseProvider reports the system-wide mise config file whose [tools]
// table declares pkg.SystemMise, e.g. Omarchy's
// /etc/mise/conf.d/omarchy-tools.toml. ok is false for a package without
// system_mise and on a host whose system config does not declare the tool.
// Unreadable or malformed files are skipped: a broken system file must never
// stop dotf installing its own copy.
func SystemMiseProvider(pkg manifest.Package) (path string, ok bool) {
	if pkg.SystemMise == "" {
		return "", false
	}
	for _, f := range systemMiseConfigFiles() {
		if miseConfigDeclares(f, pkg.SystemMise) {
			return f, true
		}
	}
	return "", false
}

// systemMiseConfigFiles lists the system mise config files in mise's load
// order: /etc/mise/config.toml, then conf.d/*.toml sorted. With
// DOTF_SYSTEM_MISE_CONF_DIR set only that directory is scanned (tests, and
// hosts that keep their system config elsewhere).
func systemMiseConfigFiles() []string {
	var files []string
	dir := os.Getenv(SystemMiseConfDirEnv)
	if dir == "" {
		dir = defaultSystemMiseConfDir
		files = append(files, defaultSystemMiseConfig)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*.toml"))
	sort.Strings(matches)
	return append(files, matches...)
}

// miseConfigDeclares reports whether the mise config at path has tool as a key
// of its [tools] table.
func miseConfigDeclares(path, tool string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var cfg struct {
		Tools map[string]any `toml:"tools"`
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return false
	}
	_, ok := cfg.Tools[tool]
	return ok
}

// SystemMiseLeftovers lists evidence of a dotf-installed copy of pkg that a
// system mise config now provides, for doctor's duplicate warning: existing
// installed_when paths, each Provides/ProvidesAny binary (else the package's
// own binary name, even beside installed_when: opencode's probe is a marker
// file, its binary sits in ~/.opencode/bin) found on PATH outside a mise directory (mise's shims, installs
// and command wrappers are the system copy), and, for a mise toolchain
// package, dotf's own user conf.d fragment still declaring the tool. The list
// is sorted and de-duplicated; empty means no leftover copy.
func SystemMiseLeftovers(pkg manifest.Package) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}

	if pkg.InstalledWhen != nil {
		paths := pkg.InstalledWhen.Paths
		if pkg.InstalledWhen.Path != "" {
			paths = []string{pkg.InstalledWhen.Path}
		}
		for _, p := range paths {
			if path, err := expandProbePath(p); err == nil {
				if _, err := os.Stat(path); err == nil {
					add(path)
				}
			}
		}
	}

	if pkg.Backend == manifest.BackendToolchain && pkg.Tool == "mise" {
		if frag := userMiseFragment(); frag != "" {
			for _, key := range []string{pkg.Names["mise"], pkg.Name} {
				if key != "" && miseConfigDeclares(frag, key) {
					add(frag)
					break
				}
			}
		}
	} else {
		bins := append(append([]string{}, pkg.Provides...), pkg.ProvidesAny...)
		if len(bins) == 0 {
			bins = []string{binaryName(pkg)}
		}
		for _, bin := range bins {
			for _, p := range nonMiseOnPath(bin) {
				add(p)
			}
			// /usr/local/bin is never a distro package's (FHS), but dotf's
			// installers used it for manual copies (install-claude.sh's
			// /usr/local/bin/claude), which can shadow the system's /usr/bin.
			if p := filepath.Join(localSystemBinDir, bin); isExecutableFile(p) {
				add(p)
			}
			// Under a native-package provider, mise's trees hold no system
			// copy: an npm global under a mise Node (an earlier npm install
			// of the CLI) is dotf's leftover. Under a system mise provider
			// those trees are the system copy and stay excluded.
			if _, miseProvided := SystemMiseProvider(pkg); !miseProvided {
				for _, p := range miseNodeGlobalBins(bin) {
					add(p)
				}
			}
		}
	}

	sort.Strings(out)
	return out
}

// localSystemBinDir is the machine-local system binary directory scanned for
// leftover dotf copies; a variable so tests can point it at a temp dir.
var localSystemBinDir = "/usr/local/bin"

// miseNodeGlobalBins returns npm-global executables named bin under every
// mise-managed Node ($MISE_DATA_DIR, else $XDG_DATA_HOME/mise, else
// ~/.local/share/mise; installs/node/<version>/bin/<bin>).
func miseNodeGlobalBins(bin string) []string {
	dir := os.Getenv("MISE_DATA_DIR")
	if !filepath.IsAbs(dir) {
		if x := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(x) {
			dir = filepath.Join(x, "mise")
		} else if home, err := os.UserHomeDir(); err == nil && home != "" {
			dir = filepath.Join(home, ".local", "share", "mise")
		} else {
			return nil
		}
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "installs", "node", "*", "bin", bin))
	var out []string
	for _, p := range matches {
		if isExecutableFile(p) {
			out = append(out, p)
		}
	}
	return out
}

// isExecutableFile reports whether p is a regular (or symlinked) executable.
func isExecutableFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir() && fi.Mode().Perm()&0o111 != 0
}

// nonMiseOnPath returns every executable named bin in a PATH directory under
// $HOME that is not a mise directory. dotf's installers put their copies in
// user directories (~/.local/bin, ~/.opencode/bin); a binary under /usr or
// /opt belongs to a system package or Homebrew, which `dotf install --remove`
// never touches, so it is not a dotf leftover.
func nonMiseOnPath(bin string) []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	home = filepath.Clean(home) + string(filepath.Separator)
	var out []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || isMisePath(dir) || isOmarchyAgentWrapperDir(dir) || !strings.HasPrefix(filepath.Clean(dir)+string(filepath.Separator), home) {
			continue
		}
		p := filepath.Join(dir, bin)
		fi, err := os.Stat(p)
		if err != nil || fi.IsDir() || fi.Mode().Perm()&0o111 == 0 {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(p); err == nil && isMisePath(resolved) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// isOmarchyAgentWrapperDir reports whether dir is Omarchy's per-account agent
// wrapper directory (…/omarchy/agent-accounts/bin, under the XDG state dir):
// its claude/codex/grok are Omarchy's exec shims onto the system copy, never a
// dotf install.
func isOmarchyAgentWrapperDir(dir string) bool {
	return strings.HasSuffix(filepath.ToSlash(filepath.Clean(dir)), "/omarchy/agent-accounts/bin")
}

// isMisePath reports whether p lies under one of mise's executable trees
// (…/mise/shims, …/mise/installs, …/mise/command-wrappers), not merely under
// any directory named "mise".
func isMisePath(p string) bool {
	s := filepath.ToSlash(p) + "/"
	for _, dir := range []string{"/mise/shims/", "/mise/installs/", "/mise/command-wrappers/"} {
		if strings.Contains(s, dir) {
			return true
		}
	}
	return false
}

// userMiseFragment is dotf's mise toolchain fragment in the user's mise config
// dir ($MISE_CONFIG_DIR, else $XDG_CONFIG_HOME/mise, else ~/.config/mise), or
// "" when the home dir cannot be resolved.
func userMiseFragment() string {
	dir := os.Getenv("MISE_CONFIG_DIR")
	if !filepath.IsAbs(dir) {
		if x := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(x) {
			dir = filepath.Join(x, "mise")
		} else if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, ".config", "mise")
		} else {
			return ""
		}
	}
	return filepath.Join(dir, "conf.d", miseFragmentName)
}
