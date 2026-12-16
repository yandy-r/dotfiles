package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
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
// warn. Non-Arch hosts emit no row, and neither do non-x86_64 ones: Arch Linux
// ARM has no multilib repository to enable.
func checkMultilib(confPath string, info platform.Info) []doctorCheck {
	if info.OS != platform.OSArch || info.Arch != platform.ArchX86_64 {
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
		c.Remedy = "uncomment the [multilib] section and its Include line in " + confPath + ", then sudo pacman -Syu"
	default:
		c.Detail = "multilib repository disabled (only the gaming intent needs it)"
	}
	return []doctorCheck{c}
}

// multilibIncludeDepth bounds Include recursion while scanning pacman.conf.
const multilibIncludeDepth = 5

// multilibEnabled reports whether confPath (following its Include files, as
// pacman does) declares an uncommented [multilib] section that also has a
// Server or Include line. A bare header with its Include still commented out
// is not a usable repository, so it reports false.
func multilibEnabled(confPath string) (bool, error) {
	section := ""
	found := false
	visited := make(map[string]bool)
	var scan func(path string, depth int, root bool) error
	scan = func(path string, depth int, root bool) error {
		if depth > multilibIncludeDepth || visited[path] {
			return nil
		}
		visited[path] = true
		f, err := os.Open(path)
		if err != nil {
			if root {
				return err
			}
			return nil // pacman ignores unmatched includes; so does this check
		}
		defer func() { _ = f.Close() }()
		sc := bufio.NewScanner(f)
		for sc.Scan() && !found {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
				section = strings.TrimSpace(line[1 : len(line)-1])
				continue
			}
			key, val, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			key, val = strings.TrimSpace(key), strings.TrimSpace(val)
			if section == "multilib" && (key == "Server" || key == "Include") {
				found = true
				return nil
			}
			if key == "Include" && val != "" {
				matches, _ := filepath.Glob(val)
				for _, m := range matches {
					if err := scan(m, depth+1, false); err != nil {
						return err
					}
				}
			}
		}
		return sc.Err()
	}
	if err := scan(confPath, 0, true); err != nil {
		return false, err
	}
	return found, nil
}
