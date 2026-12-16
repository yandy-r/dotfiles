package main

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/yandy-r/dotfiles/internal/backend"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// packageProbe is the read-only probe result for one package.
type packageProbe struct {
	// applicable reports whether the package's backend can run on this host.
	applicable bool
	// provided marks a package the system supplies (see
	// backend.SystemProvider); state is not probed then.
	provided bool
	state    backend.PackageState
	// err is the probe failure, tagged with the package name. The package's
	// installed state is unknown when it is set.
	err error
}

// probePackages probes every package through a pool of at most GOMAXPROCS
// workers and returns the results indexed like pkgs, so callers' output order
// never depends on scheduling. A failed probe is recorded on its own result and
// never stops the others. Probes must stay safe to run concurrently: today they
// only look up PATH, stat files and query package databases (pacman -Q, rpm -q,
// dpkg-query, brew list, flatpak info), or, with Engine.CheckSidecars, download
// checksum sidecars, and none takes an exclusive lock.
func probePackages(pkgs []manifest.Package, engine *backend.Engine, info platform.Info) []packageProbe {
	probes := make([]packageProbe, len(pkgs))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(pkgs)) {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < len(pkgs); i = int(next.Add(1)) - 1 {
				probes[i] = probePackage(pkgs[i], engine, info)
			}
		})
	}
	wg.Wait()
	return probes
}

func probePackage(pkg manifest.Package, engine *backend.Engine, info platform.Info) packageProbe {
	var p packageProbe
	var err error
	if p.applicable, err = engine.Applicable(pkg, info); err == nil && p.applicable {
		if _, p.provided = engine.SystemProvider(pkg); !p.provided {
			p.state, err = engine.State(pkg, info)
		}
	}
	if err != nil {
		p.err = fmt.Errorf("package %q: %w", pkg.Name, err)
	}
	return p
}
