package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
	"github.com/yandy-r/dotfiles/internal/tui"
)

// optionalReportIntents makes eza optional-only (optional in base, automatic
// nowhere) and starship optional in base but automatic in dev, so starship is
// not optional. git is automatic and stays unmarked.
const optionalReportIntents = `
[intents.base]
description = "base"
default = true
packages = ["git"]
optional = ["eza", "starship"]

[intents.dev]
description = "dev"
packages = ["starship"]
`

func writeOptionalReportManifest(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "packages.toml")
	if err := os.WriteFile(path, []byte(statusTestManifest+optionalReportIntents), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	return path
}

// wantOptional is the optional verdict every reporting command must carry.
var wantOptional = map[string]bool{"git": false, "eza": true, "starship": false}

func checkOptional(t *testing.T, rep commandReport, names ...string) {
	t.Helper()
	for _, name := range names {
		if got := findReport(t, rep, name).Optional; got != wantOptional[name] {
			t.Errorf("%s: %s optional = %t, want %t", rep.Command, name, got, wantOptional[name])
		}
	}
}

func TestOptionalPackages(t *testing.T) {
	m, err := manifest.Parse(strings.NewReader(statusTestManifest + optionalReportIntents))
	if err != nil {
		t.Fatalf("manifest.Parse() error = %v", err)
	}
	got := optionalPackages(m)
	if len(got) != 1 || !got["eza"] {
		t.Errorf("optionalPackages() = %v, want only eza", got)
	}
}

func TestRunStatus_JSONMarksOptional(t *testing.T) {
	manifestPath := writeOptionalReportManifest(t)
	var stdout, stderr bytes.Buffer
	if code := runStatus([]string{"--json", "--manifest", manifestPath}, &stdout, &stderr, archPacmanFake(t)); code != 0 {
		t.Fatalf("runStatus(--json) code = %d; stderr = %q", code, stderr.String())
	}
	var rep commandReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, stdout.String())
	}
	checkOptional(t, rep, "git", "eza", "starship")

	// omitempty: a non-optional row does not encode the key at all.
	if strings.Count(stdout.String(), `"optional"`) != 1 {
		t.Errorf("want exactly one optional key in:\n%s", stdout.String())
	}
}

func TestRunStatus_TextUnchangedByOptional(t *testing.T) {
	manifestPath := writeOptionalReportManifest(t)
	var stdout, stderr bytes.Buffer
	runStatus([]string{"--manifest", manifestPath}, &stdout, &stderr, archPacmanFake(t))
	if strings.Contains(stdout.String(), "optional") {
		t.Errorf("text status mentions optional:\n%s", stdout.String())
	}
}

func TestRunDiff_JSONMarksOptional(t *testing.T) {
	manifestPath := writeOptionalReportManifest(t)
	var stdout, stderr bytes.Buffer
	if code := runDiff([]string{"--json", "--manifest", manifestPath}, &stdout, &stderr, archPacmanFake(t)); code != 1 {
		t.Fatalf("runDiff(--json) code = %d, want 1 (drift); stderr = %q", code, stderr.String())
	}
	var rep commandReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, stdout.String())
	}
	checkOptional(t, rep, "eza", "starship")
}

func TestWritePlanJSON_MarksOptional(t *testing.T) {
	m, err := manifest.Parse(strings.NewReader(statusTestManifest + optionalReportIntents))
	if err != nil {
		t.Fatalf("manifest.Parse() error = %v", err)
	}
	sel := tui.Selection{OS: platform.OSArch, Intents: []string{"base", "dev"}, Packages: []string{"git", "eza", "starship"}}
	var buf bytes.Buffer
	if err := writePlanJSON(&buf, m, sel); err != nil {
		t.Fatalf("writePlanJSON() error = %v", err)
	}
	var rep commandReport
	if err := json.Unmarshal(buf.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, buf.String())
	}
	checkOptional(t, rep, "git", "eza", "starship")
}
