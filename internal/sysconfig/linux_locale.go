// Locale planning for the systemd Linux family: locale-gen / localectl. Split
// out of linux.go, which exceeded the repo's ~500-line soft cap.

package sysconfig

import (
	"fmt"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// planLocale generates the requested locale (when it is not already available
// and is not a built-in) and sets it via localectl. The generate strategy is
// dispatched by distro family FIRST — RedHat installs the matching
// `glibc-langpack-<lang>` RPM, since Fedora ships no locale-gen at all — and
// only then by tool presence. The generate Step(s) always precede the set Step.
// When no strategy applies it falls back through resolveLocale (ultimately C).
func (c *linuxConfigurer) planLocale(cfg Config, info platform.Info, p *Plan) {
	if cfg.Locale == "" {
		p.Skipped = append(p.Skipped, "locale")
		return
	}

	avail, availErr := c.r.Output("locale", "-a")
	current, currentErr := currentLocaleLinux(c.r)
	if cfg.Compare && (availErr != nil || currentErr != nil) {
		p.unread("locale", "locale")
		return
	}

	target := cfg.Locale
	var genSteps []Step

	if !localeAvailable(avail, cfg.Locale) && !isBuiltinLocale(cfg.Locale) {
		genSteps = c.localeGenSteps(cfg.Locale, info)
	}
	if len(genSteps) == 0 && !localeAvailable(avail, cfg.Locale) {
		target = resolveLocale(cfg.Locale, avail)
	}

	needSet := normalizeLocale(current) != normalizeLocale(target)
	if len(genSteps) > 0 {
		// A freshly generated locale must be set even if the reported current
		// value happens to match the target string.
		needSet = true
	}

	if len(genSteps) == 0 && !needSet {
		p.Skipped = append(p.Skipped, "locale")
		if target != cfg.Locale {
			p.Unresolved = append(p.Unresolved, Unresolved{
				Domain: "locale",
				Reason: fmt.Sprintf("locale %q is not available and cannot be generated; using %s", cfg.Locale, target),
				Drift:  true,
			})
		}
		return
	}

	p.Steps = append(p.Steps, genSteps...)
	p.Steps = append(p.Steps, Step{
		Domain: "locale",
		Desc:   "locale LANG=" + target,
		Argv:   []string{"sudo", "localectl", "set-locale", "LANG=" + target},
	})
}

// localeGenSteps builds the generate Steps for target, choosing the strategy by
// distro family FIRST and tool presence second:
//   - RedHat: no locale-gen exists; glibc ships pre-generated locales in
//     `glibc-langpack-<lang>` RPMs, so install that.
//   - Arch, and Debian with its non-Ubuntu derivatives (BaseDistro
//     "debian"): uncomment the entry in /etc/locale.gen (a file step) then
//     run bare `locale-gen`. Debian's locale-gen ignores locale arguments and
//     only regenerates the uncommented entries, so `locale-gen <target>`
//     there would never generate a commented-out target.
//   - everything else (Ubuntu and its derivatives, whose patched locale-gen
//     accepts locale arguments): `locale-gen <target>` directly.
//
// Returns nil when no strategy applies (no locale-gen on PATH, or no derivable
// langpack); the caller then falls back through resolveLocale.
func (c *linuxConfigurer) localeGenSteps(target string, info platform.Info) []Step {
	if info.OS == platform.OSRedHat {
		pkg := langpackFor(target)
		if pkg == "" {
			return nil
		}
		return []Step{{
			Domain: "locale",
			Desc:   "install " + pkg,
			Argv:   pkgInstallArgv(info, pkg),
		}}
	}

	if _, err := c.r.LookPath("locale-gen"); err != nil {
		return nil
	}

	if info.OS == platform.OSArch || info.BaseDistro == "debian" {
		var steps []Step
		content, _ := c.fs.ReadFile("/etc/locale.gen")
		if newContent, changed := uncommentLocaleGen(content, target); changed {
			steps = append(steps, Step{
				Domain: "locale",
				Desc:   "uncomment " + target + " in /etc/locale.gen",
				File:   &FileInstall{Dest: "/etc/locale.gen", Content: newContent, Backup: true},
			})
		}
		steps = append(steps, Step{
			Domain: "locale",
			Desc:   "locale-gen",
			Argv:   []string{"sudo", "locale-gen"},
		})
		return steps
	}

	return []Step{{
		Domain: "locale",
		Desc:   "locale-gen " + target,
		Argv:   []string{"sudo", "locale-gen", target},
	}}
}

// currentLocaleLinux reads the current system LANG via localectl status,
// returning "" when none is set.
func currentLocaleLinux(r exec.Runner) (string, error) {
	out, err := r.Output("localectl", "status")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if idx := strings.Index(line, "LANG="); idx >= 0 {
			fields := strings.Fields(line[idx+len("LANG="):])
			if len(fields) > 0 {
				return fields[0], nil
			}
		}
	}
	return "", nil
}
