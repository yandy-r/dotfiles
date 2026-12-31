package omarchyplugins

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// writeShell writes shell.json holding the given bar layout (a JSON object of
// section to entries).
func writeShell(t *testing.T, e *Engine, layout string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(e.ShellJSON), 0o755); err != nil {
		t.Fatal(err)
	}
	doc := `{"bar": {"layout": ` + layout + `}}`
	if err := os.WriteFile(e.ShellJSON, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
}

// installLive installs a fresh upstream as id at its second commit, tells the
// fake shell about it, and returns the upstream path and commits.
func installLive(t *testing.T, e *Engine, h *hostRunner, id string, enabled bool) (string, []string) {
	t.Helper()
	url, c := upstream(t, id)
	install(t, e, id, url, c[1])
	h.live[id] = livePlugin{ID: id, Kinds: []string{"bar-widget"}, Enabled: enabled}
	return url, c
}

func exportedByID(t *testing.T, r ExportResult) map[string]Plugin {
	t.Helper()
	m := map[string]Plugin{}
	for _, p := range r.List.Plugins {
		m[p.ID] = p
	}
	return m
}

func TestExport_WritesBarOrder(t *testing.T) {
	e, h := newHost(t)
	for _, id := range []string{"u.left", "u.cend", "u.right", "u.svc"} {
		installLive(t, e, h, id, true)
	}
	h.live["u.svc"] = livePlugin{ID: "u.svc", Kinds: []string{"service"}, Enabled: true}
	writeShell(t, e, `{
		"right": ["omarchy.battery", {"id": "u.right"}],
		"centerEnd": [{"id": "omarchy.clock"}, "u.cend"],
		"left": ["u.left", "omarchy.workspaces"]
	}`)

	res, err := e.Export(false, false)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, p := range res.List.Plugins {
		order = append(order, p.ID)
	}
	if want := []string{"u.left", "u.cend", "u.right", "u.svc"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	got := exportedByID(t, res)
	for id, want := range map[string][2]string{
		"u.left":  {"left", ""},
		"u.cend":  {"centerEnd", "omarchy.clock"},
		"u.right": {"right", "omarchy.battery"},
		"u.svc":   {"", ""},
	} {
		if p := got[id]; p.Section != want[0] || p.After != want[1] || !p.Enabled {
			t.Errorf("%s = %+v, want section %q after %q enabled", id, p, want[0], want[1])
		}
	}
	if !res.Changed || len(res.Dropped) != 0 {
		t.Errorf("result = changed %v dropped %v", res.Changed, res.Dropped)
	}
	// What was written is exactly the result, and it round-trips the parser.
	l, exists, err := LoadList(e.ListPath, e.CheckURL)
	if err != nil || !exists || !reflect.DeepEqual(l, res.List) {
		t.Fatalf("written list = %+v exists %v err %v, want %+v", l, exists, err, res.List)
	}
	if got["u.cend"].Commit == "" || got["u.cend"].URL == "" {
		t.Errorf("commit/url missing: %+v", got["u.cend"])
	}
}

func TestExport_Idempotent(t *testing.T) {
	e, h := newHost(t)
	installLive(t, e, h, "u.one", true)
	if res, err := e.Export(false, false); err != nil || !res.Changed {
		t.Fatalf("first export: %+v err %v, want changed", res, err)
	}
	res, err := e.Export(false, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed {
		t.Error("a second export changed the file")
	}
}

func TestExport_DisabledPlugin(t *testing.T) {
	e, h := newHost(t)
	installLive(t, e, h, "u.off", false)
	// Listed in the bar but disabled: the position is not recorded.
	writeShell(t, e, `{"right": ["u.off"]}`)
	res, err := e.Export(false, false)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := exportedByID(t, res)["u.off"]
	if !ok {
		t.Fatal("a disabled plugin must still be exported")
	}
	if p.Enabled || p.Section != "" || p.After != "" {
		t.Errorf("plugin = %+v, want disabled with no section or after", p)
	}
}

func TestExport_RefusesAndNamesAll(t *testing.T) {
	e, h := newHost(t)
	_, _ = installLive(t, e, h, "u.good", true)
	_, _ = installLive(t, e, h, "u.dirty", true)
	_, _ = installLive(t, e, h, "u.unpushed", true)
	badURL, _ := installLive(t, e, h, "u.badurl", true)

	if err := os.WriteFile(filepath.Join(e.PluginsDir, "u.dirty", "scratch.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, filepath.Join(e.PluginsDir, "u.unpushed"), "commit", "-q", "--allow-empty", "-m", "local only")
	e.CheckURL = func(u string) error {
		if u == badURL {
			return errors.New("url must start with https://")
		}
		return nil
	}

	_, err := e.Export(false, false)
	if err == nil {
		t.Fatal("want a refusal")
	}
	for _, id := range []string{"u.dirty", "u.unpushed", "u.badurl"} {
		if !strings.Contains(err.Error(), id) {
			t.Errorf("error does not name %s: %v", id, err)
		}
	}
	if strings.Contains(err.Error(), "u.good") {
		t.Errorf("error names the healthy plugin: %v", err)
	}
	if strings.Contains(err.Error(), badURL) {
		t.Errorf("error repeats a URL: %v", err)
	}
	if _, statErr := os.Stat(e.ListPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("list was written (stat err %v)", statErr)
	}
}

// updated simulates `omarchy plugin update`: the checkout moves to a newer
// upstream commit without the remote-tracking branch moving.
func updated(t *testing.T, e *Engine, h *hostRunner, id string) (url, head string) {
	t.Helper()
	url, c := upstream(t, id)
	install(t, e, id, url, c[0])
	h.live[id] = livePlugin{ID: id, Kinds: []string{"bar-widget"}, Enabled: true}
	head = addCommit(t, url, id, 4)
	dir := filepath.Join(e.PluginsDir, id)
	gitIn(t, dir, "fetch", "--quiet", "origin", "HEAD")
	gitIn(t, dir, "merge", "-q", "--ff-only", "FETCH_HEAD")
	if got := gitIn(t, dir, "branch", "-r", "--contains", "HEAD"); got != "" {
		t.Fatalf("setup: the new commit is already on %q; the test would not exercise the fetch", got)
	}
	return url, head
}

func TestExport_AfterPluginUpdate(t *testing.T) {
	e, h := newHost(t)
	_, head := updated(t, e, h, "u.upd")
	res, err := e.Export(false, false)
	if err != nil {
		t.Fatal(err)
	}
	if p := exportedByID(t, res)["u.upd"]; p.Commit != head {
		t.Errorf("commit = %s, want the updated %s", p.Commit, head)
	}
}

func TestExport_UnpushedCheckOffline(t *testing.T) {
	e, h := newHost(t)
	url, _ := updated(t, e, h, "u.upd")
	if err := os.RemoveAll(url); err != nil {
		t.Fatal(err)
	}
	_, err := e.Export(false, false)
	if err == nil || !strings.Contains(err.Error(), "u.upd") || !strings.Contains(err.Error(), "fetch") {
		t.Fatalf("err = %v, want it to name u.upd and the fetch", err)
	}
	if _, statErr := os.Stat(e.ListPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("list was written (stat err %v)", statErr)
	}
}

// A commit pushed only to another remote cannot be fetched from the URL the
// list records, so it counts as unpushed.
func TestExport_PushedToAnotherRemoteOnly(t *testing.T) {
	e, h := newHost(t)
	installLive(t, e, h, "u.fork", true)
	dir := filepath.Join(e.PluginsDir, "u.fork")
	fork := filepath.Join(t.TempDir(), "fork.git")
	for _, args := range [][]string{
		{"init", "--quiet", "--bare", fork},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "fork only"},
		{"remote", "add", "fork", fork},
		{"push", "--quiet", "fork", "HEAD:refs/heads/main"},
		{"fetch", "--quiet", "fork"},
	} {
		if _, err := e.g().Run(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	_, err := e.Export(false, false)
	if err == nil || !strings.Contains(err.Error(), "u.fork") || !strings.Contains(err.Error(), "unpushed") {
		t.Fatalf("err = %v, want u.fork refused as unpushed", err)
	}
}

// The check is about the commit that gets recorded, even when the checkout has
// moved to a pushed one in the meantime.
func TestExport_ChecksTheRecordedCommit(t *testing.T) {
	e, h := newHost(t)
	installLive(t, e, h, "u.moved", true)
	dir := filepath.Join(e.PluginsDir, "u.moved")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "local only")
	moved := false
	h.hook = func(cmd string) error {
		if strings.Contains(cmd, " status ") && !moved {
			moved = true
			gitIn(t, dir, "reset", "-q", "--hard", "origin/main")
		}
		return nil
	}
	_, err := e.Export(false, false)
	if err == nil || !strings.Contains(err.Error(), "unpushed") {
		t.Fatalf("err = %v, want the recorded commit refused as unpushed", err)
	}
}

func TestExport_UntrackedFilesHiddenByConfig(t *testing.T) {
	e, h := newHost(t)
	installLive(t, e, h, "u.dirty", true)
	dir := filepath.Join(e.PluginsDir, "u.dirty")
	gitIn(t, dir, "config", "status.showUntrackedFiles", "no")
	if err := os.WriteFile(filepath.Join(dir, "scratch"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Export(false, false); err == nil || !strings.Contains(err.Error(), "local changes") {
		t.Fatalf("err = %v, want local changes", err)
	}
}

func TestExport_DropNeedsPrune(t *testing.T) {
	e, h := newHost(t)
	installLive(t, e, h, "u.keep", true)
	url, c := upstream(t, "u.gone")
	writeList(t, e,
		Plugin{ID: "u.gone", URL: url, Commit: c[1], Enabled: true},
	)
	before, err := os.ReadFile(e.ListPath)
	if err != nil {
		t.Fatal(err)
	}

	_, err = e.Export(false, false)
	if err == nil || !strings.Contains(err.Error(), "u.gone") || !strings.Contains(err.Error(), "--prune") {
		t.Fatalf("err = %v, want it to name u.gone and --prune", err)
	}
	if after, _ := os.ReadFile(e.ListPath); string(after) != string(before) {
		t.Error("the list changed despite the refusal")
	}

	res, err := e.Export(true, false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Dropped, []string{"u.gone"}) {
		t.Errorf("Dropped = %v, want [u.gone]", res.Dropped)
	}
	if _, ok := exportedByID(t, res)["u.gone"]; ok || len(res.List.Plugins) != 1 {
		t.Errorf("list = %+v, want only u.keep", res.List.Plugins)
	}
}

func TestExport_ListedButNotAUsableCheckoutCountsAsNotInstalled(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, "u.link")
	writeList(t, e, Plugin{ID: "u.link", URL: url, Commit: c[1], Enabled: true})
	target := filepath.Join(t.TempDir(), "elsewhere")
	install(t, e, "u.real", url, c[1]) // a good checkout to point the link at
	if err := os.Rename(filepath.Join(e.PluginsDir, "u.real"), target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(e.PluginsDir, "u.link")); err != nil {
		t.Fatal(err)
	}
	h.live["u.link"] = livePlugin{ID: "u.link", Enabled: true}
	if err := os.Mkdir(filepath.Join(e.PluginsDir, "u.plain"), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := e.Export(false, false); err == nil || !strings.Contains(err.Error(), "u.link") {
		t.Fatalf("err = %v, want a refusal naming the symlinked u.link", err)
	}
	res, err := e.Export(true, true)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Dropped, []string{"u.link"}) || len(res.List.Plugins) != 0 {
		t.Errorf("result = %+v, want u.link dropped and nothing exported", res)
	}
}

func TestExport_SkipsHiddenAndOmarchyCheckouts(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, "x")
	install(t, e, "omarchy.thing", url, c[1])
	install(t, e, ".staging", url, c[1])
	installLive(t, e, h, "u.one", true)
	res, err := e.Export(false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.List.Plugins) != 1 || res.List.Plugins[0].ID != "u.one" {
		t.Errorf("plugins = %+v, want only u.one", res.List.Plugins)
	}
}

func TestExport_ManifestIDMustMatchFolder(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, "u.real")
	install(t, e, "u.folder", url, c[1])
	h.live["u.folder"] = livePlugin{ID: "u.folder", Enabled: true}
	_, err := e.Export(false, false)
	if err == nil || !strings.Contains(err.Error(), "u.folder") || !strings.Contains(err.Error(), "u.real") {
		t.Fatalf("err = %v, want both the folder and the manifest id", err)
	}
}

func TestExport_ShellMustKnowThePlugin(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, "u.new")
	install(t, e, "u.new", url, c[1])
	_, err := e.Export(false, false)
	if err == nil || !strings.Contains(err.Error(), "u.new") {
		t.Fatalf("err = %v, want a refusal naming u.new", err)
	}
}

func TestExport_InvalidExistingListIsNeverOverwritten(t *testing.T) {
	e, h := newHost(t)
	installLive(t, e, h, "u.one", true)
	if err := os.MkdirAll(filepath.Dir(e.ListPath), 0o755); err != nil {
		t.Fatal(err)
	}
	const junk = `{"version": 9}`
	if err := os.WriteFile(e.ListPath, []byte(junk), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Export(true, false); err == nil {
		t.Fatal("want an error for an invalid list")
	}
	if got, _ := os.ReadFile(e.ListPath); string(got) != junk {
		t.Errorf("the invalid list was overwritten with %q", got)
	}
}

func TestExport_NeedsShell(t *testing.T) {
	e, h := newHost(t)
	installLive(t, e, h, "u.one", true)
	h.shellUp = false
	_, err := e.Export(false, false)
	if err == nil || !strings.Contains(err.Error(), "shell") {
		t.Fatalf("err = %v, want an error about the shell", err)
	}
	if _, statErr := os.Stat(e.ListPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("list was written (stat err %v)", statErr)
	}
}

func TestExport_DryRunWritesNothing(t *testing.T) {
	e, h := newHost(t)
	installLive(t, e, h, "u.one", true)
	res, err := e.Export(false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || len(res.List.Plugins) != 1 {
		t.Errorf("result = %+v, want changed with one plugin", res)
	}
	if _, statErr := os.Stat(e.ListPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("a dry run wrote the list (stat err %v)", statErr)
	}
}
