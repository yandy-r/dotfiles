package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

// testAdditionsManifest has a gaming intent with one optional member (steam)
// and a default base intent with one optional member (fd). bat requires fd,
// so --with bat checks that requires still run after the additions.
const testAdditionsManifest = testRustProvider + `
[intents.base]
description = "base"
default = true
packages = ["rg"]
optional = ["fd"]

[intents.gaming]
description = "gaming"
default = false
packages = ["lutris"]
optional = ["steam"]

[[package]]
name = "rg"
backend = "toolchain"
tool = "cargo"

[[package]]
name = "fd"
backend = "toolchain"
tool = "cargo"

[[package]]
name = "bat"
backend = "toolchain"
tool = "cargo"
requires = ["fd"]

[[package]]
name = "lutris"
backend = "toolchain"
tool = "cargo"

[[package]]
name = "steam"
backend = "toolchain"
tool = "cargo"
`

// planned returns the packages= line of a dry-run plan.
func planned(t *testing.T, out string) []string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(line, "packages="); ok {
			if v == "" {
				return nil
			}
			return strings.Split(v, ",")
		}
	}
	t.Fatalf("no packages= line in %q", out)
	return nil
}

func TestRunInstall_WithAndAll(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{"bare install selects the default intents", nil, []string{"rust", "rg"}},
		{"bare --all selects the whole manifest", []string{"--all"}, []string{"rust", "rg", "fd", "bat", "lutris", "steam"}},
		{"bare --with adds to the default set", []string{"--with", "steam"}, []string{"rust", "rg", "steam"}},
		{"intent alone leaves optional members out", []string{"--intent", "gaming"}, []string{"rust", "lutris"}},
		{"--all adds the intent's optional members", []string{"--intent", "gaming", "--all"}, []string{"rust", "lutris", "steam"}},
		{"--with adds the named package", []string{"--intent", "gaming", "--with", "steam"}, []string{"rust", "lutris", "steam"}},
		{"--with adds a package from another intent", []string{"--intent", "gaming", "--with", "rg"}, []string{"rust", "rg", "lutris"}},
		{"--all only adds optional members of selected intents", []string{"--intent", "gaming", "--all", "--with", "rg"}, []string{"rust", "rg", "lutris", "steam"}},
		{"--skip runs after --with", []string{"--intent", "gaming", "--with", "steam", "--skip", "steam"}, []string{"rust", "lutris"}},
		{"--skip runs after --all", []string{"--intent", "gaming", "--all", "--skip", "steam"}, []string{"rust", "lutris"}},
		{"requires run after --with", []string{"--intent", "gaming", "--with", "bat"}, []string{"rust", "fd", "bat", "lutris"}},
		{"--with is repeatable", []string{"--intent", "gaming", "--with", "steam", "--with", "rg"}, []string{"rust", "rg", "lutris", "steam"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manifestPath := writeTestManifest(t, testAdditionsManifest)
			var stdout, stderr bytes.Buffer
			args := append([]string{"--manifest", manifestPath, "--dry-run"}, tt.args...)
			if code := runInstall(args, &stdout, &stderr, newInstallFake(t)); code != 0 {
				t.Fatalf("runInstall(%v) code = %d, want 0; stderr=%q", tt.args, code, stderr.String())
			}
			if got := planned(t, stdout.String()); !slices.Equal(got, tt.want) {
				t.Errorf("packages = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestRunInstall_WithInstalls checks a real (non-dry-run) install honors --with.
func TestRunInstall_WithInstalls(t *testing.T) {
	manifestPath := writeTestManifest(t, testAdditionsManifest)
	f := newInstallFake(t)
	var stdout, stderr bytes.Buffer
	code := runInstall([]string{"--manifest", manifestPath, "--intent", "gaming", "--with", "steam"}, &stdout, &stderr, f)
	if code != 0 {
		t.Fatalf("runInstall code = %d, want 0; stderr=%q", code, stderr.String())
	}
	if cargoInstallIndex(f.CallsSnapshot(), "steam") < 0 {
		t.Errorf("--with steam did not install steam; calls=%+v", f.CallsSnapshot())
	}
}

// TestRunInstall_WithAndAllUsageErrors covers every conflict and the unknown
// name: each exits 2 with its diagnostic and runs no install or sudo command.
func TestRunInstall_WithAndAllUsageErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"unknown --with name", []string{"--with", "nope"}, `unknown package "nope"; manifest defines: bat, fd, lutris, rg, rust, steam`},
		{"unknown --with name dry-run", []string{"--dry-run", "--with", "nope"}, `unknown package "nope"`},
		{"--with with --only", []string{"--with", "steam", "--only", "rg"}, errWithAndOnly.Error()},
		{"--with with a package name", []string{"rg", "--with", "steam"}, errWithAndOnly.Error()},
		{"--with with --update", []string{"--update", "rg", "--with", "steam"}, errWithAndOnly.Error()},
		{"--with with --update and --intent", []string{"--update", "--intent", "gaming", "--with", "steam"}, errAddsWithAction.Error()},
		{"--with with --remove", []string{"--remove", "--intent", "gaming", "--with", "steam"}, errAddsWithAction.Error()},
		{"--all with --update", []string{"--update", "--intent", "gaming", "--all"}, errAddsWithAction.Error()},
		{"--all with --remove", []string{"--remove", "rg", "--all"}, errAddsWithAction.Error()},
		// --all is not the target update/remove require: alone it is still
		// the --with/--all conflict, never a silent whole-set update.
		{"--all is not an update target", []string{"--update", "--all"}, errAddsWithAction.Error()},
		{"--all is not a remove target", []string{"--remove", "--all"}, errAddsWithAction.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manifestPath := writeTestManifest(t, testAdditionsManifest)
			f := newInstallFake(t)
			var stdout, stderr bytes.Buffer
			code := runInstall(append([]string{"--manifest", manifestPath}, tt.args...), &stdout, &stderr, f)
			if code != 2 {
				t.Fatalf("runInstall(%v) code = %d, want 2; stderr=%q", tt.args, code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("stderr = %q, want %q", stderr.String(), tt.want)
			}
			for _, c := range f.CallsSnapshot() {
				if c.Name == "sudo" || c.Name == "cargo" {
					t.Errorf("ran %s %v after a usage error", c.Name, c.Args)
				}
			}
		})
	}
}

func TestRunApply_WithAndAll(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{"defaults leave optional members out", nil, []string{"rust", "rg"}},
		{"--all adds the default intents' optional members", []string{"--all"}, []string{"rust", "rg", "fd"}},
		{"--gaming leaves optional members out", []string{"--gaming"}, []string{"rust", "rg", "lutris"}},
		{"--gaming --all adds the gaming members", []string{"--gaming", "--all"}, []string{"rust", "rg", "fd", "lutris", "steam"}},
		{"--gaming --with steam adds steam", []string{"--gaming", "--with", "steam"}, []string{"rust", "rg", "lutris", "steam"}},
		{"--intent narrows what --all reaches", []string{"--intent", "gaming", "--all"}, []string{"rust", "lutris", "steam"}},
		{"--skip runs after --with", []string{"--with", "steam", "--skip", "steam"}, []string{"rust", "rg"}},
		{"requires run after --with", []string{"--with", "bat"}, []string{"rust", "rg", "fd", "bat"}},
	}
	for _, mode := range []string{"dry-run", "headless"} {
		for _, tt := range tests {
			t.Run(mode+"/"+tt.name, func(t *testing.T) {
				t.Setenv("DOTFILES_ROOT", t.TempDir())
				t.Setenv("HOME", t.TempDir())
				manifestPath := writeTestManifest(t, testAdditionsManifest)
				f := newApplyFake(t)
				f.AddPath("cargo", "/usr/bin/cargo")

				args := []string{"--manifest", manifestPath, "--headless"}
				if mode == "dry-run" {
					args = append(args, "--dry-run")
				}
				var stdout, stderr bytes.Buffer
				code := runApply(append(args, tt.args...), &stdout, &stderr, f)
				if code != 0 {
					t.Fatalf("runApply(%v) code = %d, want 0; stderr=%q", tt.args, code, stderr.String())
				}
				if mode == "dry-run" {
					if got := planned(t, stdout.String()); !slices.Equal(got, tt.want) {
						t.Errorf("packages = %v, want %v", got, tt.want)
					}
					return
				}
				for _, name := range []string{"rg", "fd", "bat", "lutris", "steam"} {
					installed := cargoInstallIndex(f.CallsSnapshot(), name) >= 0
					if installed != slices.Contains(tt.want, name) {
						t.Errorf("%s installed = %v, want %v", name, installed, !installed)
					}
				}
			})
		}
	}
}

func TestRunApply_WithAndAllUsageErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"unknown --with name", []string{"--headless", "--with", "nope"}, `unknown package "nope"; manifest defines: bat, fd, lutris, rg, rust, steam`},
		{"unknown --with name dry-run", []string{"--dry-run", "--with", "nope"}, `unknown package "nope"`},
		{"--with with --only", []string{"--headless", "--with", "steam", "--only", "rg"}, errWithAndOnly.Error()},
		{"--with with --only dry-run", []string{"--dry-run", "--with", "steam", "--only", "rg"}, errWithAndOnly.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("DOTFILES_ROOT", t.TempDir())
			t.Setenv("HOME", t.TempDir())
			manifestPath := writeTestManifest(t, testAdditionsManifest)
			f := newApplyFake(t)
			var stdout, stderr bytes.Buffer
			code := runApply(append([]string{"--manifest", manifestPath}, tt.args...), &stdout, &stderr, f)
			if code != 2 {
				t.Fatalf("runApply(%v) code = %d, want 2; stderr=%q", tt.args, code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("stderr = %q, want %q", stderr.String(), tt.want)
			}
			for _, c := range f.CallsSnapshot() {
				if c.Name == "sudo" || c.Name == "cargo" {
					t.Errorf("ran %s %v after a usage error", c.Name, c.Args)
				}
			}
		})
	}
}

// TestWithAdditions_PlatformSiblings checks --with expands a name with its
// platform siblings, like --only, and keeps manifest order.
func TestWithAdditions_PlatformSiblings(t *testing.T) {
	m := &manifest.Manifest{
		Intents: map[string]manifest.Intent{"desktop": {Packages: []string{"ghostty"}, Optional: []string{"gimp"}}},
		Packages: []manifest.Package{
			{Name: "ghostty"}, {Name: "obsidian"}, {Name: "obsidian-arm64"}, {Name: "obsidian-macos"}, {Name: "gimp"},
		},
	}
	got, err := withAdditions(m, packagesByName(m, []string{"ghostty"}), []string{"desktop"}, false, []string{"obsidian"})
	if err != nil {
		t.Fatalf("withAdditions error = %v", err)
	}
	var names []string
	for _, pkg := range got {
		names = append(names, pkg.Name)
	}
	if want := []string{"ghostty", "obsidian", "obsidian-arm64", "obsidian-macos"}; !slices.Equal(names, want) {
		t.Errorf("withAdditions = %v, want %v", names, want)
	}
}

// TestResolveApplyOptions_WithAndAllPassThrough checks the additions reach
// applyOptions and have no environment twins.
func TestResolveApplyOptions_WithAndAllPassThrough(t *testing.T) {
	f := applyFlags{All: true, With: multiFlag{"steam"}}
	opts := resolveApplyOptions(f, func(string) string { return "true" })
	if !opts.All || !slices.Equal(opts.With, []string{"steam"}) {
		t.Errorf("opts = All %v With %v, want true [steam]", opts.All, opts.With)
	}
	none := resolveApplyOptions(applyFlags{}, func(string) string { return "true" })
	if none.All || len(none.With) != 0 {
		t.Errorf("env set All/With: %v %v, want no env twins", none.All, none.With)
	}
}
