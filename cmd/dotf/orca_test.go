package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/orca/orcatest"
)

func TestRunOrca_UsageErrors(t *testing.T) {
	cases := [][]string{
		{},
		{"bogus"},
		{"diff", "status"},
		{"diff", "--yes"},
		{"export", "--no-backup"},
		{"status", "--dry-run"},
		{"apply", "--nope"},
	}
	for _, args := range cases {
		var out, errb bytes.Buffer
		if code := runOrca(args, &out, &errb, strings.NewReader(""), exectest.NewFake()); code != 2 {
			t.Errorf("runOrca(%v) = %d, want 2 (stderr %q)", args, code, errb.String())
		}
	}
}

// orcaHome builds a hermetic $HOME with an empty data root (a never-launched
// Orca) and a repo holding one settings export.
func orcaHome(t *testing.T) (home, repo string) {
	t.Helper()
	home = t.TempDir()
	repo = filepath.Join(home, "dotfiles")
	if err := os.MkdirAll(filepath.Join(repo, "orca", "files"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "orca", "files", "settings.json"),
		[]byte(`{"theme":"dark","workspaceDir":"~/ws"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("DOTFILES_ROOT", repo)
	t.Setenv("ORCA_USER_DATA_PATH", "")
	return home, repo
}

func TestRunOrca_FreshProfileSeed(t *testing.T) {
	home, _ := orcaHome(t)

	var out, errb bytes.Buffer
	if code := runOrca([]string{"diff"}, &out, &errb, nil, exectest.NewFake()); code != 1 {
		t.Fatalf("diff = %d (drift expected), stderr %q", code, errb.String())
	}
	if !strings.Contains(out.String(), "orca.db=absent") || !strings.Contains(out.String(), "orca.settings.repo-only=theme") {
		t.Errorf("diff stdout = %q", out.String())
	}

	out.Reset()
	if code := runOrca([]string{"apply", "--dry-run"}, &out, &errb, nil, exectest.NewFake()); code != 0 {
		t.Fatalf("apply --dry-run = %d, stderr %q", code, errb.String())
	}
	seed := filepath.Join(home, ".config", "orca", "profiles", "local-default", "orca-data.json")
	if !strings.HasPrefix(out.String(), "dry-run=true\n") || !strings.Contains(out.String(), "orca.apply.seed="+seed) {
		t.Errorf("dry-run stdout = %q", out.String())
	}
	if _, err := os.Stat(seed); err == nil {
		t.Fatal("dry run wrote the seed")
	}

	// Non-interactive apply without --yes refuses.
	out.Reset()
	if code := runOrca([]string{"apply"}, &out, &errb, nil, exectest.NewFake()); code != 1 {
		t.Errorf("apply without --yes = %d", code)
	}

	out.Reset()
	if code := runOrca([]string{"apply", "--yes", "--json"}, &out, &errb, nil, exectest.NewFake()); code != 0 {
		t.Fatalf("apply = %d, stderr %q", code, errb.String())
	}
	var doc orcaReport
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || doc.Seed != seed {
		t.Errorf("json = %s (%v)", out.String(), err)
	}
	data, err := os.ReadFile(seed)
	if err != nil || !strings.Contains(string(data), `"workspaceDir": "`+home+`/ws"`) {
		t.Errorf("seed = %s (%v)", data, err)
	}
}

func TestCheckOrca_OmittedWithoutOrca(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("DOTFILES_ROOT", filepath.Join(home, "repo"))
	t.Setenv("ORCA_USER_DATA_PATH", "")
	if got := checkOrca(newOrcaEngine("", exectest.NewFake())); got != nil {
		t.Errorf("checks = %+v, want none", got)
	}
}

func TestCheckOrca_FreshProfileWarnsDrift(t *testing.T) {
	orcaHome(t)
	got := checkOrca(newOrcaEngine("", exectest.NewFake()))
	if len(got) != 2 || got[0].Name != "drift" || got[0].Status != checkWarn || got[1].Status != checkOK {
		t.Errorf("checks = %+v", got)
	}
}

func TestRunOrca_ExportStatusApplyOnDB(t *testing.T) {
	home, repo := orcaHome(t)
	_ = os.RemoveAll(filepath.Join(repo, "orca"))
	dataDir := filepath.Join(home, ".config", "orca")
	orcatest.NewProfile(t, dataDir, map[string]string{
		"settings": `{"theme":"dark","machineName":"box","opencodeSessionCookie":"SECRET"}`,
		"ui":       `{"sidebarWidth":280,"windowBounds":{"x":1}}`,
	})
	run := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := runOrca(args, &out, &errb, strings.NewReader(""), exectest.NewFake())
		return code, out.String(), errb.String()
	}

	if code, out, _ := run("status"); code != 0 || !strings.Contains(out, "orca.running=false") ||
		!strings.Contains(out, "orca.settings=not-exported") {
		t.Fatalf("status = %d %q", code, out)
	}
	if code, out, errs := run("export"); code != 0 || !strings.Contains(out, "orca.export.settings=written keys=1") {
		t.Fatalf("export = %d %q %q", code, out, errs)
	}
	data, _ := os.ReadFile(filepath.Join(repo, "orca", "files", "settings.json"))
	if strings.Contains(string(data), "SECRET") || strings.Contains(string(data), "box") {
		t.Errorf("export leaked: %s", data)
	}
	if code, _, _ := run("diff"); code != 0 {
		t.Errorf("diff after export = %d", code)
	}

	_ = os.WriteFile(filepath.Join(repo, "orca", "files", "settings.json"), []byte(`{"theme":"light"}`), 0o644)
	if code, _, _ := run("apply", "--json"); code != 2 {
		t.Errorf("apply --json without --yes = %d, want 2", code)
	}
	code, out, errs := run("apply", "--yes")
	if code != 0 || !strings.Contains(out, "orca.apply.settings=theme") || !strings.Contains(out, "orca.backup=") {
		t.Fatalf("apply = %d %q %q", code, out, errs)
	}
	if code, out, _ := run("apply", "--yes"); code != 0 || !strings.Contains(out, "orca.apply=in-sync") {
		t.Errorf("second apply = %d %q", code, out)
	}

	// The JSON error envelope: a malformed repo file fails with a document.
	_ = os.WriteFile(filepath.Join(repo, "orca", "files", "settings.json"), []byte(`{oops`), 0o644)
	code, out, _ = run("diff", "--json")
	var doc orcaReport
	if code != 1 || json.Unmarshal([]byte(out), &doc) != nil || doc.Error == "" {
		t.Errorf("json error = %d %q", code, out)
	}
}

func TestRunOrca_NothingExported(t *testing.T) {
	home, repo := orcaHome(t)
	_ = os.RemoveAll(filepath.Join(repo, "orca"))
	orcatest.NewProfile(t, filepath.Join(home, ".config", "orca"), map[string]string{"settings": `{}`})
	var out, errb bytes.Buffer
	if code := runOrca([]string{"apply", "--yes"}, &out, &errb, nil, exectest.NewFake()); code != 0 ||
		!strings.Contains(out.String(), "orca.apply=nothing-exported") {
		t.Errorf("apply = %d %q", code, out.String())
	}
}
