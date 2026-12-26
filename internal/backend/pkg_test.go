package backend

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

func TestPkgBackend_Install_Argv(t *testing.T) {
	t.Parallel()

	tests := []struct {
		pkgMgr platform.PkgMgr
		want   exectest.FakeCall
	}{
		{
			pkgMgr: platform.PkgMgrPacman,
			want: exectest.FakeCall{
				Name: "sudo",
				Args: []string{"pacman", "-S", "--noconfirm", "--needed", "ripgrep"},
			},
		},
		{
			pkgMgr: platform.PkgMgrAPT,
			want: exectest.FakeCall{
				Name: "sudo",
				Args: []string{"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", "ripgrep"},
			},
		},
		{
			pkgMgr: platform.PkgMgrDNF,
			want: exectest.FakeCall{
				Name: "sudo",
				Args: []string{"dnf", "install", "-y", "ripgrep"},
			},
		},
		{
			pkgMgr: platform.PkgMgrZypper,
			want: exectest.FakeCall{
				Name: "sudo",
				Args: []string{"zypper", "--non-interactive", "install", "ripgrep"},
			},
		},
		{
			pkgMgr: platform.PkgMgrHomebrew,
			want: exectest.FakeCall{
				Name: "brew",
				Args: []string{"install", "ripgrep"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(string(tt.pkgMgr), func(t *testing.T) {
			t.Parallel()

			fake := exectest.NewFake()
			b := newPkgBackend(fake)

			pkg := manifest.Package{
				Name:    "ripgrep",
				Backend: manifest.BackendPkg,
				Names: map[string]string{
					string(tt.pkgMgr): "ripgrep",
				},
			}
			info := platform.Info{PkgMgr: tt.pkgMgr}

			if err := b.Install(pkg, info); err != nil {
				t.Fatalf("Install() error = %v, want nil", err)
			}

			calls := aptRefreshStripped(t, fake.CallsSnapshot(), tt.pkgMgr)
			if calls[0].Name != tt.want.Name {
				t.Errorf("call name = %q, want %q", calls[0].Name, tt.want.Name)
			}
			if fmt.Sprint(calls[0].Args) != fmt.Sprint(tt.want.Args) {
				t.Errorf("call args = %v, want %v", calls[0].Args, tt.want.Args)
			}
			if tt.pkgMgr == platform.PkgMgrHomebrew && calls[0].Name == "sudo" {
				t.Error("brew install must never run under sudo")
			}
		})
	}
}

// aptRefreshStripped asserts the call log holds exactly one command, preceded on
// apt by the once-per-run `apt-get update`, and returns that one command.
func aptRefreshStripped(t *testing.T, calls []exectest.FakeCall, mgr platform.PkgMgr) []exectest.FakeCall {
	t.Helper()
	want := 1
	if mgr == platform.PkgMgrAPT {
		want = 2
	}
	if len(calls) != want {
		t.Fatalf("CallsSnapshot() len = %d, want %d: %v", len(calls), want, calls)
	}
	if mgr == platform.PkgMgrAPT {
		got := append([]string{calls[0].Name}, calls[0].Args...)
		if fmt.Sprint(got) != fmt.Sprint(aptUpdateArgv) {
			t.Fatalf("first apt call = %v, want %v", got, aptUpdateArgv)
		}
		return calls[1:]
	}
	return calls
}

func TestPkgBackend_APTRefresh_OncePerRun(t *testing.T) {
	t.Parallel()

	fake := exectest.NewFake()
	b := newPkgBackend(fake).(*pkgBackend)
	info := platform.Info{PkgMgr: platform.PkgMgrAPT}
	for _, name := range []string{"ripgrep", "fd-find"} {
		pkg := manifest.Package{Name: name, Backend: manifest.BackendPkg, Names: map[string]string{"apt": name}}
		if err := b.Install(pkg, info); err != nil {
			t.Fatalf("Install(%s) error = %v", name, err)
		}
		if err := b.Update(pkg, info); err != nil {
			t.Fatalf("Update(%s) error = %v", name, err)
		}
	}

	updates := 0
	for i, c := range fake.CallsSnapshot() {
		if fmt.Sprint(append([]string{c.Name}, c.Args...)) == fmt.Sprint(aptUpdateArgv) {
			updates++
			if i != 0 {
				t.Errorf("apt-get update ran at call %d, want it first", i)
			}
		}
	}
	if updates != 1 {
		t.Errorf("apt-get update ran %d times, want 1", updates)
	}
}

func TestPkgBackend_APTRefresh_FailureIsNotFatal(t *testing.T) {
	t.Parallel()

	refreshErr := errors.New("a source could not be fetched")
	installErr := errors.New("unable to locate package")
	pkg := manifest.Package{Name: "ripgrep", Backend: manifest.BackendPkg, Names: map[string]string{"apt": "ripgrep"}}
	info := platform.Info{PkgMgr: platform.PkgMgrAPT}

	// The install still runs, and succeeds, after a failed refresh.
	fake := exectest.NewFake()
	fake.RunErrors[exectest.CommandKey(aptUpdateArgv[0], aptUpdateArgv[1:]...)] = refreshErr
	if err := newPkgBackend(fake).Install(pkg, info); err != nil {
		t.Fatalf("Install() error = %v, want nil after a failed refresh", err)
	}

	// A failing install reports the refresh failure with it.
	fake = exectest.NewFake()
	fake.RunErrors[exectest.CommandKey(aptUpdateArgv[0], aptUpdateArgv[1:]...)] = refreshErr
	argv, _ := installArgv(platform.PkgMgrAPT, "ripgrep")
	fake.RunErrors[exectest.CommandKey(argv[0], argv[1:]...)] = installErr
	err := newPkgBackend(fake).Install(pkg, info)
	if !errors.Is(err, installErr) || !errors.Is(err, refreshErr) {
		t.Fatalf("Install() error = %v, want both the install and refresh errors", err)
	}
}

func TestPkgBackend_DNFExclude_Argv(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		pkgMgr platform.PkgMgr
		run    func(*pkgBackend, manifest.Package, platform.Info) error
		want   []string
	}{
		{
			name:   "install on dnf",
			pkgMgr: platform.PkgMgrDNF,
			run:    (*pkgBackend).Install,
			want:   []string{"dnf", "install", "--exclude=kf6-kmime*", "--exclude=foo", "-y", "vlc"},
		},
		{
			name:   "update on dnf",
			pkgMgr: platform.PkgMgrDNF,
			run:    (*pkgBackend).Update,
			want:   []string{"dnf", "upgrade", "--exclude=kf6-kmime*", "--exclude=foo", "-y", "vlc"},
		},
		{
			name:   "ignored on pacman",
			pkgMgr: platform.PkgMgrPacman,
			run:    (*pkgBackend).Install,
			want:   []string{"pacman", "-S", "--noconfirm", "--needed", "vlc"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fake := exectest.NewFake()
			b := newPkgBackend(fake).(*pkgBackend)
			pkg := manifest.Package{
				Name:       "vlc",
				Backend:    manifest.BackendPkg,
				Names:      map[string]string{string(tt.pkgMgr): "vlc"},
				DNFExclude: []string{"kf6-kmime*", "foo"},
			}

			if err := tt.run(b, pkg, platform.Info{PkgMgr: tt.pkgMgr}); err != nil {
				t.Fatalf("error = %v, want nil", err)
			}
			calls := fake.CallsSnapshot()
			if len(calls) != 1 {
				t.Fatalf("calls len = %d, want 1", len(calls))
			}
			if fmt.Sprint(calls[0].Args) != fmt.Sprint(tt.want) {
				t.Errorf("args = %v, want %v", calls[0].Args, tt.want)
			}
		})
	}
}

func TestPkgBackend_Update_Argv(t *testing.T) {
	t.Parallel()

	tests := []struct {
		pkgMgr platform.PkgMgr
		want   exectest.FakeCall
	}{
		{platform.PkgMgrPacman, exectest.FakeCall{Name: "sudo", Args: []string{"pacman", "-S", "--noconfirm", "--needed", "ripgrep"}}},
		{platform.PkgMgrAPT, exectest.FakeCall{Name: "sudo", Args: []string{"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "--only-upgrade", "-y", "ripgrep"}}},
		{platform.PkgMgrDNF, exectest.FakeCall{Name: "sudo", Args: []string{"dnf", "upgrade", "-y", "ripgrep"}}},
		{platform.PkgMgrZypper, exectest.FakeCall{Name: "sudo", Args: []string{"zypper", "--non-interactive", "update", "ripgrep"}}},
		{platform.PkgMgrHomebrew, exectest.FakeCall{Name: "brew", Args: []string{"upgrade", "ripgrep"}}},
	}

	for _, tt := range tests {
		t.Run(string(tt.pkgMgr), func(t *testing.T) {
			t.Parallel()

			fake := exectest.NewFake()
			b := newPkgBackend(fake).(*pkgBackend)
			pkg := manifest.Package{
				Name:    "ripgrep",
				Backend: manifest.BackendPkg,
				Names:   map[string]string{string(tt.pkgMgr): "ripgrep"},
			}
			info := platform.Info{PkgMgr: tt.pkgMgr}

			if err := b.Update(pkg, info); err != nil {
				t.Fatalf("Update() error = %v, want nil", err)
			}
			calls := aptRefreshStripped(t, fake.CallsSnapshot(), tt.pkgMgr)
			if calls[0].Name != tt.want.Name || fmt.Sprint(calls[0].Args) != fmt.Sprint(tt.want.Args) {
				t.Errorf("Update() call = %s %v, want %s %v", calls[0].Name, calls[0].Args, tt.want.Name, tt.want.Args)
			}
			if tt.pkgMgr == platform.PkgMgrHomebrew && calls[0].Name == "sudo" {
				t.Error("brew upgrade must never run under sudo")
			}
		})
	}
}

func TestPkgBackend_Remove_Argv(t *testing.T) {
	t.Parallel()

	tests := []struct {
		pkgMgr platform.PkgMgr
		want   exectest.FakeCall
	}{
		{platform.PkgMgrPacman, exectest.FakeCall{Name: "sudo", Args: []string{"pacman", "-Rns", "--noconfirm", "ripgrep"}}},
		{platform.PkgMgrAPT, exectest.FakeCall{Name: "sudo", Args: []string{"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "remove", "-y", "ripgrep"}}},
		{platform.PkgMgrDNF, exectest.FakeCall{Name: "sudo", Args: []string{"dnf", "remove", "-y", "ripgrep"}}},
		{platform.PkgMgrZypper, exectest.FakeCall{Name: "sudo", Args: []string{"zypper", "--non-interactive", "remove", "ripgrep"}}},
		{platform.PkgMgrHomebrew, exectest.FakeCall{Name: "brew", Args: []string{"uninstall", "ripgrep"}}},
	}

	for _, tt := range tests {
		t.Run(string(tt.pkgMgr), func(t *testing.T) {
			t.Parallel()

			fake := exectest.NewFake()
			b := newPkgBackend(fake).(*pkgBackend)
			pkg := manifest.Package{
				Name:    "ripgrep",
				Backend: manifest.BackendPkg,
				Names:   map[string]string{string(tt.pkgMgr): "ripgrep"},
			}
			info := platform.Info{PkgMgr: tt.pkgMgr}

			if err := b.Remove(pkg, info); err != nil {
				t.Fatalf("Remove() error = %v, want nil", err)
			}
			calls := fake.CallsSnapshot()
			if len(calls) != 1 {
				t.Fatalf("CallsSnapshot() len = %d, want 1", len(calls))
			}
			if calls[0].Name != tt.want.Name || fmt.Sprint(calls[0].Args) != fmt.Sprint(tt.want.Args) {
				t.Errorf("Remove() call = %s %v, want %s %v", calls[0].Name, calls[0].Args, tt.want.Name, tt.want.Args)
			}
			if tt.pkgMgr == platform.PkgMgrHomebrew && calls[0].Name == "sudo" {
				t.Error("brew uninstall must never run under sudo")
			}
		})
	}
}

func TestPkgBackend_Installed_QueryArgv(t *testing.T) {
	t.Parallel()

	tests := []struct {
		pkgMgr platform.PkgMgr
		want   exectest.FakeCall
		out    string
	}{
		{
			pkgMgr: platform.PkgMgrPacman,
			want:   exectest.FakeCall{Name: "pacman", Args: []string{"-Q", "ripgrep"}},
			out:    "ok",
		},
		{
			pkgMgr: platform.PkgMgrAPT,
			want:   exectest.FakeCall{Name: "dpkg-query", Args: []string{"-W", "-f=${db:Status-Status}", "ripgrep"}},
			out:    "installed",
		},
		{
			pkgMgr: platform.PkgMgrDNF,
			want:   exectest.FakeCall{Name: "rpm", Args: []string{"-q", "ripgrep"}},
			out:    "ok",
		},
		{
			pkgMgr: platform.PkgMgrZypper,
			want:   exectest.FakeCall{Name: "rpm", Args: []string{"-q", "ripgrep"}},
			out:    "ok",
		},
		{
			pkgMgr: platform.PkgMgrHomebrew,
			want:   exectest.FakeCall{Name: "brew", Args: []string{"list", "ripgrep"}},
			out:    "ok",
		},
	}

	for _, tt := range tests {
		t.Run(string(tt.pkgMgr), func(t *testing.T) {
			t.Parallel()

			fake := exectest.NewFake()
			fake.AddCommand(tt.want.Name, tt.want.Args, []byte(tt.out), nil)

			b := newPkgBackend(fake)
			pkg := manifest.Package{
				Name: "ripgrep",
				Names: map[string]string{
					string(tt.pkgMgr): "ripgrep",
				},
			}
			info := platform.Info{PkgMgr: tt.pkgMgr}

			installed, err := b.Installed(pkg, info)
			if err != nil {
				t.Fatalf("Installed() error = %v, want nil", err)
			}
			if !installed {
				t.Fatal("Installed() = false, want true")
			}

			calls := fake.CallsSnapshot()
			if len(calls) != 1 {
				t.Fatalf("CallsSnapshot() len = %d, want 1", len(calls))
			}
			if calls[0].Name != tt.want.Name {
				t.Errorf("call name = %q, want %q", calls[0].Name, tt.want.Name)
			}
			if fmt.Sprint(calls[0].Args) != fmt.Sprint(tt.want.Args) {
				t.Errorf("call args = %v, want %v", calls[0].Args, tt.want.Args)
			}
		})
	}
}

func TestPkgBackend_Installed_APTStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		out  string
		want bool
	}{
		{name: "installed", out: "installed\n", want: true},
		{name: "config-files", out: "config-files\n", want: false},
		{name: "not-installed", out: "not-installed\n", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fake := exectest.NewFake()
			fake.AddCommand("dpkg-query", []string{"-W", "-f=${db:Status-Status}", "docker-ce"}, []byte(tt.out), nil)

			b := newPkgBackend(fake)
			pkg := manifest.Package{
				Name:  "docker-ce",
				Names: map[string]string{string(platform.PkgMgrAPT): "docker-ce"},
			}
			info := platform.Info{PkgMgr: platform.PkgMgrAPT}

			installed, err := b.Installed(pkg, info)
			if err != nil {
				t.Fatalf("Installed() error = %v, want nil", err)
			}
			if installed != tt.want {
				t.Fatalf("Installed() = %v, want %v", installed, tt.want)
			}
		})
	}
}

func TestPkgBackend_Installed_NotPresent(t *testing.T) {
	t.Parallel()

	fake := exectest.NewFake()
	fake.AddCommand("pacman", []string{"-Q", "missing"}, nil, exectest.ExitError(t, 1))

	b := newPkgBackend(fake)
	pkg := manifest.Package{
		Name:  "missing",
		Names: map[string]string{string(platform.PkgMgrPacman): "missing"},
	}
	info := platform.Info{PkgMgr: platform.PkgMgrPacman}

	installed, err := b.Installed(pkg, info)
	if err != nil {
		t.Fatalf("Installed() error = %v, want nil", err)
	}
	if installed {
		t.Fatal("Installed() = true, want false")
	}
}

func TestPkgBackend_MissingPkgName_ReturnsTypedError(t *testing.T) {
	t.Parallel()

	b := newPkgBackend(exectest.NewFake())
	pkg := manifest.Package{
		Name:  "ripgrep",
		Names: map[string]string{string(platform.PkgMgrAPT): "ripgrep"},
	}
	info := platform.Info{PkgMgr: platform.PkgMgrPacman}

	if err := b.Install(pkg, info); err != nil {
		var missingErr *MissingPkgNameError
		if !errors.As(err, &missingErr) {
			t.Fatalf("Install() error = %T, want *MissingPkgNameError", err)
		}
		if missingErr.Package != "ripgrep" {
			t.Errorf("MissingPkgNameError.Package = %q, want ripgrep", missingErr.Package)
		}
		if missingErr.PkgMgr != platform.PkgMgrPacman {
			t.Errorf("MissingPkgNameError.PkgMgr = %q, want pacman", missingErr.PkgMgr)
		}
	} else {
		t.Fatal("Install() error = nil, want *MissingPkgNameError")
	}

	installed, err := b.Installed(pkg, info)
	if err != nil {
		var missingErr *MissingPkgNameError
		if !errors.As(err, &missingErr) {
			t.Fatalf("Installed() error = %T, want *MissingPkgNameError", err)
		}
	} else {
		t.Fatal("Installed() error = nil, want *MissingPkgNameError")
	}
	if installed {
		t.Error("Installed() = true, want false")
	}
}

func TestPkgBackend_UnsupportedPkgMgr_ReturnsTypedError(t *testing.T) {
	t.Parallel()

	b := newPkgBackend(exectest.NewFake())
	pkg := manifest.Package{
		Name:  "ripgrep",
		Names: map[string]string{string(platform.PkgMgrUnknown): "ripgrep"},
	}
	info := platform.Info{PkgMgr: platform.PkgMgrUnknown}

	if err := b.Install(pkg, info); err != nil {
		var unsupportedErr *UnsupportedPkgMgrError
		if !errors.As(err, &unsupportedErr) {
			t.Fatalf("Install() error = %T, want *UnsupportedPkgMgrError", err)
		}
		if unsupportedErr.PkgMgr != platform.PkgMgrUnknown {
			t.Errorf("UnsupportedPkgMgrError.PkgMgr = %q, want unknown", unsupportedErr.PkgMgr)
		}
	} else {
		t.Fatal("Install() error = nil, want *UnsupportedPkgMgrError")
	}

	installed, err := b.Installed(pkg, info)
	if err != nil {
		var unsupportedErr *UnsupportedPkgMgrError
		if !errors.As(err, &unsupportedErr) {
			t.Fatalf("Installed() error = %T, want *UnsupportedPkgMgrError", err)
		}
	} else {
		t.Fatal("Installed() error = nil, want *UnsupportedPkgMgrError")
	}
	if installed {
		t.Error("Installed() = true, want false")
	}
}

// TestPkgBackend_NativeFallback covers native_fallback (YAN-3374): on a Linux
// host whose primary manager is Homebrew, a package with no homebrew name
// installs through the native manager on PATH; everywhere else nothing changes.
func TestPkgBackend_NativeFallback(t *testing.T) {
	t.Parallel()

	onedrive := manifest.Package{
		Name:           "onedrive",
		Backend:        manifest.BackendPkg,
		NativeFallback: true,
		Names:          map[string]string{"apt": "onedrive", "dnf": "onedrive", "zypper": "onedrive"},
	}
	brewDebian := platform.Info{OS: platform.OSDebian, PkgMgr: platform.PkgMgrHomebrew}

	tests := []struct {
		name     string
		pkg      func() manifest.Package
		info     platform.Info
		paths    []string
		wantApp  bool
		wantCall []string // install argv (sudo stripped of apt's update); nil = none
	}{
		{
			name: "debian falls back to apt", pkg: func() manifest.Package { return onedrive },
			info: brewDebian, paths: []string{"brew", "apt"}, wantApp: true,
			wantCall: []string{"sudo", "env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", "onedrive"},
		},
		{
			name: "fedora falls back to dnf", pkg: func() manifest.Package { return onedrive },
			info:  platform.Info{OS: platform.OSRedHat, PkgMgr: platform.PkgMgrHomebrew},
			paths: []string{"brew", "dnf"}, wantApp: true,
			wantCall: []string{"sudo", "dnf", "install", "-y", "onedrive"},
		},
		{
			name: "opensuse falls back to zypper", pkg: func() manifest.Package { return onedrive },
			info:  platform.Info{OS: platform.OSSUSE, PkgMgr: platform.PkgMgrHomebrew},
			paths: []string{"brew", "zypper"}, wantApp: true,
			wantCall: []string{"sudo", "zypper", "--non-interactive", "install", "onedrive"},
		},
		{
			name: "no native manager on PATH", pkg: func() manifest.Package { return onedrive },
			info: brewDebian, paths: []string{"brew"}, wantApp: false,
		},
		{
			name: "opt-in is required", info: brewDebian, paths: []string{"brew", "apt"}, wantApp: false,
			pkg: func() manifest.Package { p := onedrive; p.NativeFallback = false; return p },
		},
		{
			name: "homebrew name wins", info: brewDebian, paths: []string{"brew", "apt"}, wantApp: true,
			pkg: func() manifest.Package {
				p := onedrive
				p.Names = map[string]string{"apt": "onedrive", "homebrew": "onedrive-brew"}
				return p
			},
			wantCall: []string{"brew", "install", "onedrive-brew"},
		},
		{
			name: "macos never falls back", pkg: func() manifest.Package { return onedrive },
			info:  platform.Info{OS: platform.OSMacOS, PkgMgr: platform.PkgMgrHomebrew},
			paths: []string{"brew", "apt"}, wantApp: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fake := exectest.NewFake()
			for _, p := range tt.paths {
				fake.AddPath(p, "/usr/bin/"+p)
			}
			b := newPkgBackend(fake).(*pkgBackend)
			pkg := tt.pkg()

			if got := b.applicableFor(pkg, tt.info); got != tt.wantApp {
				t.Fatalf("applicableFor() = %v, want %v", got, tt.wantApp)
			}
			if !tt.wantApp {
				return
			}
			if err := b.Install(pkg, tt.info); err != nil {
				t.Fatalf("Install() error = %v", err)
			}
			calls := fake.CallsSnapshot()
			last := calls[len(calls)-1]
			if got := append([]string{last.Name}, last.Args...); fmt.Sprint(got) != fmt.Sprint(tt.wantCall) {
				t.Errorf("install argv = %v, want %v", got, tt.wantCall)
			}
		})
	}
}

// TestAptGet_AllCallsNoninteractive keeps every backend apt-get call on
// aptGetArgv (YAN-1371): a bare "apt-get" argv element outside it would run
// without DEBIAN_FRONTEND=noninteractive, and a debconf prompt would block a
// headless run.
func TestAptGet_AllCallsNoninteractive(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if !strings.Contains(line, `"apt-get"`) {
				continue
			}
			if f == "pkg.go" && strings.Contains(line, `"DEBIAN_FRONTEND=noninteractive", "apt-get"`) {
				continue // aptGetArgv itself
			}
			t.Errorf("%s:%d: apt-get argv outside aptGetArgv: %s", f, i+1, strings.TrimSpace(line))
		}
	}
}
