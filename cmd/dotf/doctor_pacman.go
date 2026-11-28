package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/yandy-r/dotfiles/internal/platform"
)

// pacmanConfPath is the pacman configuration checkMultilib reads.
const pacmanConfPath = "/etc/pacman.conf"

// checkMultilib reports whether pacman's [multilib] repository is enabled on an
// Arch-family host. steam and every lib32-* package in the gaming intent live
// there, so a disabled repo fails those installs. A disabled repo is a warn on
// a desktop host (where gaming is plausible) and an ok row on a headless one,
// where nothing in the default set needs it. An unreadable pacman.conf is a
// warn. Non-Arch hosts emit no row.
func checkMultilib(confPath string, info platform.Info) []doctorCheck {
	if info.OS != platform.OSArch {
		return nil
	}
	c := doctorCheck{Category: "pacman", Name: "multilib", Status: checkOK}
	enabled, err := multilibEnabled(confPath)
	switch {
	case err != nil:
		c.Status = checkWarn
		c.Detail = fmt.Sprintf("could not read %s: %v", confPath, err)
		c.Remedy = "check permissions on " + confPath
	case enabled:
		c.Detail = "multilib repository enabled"
	case info.Desktop:
		c.Status = checkWarn
		c.Detail = "multilib repository disabled; steam and lib32-* gaming packages will fail to install"
		c.Remedy = "uncomment the [multilib] section and its Include line in " + confPath + ", then sudo pacman -Sy"
	default:
		c.Detail = "multilib repository disabled (only the gaming intent needs it)"
	}
	return []doctorCheck{c}
}

// multilibEnabled reports whether confPath has an uncommented [multilib]
// section header.
func multilibEnabled(confPath string) (bool, error) {
	f, err := os.Open(confPath)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "[multilib]" {
			return true, nil
		}
	}
	return false, sc.Err()
}
