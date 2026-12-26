package backend

import (
	"errors"
	osexec "os/exec"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// TestInstalled_QueryError covers every backend that asks a package database:
// a query that ran and exited non-zero means "not installed", and one that
// could not run (or was killed before it answered) is a probe error.
func TestInstalled_QueryError(t *testing.T) {
	t.Parallel()

	names := func(mgr platform.PkgMgr) map[string]string { return map[string]string{string(mgr): "tool"} }
	host := func(os platform.OS, mgr platform.PkgMgr) platform.Info {
		return platform.Info{OS: os, PkgMgr: mgr, Arch: "x86_64"}
	}
	dpkg := []string{"dpkg-query", "-W", "-f=${db:Status-Status}", "tool"}

	tests := []struct {
		name  string
		new   func(r exec.Runner) Backend
		pkg   manifest.Package
		info  platform.Info
		query []string
		// before is a query that succeeds ahead of the failing one.
		before []string
	}{
		{
			name:  "pkg pacman",
			new:   func(r exec.Runner) Backend { return newPkgBackend(r) },
			pkg:   manifest.Package{Name: "tool", Names: names(platform.PkgMgrPacman)},
			info:  host(platform.OSArch, platform.PkgMgrPacman),
			query: []string{"pacman", "-Q", "tool"},
		},
		{
			name:  "pkg apt",
			new:   func(r exec.Runner) Backend { return newPkgBackend(r) },
			pkg:   manifest.Package{Name: "tool", Names: names(platform.PkgMgrAPT)},
			info:  host(platform.OSDebian, platform.PkgMgrAPT),
			query: dpkg,
		},
		{
			name:  "aur",
			new:   func(r exec.Runner) Backend { return newAURBackend(r, nil) },
			pkg:   manifest.Package{Name: "tool"},
			info:  host(platform.OSArch, platform.PkgMgrPacman),
			query: []string{"pacman", "-Q", "tool"},
		},
		{
			name:  "repo apt",
			new:   func(r exec.Runner) Backend { return newRepoBackend(r) },
			pkg:   manifest.Package{Name: "tool", Names: names(platform.PkgMgrAPT)},
			info:  host(platform.OSDebian, platform.PkgMgrAPT),
			query: dpkg,
		},
		{
			name:  "repo dnf",
			new:   func(r exec.Runner) Backend { return newRepoBackend(r) },
			pkg:   manifest.Package{Name: "tool", Names: names(platform.PkgMgrDNF)},
			info:  host(platform.OSRedHat, platform.PkgMgrDNF),
			query: []string{"rpm", "-q", "tool"},
		},
		{
			name:  "pkg-url",
			new:   func(r exec.Runner) Backend { return newPkgURLBackend(r) },
			pkg:   manifest.Package{Name: "tool", PkgName: "tool", Format: "rpm"},
			info:  host(platform.OSRedHat, platform.PkgMgrDNF),
			query: []string{"rpm", "-q", "tool"},
		},
		{
			name:   "pkg-url repack release",
			new:    func(r exec.Runner) Backend { return newPkgURLBackend(r) },
			pkg:    manifest.Package{Name: "tool", PkgName: "tool", Format: "rpm", RPMRepackStripBuildID: true},
			info:   host(platform.OSRedHat, platform.PkgMgrDNF),
			before: []string{"rpm", "-q", "tool"},
			query:  []string{"rpm", "-q", "--qf", "%{RELEASE}", "tool"},
		},
		{
			name:  "flatpak",
			new:   func(r exec.Runner) Backend { return newFlatpakBackend(r) },
			pkg:   manifest.Package{Name: "tool", FlatpakID: "org.example.Tool"},
			info:  host(platform.OSRedHat, platform.PkgMgrDNF),
			query: []string{"flatpak", "info", "org.example.Tool"},
		},
		{
			name:  "font pacman",
			new:   func(r exec.Runner) Backend { return newFontBackend(r) },
			pkg:   manifest.Package{Name: "tool", Names: names(platform.PkgMgrPacman)},
			info:  host(platform.OSArch, platform.PkgMgrPacman),
			query: []string{"pacman", "-Q", "tool"},
		},
		{
			name:  "font brew cask",
			new:   func(r exec.Runner) Backend { return newFontBackend(r) },
			pkg:   manifest.Package{Name: "tool", Names: names(platform.PkgMgrHomebrew)},
			info:  host(platform.OSMacOS, platform.PkgMgrHomebrew),
			query: []string{"brew", "list", "--cask", "tool"},
		},
	}

	errs := []struct {
		name string
		err  error
		want bool // want a probe error
	}{
		{name: "exited non-zero", err: exectest.ExitError(t, 1)},
		{name: "could not start", err: &osexec.Error{Name: "x", Err: osexec.ErrNotFound}, want: true},
		{name: "killed", err: exectest.KilledError(t), want: true},
	}

	for _, tt := range tests {
		for _, e := range errs {
			t.Run(tt.name+"/"+e.name, func(t *testing.T) {
				t.Parallel()

				f := exectest.NewFake()
				f.AddPath("flatpak", "/usr/bin/flatpak")
				if tt.before != nil {
					f.AddCommand(tt.before[0], tt.before[1:], []byte("tool-1\n"), nil)
				}
				f.AddCommand(tt.query[0], tt.query[1:], nil, e.err)

				got, err := tt.new(f).Installed(tt.pkg, tt.info)
				if got {
					t.Error("Installed() = true, want false")
				}
				if e.want && !errors.Is(err, e.err) {
					t.Errorf("Installed() error = %v, want one wrapping %v", err, e.err)
				}
				if !e.want && err != nil {
					t.Errorf("Installed() error = %v, want nil", err)
				}
			})
		}
	}
}
