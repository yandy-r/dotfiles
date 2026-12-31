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
	planShell(c.r, c.fs, cfg, info, &p, currentShellLinux, func(user, path string) Step {
		return loginShellStep(c.r, user, path)
	})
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

// loginShellStep builds the login-shell change Step for user. chsh is
// preferred, but it is not universally present: on some Fedora releases it
// lives in the separate util-linux-user subpackage, and on others it is folded
// back into base util-linux. When chsh is absent, fall back to `usermod -s`
// from shadow-utils, which is present on Fedora, Debian, Arch and SUSE base
// installs. (macOS keeps chsh unconditionally — see darwin.go — because
// usermod does not exist there.)
func loginShellStep(r exec.Runner, user, path string) Step {
	if _, err := r.LookPath("chsh"); err == nil {
		return chshStep(user, path)
	}
	return Step{
		Domain: "shell",
		Desc:   "usermod -s " + path + " " + user,
		Argv:   []string{"sudo", "usermod", "-s", path, user},
	}
}

// noFirewallToolWarning is emitted by planSSHServerFirewallOpen when neither
// ufw nor firewalld is installed and the firewall domain is not being
// configured in the same Plan.
const noFirewallToolWarning = "ssh-server: no supported firewall tool (ufw, firewalld) found; skipping firewall rule — ensure SSH is allowed if another firewall is active"

// planSSHServer installs OpenSSH when absent, generates host keys when missing,
// enables the distro-specific ssh unit when inactive, and opens the installed
// firewall (ufw or firewalld) for SSH, warning when neither tool is present.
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

// planSSHServerFirewallOpen appends firewalld or ufw SSH-allow steps for
// whichever supported firewall tool is actually installed on the host. When
// the firewall domain is managed in the same Plan (auto, ufw, or firewalld),
// planFirewall already ensures SSH is allowed on the chosen backend, so this
// returns without duplicating steps or crossing over to another tool. When
// neither ufw nor firewalld is found, it records a warning so the skipped
// firewall step stays visible. Returns true when any step was appended.
func (c *linuxConfigurer) planSSHServerFirewallOpen(cfg Config, info platform.Info, p *Plan) bool {
	if firewallManaged(cfg.Firewall) {
		return false
	}

	switch c.sshFirewallBackend(cfg, info) {
	case FirewallFirewalld:
		allowed, known := c.firewalldSSHStatus(true)
		if !known {
			p.Unresolved = append(p.Unresolved, Unresolved{Domain: "ssh-server", Reason: firewalldUnreadable})
		}
		if !known || allowed {
			return false
		}
		p.Steps = append(p.Steps, firewalldAllowSSHSteps("ssh-server")...)
		return true

	case FirewallUfw:
		installed := c.ufwInstalled(cfg)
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

	default:
		p.Warnings = append(p.Warnings, noFirewallToolWarning)
		return false
	}
}

// sshFirewallBackend picks the installed firewall tool for ssh-server: it
// prefers the OS family's default (firewalld on RedHat/SUSE, ufw elsewhere)
// and falls back to whichever other supported tool is installed. Returns
// FirewallUnset when neither ufw nor firewalld is present.
func (c *linuxConfigurer) sshFirewallBackend(cfg Config, info platform.Info) FirewallMode {
	hasUfw := c.ufwInstalled(cfg) || c.fs.Exists(ufwSbinPath)
	_, fwErr := c.r.LookPath("firewall-cmd")
	hasFirewalld := fwErr == nil

	if info.OS == platform.OSRedHat || info.OS == platform.OSSUSE {
		if hasFirewalld {
			return FirewallFirewalld
		}
		if hasUfw {
			return FirewallUfw
		}
		return FirewallUnset
	}
	if hasUfw {
		return FirewallUfw
	}
	if hasFirewalld {
		return FirewallFirewalld
	}
	return FirewallUnset
}

// firewallManaged reports whether mode configures (and installs if absent) a
// firewall backend in planFirewall.
func firewallManaged(mode FirewallMode) bool {
	return mode == FirewallAuto || mode == FirewallUfw || mode == FirewallFirewalld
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
