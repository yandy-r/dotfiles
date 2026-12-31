package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	dotfiles "github.com/yandy-r/dotfiles"
	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
	"github.com/yandy-r/dotfiles/internal/privilege"
	"github.com/yandy-r/dotfiles/internal/sysconfig"
)

// sysconfigRoot is the filesystem root passed to sysconfig.Default. Empty
// means the host root ("/"); tests override it to isolate from host binaries
// such as /usr/sbin/ufw or /usr/sbin/sshd.
var sysconfigRoot = ""

// runSysconfig resolves the manifest and CLI flags into a desired system
// Config (flag > manifest > skip), detects the host platform, and drives the
// sysconfig engine's plan/apply split for hostname/timezone/locale/shell/
// firewall. --dry-run never primes sudo (its ufw probe is `sudo -n` and fails
// closed to "status unknown"). The real apply path is gated behind an
// interactive confirmation (or --yes) and primes sudo once with a keep-alive
// before executing the plan. The one exception is a managed ufw firewall: its
// idempotency probe needs root, so sudo is primed BEFORE Plan (even when the
// host turns out converged) so a converged host still reports converged rather
// than re-enabling ufw every run. It returns exit code 1 when any step fails (or
// the confirmation is declined), and 130 when the user aborts the confirmation
// prompt with Ctrl+C or interrupts the execute step (SIGINT/SIGTERM/SIGHUP),
// which runs under the same signal context as install/apply: the in-flight
// child is killed and no further step is dispatched.
func runSysconfig(args []string, stdout, stderr io.Writer, r exec.Runner) int {
	fs := flag.NewFlagSet("sysconfig", flag.ContinueOnError)
	fs.SetOutput(stderr)

	o := setSysconfigFlags(fs)
	noUserConfig := setNoUserConfigFlag(fs)

	if err := fs.Parse(args); err != nil {
		return 2
	}
	return withRunReport("sysconfig", o.jsonOut, o.dryRun, stdout, stderr, func(stdout, stderr io.Writer, rep *runReport) int {
		if rejectStrayArgs(fs, "sysconfig", stderr) {
			return 2
		}
		return sysconfigRun(o, noUserConfigEnabled(*noUserConfig), stdout, stderr, r, rep)
	})
}

// sysconfigRun is runSysconfig after flag parsing.
func sysconfigRun(o *sysconfigOpts, noUserConfig bool, stdout, stderr io.Writer, r exec.Runner, rep *runReport) (code int) {
	m, err := manifest.Resolve(o.manifest, os.Getenv("DOTF_MANIFEST"), dotfiles.ManifestFS,
		manifestOverlayOptions(noUserConfig, stderr))
	if err != nil {
		return reportErr(stderr, err)
	}

	info := platform.Detect(r)
	cfg := resolveSysconfig(o.hostname, o.timezone, o.locale, o.shell, o.firewall, o.sshServer, m.Sysconfig)
	cfg.User = realUserName()

	// Fail fast on a mistyped --firewall (or manifest) value before any Plan or
	// privilege work: an unknown mode would otherwise silently skip on Linux or
	// flip the wrong backend on macOS. Exit 2 marks it as a usage error.
	if !sysconfig.ValidFirewallMode(cfg.Firewall) {
		_, _ = fmt.Fprintf(stderr, "%s: invalid --firewall %q: want one of ufw, firewalld, auto, off\n", progName, cfg.Firewall)
		return 2
	}
	if !sysconfig.ValidSSHServerMode(cfg.SSHServer) {
		_, _ = fmt.Fprintf(stderr, "%s: invalid --ssh-server %q: want one of on, off\n", progName, cfg.SSHServer)
		return 2
	}

	engine := sysconfig.Default(r, sysconfigRoot)

	// A managed ufw firewall needs a privileged `sudo -n ufw status` read to
	// compute an idempotent plan, so prime sudo before Plan on the apply path.
	// Read-only --dry-run is excluded: its probe fails closed to "unknown"
	// instead of prompting.
	var sudo *privilege.Sudo
	cancel := func() {}
	defer func() { cancel() }()
	if !o.dryRun && (sysconfig.FirewallPlanNeedsSudo(cfg.Firewall, info) || sysconfig.SSHServerPlanNeedsSudo(cfg.SSHServer, info)) {
		sudo = privilege.NewSudo()
		if err := sudo.Prime(r); err != nil {
			return reportErr(stderr, fmt.Errorf("sudo prime: %w", err))
		}
		cancel = sudo.KeepAlive(context.Background(), r)
	}

	plan, err := engine.Plan(cfg, info)
	if err != nil {
		return reportErr(stderr, err)
	}
	printSysconfigWarnings(stderr, plan.Warnings)

	if o.dryRun {
		rep.addPhase("sysconfig", sysconfigPlanItems(cfg, plan.Steps, plan.Skipped))
		if err := printSysconfigDryRun(stdout, cfg, plan); err != nil {
			return reportErr(stderr, err)
		}
		return 0
	}

	if len(plan.Steps) == 0 {
		rep.addPhase("sysconfig", sysconfigResultItems(sysconfig.Result{Skipped: plan.Skipped}))
		if _, err := io.WriteString(stdout, "sysconfig=converged\n"); err != nil {
			return reportErr(stderr, err)
		}
		return 0
	}

	if code, ok := confirmOrRefuse(stdout, stderr, os.Stdin, o.yes, "apply", sysconfigConfirmPrompt, "sysconfig not confirmed"); !ok {
		return code
	}

	if sudo == nil {
		sudo = privilege.NewSudo()
		if err := sudo.Prime(r); err != nil {
			return reportErr(stderr, fmt.Errorf("sudo prime: %w", err))
		}
		cancel = sudo.KeepAlive(context.Background(), r)
	}

	// Execute step: scoped to the signal context only after the confirmation,
	// so the prompt keeps its own Ctrl+C handling. The plan is runner-free
	// data, so a fresh engine over the signal-aware runner executes it.
	ctx, execR, stop := withExecutionSignals(r)
	defer stop()
	defer mapAbortExit(ctx, stderr, &code)

	res := sysconfig.Default(execR, sysconfigRoot).ExecuteContext(ctx, plan)
	rep.addPhase("sysconfig", sysconfigResultItems(res))
	for _, sr := range res.Applied {
		rep.Failures.Record("sysconfig:"+sr.Step.Domain, sr.Err)
	}
	if err := printSysconfigResults(stdout, res); err != nil {
		return reportErr(stderr, err)
	}
	printSysconfigSummary(stderr, res, sudo.KeepAliveErr())

	return sysconfigExitCode(res)
}

// sysconfigOpts holds the parsed flag values for `dotf sysconfig`.
type sysconfigOpts struct {
	manifest, hostname, timezone, locale, shell, firewall, sshServer string
	dryRun, yes, jsonOut                                             bool
}

// setSysconfigFlags registers sysconfig's flags on fs and returns the opts
// pointer they parse into. Single source of truth for sysconfig's flag surface,
// shared by runSysconfig and the help renderer (DRY — usage strings live only
// here; --manifest reuses manifestFlagUsage).
func setSysconfigFlags(fs *flag.FlagSet) *sysconfigOpts {
	o := &sysconfigOpts{}
	fs.StringVar(&o.manifest, "manifest", "", manifestFlagUsage)
	fs.StringVar(&o.hostname, "hostname", "", "set the static hostname (per-machine; flag only)")
	fs.StringVar(&o.timezone, "timezone", "", "set the IANA timezone (e.g. America/New_York)")
	fs.StringVar(&o.locale, "locale", "", "set the system locale/LANG (Linux only)")
	fs.StringVar(&o.shell, "shell", "", "set the real user's login shell")
	fs.StringVar(&o.firewall, "firewall", "", "firewall backend to enable: ufw|firewalld|auto|off")
	fs.StringVar(&o.sshServer, "ssh-server", "", "install & enable the OpenSSH server: on|off")
	fs.BoolVar(&o.dryRun, "dry-run", false, "print the plan without executing")
	fs.BoolVar(&o.yes, "yes", false, "apply without an interactive confirmation prompt")
	fs.BoolVar(&o.jsonOut, "json", false, jsonFlagUsage)
	return o
}

// resolveSysconfig builds the desired sysconfig.Config from CLI flags and the
// optional manifest [sysconfig] defaults, precedence flag > manifest > "".
// Hostname is flag-only — it is per-machine and never sourced from the
// repo-wide manifest.
func resolveSysconfig(flagHostname, flagTimezone, flagLocale, flagShell, flagFirewall, flagSSHServer string, m *manifest.Sysconfig) sysconfig.Config {
	var mTimezone, mLocale, mShell, mFirewall, mSSHServer string
	if m != nil {
		mTimezone, mLocale, mShell, mFirewall, mSSHServer = m.Timezone, m.Locale, m.Shell, m.Firewall, m.SSHServer
	}

	return sysconfig.Config{
		Hostname:  flagHostname,
		Timezone:  cmp.Or(flagTimezone, mTimezone),
		Locale:    cmp.Or(flagLocale, mLocale),
		Shell:     cmp.Or(flagShell, mShell),
		Firewall:  sysconfig.FirewallMode(cmp.Or(flagFirewall, mFirewall)),
		SSHServer: sysconfig.SSHServerMode(cmp.Or(flagSSHServer, mSSHServer)),
	}
}

// realUserName resolves the invoking non-root account whose login shell chsh
// targets. It falls back to $USER when RealUser errors and the process is not
// root; running as root without a resolvable real user yields "" so the shell
// domain is skipped rather than changing root's shell.
func realUserName() string {
	if u, err := privilege.RealUser(); err == nil {
		return u.Name
	}
	if os.Geteuid() != 0 {
		return os.Getenv("USER")
	}
	return ""
}

// stdoutIsTTY reports whether stdout is a terminal. A non-*os.File writer (a
// test's bytes.Buffer) is definitively non-interactive, so it returns false.
func stdoutIsTTY(stdout io.Writer) bool {
	f, ok := stdout.(*os.File)
	if !ok {
		return false
	}
	return isTTY(f)
}

// sysconfigConfirmPrompt gates `dotf sysconfig` before it changes the system.
const sysconfigConfirmPrompt = "apply system configuration? [y/N] "

// printSysconfigDryRun writes the resolved Config and planned Steps as
// machine-greppable key=value lines to stdout, led by a literal dry-run=true.
// Nothing is executed. The preview is emitted with a single checked write so a
// broken stdout surfaces rather than being silently dropped.
func printSysconfigDryRun(stdout io.Writer, cfg sysconfig.Config, plan sysconfig.Plan) error {
	lines := []string{"dry-run=true"}
	if cfg.Hostname != "" {
		lines = append(lines, "hostname="+cfg.Hostname)
	}
	if cfg.Timezone != "" {
		lines = append(lines, "timezone="+cfg.Timezone)
	}
	if cfg.Locale != "" {
		lines = append(lines, "locale="+cfg.Locale)
	}
	if cfg.Shell != "" {
		lines = append(lines, "shell="+cfg.Shell)
	}
	if cfg.Firewall != "" {
		lines = append(lines, "firewall="+string(cfg.Firewall))
	}
	if cfg.SSHServer != "" {
		lines = append(lines, "ssh-server="+string(cfg.SSHServer))
	}

	for _, step := range plan.Steps {
		lines = append(lines, fmt.Sprintf("step.%s=%s", step.Domain, sysconfigStepValue(step)))
	}
	if len(plan.Skipped) > 0 {
		skipped := append([]string(nil), plan.Skipped...)
		sort.Strings(skipped)
		lines = append(lines, "skipped="+strings.Join(skipped, ","))
	}

	_, err := io.WriteString(stdout, strings.Join(lines, "\n")+"\n")
	return err
}

// sysconfigStepValue renders a Step for greppable output: the space-joined
// argv for a command step, or "file:<dest>" for a file step.
func sysconfigStepValue(s sysconfig.Step) string {
	if s.File != nil {
		return "file:" + s.File.Dest
	}
	return strings.Join(s.Argv, " ")
}

// printSysconfigResults writes one result.<domain>=ok|failed line per executed
// step and a trailing skipped= line to stdout. It writes nothing when no step
// ran and no domain was skipped.
func printSysconfigResults(stdout io.Writer, res sysconfig.Result) error {
	lines := make([]string, 0, len(res.Applied)+1)
	for _, sr := range res.Applied {
		status := "ok"
		if sr.Err != nil {
			status = "failed"
		}
		lines = append(lines, fmt.Sprintf("result.%s=%s", sr.Step.Domain, status))
	}
	if len(res.Skipped) > 0 {
		skipped := append([]string(nil), res.Skipped...)
		sort.Strings(skipped)
		lines = append(lines, "skipped="+strings.Join(skipped, ","))
	}

	if len(lines) == 0 {
		return nil
	}
	_, err := io.WriteString(stdout, strings.Join(lines, "\n")+"\n")
	return err
}

// printSysconfigWarnings writes each planning warning as a dotf: warning: line
// on stderr, matching the other subcommands' diagnostic format.
func printSysconfigWarnings(stderr io.Writer, warnings []string) {
	for _, w := range warnings {
		_, _ = fmt.Fprintf(stderr, "%s: warning: %s\n", progName, w)
	}
}

// printSysconfigSummary writes an aggregate count, per-failure diagnostics, and
// any sudo keep-alive failure to stderr, mirroring printInstallSummary.
func printSysconfigSummary(stderr io.Writer, res sysconfig.Result, keepAliveErr error) {
	var failed, succeeded int
	for _, sr := range res.Applied {
		if sr.Err != nil {
			failed++
		} else {
			succeeded++
		}
	}

	_, _ = fmt.Fprintf(stderr, "%s: sysconfig summary: total=%d succeeded=%d failed=%d\n",
		progName, len(res.Applied), succeeded, failed)

	for _, sr := range res.Applied {
		if sr.Err != nil {
			_, _ = fmt.Fprintf(stderr, "%s: %s: %v\n", progName, sr.Step.Domain, sr.Err)
		}
	}
	if keepAliveErr != nil {
		_, _ = fmt.Fprintf(stderr, "%s: sudo keep-alive: %v\n", progName, keepAliveErr)
	}
}

// sysconfigExitCode returns 1 when any executed step failed, else 0.
func sysconfigExitCode(res sysconfig.Result) int {
	for _, sr := range res.Applied {
		if sr.Err != nil {
			return 1
		}
	}
	return 0
}
