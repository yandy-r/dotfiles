package omarchythemes

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func mustPlan(t *testing.T, e *Engine, force, dryRun, setCurrent bool) Plan {
	t.Helper()
	p, err := e.Plan(force, dryRun, setCurrent)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func stagingLeft(t *testing.T, e *Engine) []string {
	t.Helper()
	entries, err := os.ReadDir(e.StageDir)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), stagePrefix) {
			left = append(left, ent.Name())
		}
	}
	return left
}

// TestApply_Rows covers each row of the apply table for one git theme.
func TestApply_Rows(t *testing.T) {
	tests := []struct {
		name       string
		force      bool
		setup      func(t *testing.T, e *Engine, url string, c []string)
		pin        int // index of the listed commit
		wantAction Action
		wantErr    string
		wantHead   string // "pin", "keep" (the HEAD before), or "" for no checkout
	}{
		{"missing installs", false, func(*testing.T, *Engine, string, []string) {}, 1, ActionInstall, "", "pin"},
		{"at pin", false, func(t *testing.T, e *Engine, url string, c []string) { install(t, e, "eva", url, c[1]) }, 1, ActionNone, "", "pin"},
		{"behind updates", false, func(t *testing.T, e *Engine, url string, c []string) { install(t, e, "eva", url, c[0]) }, 2, ActionUpdate, "", "pin"},
		{"ahead kept", false, func(t *testing.T, e *Engine, url string, c []string) { install(t, e, "eva", url, c[2]) }, 1, ActionKeep, "", "keep"},
		{"ahead forced", true, func(t *testing.T, e *Engine, url string, c []string) { install(t, e, "eva", url, c[2]) }, 1, ActionReset, "", "pin"},
		{"diverged refused", false, func(t *testing.T, e *Engine, url string, c []string) {
			install(t, e, "eva", url, c[0])
			addCommit(t, e.themeDir("eva"), 8)
		}, 1, ActionRefuse, "--force resets", "keep"},
		{"diverged forced", true, func(t *testing.T, e *Engine, url string, c []string) {
			install(t, e, "eva", url, c[0])
			addCommit(t, e.themeDir("eva"), 8)
		}, 1, ActionReset, "", "pin"},
		{"modified refused even forced", true, func(t *testing.T, e *Engine, url string, c []string) {
			install(t, e, "eva", url, c[0])
			if err := os.WriteFile(filepath.Join(e.themeDir("eva"), "colors.toml"), []byte("mine"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, 1, ActionRefuse, "local changes", "keep"},
		{"wrong url refused", true, func(t *testing.T, e *Engine, url string, c []string) {
			install(t, e, "eva", url, c[0])
			gitIn(t, e.themeDir("eva"), "remote", "set-url", "origin", "https://example.test/other")
		}, 1, ActionRefuse, "origin is not the listed URL", "keep"},
		{"not git refused", true, func(t *testing.T, e *Engine, _ string, _ []string) {
			if err := os.MkdirAll(e.themeDir("eva"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, 1, ActionRefuse, "not a git checkout", ""},
		{"symlink refused", true, func(t *testing.T, e *Engine, url string, _ []string) {
			if err := os.MkdirAll(e.ThemesDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(url, e.themeDir("eva")); err != nil {
				t.Fatal(err)
			}
		}, 1, ActionRefuse, "not a git checkout", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, h := newHost(t)
			url, c := upstream(t, "eva")
			tt.setup(t, e, url, c)
			var before string
			if tt.wantHead == "keep" {
				before = headOf(t, e, "eva")
			}
			writeList(t, e, List{Themes: []Theme{{Name: "eva", URL: url, Commit: c[tt.pin]}}})

			out, cur := e.Apply(mustPlan(t, e, tt.force, false, false))
			if len(out) != 1 || out[0].Action != tt.wantAction {
				t.Fatalf("outcomes = %+v, want action %s", out, tt.wantAction)
			}
			if !strings.Contains(out[0].Error, tt.wantErr) || (tt.wantErr == "") != (out[0].Error == "") {
				t.Errorf("error = %q, want %q", out[0].Error, tt.wantErr)
			}
			switch tt.wantHead {
			case "pin":
				if got := headOf(t, e, "eva"); got != c[tt.pin] {
					t.Errorf("HEAD = %s, want the pin %s", got, c[tt.pin])
				}
				if b := gitIn(t, e.themeDir("eva"), "rev-parse", "--abbrev-ref", "HEAD"); b != "main" {
					t.Errorf("checkout is on %q, want the main branch", b)
				}
			case "keep":
				if got := headOf(t, e, "eva"); got != before {
					t.Errorf("HEAD moved to %s", got)
				}
			}
			if cur.Action != CurrentNone || len(h.calls) != 0 {
				t.Errorf("current = %+v, omarchy calls %v", cur, h.calls)
			}
			if left := stagingLeft(t, e); len(left) != 0 {
				t.Errorf("staging left: %v", left)
			}

			// A second run changes nothing more.
			p := mustPlan(t, e, false, false, false)
			if tt.wantHead == "pin" && (p.NeedsConfirm() || p.Steps[0].Action != ActionNone) {
				t.Errorf("second plan = %+v", p)
			}
		})
	}
}

func TestPlan_ResetShowsWhatItDrops(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, "eva")
	install(t, e, "eva", url, c[2])
	writeList(t, e, List{Themes: []Theme{{Name: "eva", URL: url, Commit: c[0]}}})
	p := mustPlan(t, e, true, false, false)
	s := p.Steps[0]
	if s.Action != ActionReset || s.Head != c[2] || !strings.Contains(s.Detail, c[2]) || !strings.Contains(s.Detail, "reset --hard "+c[2]) {
		t.Errorf("reset step = %+v", s)
	}
	if !p.NeedsConfirm() {
		t.Error("a reset needs confirmation")
	}
}

func TestApply_Builtins(t *testing.T) {
	e, _ := newHost(t)
	writeList(t, e, List{Themes: []Theme{{Name: "nord", Builtin: true}, {Name: "retired", Builtin: true}}})
	p := mustPlan(t, e, false, false, false)
	if p.NeedsConfirm() {
		t.Error("built-ins need no confirmation")
	}
	out, _ := e.Apply(p)
	if out[0].Action != ActionNone || out[0].Error != "" {
		t.Errorf("nord: %+v", out[0])
	}
	if out[1].Action != ActionRefuse || !strings.Contains(out[1].Error, "omarchy update") {
		t.Errorf("retired: %+v", out[1])
	}
}

func TestApply_Current(t *testing.T) {
	tests := []struct {
		name       string
		listed     string
		here       string
		setCurrent bool
		evaAt      int // where eva starts: -1 missing, else commit index
		failSet    bool
		wantPlan   CurrentAction
		wantDone   CurrentAction
		wantHere   string
		wantCalls  []string
		wantErr    string
	}{
		{"same, nothing changes", "eva", "eva", false, 1, false, CurrentNone, CurrentNone, "eva", nil, ""},
		{"in use updated refreshes", "eva", "eva", false, 0, false, CurrentRefresh, CurrentRefresh, "eva", []string{"omarchy theme refresh"}, ""},
		{"refresh failure warns", "eva", "eva", false, 0, true, CurrentRefresh, CurrentNone, "eva", []string{"omarchy theme refresh"}, ""},
		{"different, no flag skips", "eva", "nord", false, 1, false, CurrentSkip, CurrentSkip, "nord", nil, ""},
		{"different, flag sets", "eva", "nord", true, 1, false, CurrentSet, CurrentSet, "eva", []string{"omarchy theme set eva"}, ""},
		{"set after install", "eva", "nord", true, -1, false, CurrentSet, CurrentSet, "eva", []string{"omarchy theme set eva"}, ""},
		{"set builtin", "nord", "eva", true, 1, false, CurrentSet, CurrentSet, "nord", []string{"omarchy theme set nord"}, ""},
		{"set fails", "eva", "nord", true, 1, true, CurrentSet, CurrentNone, "nord", []string{"omarchy theme set eva"}, "could not switch"},
		{"ahead never switched to", "eva", "nord", true, 2, false, CurrentSkip, CurrentSkip, "nord", nil, ""},
		{"none here, flag sets", "eva", "", true, 1, false, CurrentSet, CurrentSet, "eva", []string{"omarchy theme set eva"}, ""},
		{"nothing listed", "", "nord", true, 1, false, CurrentNone, CurrentNone, "nord", nil, ""},
		// The theme in use is not the list's but its checkout changes: it is
		// refreshed whenever it stays in use.
		{"different, in use updated, no flag", "nord", "eva", false, 0, false, CurrentSkip, CurrentSkip, "eva", []string{"omarchy theme refresh"}, ""},
		{"switch skipped, in use updated", "gone", "eva", true, 0, false, CurrentSkip, CurrentSkip, "eva", []string{"omarchy theme refresh"}, ""},
		{"switched, in use updated", "nord", "eva", true, 0, false, CurrentSet, CurrentSet, "nord", []string{"omarchy theme set nord"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, h := newHost(t)
			h.failSet = tt.failSet
			url, c := upstream(t, "eva")
			if tt.evaAt >= 0 {
				install(t, e, "eva", url, c[tt.evaAt])
			}
			if tt.here != "" {
				setCurrent(t, e, tt.here)
			}
			writeList(t, e, List{Current: tt.listed, Themes: []Theme{
				{Name: "eva", URL: url, Commit: c[1]},
				{Name: "gone", Builtin: true}, // not shipped: always refused
				{Name: "nord", Builtin: true},
			}})

			p := mustPlan(t, e, false, false, tt.setCurrent)
			if p.Current.Action != tt.wantPlan {
				t.Fatalf("planned %s (%s), want %s", p.Current.Action, p.Current.Detail, tt.wantPlan)
			}
			_, cur := e.Apply(p)
			wantRefreshed := ""
			if tt.here != tt.listed && slices.Contains(tt.wantCalls, "omarchy theme refresh") {
				wantRefreshed = tt.here
			}
			if cur.Refreshed != wantRefreshed {
				t.Errorf("refreshed = %q, want %q", cur.Refreshed, wantRefreshed)
			}
			if cur.Action != tt.wantDone {
				t.Errorf("did %s (%+v), want %s", cur.Action, cur, tt.wantDone)
			}
			if !strings.Contains(cur.Error, tt.wantErr) || (tt.wantErr == "") != (cur.Error == "") {
				t.Errorf("error = %q, want %q", cur.Error, tt.wantErr)
			}
			if got := readCurrent(t, e); got != tt.wantHere {
				t.Errorf("theme in use = %q, want %q", got, tt.wantHere)
			}
			if !slices.Equal(h.calls, tt.wantCalls) {
				t.Errorf("omarchy calls = %v, want %v", h.calls, tt.wantCalls)
			}
		})
	}
}

func TestApply_OneFailureDoesNotStopOthers(t *testing.T) {
	e, _ := newHost(t)
	urlA, a := upstream(t, "a")
	urlB, b := upstream(t, "b")
	writeList(t, e, List{Themes: []Theme{
		{Name: "a", URL: urlA, Commit: strings.Repeat("f", 40)}, // not upstream
		{Name: "b", URL: urlB, Commit: b[1]},
	}})
	out, _ := e.Apply(mustPlan(t, e, false, false, false))
	if out[0].Error == "" || !strings.Contains(out[0].Error, "pinned commit") || exists(t, e.themeDir("a")) {
		t.Errorf("a: %+v", out[0])
	}
	if out[1].Error != "" || headOf(t, e, "b") != b[1] {
		t.Errorf("b: %+v", out[1])
	}
	if left := stagingLeft(t, e); len(left) != 0 {
		t.Errorf("staging left: %v", left)
	}
	_ = a
}

func TestApply_ClearsInterruptedStaging(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, "eva")
	stale := filepath.Join(e.StageDir, stagePrefix+"eva")
	if err := os.MkdirAll(filepath.Join(stale, "junk"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeList(t, e, List{Themes: []Theme{{Name: "eva", URL: url, Commit: c[1]}}})
	out, _ := e.Apply(mustPlan(t, e, false, false, false))
	if out[0].Error != "" || out[0].Action != ActionInstall {
		t.Fatalf("outcome = %+v", out[0])
	}
	if left := stagingLeft(t, e); len(left) != 0 {
		t.Errorf("staging left: %v", left)
	}
	// Staging never happens in the themes folder, which `omarchy theme list` reads.
	entries, _ := os.ReadDir(e.ThemesDir)
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".") {
			t.Errorf("hidden folder in the themes folder: %s", ent.Name())
		}
	}
}

func TestApply_PinOnlyByHash(t *testing.T) {
	// The pin is on no branch upstream any more (force-pushed away), but the
	// server still has it: the install fetches it by hash.
	e, _ := newHost(t)
	url, c := upstream(t, "eva")
	gitIn(t, url, "reset", "-q", "--hard", c[0])
	gitIn(t, url, "config", "uploadpack.allowAnySHA1InWant", "true")
	writeList(t, e, List{Themes: []Theme{{Name: "eva", URL: url, Commit: c[2]}}})
	out, _ := e.Apply(mustPlan(t, e, false, false, false))
	if out[0].Error != "" || headOf(t, e, "eva") != c[2] {
		t.Errorf("outcome = %+v", out[0])
	}
}

func TestPlan_DryRunDoesNotFetch(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, "eva")
	install(t, e, "eva", url, c[1])
	tip := addCommit(t, url, 4)
	gitIn(t, e.themeDir("eva"), "update-ref", "-d", "refs/remotes/origin/main")
	writeList(t, e, List{Themes: []Theme{{Name: "eva", URL: url, Commit: tip}}})
	h.hook = func(cmd string) error {
		if strings.Contains(cmd, " fetch ") {
			return errors.New("dry run fetched")
		}
		return nil
	}
	p := mustPlan(t, e, false, true, false)
	if p.Steps[0].Action != ActionFetch {
		t.Fatalf("dry-run step = %+v", p.Steps[0])
	}
	out, _ := e.Apply(p)
	if out[0].Action != ActionRefuse {
		t.Errorf("a dry-run plan applied: %+v", out[0])
	}

	h.hook = nil
	out, _ = e.Apply(mustPlan(t, e, false, false, false))
	if out[0].Action != ActionUpdate || headOf(t, e, "eva") != tip {
		t.Errorf("real run: %+v", out[0])
	}
}

func TestApply_RefusesWhenChangedSincePlan(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, "eva")
	install(t, e, "eva", url, c[2])
	writeList(t, e, List{Themes: []Theme{{Name: "eva", URL: url, Commit: c[0]}}})
	p := mustPlan(t, e, true, false, false)
	mine := addCommit(t, e.themeDir("eva"), 9) // a commit made after the plan
	out, _ := e.Apply(p)
	if !strings.Contains(out[0].Error, "changed since the plan") || headOf(t, e, "eva") != mine {
		t.Errorf("outcome = %+v", out[0])
	}
}

func TestApply_UpdateWouldOverwriteUntrackedFile(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, "eva")
	install(t, e, "eva", url, c[2])
	if err := os.WriteFile(filepath.Join(url, "extra.toml"), []byte("upstream"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, url, "add", "extra.toml")
	gitIn(t, url, "commit", "-q", "-m", "extra")
	pin := gitIn(t, url, "rev-parse", "HEAD")
	gitIn(t, e.themeDir("eva"), "fetch", "-q", "origin")
	// An ignored local file at the same path: status does not show it.
	if err := os.WriteFile(filepath.Join(e.themeDir("eva"), ".git", "info", "exclude"), []byte("extra.toml\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.themeDir("eva"), "extra.toml"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeList(t, e, List{Themes: []Theme{{Name: "eva", URL: url, Commit: pin}}})
	out, _ := e.Apply(mustPlan(t, e, false, false, false))
	if !strings.Contains(out[0].Error, "overwrite the local file") {
		t.Errorf("outcome = %+v", out[0])
	}
	if data, _ := os.ReadFile(filepath.Join(e.themeDir("eva"), "extra.toml")); string(data) != "mine" {
		t.Error("the local file was overwritten")
	}
}

func TestPlan_NoList(t *testing.T) {
	e, _ := newHost(t)
	if _, err := e.Plan(false, false, false); err == nil || !strings.Contains(err.Error(), "themes export") {
		t.Errorf("err = %v", err)
	}
}

func TestBuiltinShadowedByUserFolder(t *testing.T) {
	e, h := newHost(t)
	if err := os.MkdirAll(e.themeDir("nord"), 0o755); err != nil {
		t.Fatal(err)
	}
	setCurrent(t, e, "eva")
	writeList(t, e, List{Current: "nord", Themes: []Theme{{Name: "nord", Builtin: true}}})
	rep, err := e.Status()
	if err != nil {
		t.Fatal(err)
	}
	if rep.Items[0].State != StateShadowed || !strings.Contains(strings.Join(e.Remedies(rep), "\n"), "nord (shadowed)") {
		t.Fatalf("status: %+v", rep.Items)
	}
	p := mustPlan(t, e, true, false, true)
	if p.Steps[0].Action != ActionRefuse || p.Current.Action != CurrentSkip {
		t.Fatalf("plan: %+v %+v", p.Steps[0], p.Current)
	}
	out, cur := e.Apply(p)
	if !strings.Contains(out[0].Error, "hides the built-in") || cur.Action != CurrentSkip || len(h.calls) != 0 || readCurrent(t, e) != "eva" {
		t.Errorf("apply: %+v %+v calls %v", out[0], cur, h.calls)
	}
	if !exists(t, e.themeDir("nord")) {
		t.Error("the user folder was removed")
	}
}
