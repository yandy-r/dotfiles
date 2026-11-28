package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yandy-r/dotfiles/internal/platform"
)

func TestCheckMultilib(t *testing.T) {
	enabled := "[options]\nArchitecture = auto\n\n[core]\nInclude = /etc/pacman.d/mirrorlist\n\n[multilib]\nInclude = /etc/pacman.d/mirrorlist\n"
	disabled := "[options]\n\n[core]\nInclude = /etc/pacman.d/mirrorlist\n\n#[multilib]\n#Include = /etc/pacman.d/mirrorlist\n"

	tests := []struct {
		name    string
		info    platform.Info
		conf    *string // nil: file missing
		want    checkStatus
		wantRow bool
	}{
		{"non-arch emits no row", platform.Info{OS: platform.OSRedHat, Desktop: true}, &disabled, "", false},
		{"enabled", platform.Info{OS: platform.OSArch, Desktop: true}, &enabled, checkOK, true},
		{"disabled on desktop warns", platform.Info{OS: platform.OSArch, Desktop: true}, &disabled, checkWarn, true},
		{"disabled headless is ok", platform.Info{OS: platform.OSArch}, &disabled, checkOK, true},
		{"unreadable warns", platform.Info{OS: platform.OSArch}, nil, checkWarn, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "pacman.conf")
			if tt.conf != nil {
				if err := os.WriteFile(path, []byte(*tt.conf), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			got := checkMultilib(path, tt.info)
			if !tt.wantRow {
				if len(got) != 0 {
					t.Fatalf("want no row, got %+v", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("want 1 row, got %d", len(got))
			}
			if got[0].Category != "pacman" || got[0].Name != "multilib" {
				t.Errorf("row = %s.%s, want pacman.multilib", got[0].Category, got[0].Name)
			}
			if got[0].Status != tt.want {
				t.Errorf("status = %s, want %s (detail %q)", got[0].Status, tt.want, got[0].Detail)
			}
			if got[0].Status == checkWarn && got[0].Remedy == "" {
				t.Error("warn row has no remedy")
			}
		})
	}
}
