package snapper

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

func writeFile(t *testing.T, root, name, content string) {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHealth(t *testing.T) {
	const btrfs = "proc /proc proc rw 0 0\n/dev/sda2 / btrfs rw,subvol=/@ 0 0\n/dev/sda1 /boot vfat rw 0 0\n"
	tests := []struct {
		name      string
		os        platform.OS
		mounts    string
		installed bool
		config    bool
		want      Health
	}{
		{"configured", platform.OSArch, btrfs, true, true, HealthOK},
		{"no root config", platform.OSRedHat, btrfs, true, false, HealthNoRootConfig},
		{"not installed", platform.OSRedHat, btrfs, false, false, HealthNotInstalled},
		{"ext4 root", platform.OSDebian, "/dev/sda2 / ext4 rw 0 0\n/dev/sdb1 /data btrfs rw 0 0\n", true, false, HealthNotApplicable},
		{"last root mount wins", platform.OSArch, "/dev/sda2 / btrfs rw 0 0\noverlay / overlay rw 0 0\n", true, false, HealthNotApplicable},
		{"mounts unreadable", platform.OSArch, "", true, false, HealthNotApplicable},
		{"macOS", platform.OSMacOS, btrfs, true, true, HealthNotApplicable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			if tt.mounts != "" {
				writeFile(t, root, mountsPath, tt.mounts)
			}
			if tt.config {
				writeFile(t, root, RootConfigPath, "SUBVOLUME=\"/\"\n")
			}
			fake := exectest.NewFake()
			if tt.installed {
				fake.AddPath("snapper", "/usr/bin/snapper")
			}
			got, err := New(fake, platform.Info{OS: tt.os}).Health(root)
			if err != nil || got != tt.want {
				t.Errorf("Health() = %v, %v; want %v, nil", got, err, tt.want)
			}
			assertZeroCalls(t, fake)
		})
	}
}

// TestHealth_UnreadableConfig covers a stat error other than "not found": it
// must be reported, not read as a missing config.
func TestHealth_UnreadableConfig(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, mountsPath, "/dev/sda2 / btrfs rw 0 0\n")
	writeFile(t, root, "/etc/snapper/configs", "a file, so stat below it fails with ENOTDIR")
	fake := exectest.NewFake()
	fake.AddPath("snapper", "/usr/bin/snapper")

	if _, err := New(fake, platform.Info{OS: platform.OSArch}).Health(root); err == nil {
		t.Error("Health() error = nil, want the stat error")
	}
}
