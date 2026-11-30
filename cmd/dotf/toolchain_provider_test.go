package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/backend"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/symlink"
)

// packagesLine returns the comma-split value of the stdout `packages=` line.
func packagesLine(t *testing.T, out string) []string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(line, "packages="); ok {
			return strings.Split(v, ",")
		}
	}
	t.Fatalf("no packages= line in %q", out)
	return nil
}

// assertProviderFirst fails unless provider precedes every dependent in pkgs.
func assertProviderFirst(t *testing.T, pkgs []string, provider string, dependents ...string) {
	t.Helper()
	pi := slices.Index(pkgs, provider)
	if pi < 0 {
		t.Fatalf("packages = %v, want %q pulled in", pkgs, provider)
	}
	for _, d := range dependents {
		if di := slices.Index(pkgs, d); di < pi {
			t.Errorf("packages = %v, want %q before %q", pkgs, provider, d)
		}
	}
}

// isolateEmbedded points the run at the embedded manifest with no user overlay
// or env override, and a throwaway HOME/repo root.
func isolateEmbedded(t *testing.T) {
	t.Helper()
	t.Setenv("DOTF_MANIFEST", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DOTFILES_ROOT", t.TempDir())
}

// TestInstallDryRun_CloudIntent_MiseBeforeNpm: the cloud intent's npm packages
// implicitly require mise, which is selected and ordered ahead of them.
func TestInstallDryRun_CloudIntent_MiseBeforeNpm(t *testing.T) {
	isolateEmbedded(t)
	var stdout, stderr bytes.Buffer
	if code := runInstall([]string{"--dry-run", "--intent", "cloud"}, &stdout, &stderr, newApplyFake(t)); code != 0 {
		t.Fatalf("code = %d, want 0; stderr=%q", code, stderr.String())
	}
	assertProviderFirst(t, packagesLine(t, stdout.String()), "mise", "vercel", "railway", "stripe", "neon",
		"terraform", "tflint", "skaffold", "hadolint")
}

// TestInstallDryRun_K8sIntent_MiseFirst: the k8s intent's mise-tool packages
// implicitly require mise, which is selected and ordered ahead of them.
func TestInstallDryRun_K8sIntent_MiseFirst(t *testing.T) {
	isolateEmbedded(t)
	var stdout, stderr bytes.Buffer
	if code := runInstall([]string{"--dry-run", "--intent", "k8s"}, &stdout, &stderr, newApplyFake(t)); code != 0 {
		t.Fatalf("code = %d, want 0; stderr=%q", code, stderr.String())
	}
	assertProviderFirst(t, packagesLine(t, stdout.String()), "mise", "kubectl", "helm", "k9s")
}

// TestApplyDryRun_CloudIntent_MiseBeforeNpm is the same ordering check through
// the apply orchestration path.
func TestApplyDryRun_CloudIntent_MiseBeforeNpm(t *testing.T) {
	isolateEmbedded(t)
	var stdout, stderr bytes.Buffer
	if code := runApply([]string{"--dry-run", "--headless", "--intent", "cloud"}, &stdout, &stderr, newApplyFake(t)); code != 0 {
		t.Fatalf("code = %d, want 0; stderr=%q", code, stderr.String())
	}
	assertProviderFirst(t, packagesLine(t, stdout.String()), "mise", "vercel", "railway", "stripe", "neon")
}

// TestSkipProvider_FailsClosed: skipping a provider a selected toolchain
// package needs is a usage error, like any explicit requires.
func TestSkipProvider_FailsClosed(t *testing.T) {
	isolateEmbedded(t)
	var stdout, stderr bytes.Buffer
	code := runInstall([]string{"--dry-run", "--intent", "cloud", "--skip", "mise"}, &stdout, &stderr, newApplyFake(t))
	if code != 2 || !strings.Contains(stderr.String(), `required package "mise" excluded or missing`) {
		t.Fatalf("code = %d stderr = %q, want 2 with required package \"mise\" excluded or missing", code, stderr.String())
	}
}

// providerGatedManifest has a mise provider that is never applicable on Linux,
// so its npm dependent must be reported not-applicable, never run.
const providerGatedManifest = `
[[package]]
name = "mise"
backend = "custom-script"
script = "bin/install-mise.sh"
os = "windows"
provides = ["mise"]
class = "rolling"
justification = "test provider"

[[package]]
name = "x"
backend = "toolchain"
tool = "npm"
`

// TestBlockedPrerequisite_NotApplicable: a not-applicable provider makes its
// dependent not-applicable with a reason, exit 0, and no npm call.
func TestBlockedPrerequisite_NotApplicable(t *testing.T) {
	isolateEmbedded(t)
	f := newApplyFake(t)
	f.AddPath("npm", "/usr/bin/npm")
	var stdout, stderr bytes.Buffer
	code := runInstall([]string{"--manifest", writeTestManifest(t, providerGatedManifest), "--only", "x"}, &stdout, &stderr, f)
	if code != 0 {
		t.Fatalf("code = %d, want 0; stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "result.toolchain=x:not-applicable") {
		t.Errorf("stdout = %q, want result.toolchain=x:not-applicable", stdout.String())
	}
	if !strings.Contains(stderr.String(), `x: not-applicable: prerequisite "mise" is not applicable on this host`) {
		t.Errorf("stderr = %q, want the not-applicable reason line", stderr.String())
	}
	for _, c := range f.CallsSnapshot() {
		if c.Name == "npm" {
			t.Errorf("npm ran (%+v), want no exec for a blocked dependent", c)
		}
	}
}

// TestBlockedPrerequisite_ByAction: on install a failed prerequisite fails
// its dependent (and wins over a not-applicable one); on update/remove only
// not-applicable propagates, so a failed provider never fails its dependents.
func TestBlockedPrerequisite_ByAction(t *testing.T) {
	pkg := manifest.Package{Name: "x", Backend: manifest.BackendToolchain, Requires: []string{"a", "b"}}

	res, blocked := blockedPrerequisite(backend.ActionInstall, pkg, map[string]string{"a": "not-applicable", "b": "failed"})
	if !blocked || res.status != "failed" || res.err == nil || !strings.Contains(res.err.Error(), `prerequisite "b" failed`) {
		t.Errorf("install failed+not-applicable = %+v blocked=%v, want failed on b", res, blocked)
	}
	for _, action := range []backend.Action{backend.ActionInstall, backend.ActionUpdate, backend.ActionRemove} {
		res, blocked = blockedPrerequisite(action, pkg, map[string]string{"a": "not-applicable", "b": "ok"})
		if !blocked || res.status != "not-applicable" || res.err != nil || !strings.Contains(res.reason, `"a"`) {
			t.Errorf("%s not-applicable = %+v blocked=%v, want not-applicable with reason naming a", action, res, blocked)
		}
		if _, blocked = blockedPrerequisite(action, pkg, map[string]string{"a": "ok", "b": "already-installed"}); blocked {
			t.Errorf("%s: ok prerequisites blocked the dependent", action)
		}
	}
	for _, action := range []backend.Action{backend.ActionUpdate, backend.ActionRemove} {
		if res, blocked = blockedPrerequisite(action, pkg, map[string]string{"a": "failed", "b": "failed"}); blocked {
			t.Errorf("%s: failed prerequisite blocked the dependent (%+v), want per-package outcome", action, res)
		}
	}
}

// updatableProviderManifest has a provider custom-script without update/remove
// support, so `--update`/`--remove` of it fails with ActionUnsupportedError.
const updatableProviderManifest = `
[[package]]
name = "mise"
backend = "custom-script"
script = "bin/install-mise.sh"
provides = ["mise"]
class = "rolling"
justification = "test provider"

[[package]]
name = "x"
backend = "toolchain"
tool = "npm"
`

// TestUpdateRemove_FailedProviderDoesNotBlockDependent: `dotf install --update
// mise x` (and --remove) still acts on x when mise's own action is unsupported.
func TestUpdateRemove_FailedProviderDoesNotBlockDependent(t *testing.T) {
	// An unsupported update is a skip (exit 0); an unsupported remove fails
	// that package (exit 1). Either way the dependent still runs.
	tests := []struct {
		flag, wantArgs, wantStatus, wantMise string
		wantCode                             int
	}{
		{"--update", "update -g x", "x:updated", "mise:unsupported", 0},
		{"--remove", "uninstall -g x", "x:removed", "mise:failed", 1},
	}
	for _, tt := range tests {
		t.Run(tt.flag, func(t *testing.T) {
			isolateEmbedded(t)
			f := newApplyFake(t)
			for _, exe := range []string{"mise", "npm", "x"} {
				f.AddPath(exe, "/usr/bin/"+exe)
			}
			var stdout, stderr bytes.Buffer
			code := runInstall([]string{"--manifest", writeTestManifest(t, updatableProviderManifest), tt.flag, "mise", "x"}, &stdout, &stderr, f)
			if code != tt.wantCode || !strings.Contains(stdout.String(), tt.wantMise) || !strings.Contains(stdout.String(), tt.wantStatus) {
				t.Fatalf("code=%d stdout=%q stderr=%q, want %s and %s (exit %d)", code, stdout.String(), stderr.String(), tt.wantMise, tt.wantStatus, tt.wantCode)
			}
			ran := false
			for _, c := range f.CallsSnapshot() {
				if c.Name == "npm" && strings.Join(c.Args, " ") == tt.wantArgs {
					ran = true
				}
			}
			if !ran {
				t.Errorf("npm %s never ran: %+v", tt.wantArgs, f.CallsSnapshot())
			}
		})
	}
}

// TestLinksMiseDir: apply redirects a not-yet-linked mise fragment only
// because the default table links ~/.config/mise to the repo's mise dir.
func TestLinksMiseDir(t *testing.T) {
	if !linksMiseDir(symlink.DefaultTable()) {
		t.Fatal("DefaultTable() no longer links ~/.config/mise; ExpectMiseLink would be wrong")
	}
	if linksMiseDir(nil) {
		t.Error("linksMiseDir(nil) = true, want false")
	}
}
