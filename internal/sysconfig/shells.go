package sysconfig

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// planShell resolves cfg.Shell, ensures it is present in /etc/shells (a file
// step that MUST precede the login-shell change), then changes the real user's
// login shell via changeStep when currentShell differs.
func planShell(
	r exec.Runner,
	fs FileSystem,
	cfg Config,
	info platform.Info,
	p *Plan,
	currentShell func(exec.Runner, string) string,
	changeStep func(user, path string) Step,
) {
	if cfg.Shell == "" {
		p.Skipped = append(p.Skipped, "shell")
		return
	}

	if cfg.User == "" {
		// No resolvable real user (e.g. root with no SUDO_USER). Skip rather
		// than emit `chsh -s <path> ""`, which errors and exits 1 — the shell
		// domain is left unmanaged, not fatally attempted.
		p.Skipped = append(p.Skipped, "shell")
		p.Unresolved = append(p.Unresolved, Unresolved{Domain: "shell", Reason: "no non-root user to check"})
		return
	}

	path := resolveShellPath(r, cfg.Shell, info)
	if path == "" {
		// No shell found — warn (via Skipped) and skip rather than fail.
		p.Skipped = append(p.Skipped, "shell")
		p.Unresolved = append(p.Unresolved, Unresolved{
			Domain: "shell", Reason: fmt.Sprintf("shell %q is not installed", cfg.Shell), Drift: true,
		})
		return
	}

	changed := false

	content, _ := fs.ReadFile("/etc/shells")
	if !etcShellsHasPath(content, path) {
		p.Steps = append(p.Steps, Step{
			Domain: "shell",
			Desc:   "/etc/shells += " + path,
			File:   &FileInstall{Dest: "/etc/shells", Content: renderEtcShells(content, path), Backup: true},
		})
		changed = true
	}

	if current := currentShell(r, cfg.User); current == "" && cfg.Compare {
		p.unread("shell", "login shell")
	} else if current != path {
		p.Steps = append(p.Steps, changeStep(cfg.User, path))
		changed = true
	}

	if !changed {
		p.Skipped = append(p.Skipped, "shell")
	}
}

// chshStep builds a `sudo chsh -s <path> <user>` Step.
func chshStep(user, path string) Step {
	return Step{
		Domain: "shell",
		Desc:   "chsh " + user + " " + path,
		Argv:   []string{"sudo", "chsh", "-s", path, user},
	}
}

// etcShellsHasPath reports whether path is listed on its own line in an
// /etc/shells file body.
func etcShellsHasPath(content []byte, path string) bool {
	for _, line := range strings.Split(string(content), "\n") {
		if strings.TrimSpace(line) == path {
			return true
		}
	}
	return false
}

// renderEtcShells returns content with path appended on its own line when it
// is absent; when already present, content is returned unchanged. A trailing
// newline is ensured before appending.
func renderEtcShells(content []byte, path string) []byte {
	if etcShellsHasPath(content, path) {
		return content
	}

	s := string(content)
	if len(s) > 0 && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	s += path + "\n"
	return []byte(s)
}

// resolveShellPath resolves a shell name or path to an absolute shell path. An
// absolute name is used only when it resolves to an existing executable (via
// r.LookPath, which existence-checks a path with a slash); a mistyped or
// missing absolute path is NOT blindly returned, since making it the login
// shell risks locking the user out. A bare name is resolved via r.LookPath,
// then via a per-OS candidate list (matching bootstrap.sh's zsh candidates).
// It returns "" when no shell can be found, so the caller can
// warn and skip rather than fail.
func resolveShellPath(r exec.Runner, name string, info platform.Info) string {
	if name == "" {
		return ""
	}

	if filepath.IsAbs(name) {
		if p, err := r.LookPath(name); err == nil {
			return p
		}
		// Absolute path does not exist as an executable — skip rather than
		// return a login shell that would lock the user out.
		return ""
	}

	if p, err := r.LookPath(name); err == nil {
		return p
	}

	for _, candidate := range shellCandidates(name, info) {
		if _, err := r.LookPath(candidate); err == nil {
			return candidate
		}
	}

	return ""
}

// shellCandidates returns the per-OS absolute-path candidate list for a shell
// name, ported from bootstrap.sh:1690-1695.
func shellCandidates(name string, info platform.Info) []string {
	if info.OS == platform.OSMacOS {
		return []string{"/opt/homebrew/bin/" + name, "/usr/bin/" + name}
	}
	return []string{
		"/home/linuxbrew/.linuxbrew/bin/" + name,
		"/usr/bin/" + name,
		"/bin/" + name,
	}
}
