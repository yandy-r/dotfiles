package omarchythemes

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestStatus_NoListNoThemes(t *testing.T) {
	e, _ := newHost(t)
	rep, err := e.Status()
	if err != nil {
		t.Fatal(err)
	}
	if rep.Exists || len(rep.Items) != 0 || rep.CurrentHere != "" || rep.DriftCount() != 0 {
		t.Errorf("fresh host: %+v", rep)
	}
}

func TestStatus_States(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, "eva")
	install(t, e, "ok", url, c[2])
	install(t, e, "behind", url, c[0])
	install(t, e, "ahead", url, c[2])
	install(t, e, "unlisted", url, c[2])
	if err := os.MkdirAll(filepath.Join(e.ThemesDir, "local"), 0o755); err != nil { // not git: never reported
		t.Fatal(err)
	}
	setCurrent(t, e, "ok")
	writeList(t, e, List{Current: "ok", Themes: []Theme{
		{Name: "ahead", URL: url, Commit: c[1]},
		{Name: "behind", URL: url, Commit: c[2]},
		{Name: "gone", URL: url, Commit: c[2]},
		{Name: "nord", Builtin: true},
		{Name: "ok", URL: url, Commit: c[2]},
		{Name: "retired", Builtin: true},
	}})

	rep, err := e.Status()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]State{
		"ahead": StateAhead, "behind": StateBehind, "gone": StateMissing,
		"nord": StateOK, "ok": StateOK, "retired": StateUnavailable,
	}
	for _, it := range rep.Items {
		if it.State != want[it.Theme.Name] {
			t.Errorf("%s: state %s, want %s", it.Theme.Name, it.State, want[it.Theme.Name])
		}
	}
	if !slices.Equal(rep.Unlisted, []string{"unlisted"}) {
		t.Errorf("unlisted = %v", rep.Unlisted)
	}
	if rep.CurrentDrifted() || rep.DriftCount() != 4 {
		t.Errorf("drift = %d, current drifted %v", rep.DriftCount(), rep.CurrentDrifted())
	}

	remedies := strings.Join(e.Remedies(rep), "\n")
	for _, want := range []string{
		"run `dotf omarchy themes apply`",
		"export` to record ahead, unlisted",
		"no built-in theme retired",
	} {
		if !strings.Contains(remedies, want) {
			t.Errorf("remedies lack %q:\n%s", want, remedies)
		}
	}
}

func TestStatus_CurrentDrift(t *testing.T) {
	tests := []struct {
		name, listed, here string
		drift              bool
	}{
		{"same", "nord", "nord", false},
		{"different", "nord", "tokyo-night", true},
		{"none here", "nord", "", true},
		{"none listed", "", "tokyo-night", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, _ := newHost(t)
			l := List{Themes: []Theme{{Name: "nord", Builtin: true}}, Current: tt.listed}
			writeList(t, e, l)
			if tt.here != "" {
				setCurrent(t, e, tt.here)
			}
			rep, err := e.Status()
			if err != nil {
				t.Fatal(err)
			}
			if rep.CurrentDrifted() != tt.drift {
				t.Fatalf("drifted = %v, want %v", rep.CurrentDrifted(), tt.drift)
			}
			has := strings.Contains(strings.Join(e.Remedies(rep), "\n"), "--set-current")
			if has != tt.drift {
				t.Errorf("remedy mentions --set-current: %v, want %v", has, tt.drift)
			}
		})
	}
}

func TestStatus_DivergedAndModified(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, "eva")
	install(t, e, "div", url, c[0])
	addCommit(t, e.themeDir("div"), 9)
	install(t, e, "dirty", url, c[2])
	if err := os.WriteFile(filepath.Join(e.themeDir("dirty"), "colors.toml"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeList(t, e, List{Themes: []Theme{
		{Name: "dirty", URL: url, Commit: c[2]},
		{Name: "div", URL: url, Commit: c[1]},
	}})
	rep, err := e.Status()
	if err != nil {
		t.Fatal(err)
	}
	if rep.Items[0].State != StateModified || rep.Items[1].State != StateDiverged {
		t.Fatalf("items = %+v", rep.Items)
	}
	remedies := strings.Join(e.Remedies(rep), "\n")
	if !strings.Contains(remedies, "--force` to reset div") || !strings.Contains(remedies, "apply will not touch it") {
		t.Errorf("remedies:\n%s", remedies)
	}
}

func TestStatus_IsOffline(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, "eva")
	install(t, e, "eva", url, c[0])
	writeList(t, e, List{Themes: []Theme{{Name: "eva", URL: url, Commit: strings.Repeat("a", 40)}}})
	h.hook = func(cmd string) error {
		if strings.Contains(cmd, " fetch ") || strings.Contains(cmd, " clone ") {
			t.Errorf("status ran %s", cmd)
		}
		return nil
	}
	rep, err := e.Status()
	if err != nil {
		t.Fatal(err)
	}
	if rep.Items[0].State != StateDiffers {
		t.Errorf("state = %s", rep.Items[0].State)
	}
	if len(h.calls) != 0 {
		t.Errorf("status ran omarchy: %v", h.calls)
	}
}
