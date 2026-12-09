package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/failure"
)

// t3Env sets up a hermetic HOME and repo; repo/live are settings.json bodies.
func t3Env(t *testing.T, repo, live, ps string) (home string, r *exectest.Fake) {
	t.Helper()
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DOTFILES_ROOT", root)
	t.Setenv("T3CODE_HOME", "")
	for path, body := range map[string]string{
		filepath.Join(root, "t3/files/settings.json"):     repo,
		filepath.Join(home, ".t3/userdata/settings.json"): live,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r = exectest.NewFake()
	r.AddCommand("ps", []string{"-axo", "comm="}, []byte(ps), nil)
	return home, r
}

func t3Live(t *testing.T, home string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, ".t3/userdata/settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRunT3_Apply(t *testing.T) {
	const repo, live = `{"defaultAutoPull":true}`, `{"deviceHosts":["h"]}`
	cases := []struct {
		name, ps string
		args     []string
		code     int
		wrote    bool
		stderr   string
	}{
		{"dry run", "t3code\n", []string{"apply", "--dry-run"}, 0, false, ""},
		{"app running refuses", "t3code\n", []string{"apply", "--yes"}, 1, false, "desktop app is running"},
		{"force overrides", "t3code\n", []string{"apply", "--yes", "--force"}, 0, true, ""},
		{"non-interactive needs yes", "t3\n", []string{"apply"}, 1, false, "without --yes"},
		{"applies", "t3\n", []string{"--yes", "apply"}, 0, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home, r := t3Env(t, repo, live, tc.ps)
			var out, errb bytes.Buffer
			if code := runT3(tc.args, &out, &errb, strings.NewReader(""), r); code != tc.code {
				t.Fatalf("exit = %d, want %d; stderr=%s", code, tc.code, errb.String())
			}
			got := t3Live(t, home)
			if (got != live) != tc.wrote || !strings.Contains(got, "deviceHosts") {
				t.Errorf("live = %s", got)
			}
			if !strings.Contains(errb.String(), tc.stderr) {
				t.Errorf("stderr = %q", errb.String())
			}
			backups, _ := filepath.Glob(filepath.Join(home, ".config/dotfiles_backup_*/.dotf-backup.json"))
			if (len(backups) == 1) != tc.wrote {
				t.Errorf("backups = %v", backups)
			}
		})
	}
}

func TestRunT3_ConvergedApplyIgnoresRunningApp(t *testing.T) {
	_, r := t3Env(t, `{"defaultAutoPull":true}`, `{"defaultAutoPull":true}`, "t3code\n")
	var out, errb bytes.Buffer
	if code := runT3([]string{"apply"}, &out, &errb, nil, r); code != 0 {
		t.Errorf("exit = %d, stderr = %s", code, errb.String())
	}
}

func TestRunT3_Export(t *testing.T) {
	_, r := t3Env(t, `{}`, `{"defaultAutoPull":true,"branchNameInstructions":"see /home/me/x"}`, "t3\n")
	file := filepath.Join(os.Getenv("DOTFILES_ROOT"), "t3/files/settings.json")
	var out, errb bytes.Buffer
	if code := runT3([]string{"export", "--dry-run"}, &out, &errb, nil, r); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if data, _ := os.ReadFile(file); string(data) != `{}` {
		t.Errorf("dry run wrote %s", data)
	}
	if code := runT3([]string{"export"}, &out, &errb, nil, r); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if data, _ := os.ReadFile(file); string(data) != "{\n  \"defaultAutoPull\": true\n}\n" {
		t.Errorf("export = %s", data)
	}
	if !strings.Contains(errb.String(), "branchNameInstructions") || !strings.Contains(out.String(), "t3.rejected=settings.json:branchNameInstructions") {
		t.Errorf("rejected key not reported: %s%s", out.String(), errb.String())
	}
}

func TestRunT3_FailureIsAJSONDocument(t *testing.T) {
	for name, live := range map[string]string{"corrupt": `{`, "unsafe": `{"branchNameInstructions":"see /home/me/x"}`} {
		_, r := t3Env(t, `{"branchNameInstructions":"a","defaultAutoPull":true}`, live, "t3\n")
		var out bytes.Buffer
		// A non-interactive apply without --yes fails in both cases.
		if code := runT3([]string{"apply", "--json"}, &out, &bytes.Buffer{}, nil, r); code != 1 {
			t.Errorf("%s: exit = %d", name, code)
		}
		var doc map[string]any
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil || doc["error"] == "" || doc["files"] == nil {
			t.Errorf("%s: document = %s (%v)", name, out.String(), err)
		}
		if strings.Contains(out.String(), "/home/me") {
			t.Errorf("%s: guarded live value printed: %s", name, out.String())
		}
	}
}

func TestRunT3_DiffExitAndJSON(t *testing.T) {
	_, r := t3Env(t, `{"defaultAutoPull":true}`, `{"futureKey":1}`, "t3\n")
	var out, errb bytes.Buffer
	if code := runT3([]string{"diff"}, &out, &errb, nil, r); code != 1 {
		t.Errorf("drifted diff exit = %d", code)
	}
	for _, want := range []string{
		"t3.drift.settings.json:defaultAutoPull=(unset) -> true\n", "t3.unmanaged=settings.json:futureKey\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("diff lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if code := runT3([]string{"status", "--json"}, &out, &errb, nil, r); code != 0 {
		t.Errorf("status exit = %d", code)
	}
	var doc t3Report
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || !doc.Files[0].Drifted {
		t.Errorf("json = %s (%v)", out.String(), err)
	}
}

func TestRunT3_Usage(t *testing.T) {
	for _, args := range [][]string{{}, {"bogus"}, {"diff", "apply"}, {"diff", "--force"}, {"apply", "--backup", "--no-backup"}, {"--nope"}} {
		if code := runT3(args, &bytes.Buffer{}, &bytes.Buffer{}, nil, exectest.NewFake()); code != 2 {
			t.Errorf("t3 %v exit = %d, want 2", args, code)
		}
	}
}

func TestApplyT3Phase(t *testing.T) {
	for _, tc := range []struct {
		ps    string
		code  int
		wrote bool
	}{{"t3\n", 0, true}, {"t3code\n", 1, false}} {
		home, r := t3Env(t, `{"defaultAutoPull":true}`, `{}`, tc.ps)
		var coll failure.Collector
		applyT3Phase(r, applyOptions{T3: true}, os.Getenv("DOTFILES_ROOT"), home, &bytes.Buffer{}, &coll)
		if coll.ExitCode() != tc.code || (t3Live(t, home) != `{}`) != tc.wrote {
			t.Errorf("ps=%q exit=%d live=%s", tc.ps, coll.ExitCode(), t3Live(t, home))
		}
	}

	// Not installed: a no-op, not a failure.
	home, r := t3Env(t, `{}`, `{}`, "")
	if err := os.RemoveAll(filepath.Join(home, ".t3")); err != nil {
		t.Fatal(err)
	}
	var coll failure.Collector
	if res := applyT3Phase(r, applyOptions{T3: true}, os.Getenv("DOTFILES_ROOT"), home, &bytes.Buffer{}, &coll); res != nil || coll.ExitCode() != 0 {
		t.Errorf("not installed = %+v, exit %d", res, coll.ExitCode())
	}
}

func TestCheckT3(t *testing.T) {
	home, r := t3Env(t, `{"defaultAutoPull":true}`, `{}`, "")
	root := os.Getenv("DOTFILES_ROOT")
	r.AddPath("t3", "/bin/t3")
	r.AddCommand("t3", []string{"--version"}, []byte("t3 v0.1.14\n"), nil)
	if err := os.WriteFile(filepath.Join(root, "t3/files/.t3-version"), []byte("0.2.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	checks := checkT3(root, home, r)
	if len(checks) != 2 || checks[0].Status != checkWarn || checks[1].Status != checkWarn {
		t.Errorf("checks = %+v", checks)
	}
	if got := checkT3(root, t.TempDir(), r); got != nil {
		t.Errorf("not installed = %+v", got)
	}
}

func TestResolveApplyOptions_T3Twin(t *testing.T) {
	opts := resolveApplyOptions(applyFlags{}, func(k string) string {
		if k == "T3" {
			return "true"
		}
		return ""
	})
	if !opts.T3 {
		t.Error("T3=true did not set T3")
	}
}
