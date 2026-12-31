package omarchyplugins

import (
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
)

// writeList writes the repo's plugin list for e.
func writeList(t *testing.T, e *Engine, plugins ...Plugin) {
	t.Helper()
	data, err := List{Version: listVersion, Plugins: plugins}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(e.ListPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.ListPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func onlyItem(t *testing.T, r Report) Item {
	t.Helper()
	if len(r.Items) != 1 {
		t.Fatalf("want 1 item, got %+v", r.Items)
	}
	return r.Items[0]
}

func TestStatus_States(t *testing.T) {
	const id = "a.widget"
	tests := []struct {
		name  string
		want  State
		setup func(t *testing.T, e *Engine, url string, c []string) (pin string)
	}{
		{"ok", StateOK, func(t *testing.T, e *Engine, url string, c []string) string {
			install(t, e, id, url, c[1])
			return c[1]
		}},
		{"missing", StateMissing, func(_ *testing.T, _ *Engine, _ string, c []string) string {
			return c[1]
		}},
		{"behind", StateBehind, func(t *testing.T, e *Engine, url string, c []string) string {
			install(t, e, id, url, c[0])
			return c[2]
		}},
		{"ahead", StateAhead, func(t *testing.T, e *Engine, url string, c []string) string {
			install(t, e, id, url, c[2])
			return c[0]
		}},
		{"diverged", StateDiverged, func(t *testing.T, e *Engine, url string, c []string) string {
			install(t, e, id, url, c[0])
			dir := filepath.Join(e.PluginsDir, id)
			if err := os.WriteFile(filepath.Join(dir, "local.txt"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitIn(t, dir, "add", "local.txt")
			gitIn(t, dir, "commit", "-q", "-m", "local")
			return c[2]
		}},
		{"differs", StateDiffers, func(t *testing.T, e *Engine, url string, c []string) string {
			install(t, e, id, url, c[2])
			return addCommit(t, url, id, 4) // pushed upstream after the clone
		}},
		{"modified tracked file", StateModified, func(t *testing.T, e *Engine, url string, c []string) string {
			install(t, e, id, url, c[1])
			if err := os.WriteFile(filepath.Join(e.PluginsDir, id, "manifest.json"), []byte("{}"), 0o644); err != nil {
				t.Fatal(err)
			}
			return c[1]
		}},
		{"modified untracked file", StateModified, func(t *testing.T, e *Engine, url string, c []string) string {
			install(t, e, id, url, c[1])
			if err := os.WriteFile(filepath.Join(e.PluginsDir, id, "scratch.txt"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			return c[1]
		}},
		{"wrong-url", StateWrongURL, func(t *testing.T, e *Engine, url string, c []string) string {
			install(t, e, id, url, c[1])
			gitIn(t, filepath.Join(e.PluginsDir, id), "remote", "set-url", "origin", url+"-fork")
			return c[1]
		}},
		{"not-git plain folder", StateNotGit, func(t *testing.T, e *Engine, _ string, c []string) string {
			if err := os.MkdirAll(filepath.Join(e.PluginsDir, id), 0o755); err != nil {
				t.Fatal(err)
			}
			return c[1]
		}},
		{"not-git symlink to a checkout", StateNotGit, func(t *testing.T, e *Engine, url string, c []string) string {
			install(t, e, "real", url, c[1])
			if err := os.Symlink(filepath.Join(e.PluginsDir, "real"), filepath.Join(e.PluginsDir, id)); err != nil {
				t.Fatal(err)
			}
			return c[1]
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, h := newHost(t)
			h.live[id] = livePlugin{ID: id}
			url, commits := upstream(t, id)
			pin := tc.setup(t, e, url, commits)
			writeList(t, e, Plugin{ID: id, URL: url, Commit: pin})

			r, err := e.Status()
			if err != nil {
				t.Fatal(err)
			}
			it := onlyItem(t, r)
			if it.State != tc.want {
				t.Fatalf("state = %q, want %q", it.State, tc.want)
			}
			if wantDrift := tc.want != StateOK; it.Drifted() != wantDrift {
				t.Errorf("Drifted() = %v, want %v", it.Drifted(), wantDrift)
			}
			switch tc.want {
			case StateMissing, StateNotGit:
				if it.Head != "" {
					t.Errorf("head = %q, want empty", it.Head)
				}
			default:
				if want := gitIn(t, filepath.Join(e.PluginsDir, id), "rev-parse", "HEAD"); it.Head != want {
					t.Errorf("head = %q, want %q", it.Head, want)
				}
			}
		})
	}
}

func TestStatus_URLSuffixMatches(t *testing.T) {
	const id = "a.widget"
	for _, tc := range []struct{ name, origin, listed string }{
		{"origin has .git", "+.git", ""},
		{"list has .git", "", "+.git"},
		{"origin has a trailing slash", "+/", ""},
		{"both differ in suffix", "+.git/", "+/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := newHost(t)
			url, commits := upstream(t, id)
			install(t, e, id, url, commits[1])
			suffix := func(s string) string { return url + strings.TrimPrefix(s, "+") }
			if tc.origin != "" {
				gitIn(t, filepath.Join(e.PluginsDir, id), "remote", "set-url", "origin", suffix(tc.origin))
			}
			listed := url
			if tc.listed != "" {
				listed = suffix(tc.listed)
			}
			writeList(t, e, Plugin{ID: id, URL: listed, Commit: commits[1]})

			r, err := e.Status()
			if err != nil {
				t.Fatal(err)
			}
			if got := onlyItem(t, r).State; got != StateOK {
				t.Fatalf("state = %q, want ok", got)
			}
		})
	}
}

func TestStatus_InsteadOfKeepsConfiguredURL(t *testing.T) {
	const id, listed = "a.widget", "https://git.example.test/a/widget.git"
	e, _ := newHost(t)
	url, commits := upstream(t, id)
	// `remote get-url` would report url here; the configured URL is what the list records.
	if out, err := osexec.Command("git", "config", "--global", "url."+url+".insteadOf", listed).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	install(t, e, id, listed, commits[1])
	writeList(t, e, Plugin{ID: id, URL: listed, Commit: commits[1]})

	r, err := e.Status()
	if err != nil {
		t.Fatal(err)
	}
	if got := onlyItem(t, r).State; got != StateOK {
		t.Fatalf("state = %q, want ok", got)
	}
}

func TestStatus_Enabled(t *testing.T) {
	const id = "a.widget"
	setup := func(t *testing.T) (*Engine, *hostRunner) {
		e, h := newHost(t)
		url, commits := upstream(t, id)
		install(t, e, id, url, commits[1])
		writeList(t, e, Plugin{ID: id, URL: url, Commit: commits[1], Enabled: true})
		return e, h
	}

	t.Run("listed enabled but off in the shell", func(t *testing.T) {
		e, h := setup(t)
		h.live[id] = livePlugin{ID: id, Enabled: false}
		r, err := e.Status()
		if err != nil {
			t.Fatal(err)
		}
		it := onlyItem(t, r)
		if !r.ShellRunning || it.Enabled == nil || *it.Enabled {
			t.Fatalf("running=%v enabled=%v, want running and off", r.ShellRunning, it.Enabled)
		}
		if it.State != StateOK || !it.Drifted() {
			t.Errorf("state=%q drifted=%v, want ok and drifted", it.State, it.Drifted())
		}
	})
	t.Run("listed enabled and on", func(t *testing.T) {
		e, h := setup(t)
		h.live[id] = livePlugin{ID: id, Enabled: true}
		r, err := e.Status()
		if err != nil {
			t.Fatal(err)
		}
		it := onlyItem(t, r)
		if it.Enabled == nil || !*it.Enabled || it.Drifted() {
			t.Errorf("enabled=%v drifted=%v, want on and not drifted", it.Enabled, it.Drifted())
		}
	})
	t.Run("shell not running", func(t *testing.T) {
		e, h := setup(t)
		h.shellUp = false
		r, err := e.Status()
		if err != nil {
			t.Fatal(err)
		}
		it := onlyItem(t, r)
		if r.ShellRunning || it.Enabled != nil || it.Drifted() {
			t.Errorf("running=%v enabled=%v drifted=%v, want unknown and not drifted", r.ShellRunning, it.Enabled, it.Drifted())
		}
	})
	t.Run("shell does not know the plugin", func(t *testing.T) {
		e, _ := setup(t)
		r, err := e.Status()
		if err != nil {
			t.Fatal(err)
		}
		it := onlyItem(t, r)
		if !r.ShellRunning || it.Enabled != nil || it.Drifted() {
			t.Errorf("running=%v enabled=%v drifted=%v, want unknown and not drifted", r.ShellRunning, it.Enabled, it.Drifted())
		}
	})
}

func TestStatus_Unlisted(t *testing.T) {
	e, _ := newHost(t)
	url, commits := upstream(t, "a.widget")
	for _, id := range []string{"a.widget", "z.extra", "b.extra", ".hidden", "omarchy.cloned"} {
		install(t, e, id, url, commits[1])
	}
	if err := os.Symlink(filepath.Join(e.PluginsDir, ".hidden"), filepath.Join(e.PluginsDir, "c.link")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(e.PluginsDir, "d.plain"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.PluginsDir, "e.file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeList(t, e, Plugin{ID: "a.widget", URL: url, Commit: commits[1]})

	r, err := e.Status()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"b.extra", "z.extra"}; !reflect.DeepEqual(r.Unlisted, want) {
		t.Errorf("unlisted = %v, want %v", r.Unlisted, want)
	}
}

func TestStatus_FreshHost(t *testing.T) {
	e, h := newHost(t)
	h.shellUp = false
	url, commits := upstream(t, "a.widget")
	writeList(t, e,
		Plugin{ID: "a.widget", URL: url, Commit: commits[1], Enabled: true},
		Plugin{ID: "b.widget", URL: url, Commit: commits[0]},
	)
	// no plugins folder, no shell.json
	r, err := e.Status()
	if err != nil {
		t.Fatal(err)
	}
	if !r.Exists || len(r.Items) != 2 || len(r.Unlisted) != 0 {
		t.Fatalf("report = %+v", r)
	}
	for _, it := range r.Items {
		if it.State != StateMissing || it.Enabled != nil {
			t.Errorf("%s: state=%q enabled=%v, want missing and unknown", it.Plugin.ID, it.State, it.Enabled)
		}
	}
}

func TestStatus_NoList(t *testing.T) {
	e, _ := newHost(t)
	url, commits := upstream(t, "a.widget")
	install(t, e, "a.widget", url, commits[1])
	r, err := e.Status()
	if err != nil {
		t.Fatal(err)
	}
	if r.Exists || len(r.Items) != 0 || !reflect.DeepEqual(r.Unlisted, []string{"a.widget"}) {
		t.Fatalf("report = %+v", r)
	}
}

func TestStatus_ListOrder(t *testing.T) {
	e, _ := newHost(t)
	url, commits := upstream(t, "a.widget")
	writeList(t, e,
		Plugin{ID: "z.last", URL: url, Commit: commits[0]},
		Plugin{ID: "a.first", URL: url, Commit: commits[0]},
	)
	r, err := e.Status()
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Items) != 2 || r.Items[0].Plugin.ID != "z.last" || r.Items[1].Plugin.ID != "a.first" {
		t.Fatalf("items = %+v, want list order", r.Items)
	}
}

func TestStatus_BadListIsAnError(t *testing.T) {
	e, _ := newHost(t)
	if err := os.MkdirAll(filepath.Dir(e.ListPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.ListPath, []byte(`{"version": 9}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Status(); err == nil {
		t.Fatal("want an error for an unsupported list")
	}
}

func TestStatus_NeverFetches(t *testing.T) {
	const id = "a.widget"
	e, _ := newHost(t)
	url, commits := upstream(t, id)
	install(t, e, id, url, commits[0])
	writeList(t, e, Plugin{ID: id, URL: url, Commit: commits[0]})
	dir := filepath.Join(e.PluginsDir, id)
	before := gitIn(t, dir, "rev-parse", "refs/remotes/origin/main")
	addCommit(t, url, id, 4)

	if _, err := e.Status(); err != nil {
		t.Fatal(err)
	}
	if after := gitIn(t, dir, "rev-parse", "refs/remotes/origin/main"); after != before {
		t.Errorf("remote-tracking ref moved from %s to %s: status fetched", before, after)
	}
}

func TestLayout_StringAndObjectEntries(t *testing.T) {
	e, _ := newHost(t)
	doc := `{"bar": {"layout": {
		"left": ["a.b", {"id": "c.d", "format": "x"}],
		"tray": [],
		"right": [{"id": "e.f"}, 7, {"noid": true}]
	}}, "other": 1}`
	if err := os.MkdirAll(filepath.Dir(e.ShellJSON), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.ShellJSON, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := e.layout()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"left": {"a.b", "c.d"}, "tray": {}, "right": {"e.f"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("layout = %v, want %v", got, want)
	}
}

func TestLayout_SkipsEmptyIDs(t *testing.T) {
	e, _ := newHost(t)
	doc := `{"bar": {"layout": {"right": [null, "", {"id": ""}, "a.b", {"id": null}, "c.d"]}}}`
	if err := os.MkdirAll(filepath.Dir(e.ShellJSON), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.ShellJSON, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := e.layout()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"right": {"a.b", "c.d"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("layout = %v, want %v", got, want)
	}
}

func TestLayout_MissingAndBroken(t *testing.T) {
	e, _ := newHost(t)
	got, err := e.layout()
	if err != nil || len(got) != 0 {
		t.Fatalf("missing file: layout=%v err=%v, want empty and nil", got, err)
	}
	if err := os.MkdirAll(filepath.Dir(e.ShellJSON), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.ShellJSON, []byte(`{"bar": `), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.layout(); err == nil {
		t.Fatal("want an error for a broken shell.json")
	}
	if err := os.WriteFile(e.ShellJSON, []byte(`{"theme": "x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := e.layout(); err != nil || len(got) != 0 {
		t.Fatalf("no bar: layout=%v err=%v, want empty and nil", got, err)
	}
}

func TestLive(t *testing.T) {
	e, h := newHost(t)
	h.live["a.b"] = livePlugin{ID: "a.b", Kinds: []string{"service", "bar-widget"}, Enabled: true}
	got, ok := e.live()
	if !ok || !reflect.DeepEqual(got, h.live) {
		t.Fatalf("live = %v ok=%v, want %v", got, ok, h.live)
	}
	h.shellUp = false
	if got, ok := e.live(); ok || got != nil {
		t.Fatalf("shell down: live = %v ok=%v, want nil and false", got, ok)
	}
}

func TestGit_Invocation(t *testing.T) {
	f := exectest.NewFake()
	e := New(f, "/repo", "/home/u")
	wantArgs := []string{"-u", "GIT_DIR", "-u", "GIT_WORK_TREE", "-u", "GIT_INDEX_FILE", "-u", "GIT_OBJECT_DIRECTORY", "-u", "GIT_COMMON_DIR", "-u", "GIT_NAMESPACE",
		"GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -oBatchMode=yes", "git", "-C", "/some/dir", "rev-parse", "HEAD"}
	f.AddCommand("env", wantArgs, []byte("abc123\n"), nil)
	out, err := e.g().Run("/some/dir", "rev-parse", "HEAD")
	if err != nil || out != "abc123" {
		t.Fatalf("out=%q err=%v, want trimmed stdout", out, err)
	}

	failArgs := []string{"-u", "GIT_DIR", "-u", "GIT_WORK_TREE", "-u", "GIT_INDEX_FILE", "-u", "GIT_OBJECT_DIRECTORY", "-u", "GIT_COMMON_DIR", "-u", "GIT_NAMESPACE",
		"GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -oBatchMode=yes", "git", "-C", "/some/dir", "fetch"}
	f.AddCommand("env", failArgs, nil, &osexec.ExitError{Stderr: []byte("fatal: could not read\n")})
	_, err = e.g().Run("/some/dir", "fetch")
	var ee *osexec.ExitError
	if err == nil || !strings.Contains(err.Error(), "fatal: could not read") || !errors.As(err, &ee) {
		t.Fatalf("err = %v, want stderr text wrapped around the exit error", err)
	}
}

func TestRemedies(t *testing.T) {
	off := false
	e := &Engine{PluginsDir: "/p"}
	item := func(id string, st State) Item { return Item{Plugin: Plugin{ID: id, Enabled: true}, State: st} }
	disabled := item("off", StateOK)
	disabled.Enabled = &off
	const (
		apply  = "run `dotf omarchy plugins apply`"
		export = "run `dotf omarchy plugins export` to record "
		force  = "run `dotf omarchy plugins apply --force` to reset "
	)
	tests := []struct {
		name string
		rep  Report
		want []string
	}{
		{"no difference", Report{Items: []Item{item("a", StateOK)}}, nil},
		{"missing, behind, differs and off share one remedy",
			Report{Items: []Item{item("a", StateMissing), item("b", StateBehind), item("c", StateDiffers), disabled}}, []string{apply}},
		{"ahead and unlisted share one remedy",
			Report{Items: []Item{item("a", StateAhead)}, Unlisted: []string{"z"}}, []string{export + "a, z (first push any local commits in a: export refuses unpushed ones)"}},
		{"diverged", Report{Items: []Item{item("d", StateDiverged)}}, []string{force + "d to the pin (this drops local commits)"}},
		// --force resets the plugins that are ahead as well.
		{"diverged and ahead", Report{Items: []Item{item("a", StateAhead), item("d", StateDiverged)}},
			[]string{export + "a (first push any local commits in a: export refuses unpushed ones)", force + "d to the pin (this drops local commits, also those of a)"}},
		{"one folder to look at", Report{Items: []Item{item("m", StateModified)}},
			[]string{"check /p/m (modified) yourself, apply will not touch it"}},
		{"everything", Report{Items: []Item{item("w", StateWrongURL), item("n", StateNotGit), item("d", StateDiverged), item("a", StateMissing)}, Unlisted: []string{"z"}},
			[]string{apply, export + "z", force + "d to the pin (this drops local commits)",
				"check /p/w (wrong-url), /p/n (not-git) yourself, apply will not touch them"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := e.Remedies(tc.rep); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

// git runs hooks with GIT_DIR and friends set, and they win over -C.
func TestGit_IgnoresInheritedRepository(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, "a.one")
	install(t, e, "a.one", url, c[2])
	decoy, d := upstream(t, "z.decoy")
	writeList(t, e, Plugin{ID: "a.one", URL: url, Commit: c[0]})

	t.Setenv("GIT_DIR", filepath.Join(decoy, ".git"))
	t.Setenv("GIT_WORK_TREE", decoy)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(decoy, ".git", "index"))
	p, err := e.Plan(true, false)
	if err != nil {
		t.Fatal(err)
	}
	out := e.Apply(p)
	clearGitLocation(t)

	if out[0].Action != ActionReset || out[0].Error != "" {
		t.Errorf("outcome %+v (step %+v)", out[0], p.Steps[0])
	}
	if got := gitIn(t, filepath.Join(e.PluginsDir, "a.one"), "rev-parse", "HEAD"); got != c[0] {
		t.Errorf("plugin HEAD = %s, want the pin", got)
	}
	if got := gitIn(t, decoy, "rev-parse", "HEAD"); got != d[2] {
		t.Errorf("another repository was moved to %s", got)
	}
}

func TestStatus_UntrackedFilesHiddenByConfig(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, "a.one")
	install(t, e, "a.one", url, c[1])
	dir := filepath.Join(e.PluginsDir, "a.one")
	gitIn(t, dir, "config", "status.showUntrackedFiles", "no")
	if err := os.WriteFile(filepath.Join(dir, "scratch"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	writeList(t, e, Plugin{ID: "a.one", URL: url, Commit: c[1]})
	r, err := e.Status()
	if err != nil {
		t.Fatal(err)
	}
	if it := onlyItem(t, r); it.State != StateModified {
		t.Errorf("state = %s, want modified", it.State)
	}
}
