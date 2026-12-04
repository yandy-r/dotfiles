package omarchy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testPaths(t *testing.T) Paths {
	t.Helper()
	home := t.TempDir()
	return NewPaths(home, filepath.Join(home, ".config"), filepath.Join(home, ".local", "share"))
}

func TestStateRoundTrip(t *testing.T) {
	p := testPaths(t)
	cases := []State{
		DefaultState(p.Home),
		{ScreenshotTool: "satty", ScreenshotDir: "/home/u/Drop box/Shots", RecordingDir: "/home/u/Videos"},
		{ScreenshotTool: "satty", ScreenshotDir: "/home/u/it's 'quoted'", RecordingDir: `/tmp/back\slash $HOME "dq"`},
		{ScreenshotTool: "omarchy", ScreenshotDir: "/tmp/ünïcode/%Y", RecordingDir: "/tmp/#hash"},
	}
	for _, want := range cases {
		if _, err := WriteFileAtomic(p.State, []byte(want.Format()), 0o644); err != nil {
			t.Fatal(err)
		}
		got, exists, err := LoadState(p.State, p.Home)
		if err != nil || !exists {
			t.Fatalf("LoadState(%+v) = exists %v, err %v", want, exists, err)
		}
		if got != want {
			t.Errorf("round trip:\n got %+v\nwant %+v", got, want)
		}
	}
}

func TestLoadState_MissingIsDefault(t *testing.T) {
	p := testPaths(t)
	st, exists, err := LoadState(p.State, p.Home)
	if err != nil || exists {
		t.Fatalf("exists=%v err=%v", exists, err)
	}
	if st != DefaultState(p.Home) {
		t.Errorf("got %+v", st)
	}
}

func TestLoadState_Errors(t *testing.T) {
	p := testPaths(t)
	for _, body := range []string{
		"SCREENSHOT_TOOL='spectacle'\n",
		"SCREENSHOT_DIR='/unterminated\n",
		"garbage line\n",
		`SCREENSHOT_DIR="$HOME/x"` + "\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p.State), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p.State, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadState(p.State, p.Home); err == nil {
			t.Errorf("LoadState(%q) succeeded, want error", body)
		}
	}
}

func TestShellUnquote(t *testing.T) {
	cases := map[string]string{
		`'a b'`:          "a b",
		`'it'\''s'`:      "it's",
		`bare`:           "bare",
		`'x' # comment`:  "x",
		`''`:             "",
		`a\ b`:           "a b",
		`'/p/'"`:         "", // rejected below
		`'one''two'`:     "onetwo",
		`  'lead space'`: "lead space",
	}
	for in, want := range cases {
		got, err := shellUnquote(in)
		if in == `'/p/'"` {
			if err == nil {
				t.Errorf("shellUnquote(%q) accepted a double quote", in)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("shellUnquote(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := shellUnquote("'a' b"); err == nil {
		t.Error("trailing word accepted")
	}
}

func TestShellQuote_SourcedByBash(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	p := testPaths(t)
	st := State{ScreenshotTool: "satty", ScreenshotDir: `/tmp/it's a "dir" $HOME \n`, RecordingDir: "/tmp/v"}
	if _, err := WriteFileAtomic(p.State, []byte(st.Format()), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runSh(". " + ShellQuote(p.State) + ` && printf '%s' "$SCREENSHOT_DIR"`)
	if err != nil {
		t.Fatal(err)
	}
	if out != st.ScreenshotDir {
		t.Errorf("sourced SCREENSHOT_DIR = %q, want %q", out, st.ScreenshotDir)
	}
}

func TestLuaQuote(t *testing.T) {
	cases := map[string]string{
		`plain`:       `"plain"`,
		`a"b`:         `"a\"b"`,
		`back\slash`:  `"back\\slash"`,
		"nl\nx":       `"nl\nx"`,
		"tab\tx":      `"tab\009x"`,
		"ünï":         `"ünï"`,
		`'single' ok`: `"'single' ok"`,
	}
	for in, want := range cases {
		if got := LuaQuote(in); got != want {
			t.Errorf("LuaQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestExpandPath(t *testing.T) {
	home := "/home/u"
	cwd, _ := os.Getwd()
	cases := map[string]string{
		"~":                     home,
		"~/Dropbox/Screenshots": "/home/u/Dropbox/Screenshots",
		"/abs/./x/../y/":        "/abs/y",
		"rel/dir":               filepath.Join(cwd, "rel/dir"),
	}
	for in, want := range cases {
		got, err := ExpandPath(in, home)
		if err != nil || got != want {
			t.Errorf("ExpandPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "  ", "~other/x", "/a\nb"} {
		if _, err := ExpandPath(bad, home); err == nil {
			t.Errorf("ExpandPath(%q) succeeded", bad)
		}
	}
}

const sampleMenu = `{
  // Extend the menu. Example { "x": 1 }
  // "personal": {"icon":"","label":"Personal"},
  "about": {"label": "About {me}"},
}
`

func TestMenuBlock_InsertReplaceRemove(t *testing.T) {
	block := MenuBlock(`'/p/dotf-capture-satty' region`, "")
	got, err := SetMenuBlock(sampleMenu, block)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n" + block + strings.TrimPrefix(sampleMenu, "{\n")
	if got != want {
		t.Fatalf("insert:\n%s\nwant:\n%s", got, want)
	}
	// Idempotent.
	again, err := SetMenuBlock(got, block)
	if err != nil || again != got {
		t.Fatalf("second insert changed content:\n%s", again)
	}
	// Replace in place.
	block2 := MenuBlock(`'/q/x' region`, "")
	replaced, _ := SetMenuBlock(got, block2)
	if replaced != "{\n"+block2+strings.TrimPrefix(sampleMenu, "{\n") {
		t.Fatalf("replace:\n%s", replaced)
	}
	// Remove restores the original bytes.
	removed, ok := RemoveMenuBlock(replaced)
	if !ok || removed != sampleMenu {
		t.Fatalf("remove = %v:\n%q\nwant\n%q", ok, removed, sampleMenu)
	}
	if _, ok := RemoveMenuBlock(removed); ok {
		t.Error("second remove found a block")
	}
}

func TestMenuBlock_Content(t *testing.T) {
	got := MenuBlock(`'/a b/s' region && x > y "q"`, "")
	want := MenuBlockStart + "\n" +
		`  "trigger.capture.screenshot": {"action":"'/a b/s' region && x > y \"q\"","icon":"` + "\uf030" + `","label":"Screenshot"},` + "\n" +
		MenuBlockEnd + "\n"
	if got != want {
		t.Errorf("MenuBlock:\n%s\nwant\n%s", got, want)
	}
}

func TestSetMenuBlock_EdgeCases(t *testing.T) {
	block := MenuBlock("cmd", "")
	got, err := SetMenuBlock(EmptyMenu, block)
	if err != nil || got != "{\n"+block+"}\n" {
		t.Errorf("empty menu: %q, %v", got, err)
	}
	// Comment-only is an empty menu to Omarchy: dotf gives it an object.
	if got, err := SetMenuBlock("// only a comment {\n", block); err != nil || got != "// only a comment {\n{\n"+block+"}\n" {
		t.Errorf("comment-only menu: %q, %v", got, err)
	}
}

// A use -> re-render -> restore round trip gives back the original bytes,
// also when the object continues on the brace's own line.
func TestMenuBlock_RoundTrip(t *testing.T) {
	block, block2 := MenuBlock("cmd", ""), MenuBlock("other", "")
	for _, orig := range []string{
		"{}\n", "{}", `{"a": 1}`, "{ \"k\": 1 }\n", "{ \"about\": {\"label\": \"x\"} }\n",
		EmptyMenu, sampleMenu, "// header\n{\n  \"a\": 1,\n}\n",
	} {
		set, err := SetMenuBlock(orig, block)
		if err != nil {
			t.Fatalf("%q: %v", orig, err)
		}
		if items, ok := ParseMenuJSONC(set); !ok || items[MenuScreenshotID]["action"] != "cmd" {
			t.Errorf("%q: block does not parse: %q", orig, set)
		}
		if got, ok := hasMenuBlock(set); !ok || got != block {
			t.Errorf("%q: hasMenuBlock = %q, %v", orig, got, ok)
		}
		replaced, err := SetMenuBlock(set, block2)
		if err != nil {
			t.Fatal(err)
		}
		if again, _ := SetMenuBlock(replaced, block2); again != replaced {
			t.Errorf("%q: re-set not idempotent: %q", orig, again)
		}
		removed, ok := RemoveMenuBlock(replaced)
		if !ok || removed != orig {
			t.Errorf("round trip of %q = %q (found=%v)", orig, removed, ok)
		}
	}
}

// mergeRow mirrors Omarchy's MenuModel.js: normalizeItem fills label (id) and
// icon ("") before mergeMenuSources copies every user key over the stock row.
func mergeRow(id string, stock, user map[string]any) map[string]any {
	norm := func(v map[string]any) map[string]any {
		out := map[string]any{"icon": "", "label": id, "action": ""}
		for k, x := range v {
			out[k] = x
		}
		return out
	}
	merged := norm(stock)
	for k, x := range norm(user) {
		merged[k] = x
	}
	return merged
}

func TestMenuBlock_KeepsStockLabelAndIcon(t *testing.T) {
	dir := t.TempDir()
	stockFile := filepath.Join(dir, "omarchy-menu.jsonc")
	stockJSONC := "{\n  // c\n  \"trigger.capture\": {\"label\":\"Capture\"},\n" +
		"  \"trigger.capture.screenshot\": {\"icon\":\"S\",\"label\":\"Shot\",\"action\":\"omarchy-capture-screenshot\"},\n}\n"
	if err := os.WriteFile(stockFile, []byte(stockJSONC), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, icon, label string
	}{
		{stockFile, "S", "Shot"},
		{filepath.Join(dir, "missing"), "\uf030", "Screenshot"},
		{"", "\uf030", "Screenshot"},
	} {
		user, ok := ParseMenuJSONC(mustSet(t, EmptyMenu, MenuBlock("dotf-cmd", tc.path)))
		if !ok {
			t.Fatal("user menu does not parse")
		}
		stock, _ := ParseMenuJSONC(stockJSONC)
		got := mergeRow(MenuScreenshotID, stock[MenuScreenshotID], user[MenuScreenshotID])
		if got["label"] != tc.label || got["icon"] != tc.icon || got["action"] != "dotf-cmd" {
			t.Errorf("%q: merged row = %v", tc.path, got)
		}
	}
}

func mustSet(t *testing.T, content, block string) string {
	t.Helper()
	out, err := SetMenuBlock(content, block)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRenderLua_Golden(t *testing.T) {
	p := NewPaths("/home/u", "/home/u/.config", "/home/u/.local/share")
	st := State{ScreenshotTool: "satty", ScreenshotDir: `/home/u/Drop "box"`, RecordingDir: "/home/u/Videos"}
	script := `'/home/u/.local/share/dotf/omarchy/bin/dotf-capture-satty'`
	want := "-- Generated by `dotf omarchy`; do not edit. Change it with\n" +
		"-- `dotf omarchy screenshot use|restore|path` (state: /home/u/.config/dotf/omarchy.env).\n" +
		"-- Loaded last from hypr/bindings.lua, so these values and binds win over\n" +
		"-- Omarchy's defaults and the dotfiles overlay.\n\n" +
		"-- Capture directories read by Omarchy's screenshot and recording tools.\n" +
		`hl.env("OMARCHY_SCREENSHOT_DIR", "/home/u/Drop \"box\"")` + "\n" +
		`hl.env("OMASNAP_SCREENSHOT_DIR", "/home/u/Drop \"box\"")` + "\n" +
		`hl.env("OMARCHY_SCREENRECORD_DIR", "/home/u/Videos")` + "\n" +
		"\n-- Screenshots: satty (recording chords stay Omarchy's).\n" +
		`o.rebind("PRINT", "Screenshot region (satty)", "` + script + ` region")` + "\n" +
		`o.rebind("SUPER + CTRL + ALT + C", "Screenshot region (satty)", "` + script + ` region")` + "\n" +
		`o.rebind("CTRL + SHIFT + 4", "Screenshot region (satty)", "` + script + ` region")` + "\n" +
		`o.rebind("CTRL + SHIFT + 5", "Screenshot region (copy) (satty)", "` + script + ` region-copy")` + "\n" +
		`o.rebind("CTRL + SHIFT + 6", "Screenshot screen (satty)", "` + script + ` fullscreen")` + "\n" +
		`o.rebind("SHIFT + PRINT", "Screenshot screen (satty)", "` + script + ` fullscreen")` + "\n" +
		`o.rebind("CTRL + PRINT", "Screenshot window (satty)", "` + script + ` window")` + "\n"
	if got := RenderLua(st, p); got != want {
		t.Errorf("RenderLua:\n%s\nwant:\n%s", got, want)
	}

	st.ScreenshotTool = ToolOmarchy
	got := RenderLua(st, p)
	if strings.Contains(got, "o.rebind") || !strings.Contains(got, `hl.env("OMARCHY_SCREENRECORD_DIR"`) {
		t.Errorf("omarchy render should keep env and drop binds:\n%s", got)
	}
}

func TestRenderApply_UseRestoreRoundTrip(t *testing.T) {
	p := testPaths(t)
	if err := os.MkdirAll(filepath.Dir(p.MenuFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.MenuFile, []byte(sampleMenu), 0o600); err != nil {
		t.Fatal(err)
	}
	st := DefaultState(p.Home)
	st.ScreenshotTool = "satty"
	st.ScreenshotDir = filepath.Join(p.Home, "Shots")

	plan, err := Render(st, p)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.MenuChanged || len(plan.Changes) != 4 {
		t.Fatalf("use plan: menu=%v changes=%+v", plan.MenuChanged, paths(plan.Changes))
	}
	if _, err := plan.Apply(); err != nil {
		t.Fatal(err)
	}
	script := p.ScriptPath(Tools[0])
	if fi, err := os.Stat(script); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("script: %v %v", fi, err)
	}
	if fi, _ := os.Stat(p.MenuFile); fi.Mode().Perm() != 0o600 {
		t.Errorf("menu perm changed to %v", fi.Mode().Perm())
	}
	if fi, err := os.Stat(st.ScreenshotDir); err != nil || !fi.IsDir() {
		t.Errorf("screenshot dir not created: %v", err)
	}

	// Re-render is a no-op.
	again, err := Render(st, p)
	if err != nil || len(again.Changes) != 0 {
		t.Fatalf("re-render changes: %v %v", paths(again.Changes), err)
	}

	// Restore: tool back to omarchy, dirs kept.
	st.ScreenshotTool = ToolOmarchy
	back, err := Render(st, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := back.Apply(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); !os.IsNotExist(err) {
		t.Errorf("script not removed: %v", err)
	}
	menu, _ := os.ReadFile(p.MenuFile)
	if string(menu) != sampleMenu {
		t.Errorf("menu not restored byte-for-byte:\n%s", menu)
	}
	lua, _ := os.ReadFile(p.HyprFile)
	if !strings.Contains(string(lua), filepath.Join(p.Home, "Shots")) || strings.Contains(string(lua), "o.rebind") {
		t.Errorf("restored lua:\n%s", lua)
	}
}

func TestRender_NoMenuFileOnRestore(t *testing.T) {
	p := testPaths(t)
	plan, err := Render(DefaultState(p.Home), p)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range plan.Changes {
		if c.Path == p.MenuFile {
			t.Errorf("restore created the menu file")
		}
	}
}

func TestCheck_Drift(t *testing.T) {
	p := testPaths(t)
	rep, err := Check(p, func(string) bool { return false })
	if err != nil || rep.Configured || len(rep.Drift) != 0 {
		t.Fatalf("unconfigured: %+v %v", rep, err)
	}

	st := DefaultState(p.Home)
	st.ScreenshotTool = "satty"
	plan, _ := Render(st, p)
	if _, err := plan.Apply(); err != nil {
		t.Fatal(err)
	}
	rep, err = Check(p, func(pkg string) bool { return pkg != "satty" })
	if err != nil {
		t.Fatal(err)
	}
	items := map[string]bool{}
	for _, d := range rep.Drift {
		items[d.Item+":"+d.Path] = true
	}
	if !items["hook:"+p.Bindings] || !items["package:satty"] || len(rep.Drift) != 2 {
		t.Errorf("drift = %+v", rep.Drift)
	}

	if err := os.WriteFile(p.Bindings, []byte("-- x\n"+hookLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p.HyprFile); err != nil {
		t.Fatal(err)
	}
	rep, _ = Check(p, func(string) bool { return true })
	if len(rep.Drift) != 1 || rep.Drift[0].Item != "hypr-file" || rep.Drift[0].Detail != "missing" {
		t.Errorf("drift = %+v", rep.Drift)
	}
}

func TestScriptEmbedded(t *testing.T) {
	s := string(Script(Tools[0]))
	for _, want := range []string{"#!/usr/bin/env bash", "set -euo pipefail", "satty --filename -", "omarchy.env"} {
		if !strings.Contains(s, want) {
			t.Errorf("embedded script lacks %q", want)
		}
	}
}

func TestLookupTool(t *testing.T) {
	if _, ok := LookupTool("satty"); !ok {
		t.Error("satty missing")
	}
	if _, ok := LookupTool(ToolOmarchy); ok {
		t.Error("omarchy must not be a replacement tool")
	}
}

func paths(cs []Change) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Path)
	}
	return out
}

func TestSetMenuBlock_ItemsWrapperAndEmpty(t *testing.T) {
	block := MenuBlock("cmd", "")
	wrapped := "{\n  \"items\": {\n    \"a\": {\"label\":\"A\"},\n  },\n}\n"
	set, err := SetMenuBlock(wrapped, block)
	if err != nil {
		t.Fatal(err)
	}
	items, ok := ParseMenuJSONC(set)
	if !ok || items[MenuScreenshotID]["action"] != "cmd" || items["a"] == nil {
		t.Fatalf("block not inside items:\n%s", set)
	}
	if back, _ := RemoveMenuBlock(set); back != wrapped {
		t.Fatalf("round trip changed bytes:\n%q\n%q", wrapped, back)
	}

	for _, empty := range []string{"", "// only a comment\n", "// no newline"} {
		set, err := SetMenuBlock(empty, block)
		if err != nil {
			t.Fatalf("%q: %v", empty, err)
		}
		if items, ok := ParseMenuJSONC(set); !ok || items[MenuScreenshotID]["action"] != "cmd" {
			t.Fatalf("%q: unparsable result:\n%s", empty, set)
		}
	}
	if _, err := SetMenuBlock("[1]", block); err == nil {
		t.Fatal("non-object content must fail")
	}
}

func TestMenuIDOutsideBlock(t *testing.T) {
	block := MenuBlock("cmd", "")
	set, _ := SetMenuBlock(EmptyMenu, block)
	if MenuIDOutsideBlock(set, MenuScreenshotID) {
		t.Fatal("the managed block itself must not count")
	}
	user := "{\n  // \"trigger.capture.screenshot\": {},\n  \"trigger.capture.screenshot\": {\"action\":\"x\"},\n}\n"
	set, _ = SetMenuBlock(user, block)
	if !MenuIDOutsideBlock(set, MenuScreenshotID) {
		t.Fatal("user row outside the block not detected")
	}
}

func TestHookPresent_IgnoresComments(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "bindings.lua")
	write := func(s string) { _ = os.WriteFile(f, []byte(s), 0o644) }
	write("-- require(\"default.hypr.require_optional\").module(\"" + HyprModule + "\")\n")
	if HookPresent(f) {
		t.Fatal("commented hook counted as present")
	}
	write("require(\"default.hypr.require_optional\").module(\"" + HyprModule + "\")\n")
	if !HookPresent(f) {
		t.Fatal("hook not detected")
	}
}

func TestWriteFileAtomic_FollowsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "repo.jsonc")
	link := filepath.Join(dir, "link.jsonc")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteFileAtomic(link, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink was replaced")
	}
	if got, _ := os.ReadFile(target); string(got) != "new" {
		t.Fatalf("target = %q", got)
	}
}

func TestApply_DirFailureWritesNothing(t *testing.T) {
	home := t.TempDir()
	p := NewPaths(home, filepath.Join(home, ".config"), filepath.Join(home, ".local", "share"))
	blocker := filepath.Join(home, "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	st := DefaultState(home)
	st.ScreenshotDir = filepath.Join(blocker, "shots")
	plan, err := Render(st, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plan.Apply(); err == nil {
		t.Fatal("expected mkdir failure")
	}
	if _, err := os.Stat(p.State); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("state written despite dir failure: %v", err)
	}
}

// hasMenuBlock reports whether content holds a managed block, and the block
// text when it does (always with the plain start marker, so it compares equal
// to MenuBlock's output).
func hasMenuBlock(content string) (string, bool) {
	start, end, joined, ok := findMenuBlock(content)
	if !ok {
		return "", false
	}
	block := content[start:end]
	if nl := strings.IndexByte(block, '\n'); joined && nl >= 0 {
		block = MenuBlockStart + block[nl:]
	}
	return block, true
}

// hookLine is the statement omarchy/hypr/bindings.lua ends with to load the
// generated module; require_optional makes a missing file a no-op.
const hookLine = `require("default.hypr.require_optional").module("` + HyprModule + `")`
