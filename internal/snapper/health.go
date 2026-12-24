package snapper

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yandy-r/dotfiles/internal/platform"
)

// Health is whether a pre-apply snapshot can work on this host.
type Health int

// Health values.
const (
	// HealthNotApplicable: not Linux, or the root filesystem is not btrfs.
	HealthNotApplicable Health = iota
	// HealthOK: snapper is installed and has a root config.
	HealthOK
	// HealthNotInstalled: no snapper binary on PATH, so Create is a no-op.
	HealthNotInstalled
	// HealthNoRootConfig: snapper is installed without a "root" config, the one
	// Create snapshots, so every snapshot fails.
	HealthNoRootConfig
)

// RootConfigPath is snapper's "root" config, which `snapper create` uses when
// it gets no -c argument.
const RootConfigPath = "/etc/snapper/configs/root"

// mountsPath lists the mounts this process sees.
const mountsPath = "/proc/self/mounts"

// Health classifies the host from files under root ("" = the real /) and the
// PATH lookup. It runs no command and needs no privilege. The error is non-nil
// only when the root config's presence could not be read.
func (s *Snapshotter) Health(root string) (Health, error) {
	if !platform.IsLinuxFamily(s.info.OS) || rootFSType(filepath.Join(root, mountsPath)) != "btrfs" {
		return HealthNotApplicable, nil
	}
	if !s.Available() {
		return HealthNotInstalled, nil
	}
	switch _, err := os.Stat(filepath.Join(root, RootConfigPath)); {
	case err == nil:
		return HealthOK, nil
	case errors.Is(err, os.ErrNotExist):
		return HealthNoRootConfig, nil
	default:
		return HealthNoRootConfig, fmt.Errorf("snapper: read root config: %w", err)
	}
}

// rootFSType returns the filesystem type mounted at /, or "" when it cannot be
// read. The last entry wins: a later mount on / hides the earlier ones.
func rootFSType(mounts string) string {
	data, err := os.ReadFile(mounts)
	if err != nil {
		return ""
	}
	fsType := ""
	for line := range strings.Lines(string(data)) {
		if f := strings.Fields(line); len(f) >= 3 && f[1] == "/" {
			fsType = f[2]
		}
	}
	return fsType
}
