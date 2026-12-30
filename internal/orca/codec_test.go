package orca

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func mustDoc(t *testing.T, s string) Doc {
	t.Helper()
	d, err := DecodeDoc([]byte(s))
	if err != nil {
		t.Fatalf("DecodeDoc(%s): %v", s, err)
	}
	return d
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := EncodeCompact(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDecodeDoc_Rejects(t *testing.T) {
	for _, in := range []string{`[]`, `null`, `{"a":1} {}`, `{`, `"x"`} {
		if _, err := DecodeDoc([]byte(in)); err == nil {
			t.Errorf("DecodeDoc(%s) succeeded, want error", in)
		}
	}
}

func TestFilter(t *testing.T) {
	d := settingsDomain()
	live := mustDoc(t, `{
		"theme":"dark","terminalFontSize":14,"terminalScrollSensitivity":1.25,
		"machineName":"g7srv","opencodeSessionCookie":"SECRET",
		"workspaceDir":"/home/u/orca/workspaces","floatingTerminalCwd":"/home/u",
		"notifications":{"enabled":true,"customSoundPath":"/home/u/a.wav"},
		"telemetry":{"installId":"abc","optedIn":false},
		"agentYoloDefaultsMigrated":true,"brandNewKey":1,"odd.key":true
	}`)
	filtered, withheld := d.Filter(live, "/home/u")
	if len(withheld) != 0 {
		t.Errorf("withheld = %v", withheld)
	}
	got := mustJSON(t, filtered)
	want := `{"floatingTerminalCwd":"~","notifications":{"enabled":true},` +
		`"terminalFontSize":14,"terminalScrollSensitivity":1.25,"theme":"dark",` +
		`"workspaceDir":"~/orca/workspaces"}`
	if got != want {
		t.Errorf("Filter =\n%s\nwant\n%s", got, want)
	}
}

func TestHomeRewrite(t *testing.T) {
	cases := []struct{ in, collapsed string }{
		{"/home/u", "~"},
		{"/home/u/a/b", "~/a/b"},
		{"/home/user2/a", "/home/user2/a"},
		{"/srv", "/srv"},
		{"relative", "relative"},
	}
	for _, c := range cases {
		got := collapseHome(c.in, "/home/u")
		if got != c.collapsed {
			t.Errorf("collapseHome(%q) = %v, want %q", c.in, got, c.collapsed)
		}
		if back := expandHome(got, "/home/u"); back != c.in {
			t.Errorf("expandHome(%v) = %v, want %q", got, back, c.in)
		}
	}
	if got := collapseHome(42, "/home/u"); got != 42 {
		t.Errorf("non-string changed: %v", got)
	}
	if got := expandHome("~/x", "/Users/v"); got != "/Users/v/x" {
		t.Errorf("expandHome to macOS home = %v", got)
	}
}

func TestMerge(t *testing.T) {
	d := settingsDomain()
	live := mustDoc(t, `{
		"theme":"light","terminalFontSize":14,"machineName":"a",
		"notifications":{"enabled":false,"customSoundPath":"/x"},
		"workspaceDir":"/home/u/ws","opencodeSessionCookie":"KEEP"
	}`)
	repo := mustDoc(t, `{
		"theme":"dark","terminalFontSize":14,"editorWordWrap":true,
		"notifications":{"enabled":true},"workspaceDir":"~/ws"
	}`)
	merged, changed, err := d.Merge(live, repo, "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"editorWordWrap", "notifications.enabled", "theme"}; !slices.Equal(changed, want) {
		t.Errorf("changed = %v, want %v", changed, want)
	}
	want := `{"editorWordWrap":true,"machineName":"a",` +
		`"notifications":{"customSoundPath":"/x","enabled":true},` +
		`"opencodeSessionCookie":"KEEP","terminalFontSize":14,"theme":"dark","workspaceDir":"/home/u/ws"}`
	if got := mustJSON(t, merged); got != want {
		t.Errorf("merged =\n%s\nwant\n%s", got, want)
	}
	if mustJSON(t, live["theme"]) != `"light"` {
		t.Error("Merge mutated the live document")
	}
}

func TestMerge_CreatesSplitParent(t *testing.T) {
	d := settingsDomain()
	merged, changed, err := d.Merge(mustDoc(t, `{}`), mustDoc(t, `{"voice":{"enabled":true}}`), "/h")
	if err != nil || len(changed) != 1 {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if got := mustJSON(t, merged); got != `{"voice":{"enabled":true}}` {
		t.Errorf("merged = %s", got)
	}
}

func TestMerge_RefusesUnmanagedAndSecret(t *testing.T) {
	d := settingsDomain()
	for _, repo := range []string{
		`{"opencodeSessionCookie":"x"}`,
		`{"telemetry":{"installId":"x"}}`,
		`{"machineName":"x"}`,
		`{"brandNewKey":1}`,
		`{"voice":true}`,
		`{"odd.key":1}`,
	} {
		_, _, err := d.Merge(mustDoc(t, `{}`), mustDoc(t, repo), "/h")
		var uk *UnmanagedKeyError
		if !errors.As(err, &uk) {
			t.Errorf("Merge(%s) err = %v, want UnmanagedKeyError", repo, err)
		}
	}
}

func TestNumbersRoundTrip(t *testing.T) {
	in := `{"a":1.10,"b":12345678901234567890,"c":-0.5e3}`
	if got := mustJSON(t, mustDoc(t, in)); got != `{"a":1.10,"b":12345678901234567890,"c":-0.5e3}` {
		t.Errorf("numbers changed: %s", got)
	}
}

func TestFilter_WithholdsUnsafeValues(t *testing.T) {
	d := settingsDomain()
	live := mustDoc(t, `{
		"terminalFontFamily":"JetBrains Mono",
		"editorFontFamily":"curl https://bob:hunter2@example.com",
		"editorTheme":"ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"terminalThemeDark":"MYSVC_API_KEY=abc123",
		"terminalCursorStyle":"cd /home/u",
		"agentPermissionOverrides":{"/home/u/repo":"allow"},
		"workspaceDir":"/home/u/ws",
		"floatingTerminalCwd":"/mnt/clients/x"
	}`)
	filtered, withheld := d.Filter(live, "/home/u")
	if got := mustJSON(t, filtered); got != `{"terminalFontFamily":"JetBrains Mono","workspaceDir":"~/ws"}` {
		t.Errorf("filtered = %s", got)
	}
	got := map[string]string{}
	for _, w := range withheld {
		got[w.Path] = w.Reason
	}
	if len(got) != 6 || got["editorFontFamily"] != "embeds URL credentials" ||
		got["editorTheme"] != "looks like a credential" || got["terminalThemeDark"] != "looks like a credential" ||
		!strings.Contains(got["terminalCursorStyle"], "$HOME") || !strings.Contains(got["agentPermissionOverrides"], "$HOME") ||
		!strings.Contains(got["floatingTerminalCwd"], "outside") {
		t.Errorf("withheld = %v", withheld)
	}
}

// Orca and T3 share one detector, so a shape only one list knew is withheld here too.
func TestFilter_WithholdsSharedTokenShapes(t *testing.T) {
	for _, prefix := range []string{"ghu_", "ghr_", "npm_", "hf_", "xai-", "gsk_", "AIza"} {
		live := Doc{"editorTheme": prefix + strings.Repeat("a", 40)}
		filtered, withheld := settingsDomain().Filter(live, "/home/u")
		if len(filtered) != 0 || len(withheld) != 1 || withheld[0].Reason != "looks like a credential" {
			t.Errorf("%s: filtered = %v, withheld = %v", prefix, filtered, withheld)
		}
	}
}

func TestContainsHomePath(t *testing.T) {
	for s, want := range map[string]bool{
		"/home/u": true, "cd /home/u": true, "/home/u/x": true, "/home/u:/bin": true,
		"/home/user2/x": false, "/home/u2": false, "nothing": false,
	} {
		if got := containsHomePath(s, "/home/u"); got != want {
			t.Errorf("containsHomePath(%q) = %v", s, got)
		}
	}
}

// TestMerge_KeepsLiteralTildePath is the regression: Orca can store
// a path key as a literal "~". Export keeps it as "~", so apply must treat
// the repo's "~" as equal to it and leave the live value alone, instead of
// rewriting it to the expanded $HOME.
func TestMerge_KeepsLiteralTildePath(t *testing.T) {
	d := settingsDomain()
	live := mustDoc(t, `{"floatingTerminalCwd":"~","workspaceDir":"/home/u/ws"}`)
	repo := mustDoc(t, `{"floatingTerminalCwd":"~","workspaceDir":"~/ws"}`)
	merged, changed, err := d.Merge(live, repo, "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 0 {
		t.Errorf("changed = %v, want none", changed)
	}
	if got := mustJSON(t, merged); got != `{"floatingTerminalCwd":"~","workspaceDir":"/home/u/ws"}` {
		t.Errorf("merged = %s", got)
	}
}

// An empty repo array must be written as [], not null, whether or not the key
// has host items.
func TestMerge_KeepsEmptyArrays(t *testing.T) {
	live := mustDoc(t, `{"disabledTuiAgents":["pi"],"terminalCustomThemes":[{"id":"mine"}]}`)
	repo := mustDoc(t, `{"disabledTuiAgents":[],"terminalCustomThemes":[]}`)
	merged, changed, err := settingsDomain().Merge(live, repo, "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"disabledTuiAgents":[],"terminalCustomThemes":[]}`; mustJSON(t, merged) != want || len(changed) != 2 {
		t.Errorf("merged = %s (changed %v), want %s", mustJSON(t, merged), changed, want)
	}
}
