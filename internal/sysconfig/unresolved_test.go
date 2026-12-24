package sysconfig

import (
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// TestPlan_Unresolved covers every managed domain that yields no Step although
// the host is not known to be converged.
func TestPlan_Unresolved(t *testing.T) {
	arch := platform.Info{OS: platform.OSArch}
	redhat := platform.Info{OS: platform.OSRedHat}
	mac := platform.Info{OS: platform.OSMacOS}
	tests := []struct {
		name   string
		info   platform.Info
		cfg    Config
		bins   []string
		files  map[string]string
		cmds   map[string]string // space-joined argv -> stdout
		domain string
		reason string
		drift  bool
	}{
		{name: "shell not installed", info: arch, cfg: Config{Shell: "fish", User: "u"},
			domain: "shell", reason: `shell "fish" is not installed`, drift: true},
		{name: "shell not installed on macOS", info: mac, cfg: Config{Shell: "fish", User: "u"},
			domain: "shell", reason: `shell "fish" is not installed`, drift: true},
		{name: "no real user", info: arch, cfg: Config{Shell: "zsh"}, bins: []string{"zsh"},
			domain: "shell", reason: "no non-root user"},
		{name: "locale cannot be generated", info: arch, cfg: Config{Locale: "xx_XX.UTF-8"},
			cmds:   map[string]string{"localectl status": "System Locale: LANG=C\n"},
			domain: "locale", reason: "cannot be generated; using C", drift: true},
		{name: "ufw rules unreadable", info: arch, cfg: Config{Firewall: FirewallAuto}, bins: []string{"ufw"},
			files:  map[string]string{"etc/ufw/ufw.conf": "# ENABLED=no\nENABLED=yes\n"},
			domain: "firewall", reason: ufwUnreadable},
		{name: "ufw disabled", info: arch, cfg: Config{Firewall: FirewallAuto}, bins: []string{"ufw"},
			files:  map[string]string{"etc/ufw/ufw.conf": "ENABLED=no\nLOGLEVEL=low\n"},
			domain: "firewall", reason: "not enabled", drift: true},
		{name: "firewalld rules unreadable", info: redhat, cfg: Config{Firewall: FirewallAuto}, bins: []string{"firewall-cmd"},
			cmds:   map[string]string{"firewall-cmd --state": "running\n"},
			domain: "firewall", reason: firewalldUnreadable},
		{name: "ssh rule in ufw unreadable", info: arch, cfg: Config{SSHServer: SSHServerOn}, bins: []string{"ufw"},
			files:  map[string]string{"usr/sbin/sshd": "", "etc/ssh/ssh_host_ed25519_key": ""},
			cmds:   map[string]string{"systemctl is-active sshd": "active\n"},
			domain: "ssh-server", reason: ufwUnreadable},
		{name: "ssh rule in firewalld unreadable", info: redhat, cfg: Config{SSHServer: SSHServerOn}, bins: []string{"firewall-cmd"},
			files:  map[string]string{"usr/sbin/sshd": "", "etc/ssh/ssh_host_ed25519_key": ""},
			cmds:   map[string]string{"systemctl is-active sshd": "active\n"},
			domain: "ssh-server", reason: firewalldUnreadable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			for name, content := range tt.files {
				seedFile(t, root, name, []byte(content))
			}
			fake := exectest.NewFake()
			for _, b := range tt.bins {
				fake.AddPath(b, "/usr/bin/"+b)
			}
			for argv, out := range tt.cmds {
				f := strings.Fields(argv)
				fake.AddCommand(f[0], f[1:], []byte(out), nil)
			}

			plan, err := Default(fake, root).Plan(tt.cfg, tt.info)
			if err != nil {
				t.Fatalf("Plan() error = %v", err)
			}
			if len(plan.Steps) != 0 {
				t.Errorf("Plan() steps = %s, want none", formatSteps(plan.Steps))
			}
			if len(plan.Unresolved) != 1 {
				t.Fatalf("Plan().Unresolved = %+v, want one", plan.Unresolved)
			}
			u := plan.Unresolved[0]
			if u.Domain != tt.domain || u.Drift != tt.drift || !strings.Contains(u.Reason, tt.reason) {
				t.Errorf("Unresolved = %+v, want domain=%s drift=%v reason containing %q", u, tt.domain, tt.drift, tt.reason)
			}
		})
	}
}

// TestDarwin_Timezone_RefusedRead covers systemsetup printing a refusal with
// exit 0: the zone comes from /etc/localtime instead of the refusal text.
func TestDarwin_Timezone_RefusedRead(t *testing.T) {
	fake := exectest.NewFake()
	fake.AddCommand("systemsetup", []string{"-gettimezone"}, []byte("You need administrator access to run this tool... exiting!\n"), nil)
	fake.AddCommand("readlink", []string{"/etc/localtime"}, []byte("/var/db/timezone/zoneinfo/America/New_York\n"), nil)

	plan, err := newDarwinTest(fake, t.TempDir()).Plan(Config{Timezone: "America/New_York"}, platform.Info{OS: platform.OSMacOS})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Steps) != 0 {
		t.Errorf("Plan() steps = %s, want none", formatSteps(plan.Steps))
	}
}

// TestPlan_CompareOnlyChangesReports pins that a failed read still plans its
// Step for the callers that execute the Plan, and is Unresolved only in Compare.
func TestPlan_CompareOnlyChangesReports(t *testing.T) {
	root := t.TempDir()
	seedFile(t, root, "usr/share/zoneinfo/UTC", nil)
	seedFile(t, root, "etc/shells", []byte("/usr/bin/zsh\n"))
	for _, tt := range []struct {
		domain string
		os     platform.OS
		cfg    Config
	}{
		{"timezone", platform.OSArch, Config{Timezone: "UTC"}},
		{"timezone", platform.OSMacOS, Config{Timezone: "UTC"}},
		{"locale", platform.OSArch, Config{Locale: "en_US.UTF-8"}},
		{"shell", platform.OSArch, Config{Shell: "zsh", User: "u"}},
		{"shell", platform.OSMacOS, Config{Shell: "zsh", User: "u"}},
		{"firewall", platform.OSMacOS, Config{Firewall: FirewallAuto}},
	} {
		t.Run(tt.domain+"/"+string(tt.os), func(t *testing.T) {
			fake := exectest.NewFake() // every read fails
			fake.AddPath("zsh", "/usr/bin/zsh")
			eng := Default(fake, root)
			info := platform.Info{OS: tt.os}

			plan, err := eng.Plan(tt.cfg, info)
			if err != nil || len(plan.Steps) == 0 {
				t.Errorf("Plan() steps = %s, err = %v; want a Step", formatSteps(plan.Steps), err)
			}
			tt.cfg.Compare = true
			plan, err = eng.Plan(tt.cfg, info)
			if err != nil || len(plan.Steps) != 0 || len(plan.Unresolved) != 1 || plan.Unresolved[0].Drift {
				t.Errorf("Compare Plan() = %+v, err = %v; want one unread domain", plan, err)
			}
		})
	}
}
