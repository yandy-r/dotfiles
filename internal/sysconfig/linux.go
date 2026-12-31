package sysconfig

import (
	"fmt"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// linuxConfigurer plans system config for the systemd Linux family
// (debian/redhat/arch/suse/linux/wsl): hostnamectl, timedatectl, localectl +
// locale-gen, chsh guarded by /etc/shells, and ufw/firewalld.
type linuxConfigurer struct {
	r  exec.Runner
	fs FileSystem
}

// newLinuxConfigurer constructs a linuxConfigurer backed by r and fs.
func newLinuxConfigurer(r exec.Runner, fs FileSystem) *linuxConfigurer {
	return &linuxConfigurer{r: r, fs: fs}
}

// Plan computes the ordered convergence Steps for the six domains in the
// canonical order hostname → timezone → locale → shell → firewall → ssh-server.
func (c *linuxConfigurer) Plan(cfg Config, info platform.Info) (Plan, error) {
	var p Plan

	c.planHostname(cfg, &p)
	if err := c.planTimezone(cfg, &p); err != nil {
		return Plan{}, err
	}
	c.planLocale(cfg, info, &p)
	c.planShell(cfg, info, &p)
	c.planFirewall(cfg, info, &p)
	c.planSSHServer(cfg, info, &p)

	return p, nil
}

// planHostname sets the static hostname via hostnamectl and ensures the
// Debian-convention 127.0.1.1 line in /etc/hosts (hostnamectl does not touch
// /etc/hosts).
func (c *linuxConfigurer) planHostname(cfg Config, p *Plan) {
	if cfg.Hostname == "" {
		p.Skipped = append(p.Skipped, "hostname")
		return
	}

	changed := false

	current := ""
	if out, err := c.r.Output("hostnamectl", "--static"); err == nil {
		current = strings.TrimSpace(string(out))
	}
	if current != cfg.Hostname {
		p.Steps = append(p.Steps, Step{
			Domain: "hostname",
			Desc:   "hostname=" + cfg.Hostname,
			Argv:   []string{"sudo", "hostnamectl", "set-hostname", cfg.Hostname},
		})
		changed = true
	}

	content, _ := c.fs.ReadFile("/etc/hosts")
	if hostsNeedsUpdate(content, cfg.Hostname) {
		p.Steps = append(p.Steps, Step{
			Domain: "hostname",
			Desc:   "/etc/hosts 127.0.1.1 " + cfg.Hostname,
			File:   &FileInstall{Dest: "/etc/hosts", Content: renderHosts(content, cfg.Hostname), Backup: true},
		})
		changed = true
	}

	if !changed {
		p.Skipped = append(p.Skipped, "hostname")
	}
}

// planTimezone validates the zoneinfo file exists then sets the timezone via
// timedatectl when it differs from the current one.
func (c *linuxConfigurer) planTimezone(cfg Config, p *Plan) error {
	if cfg.Timezone == "" {
		p.Skipped = append(p.Skipped, "timezone")
		return nil
	}

	if !c.fs.Exists("/usr/share/zoneinfo/" + cfg.Timezone) {
		return fmt.Errorf("sysconfig: timezone: unknown timezone %q (no /usr/share/zoneinfo/%s)", cfg.Timezone, cfg.Timezone)
	}

	current := ""
	out, err := c.r.Output("timedatectl", "show", "-p", "Timezone", "--value")
	if err == nil {
		current = strings.TrimSpace(string(out))
	} else if cfg.Compare {
		p.unread("timezone", "timezone")
		return nil
	}
	if current == cfg.Timezone {
		p.Skipped = append(p.Skipped, "timezone")
		return nil
	}

	p.Steps = append(p.Steps, Step{
		Domain: "timezone",
		Desc:   "timezone=" + cfg.Timezone,
		Argv:   []string{"sudo", "timedatectl", "set-timezone", cfg.Timezone},
	})
	return nil
}

// planShell resolves the shell path, ensures it is present in /etc/shells (a
// file step that MUST precede chsh), then changes the real user's login shell
// via chsh — or usermod where chsh is absent — run as root.
func (c *linuxConfigurer) planShell(cfg Config, info platform.Info, p *Plan) {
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

	path := resolveShellPath(c.r, cfg.Shell, info)
	if path == "" {
		// No shell found — warn (via Skipped) and skip rather than fail.
		p.Skipped = append(p.Skipped, "shell")
		p.Unresolved = append(p.Unresolved, Unresolved{
			Domain: "shell", Reason: fmt.Sprintf("shell %q is not installed", cfg.Shell), Drift: true,
		})
		return
	}

	changed := false

	content, _ := c.fs.ReadFile("/etc/shells")
	if !etcShellsHasPath(content, path) {
		p.Steps = append(p.Steps, Step{
			Domain: "shell",
			Desc:   "/etc/shells += " + path,
			File:   &FileInstall{Dest: "/etc/shells", Content: renderEtcShells(content, path), Backup: true},
		})
		changed = true
	}

	if current := currentShellLinux(c.r, cfg.User); current == "" && cfg.Compare {
		p.unread("shell", "login shell")
	} else if current != path {
		p.Steps = append(p.Steps, loginShellStep(c.r, cfg.User, path))
		changed = true
	}

	if !changed {
		p.Skipped = append(p.Skipped, "shell")
	}
}

// loginShellStep builds the login-shell change Step for user. chsh is
// preferred, but it is not universally present: on some Fedora releases it
// lives in the separate util-linux-user subpackage, and on others it is folded
// back into base util-linux. When chsh is absent, fall back to `usermod -s`
// from shadow-utils, which is present on Fedora, Debian, Arch and SUSE base
// installs. (macOS keeps chsh unconditionally — see darwin.go — because
// usermod does not exist there.)
func loginShellStep(r exec.Runner, user, path string) Step {
	if _, err := r.LookPath("chsh"); err == nil {
		return Step{
			Domain: "shell",
			Desc:   "chsh " + user + " " + path,
			Argv:   []string{"sudo", "chsh", "-s", path, user},
		}
	}
	return Step{
		Domain: "shell",
		Desc:   "usermod -s " + path + " " + user,
		Argv:   []string{"sudo", "usermod", "-s", path, user},
	}
}

// planSSHServer installs OpenSSH when absent, generates host keys when missing,
// enables the distro-specific ssh unit when inactive, and opens the firewall for
// SSH when one is installed (firewalld on RedHat/SUSE, ufw elsewhere).
func (c *linuxConfigurer) planSSHServer(cfg Config, info platform.Info, p *Plan) {
	switch cfg.SSHServer {
	case SSHServerUnset, SSHServerOff:
		p.Skipped = append(p.Skipped, "ssh-server")
		return
	case SSHServerOn:
	default:
		p.Skipped = append(p.Skipped, "ssh-server")
		return
	}

	changed := false

	if !c.fs.Exists("/usr/sbin/sshd") {
		p.Steps = append(p.Steps, Step{
			Domain: "ssh-server",
			Desc:   "install openssh",
			Argv:   sshInstallArgv(info),
		})
		changed = true
	}

	if !c.fs.Exists("/etc/ssh/ssh_host_ed25519_key") {
		p.Steps = append(p.Steps, Step{
			Domain: "ssh-server",
			Desc:   "generate host keys",
			Argv:   []string{"sudo", "ssh-keygen", "-A"},
		})
		changed = true
	}

	unit := sshServiceName(info)
	active := ""
	// is-active exits non-zero for a stopped unit but still names its state;
	// no output at all means systemd did not answer.
	out, err := c.r.Output("systemctl", "is-active", unit)
	if err == nil {
		active = strings.TrimSpace(string(out))
	}
	if cfg.Compare && err != nil && len(out) == 0 {
		p.unread("ssh-server", "state of the "+unit+" service")
	} else if active != "active" {
		p.Steps = append(p.Steps, Step{
			Domain: "ssh-server",
			Desc:   "enable " + unit,
			Argv:   []string{"sudo", "systemctl", "enable", "--now", unit},
		})
		changed = true
	}

	if c.planSSHServerFirewallOpen(cfg, info, p) {
		changed = true
	}

	if !changed {
		p.Skipped = append(p.Skipped, "ssh-server")
	}
}

// planSSHServerFirewallOpen appends firewalld or ufw SSH-allow steps when the
// resolved backend lacks an ssh rule. A backend that is not installed blocks
// nothing and has no command to run, so it gets no step. Returns true when any
// step was appended.
func (c *linuxConfigurer) planSSHServerFirewallOpen(cfg Config, info platform.Info, p *Plan) bool {
	if info.OS == platform.OSRedHat || info.OS == platform.OSSUSE {
		if _, err := c.r.LookPath("firewall-cmd"); err != nil {
			return false
		}
		allowed, known := c.firewalldSSHStatus(true)
		if !known {
			p.Unresolved = append(p.Unresolved, Unresolved{Domain: "ssh-server", Reason: firewalldUnreadable})
		}
		if !known || allowed {
			return false
		}
		p.Steps = append(p.Steps, firewalldAllowSSHSteps("ssh-server")...)
		return true
	}

	installed := c.ufwInstalled(cfg)
	if !installed && !c.fs.Exists(ufwSbinPath) {
		return false
	}
	status, known := c.ufwStatus(installed)
	if !known {
		p.Unresolved = append(p.Unresolved, Unresolved{Domain: "ssh-server", Reason: ufwUnreadable})
	}
	if !known || ufwHasSSHRule(status) {
		return false
	}

	p.Steps = append(p.Steps, Step{
		Domain: "ssh-server",
		Desc:   "ufw allow OpenSSH",
		Argv:   []string{"sudo", "ufw", "allow", "OpenSSH"},
	})
	return true
}

// sshServiceName returns the systemd unit name for the OpenSSH server on info.
func sshServiceName(info platform.Info) string {
	switch info.OS {
	case platform.OSDebian, platform.OSWSL:
		return "ssh"
	default:
		return "sshd"
	}
}

// pkgInstallArgv builds the non-interactive install argv for name using the
// native package manager of info's distro family. It is the single source of
// truth for every sysconfig-owned package install (ufw, firewalld, openssh),
// so a new family is added in exactly one place. The apt argv sets debconf's
// noninteractive frontend, so no debconf question can block a headless run
// (it does not answer dpkg conffile prompts).
func pkgInstallArgv(info platform.Info, name string) []string {
	switch info.OS {
	case platform.OSArch:
		return []string{"sudo", "pacman", "-S", "--noconfirm", "--needed", name}
	case platform.OSRedHat:
		return []string{"sudo", "dnf", "install", "-y", name}
	case platform.OSSUSE:
		return []string{"sudo", "zypper", "--non-interactive", "install", name}
	default:
		return []string{"sudo", "env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", name}
	}
}

// sshInstallArgv builds the OpenSSH server install argv for the distro family.
// Arch's package is `openssh`; every other family ships it as `openssh-server`.
func sshInstallArgv(info platform.Info) []string {
	name := "openssh-server"
	if info.OS == platform.OSArch {
		name = "openssh"
	}
	return pkgInstallArgv(info, name)
}

// SSHServerPlanNeedsSudo reports whether planning the ssh-server domain for mode
// on info issues a privileged read, so the command layer can prime sudo before
// Plan on the apply path. Every Linux family does: the ufw SSH-allow probe
// (`sudo -n ufw status`) and the firewalld one
// (`sudo -n firewall-cmd --permanent --query-service=ssh`) both need root.
func SSHServerPlanNeedsSudo(mode SSHServerMode, info platform.Info) bool {
	if info.OS == platform.OSMacOS || info.OS == platform.OSWindows {
		return false
	}
	return mode == SSHServerOn
}

// currentShellLinux reads the login shell (passwd field 7) for user via
// getent, returning "" when it cannot be read.
func currentShellLinux(r exec.Runner, user string) string {
	out, err := r.Output("getent", "passwd", user)
	if err != nil {
		return ""
	}
	line := strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)[0]
	fields := strings.Split(line, ":")
	if len(fields) >= 7 {
		if fields[6] == "" {
			return "/bin/sh" // passwd(5): an empty field means /bin/sh
		}
		return fields[6]
	}
	return ""
}

var _ Configurer = (*linuxConfigurer)(nil)
