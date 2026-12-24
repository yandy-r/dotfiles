package main

import (
	"fmt"
	"os"

	"github.com/yandy-r/dotfiles/internal/backend"
	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// checkLock reports on the lock install and apply verify pinned downloads
// against (lock, lockErr is lockfile.Resolve's result). lock.parse fails when it
// does not load, because install and apply then refuse to run. lock.coverage
// warns when a pinned package that applies here is stale in the lock or has no
// checksum for this platform. It is offline, so it does not replace
// `dotf lock --check`, which resolves every release again. Without a manifest
// (m nil) only a load error is reported.
func checkLock(m *manifest.Manifest, lock *lockfile.Lock, lockErr error, info platform.Info, r exec.Runner, manifestPath string) []doctorCheck {
	if lockErr != nil {
		return []doctorCheck{{
			Category: "lock", Name: "parse", Status: checkFail,
			Detail: lockErr.Error(),
			Remedy: "restore dotf.lock from git, or regenerate it with `dotf lock" + manifestArg(manifestPath) + "`",
		}}
	}
	if m == nil {
		return nil
	}

	engine := backend.Default(r, nil, "", lock)
	var gaps []doctorItem
	for _, pkg := range m.Packages {
		if why := engine.LockGap(pkg, info, lock); why != "" {
			gaps = append(gaps, doctorItem{Kind: "lock", Name: pkg.Name, Action: why})
		}
	}

	host := platformToken(info)
	coverage := doctorCheck{
		Category: "lock", Name: "coverage", Status: checkOK,
		Detail: "every pinned package that applies here has a checksum for " + host,
	}
	if len(gaps) > 0 {
		coverage.Status = checkWarn
		coverage.Detail = fmt.Sprintf("%d pinned package(s) without a current lock entry for %s", len(gaps), host)
		coverage.Remedy = "run `" + lockHostCommand(lock, info) + manifestArg(manifestPath) + "`"
		if lockfile.ResolvePath("", manifestPath, os.Getenv("DOTF_MANIFEST")) == "" {
			// The default lock is compiled into the binary; `dotf lock` writes
			// the repo's copy.
			coverage.Remedy += " in the dotfiles repo, then use a dotf built or released with that lock"
		}
		coverage.Items = gaps
	}
	return []doctorCheck{
		{
			Category: "lock", Name: "parse", Status: checkOK,
			Detail: fmt.Sprintf("dotf.lock loads; %d locked package(s)", len(lock.Packages)),
		},
		coverage,
	}
}

// lockHostCommand is the `dotf lock` command that adds this host's platform and
// keeps every platform the lock already records.
func lockHostCommand(lock *lockfile.Lock, info platform.Info) string {
	var targets []platform.Info
	for _, tok := range committedTargets(lock) {
		if t, err := parsePlatform(tok); err == nil {
			targets = appendTarget(targets, t)
		}
	}
	return refreshCommand(targets, []platform.Info{lockTarget(info.OS, info.Arch)})
}
