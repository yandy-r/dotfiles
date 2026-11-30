package main

import (
	"bytes"
	"testing"
)

// TestInstallDryRun_PythonTools_UVBeforeBlack: black (tool = "uv") pulls in the
// uv github-release first; fabric (tool = "go") pulls in mise.
func TestInstallDryRun_PythonTools_UVBeforeBlack(t *testing.T) {
	isolateEmbedded(t)
	var stdout, stderr bytes.Buffer
	if code := runInstall([]string{"--dry-run", "--only", "black", "--only", "ruff", "--only", "fabric"}, &stdout, &stderr, newApplyFake(t)); code != 0 {
		t.Fatalf("code = %d, want 0; stderr=%q", code, stderr.String())
	}
	pkgs := packagesLine(t, stdout.String())
	assertProviderFirst(t, pkgs, "uv", "black")
	assertProviderFirst(t, pkgs, "mise", "fabric")
}
