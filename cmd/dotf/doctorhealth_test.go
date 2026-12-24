package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/platform"
	"github.com/yandy-r/dotfiles/internal/snapper"
	"github.com/yandy-r/dotfiles/internal/sysconfig"
)

// seedRoot writes files (root-relative name -> content) into a new temp root.
func seedRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// convergedSysconfig is a host that matches convergedConfig, with a sudo that
// would answer if it were asked.
func convergedSysconfig(t *testing.T) (*exectest.Fake, string) {
	t.Helper()
	fake := exectest.NewFake()
	fake.AddPath("zsh", "/usr/bin/zsh")
	fake.AddPath("ufw", "/usr/bin/ufw")
	fake.AddCommand("timedatectl", []string{"show", "-p", "Timezone", "--value"}, []byte("America/New_York\n"), nil)
	fake.AddCommand("locale", []string{"-a"}, []byte("C\nen_US.utf8\n"), nil)
	fake.AddCommand("localectl", []string{"status"}, []byte("System Locale: LANG=en_US.UTF-8\n"), nil)
	fake.AddCommand("getent", []string{"passwd", "u"}, []byte("u:x:1000:1000::/home/u:/usr/bin/zsh\n"), nil)
	fake.AddCommand("systemctl", []string{"is-active", "sshd"}, []byte("active\n"), nil)
	fake.AddCommand("sudo", []string{"-n", "ufw", "status"}, []byte("Status: inactive\n"), nil)
	return fake, seedRoot(t, map[string]string{
		"usr/share/zoneinfo/America/New_York": "",
		"etc/shells":                          "/usr/bin/zsh\n",
		"etc/ufw/ufw.conf":                    "ENABLED=yes\n",
		"usr/sbin/sshd":                       "",
		"etc/ssh/ssh_host_ed25519_key":        "",
	})
}

func convergedConfig() sysconfig.Config {
	return sysconfig.Config{
		Timezone: "America/New_York", Locale: "en_US.UTF-8", Shell: "zsh", User: "u",
		Firewall: sysconfig.FirewallAuto, SSHServer: sysconfig.SSHServerOn,
	}
}

// driftRows runs the drift check through noSudoRunner and fails the test if
// sudo was reached.
func driftRows(t *testing.T, fake *exectest.Fake, root string, cfg sysconfig.Config, info platform.Info) map[string]doctorCheck {
	t.Helper()
	rows := map[string]doctorCheck{}
	for _, c := range checkSysconfigDrift(sysconfig.Default(noSudoRunner{Runner: fake}, root), cfg, info, "") {
		if c.Category != "sysconfig" {
			t.Errorf("category = %q, want sysconfig", c.Category)
		}
		if c.Status != checkOK && c.Remedy == "" {
			t.Errorf("%s is %s without a remedy", c.Name, c.Status)
		}
		rows[c.Name] = c
	}
	for _, call := range fake.CallsSnapshot() {
		if call.Name == "sudo" {
			t.Errorf("doctor ran sudo %v", call.Args)
		}
	}
	return rows
}

func TestCheckSysconfigDrift_Converged(t *testing.T) {
	fake, root := convergedSysconfig(t)
	rows := driftRows(t, fake, root, convergedConfig(), archInfo())
	if len(rows) != 5 {
		t.Fatalf("rows = %v, want the 5 managed fields", rows)
	}
	for name, c := range rows {
		if c.Status != checkOK {
			t.Errorf("%s = %s (%s), want ok", name, c.Status, c.Detail)
		}
	}
	for _, name := range []string{"firewall", "ssh-server"} {
		if !strings.Contains(rows[name].Detail, "not fully checked") {
			t.Errorf("%s detail = %q, want it to admit the unread rules", name, rows[name].Detail)
		}
	}
}

// TestCheckSysconfigDrift_PerField drifts one field at a time and wants a
// warning on that row only.
func TestCheckSysconfigDrift_PerField(t *testing.T) {
	tests := []struct {
		field, detail string
		drift         func(t *testing.T, fake *exectest.Fake, root string, cfg *sysconfig.Config)
	}{
		{"timezone", "pending: timezone=America/New_York", func(_ *testing.T, f *exectest.Fake, _ string, _ *sysconfig.Config) {
			f.AddCommand("timedatectl", []string{"show", "-p", "Timezone", "--value"}, []byte("UTC\n"), nil)
		}},
		// An invalid zone makes Plan fail; the other fields must still be checked.
		{"timezone", "unknown timezone", func(_ *testing.T, _ *exectest.Fake, _ string, cfg *sysconfig.Config) {
			cfg.Timezone = "Nowhere/Land"
		}},
		{"locale", "pending: locale LANG=en_US.UTF-8", func(_ *testing.T, f *exectest.Fake, _ string, _ *sysconfig.Config) {
			f.AddCommand("localectl", []string{"status"}, []byte("System Locale: LANG=C\n"), nil)
		}},
		{"shell", "pending: usermod -s /usr/bin/zsh u", func(_ *testing.T, f *exectest.Fake, _ string, _ *sysconfig.Config) {
			f.AddCommand("getent", []string{"passwd", "u"}, []byte("u:x:1000:1000::/home/u:/bin/bash\n"), nil)
		}},
		// passwd(5): an empty shell field means /bin/sh, not an unreadable shell.
		{"shell", "pending: usermod -s /usr/bin/zsh u", func(_ *testing.T, f *exectest.Fake, _ string, _ *sysconfig.Config) {
			f.AddCommand("getent", []string{"passwd", "u"}, []byte("u:x:1000:1000::/home/u:\n"), nil)
		}},
		{"shell", `shell "fish" is not installed`, func(_ *testing.T, _ *exectest.Fake, _ string, cfg *sysconfig.Config) {
			cfg.Shell = "fish"
		}},
		{"firewall", "not enabled", func(t *testing.T, _ *exectest.Fake, root string, _ *sysconfig.Config) {
			if err := os.WriteFile(filepath.Join(root, "etc/ufw/ufw.conf"), []byte("ENABLED=no\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"ssh-server", "pending: enable sshd", func(_ *testing.T, f *exectest.Fake, _ string, _ *sysconfig.Config) {
			f.AddCommand("systemctl", []string{"is-active", "sshd"}, []byte("inactive\n"), errors.New("exit status 3"))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.field+"/"+tt.detail, func(t *testing.T) {
			fake, root := convergedSysconfig(t)
			cfg := convergedConfig()
			tt.drift(t, fake, root, &cfg)
			rows := driftRows(t, fake, root, cfg, archInfo())
			if len(rows) != 5 {
				t.Fatalf("rows = %v, want the 5 managed fields", rows)
			}
			for name, c := range rows {
				want := checkOK
				if name == tt.field {
					want = checkWarn
					if !strings.Contains(c.Detail, tt.detail) {
						t.Errorf("%s detail = %q, want %q", name, c.Detail, tt.detail)
					}
				}
				if c.Status != want {
					t.Errorf("%s = %s (%s), want %s", name, c.Status, c.Detail, want)
				}
			}
		})
	}
}

// TestCheckSysconfigDrift_Unreadable covers a host whose current values cannot
// be read (no systemd): that is not drift, and `dotf sysconfig` could not fix it.
func TestCheckSysconfigDrift_Unreadable(t *testing.T) {
	converged, root := convergedSysconfig(t)
	fake := exectest.NewFake()
	fake.Found = converged.Found
	for name, c := range driftRows(t, fake, root, convergedConfig(), archInfo()) {
		if c.Status != checkOK || !strings.Contains(c.Detail, "not fully checked") {
			t.Errorf("%s = %s (%s), want ok and not fully checked", name, c.Status, c.Detail)
		}
	}
}

// TestCheckSysconfigDrift_NoFirewallTool: without a firewall installed or
// managed, ssh-server needs no firewall rule, so a running sshd is converged.
func TestCheckSysconfigDrift_NoFirewallTool(t *testing.T) {
	for _, info := range []platform.Info{archInfo(), {OS: platform.OSRedHat}} {
		fake, root := convergedSysconfig(t)
		delete(fake.Found, "ufw")
		c := driftRows(t, fake, root, sysconfig.Config{SSHServer: sysconfig.SSHServerOn}, info)["ssh-server"]
		if c.Status != checkOK || !strings.Contains(c.Detail, "matches") {
			t.Errorf("%s: ssh-server = %s (%s), want a match", info.OS, c.Status, c.Detail)
		}
	}
}

// TestCheckSysconfigDrift_UfwOffPath: Debian keeps /usr/sbin out of a normal
// user's PATH, so ufw there is installed, not missing.
func TestCheckSysconfigDrift_UfwOffPath(t *testing.T) {
	fake, root := convergedSysconfig(t)
	delete(fake.Found, "ufw")
	if err := os.WriteFile(filepath.Join(root, "usr/sbin/ufw"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if c := driftRows(t, fake, root, convergedConfig(), archInfo())["firewall"]; c.Status != checkOK {
		t.Errorf("firewall = %s (%s), want ok", c.Status, c.Detail)
	}
}

// TestNoSudoRunner_Root: root reads the firewall rules directly, still without
// sudo, so the row is a full verdict.
func TestNoSudoRunner_Root(t *testing.T) {
	fake, root := convergedSysconfig(t)
	fake.AddCommand("ufw", []string{"status"}, []byte("Status: active\n\nOpenSSH ALLOW Anywhere\n"), nil)
	eng := sysconfig.Default(noSudoRunner{Runner: fake, root: true}, root)
	for _, c := range checkSysconfigDrift(eng, convergedConfig(), archInfo(), "") {
		if c.Status != checkOK || !strings.Contains(c.Detail, "matches") {
			t.Errorf("%s = %s (%s), want a full match", c.Name, c.Status, c.Detail)
		}
	}
	for _, call := range fake.CallsSnapshot() {
		if call.Name == "sudo" {
			t.Errorf("doctor ran sudo %v", call.Args)
		}
	}
}

// TestCheckSysconfigDrift_Rows pins which fields get a row.
func TestCheckSysconfigDrift_Rows(t *testing.T) {
	off := sysconfig.Config{Firewall: sysconfig.FirewallOff, SSHServer: sysconfig.SSHServerOff, User: "u"}
	tests := []struct {
		name string
		cfg  sysconfig.Config
		info platform.Info
		want []string
	}{
		{"nothing managed", sysconfig.Config{User: "u"}, archInfo(), nil},
		{"off is not a desired state", off, archInfo(), nil},
		{"macOS has no locale or ssh-server", convergedConfig(), macInfo(), []string{"timezone", "shell", "firewall"}},
		{"unsupported OS", convergedConfig(), platform.Info{OS: platform.OSWindows}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows := driftRows(t, exectest.NewFake(), t.TempDir(), tt.cfg, tt.info)
			if len(rows) != len(tt.want) {
				t.Fatalf("rows = %v, want %v", rows, tt.want)
			}
			for _, name := range tt.want {
				if _, ok := rows[name]; !ok {
					t.Errorf("row %q missing", name)
				}
			}
		})
	}
}

const lockedPkgManifest = `[[package]]
name = "tool"
backend = "github-release"
repo = "o/r"
tag = "v2"
asset = "tool.tar.gz"
checksums_asset = "SHA256SUMS"

[intents.base]
default = true
packages = ["tool"]
`

func toolLock(tag, os string) *lockfile.Lock {
	return &lockfile.Lock{Version: lockfile.Version, Packages: []lockfile.LockedPackage{{
		Name: "tool", Backend: "github-release", Tag: tag,
		Artifacts: []lockfile.Artifact{{OS: os, Arch: "amd64", Asset: "tool.tar.gz", SHA256: "abc"}},
	}}}
}

func TestCheckLock(t *testing.T) {
	m := parsePkgManifest(t, lockedPkgManifest)
	run := func(l *lockfile.Lock, err error) []doctorCheck {
		return checkLock(m, l, err, archInfo(), exectest.NewFake(), "/tmp/my m/packages.toml")
	}

	t.Run("covered", func(t *testing.T) {
		checks := run(toolLock("v2", "arch"), nil)
		for _, name := range []string{"parse", "coverage"} {
			if c, ok := findCheck(checks, "lock", name); !ok || c.Status != checkOK {
				t.Errorf("lock.%s = %+v, want ok", name, c)
			}
		}
	})
	t.Run("platform missing", func(t *testing.T) {
		c, _ := findCheck(run(toolLock("v2", "debian"), nil), "lock", "coverage")
		if c.Status != checkWarn || len(c.Items) != 1 {
			t.Fatalf("lock.coverage = %+v, want warn with one item", c)
		}
		if got := doctorItemLine(c.Items[0]); got != "tool: no locked artifact for arch/amd64" {
			t.Errorf("item line = %q", got)
		}
		// The command must keep the platform the lock already has.
		if want := "`dotf lock --platform debian/amd64 --platform arch/amd64 --manifest '/tmp/my m/packages.toml'`"; !strings.Contains(c.Remedy, want) {
			t.Errorf("remedy = %q, want %s", c.Remedy, want)
		}
	})
	t.Run("embedded lock", func(t *testing.T) {
		t.Setenv("DOTF_MANIFEST", "")
		checks := checkLock(m, toolLock("v2", "debian"), nil, archInfo(), exectest.NewFake(), "")
		c, _ := findCheck(checks, "lock", "coverage")
		if strings.Contains(c.Remedy, "--manifest") || !strings.Contains(c.Remedy, "built or released with that lock") {
			t.Errorf("remedy = %q, want it to say the lock is compiled in", c.Remedy)
		}
	})
	t.Run("stale tag", func(t *testing.T) {
		c, _ := findCheck(run(toolLock("v1", "arch"), nil), "lock", "coverage")
		if c.Status != checkWarn || len(c.Items) != 1 || !strings.Contains(c.Items[0].Action, "locked at v1") {
			t.Errorf("lock.coverage = %+v, want a stale-tag item", c)
		}
	})
	t.Run("does not load", func(t *testing.T) {
		checks := run(nil, errors.New("lockfile: decode: boom"))
		if len(checks) != 1 || checks[0].Name != "parse" || checks[0].Status != checkFail || !strings.Contains(checks[0].Remedy, "--manifest '/tmp/my m/packages.toml'") {
			t.Errorf("checks = %+v, want only a failing lock.parse", checks)
		}
	})
	t.Run("no manifest", func(t *testing.T) {
		if got := checkLock(nil, toolLock("v2", "arch"), nil, archInfo(), exectest.NewFake(), ""); got != nil {
			t.Errorf("checks = %+v, want none", got)
		}
	})
}

func TestCheckSnapper(t *testing.T) {
	const mounts = "proc/self/mounts"
	btrfs := map[string]string{mounts: "/dev/sda2 / btrfs rw 0 0\n"}
	configured := map[string]string{mounts: btrfs[mounts], "etc/snapper/configs/root": ""}
	unreadable := map[string]string{mounts: btrfs[mounts], "etc/snapper/configs": ""}
	tests := []struct {
		name      string
		files     map[string]string
		installed bool
		want      checkStatus // "" means no row
		remedy    string
	}{
		{"configured", configured, true, checkOK, ""},
		{"no config", btrfs, true, checkWarn, "run `sudo snapper -c root create-config /`"},
		{"not installed", btrfs, false, checkWarn, "install snapper"},
		{"unreadable", unreadable, true, checkWarn, "check permissions"},
		{"not btrfs", map[string]string{mounts: "/dev/sda2 / ext4 rw 0 0\n"}, true, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := exectest.NewFake()
			if tt.installed {
				fake.AddPath("snapper", "/usr/bin/snapper")
			}
			checks := checkSnapper(snapper.New(fake, archInfo()), seedRoot(t, tt.files))
			if tt.want == "" {
				if len(checks) != 0 {
					t.Errorf("checks = %+v, want none", checks)
				}
				return
			}
			if len(checks) != 1 || checks[0].Status != tt.want || !strings.Contains(checks[0].Remedy, tt.remedy) {
				t.Errorf("checks = %+v, want %s with remedy %q", checks, tt.want, tt.remedy)
			}
		})
	}
}

// TestRunDoctor_SysconfigAndLock proves the new rows reach the output, that
// drift stays a warning, that a corrupt lock fails the run, and that a managed
// firewall never makes doctor run sudo.
func TestRunDoctor_SysconfigAndLock(t *testing.T) {
	t.Setenv("DOTFILES_ROOT", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	path := writeManifestFile(t, singlePkgManifest+"\n[sysconfig]\ntimezone = \"Nowhere/Land\"\nfirewall = \"ufw\"\n")
	fake := healthyDoctorFake()
	fake.AddPath("ufw", "/usr/bin/ufw")

	run := func() (int, string) {
		var stdout, stderr bytes.Buffer
		code := runDoctor([]string{"--manifest", path, "--no-user-config"}, &stdout, &stderr, fake)
		return code, stdout.String()
	}

	code, out := run()
	if code != 0 {
		t.Errorf("code = %d, want 0 (drift only warns)", code)
	}
	for _, want := range []string{"check.sysconfig.timezone=warn", "check.sysconfig.firewall=", "check.lock.parse=ok", "check.lock.coverage=ok"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}
	for _, call := range fake.CallsSnapshot() {
		if call.Name == "sudo" {
			t.Errorf("doctor ran sudo %v", call.Args)
		}
	}

	if err := os.WriteFile(lockfile.SiblingPath(path), []byte("version = \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := run(); code != 1 || !strings.Contains(out, "check.lock.parse=fail") {
		t.Errorf("corrupt lock: code = %d, stdout:\n%s", code, out)
	}
}
