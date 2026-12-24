package main

import (
	"errors"
	"os"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
	"github.com/yandy-r/dotfiles/internal/rc"
	"github.com/yandy-r/dotfiles/internal/sysconfig"
)

// noSudoRunner never runs sudo. The sysconfig planner reads firewall rules with
// `sudo -n CMD`, and doctor must not elevate: even -n can start a PAM prompt
// such as a fingerprint reader. Root runs CMD directly. For anyone else the call
// fails, which the planner treats like an unprimed sudo: the rules are unreadable.
type noSudoRunner struct {
	exec.Runner
	root bool
}

// errNoSudo is what noSudoRunner returns for a refused command.
var errNoSudo = errors.New("doctor does not run sudo")

// Output implements exec.Runner.
func (n noSudoRunner) Output(name string, args ...string) ([]byte, error) {
	if name != "sudo" {
		return n.Runner.Output(name, args...)
	}
	if n.root && len(args) > 1 && args[0] == "-n" {
		return n.Runner.Output(args[1], args[2:]...)
	}
	return nil, errNoSudo
}

// doctorSysconfigEngine is the sysconfig engine doctor plans with.
func doctorSysconfigEngine(r exec.Runner) *sysconfig.Engine {
	return sysconfig.Default(noSudoRunner{Runner: r, root: os.Geteuid() == 0}, "")
}

// manifestArg is the " --manifest PATH" a remedy needs to act on the manifest
// doctor was given, or "" for the default one ($DOTF_MANIFEST applies by itself).
func manifestArg(path string) string {
	if path == "" {
		return ""
	}
	return " --manifest " + rc.ShellQuote(path)
}

// manifestSysconfig is the full desired state of the manifest's [sysconfig]
// table for the invoking user. Hostname is never in it: it is flag-only.
func manifestSysconfig(m *manifest.Manifest) sysconfig.Config {
	cfg := resolveSysconfig("", "", "", "", "", "", m.Sysconfig)
	cfg.User = realUserName()
	return cfg
}

// sysconfigField is one managed [sysconfig] field and a Config holding only it.
type sysconfigField struct {
	domain, want string
	cfg          sysconfig.Config
}

// managedSysconfigFields splits cfg into the fields it manages on info's OS, in
// plan order. Firewall and ssh-server "off" are a skip, not a desired state,
// and macOS has neither a locale nor an ssh-server domain.
func managedSysconfigFields(cfg sysconfig.Config, info platform.Info) []sysconfigField {
	var fields []sysconfigField
	add := func(domain, want string, one sysconfig.Config) {
		if want != "" && want != "off" {
			fields = append(fields, sysconfigField{domain, want, one})
		}
	}
	linux := platform.IsLinuxFamily(info.OS)
	add("timezone", cfg.Timezone, sysconfig.Config{Timezone: cfg.Timezone})
	if linux {
		add("locale", cfg.Locale, sysconfig.Config{Locale: cfg.Locale})
	}
	add("shell", cfg.Shell, sysconfig.Config{Shell: cfg.Shell, User: cfg.User})
	add("firewall", string(cfg.Firewall), sysconfig.Config{Firewall: cfg.Firewall})
	if linux {
		add("ssh-server", string(cfg.SSHServer), sysconfig.Config{SSHServer: cfg.SSHServer})
	}
	return fields
}

// checkSysconfigDrift compares the host with each managed [sysconfig] field
// through the engine's read-only Plan and emits one sysconfig.FIELD row per
// field: warn when they differ, else ok. An ok row whose state could only be
// read in part says so in its detail. Each field is planned alone, so an
// invalid timezone cannot hide the rest. A manifest that manages no field, or
// an OS sysconfig does not support, yields no row.
func checkSysconfigDrift(eng *sysconfig.Engine, cfg sysconfig.Config, info platform.Info, manifestPath string) []doctorCheck {
	if sysconfig.Support(info) != sysconfig.SupportSupported {
		return nil
	}
	var checks []doctorCheck
	for _, f := range managedSysconfigFields(cfg, info) {
		checks = append(checks, sysconfigFieldCheck(eng, f, info, manifestPath))
	}
	return checks
}

// sysconfigFieldCheck builds the row for one managed field.
func sysconfigFieldCheck(eng *sysconfig.Engine, f sysconfigField, info platform.Info, manifestPath string) doctorCheck {
	c := doctorCheck{Category: "sysconfig", Name: f.domain, Status: checkOK}
	fix := "fix " + strings.ReplaceAll(f.domain, "-", "_") + " in the manifest's [sysconfig] table"

	apply := "run `dotf sysconfig" + manifestArg(manifestPath) + "`"

	f.cfg.Compare = true
	plan, err := eng.Plan(f.cfg, info)
	if err != nil {
		c.Status, c.Detail, c.Remedy = checkWarn, err.Error(), fix
		return c
	}

	var pending, drift, unread []string
	for _, s := range plan.Steps {
		pending = append(pending, s.Desc)
	}
	for _, u := range plan.Unresolved {
		if u.Drift {
			drift = append(drift, u.Reason)
		} else {
			unread = append(unread, u.Reason)
		}
	}

	switch {
	case len(pending) > 0:
		c.Status = checkWarn
		c.Detail = "host differs from the manifest (" + f.want + "); pending: " + strings.Join(pending, ", ")
		c.Remedy = apply
	case len(drift) > 0:
		c.Status = checkWarn
		c.Detail = "host differs from the manifest (" + f.want + "): " + strings.Join(drift, ", ")
		c.Remedy = "install it on this host, or " + fix
		if f.domain == "firewall" {
			c.Remedy = apply
		}
	case len(unread) > 0:
		c.Detail = "no difference found from the manifest (" + f.want + "), but not fully checked: " + strings.Join(unread, ", ")
	default:
		c.Detail = "matches the manifest (" + f.want + ")"
	}
	return c
}
