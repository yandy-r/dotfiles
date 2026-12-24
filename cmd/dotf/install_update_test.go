package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/backend"
	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/manifest"
)

// writeTestReceipt stores an install receipt under a per-test XDG_STATE_HOME,
// in the on-disk shape the backend reads.
func writeTestReceipt(t *testing.T, stateHome, name string, b manifest.Backend, version string) {
	t.Helper()
	dir := filepath.Join(stateHome, "dotf", "receipts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The sha256 matches ghPkg's pin, so only the version decides the state.
	data, err := json.Marshal(map[string]string{"package": name, "backend": string(b), "version": version, "sha256": strings.Repeat("a", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeTestBinary places an executable where the github-release backend
// installs it (~/.local/bin under home) and returns its path.
func writeTestBinary(t *testing.T, home, name string) string {
	t.Helper()
	dir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// ghPkg is a github-release package; tests point HOME at a temp dir so the
// backend's ~/.local/bin install dir is never the developer's.
func ghPkg(tag string) manifest.Package {
	return manifest.Package{
		Name: "yan1317-tool", Backend: manifest.BackendGitHubRelease, Repo: "owner/tool", Tag: tag,
		Asset: "tool.tar.gz", SHA256: strings.Repeat("a", 64),
	}
}

func TestPerformPackage_UpdateSkipsForeign(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // the backend's ~/.local/bin install dir
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	fake := exectest.NewFake()
	fake.AddPath("yan1317-tool", "/usr/bin/yan1317-tool") // a package manager's copy
	engine := testDriftEngine(t, fake)
	pkg := ghPkg("v1.0.0")

	res := performPackage(engine, backend.ActionUpdate, pkg, archInfo(), false)
	if res.status != "foreign" || res.err == nil || !strings.Contains(res.err.Error(), "--force") {
		t.Fatalf("result = %q (%v), want foreign with a --force hint", res.status, res.err)
	}
	if code := installExitCode([]installResult{res}); code != 0 {
		t.Errorf("installExitCode = %d, want 0 (a skip is not a failure)", code)
	}
	if skip, _ := updateGate(engine, pkg, archInfo(), true); skip != nil {
		t.Errorf("updateGate(force) = %+v, want dispatch (force adopts a foreign install)", skip)
	}
}

func TestPerformPackage_UpdateSkipsUpToDate(t *testing.T) {
	home, stateHome := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", stateHome)
	writeTestReceipt(t, stateHome, "yan1317-tool", manifest.BackendGitHubRelease, "v1.0.0")
	bin := writeTestBinary(t, home, "yan1317-tool")
	fake := exectest.NewFake()
	fake.AddPath("yan1317-tool", bin)
	engine := testDriftEngine(t, fake)

	if res := performPackage(engine, backend.ActionUpdate, ghPkg("v1.0.0"), archInfo(), false); res.status != "up-to-date" {
		t.Errorf("status = %q, want up-to-date (receipt matches the pin)", res.status)
	}
	if skip, _ := updateGate(engine, ghPkg("v2.0.0"), archInfo(), false); skip != nil {
		t.Errorf("updateGate(bumped tag) = %+v, want dispatch (outdated)", skip)
	}
}

func TestPerformPackage_UpdateUnsupportedIsSkipped(t *testing.T) {
	fake := exectest.NewFake()
	fake.AddPath("tool", "/usr/local/bin/tool")
	engine := testDriftEngine(t, fake)
	// A custom-script that does not declare the "update" action.
	pkg := manifest.Package{Name: "tool", Backend: manifest.BackendCustomScript, Script: "bin/install-tool.sh", Class: manifest.ClassRolling}

	res := performPackage(engine, backend.ActionUpdate, pkg, archInfo(), false)
	if res.status != "unsupported" || res.err == nil {
		t.Fatalf("result = %q (%v), want unsupported with a reason", res.status, res.err)
	}
	if code := installExitCode([]installResult{res}); code != 0 {
		t.Errorf("installExitCode = %d, want 0", code)
	}
	var stderr bytes.Buffer
	printInstallSummary(&stderr, []installResult{res})
	if !strings.Contains(stderr.String(), "skipped=1") || !strings.Contains(stderr.String(), "tool: skipped (unsupported)") {
		t.Errorf("summary = %q, want the skip counted and its reason printed", stderr.String())
	}
}

func TestDriftReport_DiffShowsOutdated(t *testing.T) {
	home, stateHome := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", stateHome)
	writeTestReceipt(t, stateHome, "eza", manifest.BackendGitHubRelease, "v0.20.0") // manifest pins v0.21.0

	fake := archPacmanFake(t)
	fake.AddPath("eza", writeTestBinary(t, home, "eza"))
	fake.AddPath("starship", "/usr/bin/starship")
	engine := testDriftEngine(t, fake)

	var buf bytes.Buffer
	driftCount, err := driftReport(&buf, parseManifest(t), engine, archInfo(), true, false, false)
	if err != nil {
		t.Fatalf("driftReport() error = %v", err)
	}
	want := "drift=declared-outdated package=eza backend=github-release have=v0.20.0 want=v0.21.0"
	if strings.TrimSpace(buf.String()) != want {
		t.Errorf("diff output = %q, want %q", buf.String(), want)
	}
	if driftCount != 1 {
		t.Errorf("driftCount = %d, want 1 (outdated is drift; receipt-less starship is unknown, not drift)", driftCount)
	}

	buf.Reset()
	if _, err := driftReport(&buf, parseManifest(t), engine, archInfo(), true, true, false); err != nil {
		t.Fatal(err)
	}
	var cr commandReport
	if err := json.Unmarshal(buf.Bytes(), &cr); err != nil {
		t.Fatal(err)
	}
	if len(cr.Packages) != 1 || cr.Packages[0].State != "outdated" || cr.Packages[0].Action != "update" ||
		cr.Packages[0].Version != "v0.20.0" || cr.Packages[0].WantVersion != "v0.21.0" {
		t.Errorf("diff --json rows = %+v, want one outdated eza row with action update", cr.Packages)
	}
}

// TestPerformPackage_UpdateSkipsUpToDateToolchain: a tagged toolchain package
// whose receipt matches the tag is up-to-date; a bumped tag dispatches, and an
// untagged one is always dispatched (no version to compare).
func TestPerformPackage_UpdateSkipsUpToDateToolchain(t *testing.T) {
	stateHome := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", stateHome)
	writeTestReceipt(t, stateHome, "black", manifest.BackendToolchain, "26.10.1")
	fake := exectest.NewFake()
	fake.AddPath("black", "/home/u/.local/bin/black")
	fake.AddPath("uv", "/home/u/.local/bin/uv")
	engine := testDriftEngine(t, fake)
	pkg := manifest.Package{Name: "black", Backend: manifest.BackendToolchain, Tool: "uv", Tag: "26.10.1"}

	if res := performPackage(engine, backend.ActionUpdate, pkg, archInfo(), false); res.status != "up-to-date" {
		t.Errorf("status = %q (%v), want up-to-date", res.status, res.err)
	}
	bumped := pkg
	bumped.Tag = "26.11.0"
	if skip, _ := updateGate(engine, bumped, archInfo(), false); skip != nil {
		t.Errorf("updateGate(bumped) = %+v, want dispatch (outdated)", skip)
	}
	unpinned := pkg
	unpinned.Tag = ""
	if skip, _ := updateGate(engine, unpinned, archInfo(), false); skip != nil {
		t.Errorf("updateGate(unpinned) = %+v, want dispatch", skip)
	}
	if skip, _ := updateGate(engine, pkg, archInfo(), true); skip != nil {
		t.Errorf("updateGate(force) = %+v, want dispatch", skip)
	}
}

// TestUpdateGate_ToolchainMovingSelectorAlwaysDispatches: a receipt that
// equals a moving selector ("latest", mise "20") never makes the update
// up-to-date; an exact pin with a matching receipt does.
func TestUpdateGate_ToolchainMovingSelectorAlwaysDispatches(t *testing.T) {
	tests := []struct {
		tool, tag string
		wantSkip  bool
	}{
		{"mise", "latest", false},
		{"mise", "20", false},
		{"go", "latest", false},
		{"mise", "0.10.0", true},
	}
	for _, tt := range tests {
		t.Run(tt.tool+"@"+tt.tag, func(t *testing.T) {
			stateHome := t.TempDir()
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_STATE_HOME", stateHome)
			writeTestReceipt(t, stateHome, "sc", manifest.BackendToolchain, tt.tag)
			fake := exectest.NewFake()
			fake.AddPath("sc", "/home/u/.local/share/mise/shims/sc")
			engine := testDriftEngine(t, fake)
			pkg := manifest.Package{Name: "sc", Backend: manifest.BackendToolchain, Tool: tt.tool, Tag: tt.tag}
			if tt.tool == "go" {
				pkg.Names = map[string]string{"go": "example.com/x/sc"}
			}
			skip, _ := updateGate(engine, pkg, archInfo(), false)
			if gotSkip := skip != nil && skip.status == "up-to-date"; gotSkip != tt.wantSkip {
				t.Errorf("updateGate() = %+v, want up-to-date skip %v", skip, tt.wantSkip)
			}
		})
	}
}
