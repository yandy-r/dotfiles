package omarchyplugins

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func mustPlan(t *testing.T, e *Engine, force, dryRun bool) Plan {
	t.Helper()
	p, err := e.Plan(force, dryRun)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// planAndApply runs both halves and checks there is one outcome per plugin, in
// list order.
func planAndApply(t *testing.T, e *Engine, force bool) []Outcome {
	t.Helper()
	p := mustPlan(t, e, force, false)
	out := e.Apply(p)
	if len(out) != len(p.Steps) {
		t.Fatalf("got %d outcomes for %d steps: %+v", len(out), len(p.Steps), out)
	}
	for i, o := range out {
		if o.ID != p.Steps[i].Plugin.ID {
			t.Errorf("outcome %d is for %s, want %s", i, o.ID, p.Steps[i].Plugin.ID)
		}
	}
	return out
}

func applyOne(t *testing.T, e *Engine, force bool) Outcome {
	t.Helper()
	out := planAndApply(t, e, force)
	if len(out) != 1 {
		t.Fatalf("want 1 outcome, got %+v", out)
	}
	return out[0]
}

func wantClean(t *testing.T, o Outcome) {
	t.Helper()
	if o.Error != "" || o.Warning != "" {
		t.Errorf("%s: unexpected error %q, warning %q", o.ID, o.Error, o.Warning)
	}
}

func pluginDir(e *Engine, id string) string { return filepath.Join(e.PluginsDir, id) }

func headOf(t *testing.T, e *Engine, id string) string {
	t.Helper()
	return gitIn(t, pluginDir(e, id), "rev-parse", "HEAD")
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

func stagingLeft(t *testing.T, e *Engine) []string {
	t.Helper()
	entries, err := os.ReadDir(e.PluginsDir)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".") {
			left = append(left, ent.Name())
		}
	}
	return left
}

// changing returns the recorded Omarchy calls without the read-only listing.
func (h *hostRunner) changing() []string {
	var out []string
	for _, c := range h.calls {
		if c != "omarchy plugin list --json" {
			out = append(out, c)
		}
	}
	return out
}

func count(calls []string, want string) int {
	n := 0
	for _, c := range calls {
		if c == want {
			n++
		}
	}
	return n
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// localCommit commits a file in the installed checkout of id.
func localCommit(t *testing.T, e *Engine, id string) string {
	t.Helper()
	dir := pluginDir(e, id)
	writeFile(t, filepath.Join(dir, "local.txt"), "x")
	gitIn(t, dir, "add", "local.txt")
	gitIn(t, dir, "commit", "-q", "-m", "local")
	return gitIn(t, dir, "rev-parse", "HEAD")
}

const widget = "a.one"

func TestPlan_Actions(t *testing.T) {
	tests := []struct {
		state       State
		want, force Action
		detail      string
		setup       func(t *testing.T, e *Engine, url string, c []string)
	}{
		{StateMissing, ActionInstall, ActionInstall, "", func(*testing.T, *Engine, string, []string) {}},
		{StateOK, ActionNone, ActionNone, "", func(t *testing.T, e *Engine, url string, c []string) {
			install(t, e, widget, url, c[1])
		}},
		{StateBehind, ActionUpdate, ActionUpdate, "", func(t *testing.T, e *Engine, url string, c []string) {
			install(t, e, widget, url, c[0])
		}},
		{StateAhead, ActionKeep, ActionReset, "export", func(t *testing.T, e *Engine, url string, c []string) {
			install(t, e, widget, url, c[2])
		}},
		{StateDiverged, ActionRefuse, ActionReset, "--force", func(t *testing.T, e *Engine, url string, c []string) {
			install(t, e, widget, url, c[0])
			localCommit(t, e, widget)
		}},
		{StateModified, ActionRefuse, ActionRefuse, "local changes", func(t *testing.T, e *Engine, url string, c []string) {
			install(t, e, widget, url, c[0])
			writeFile(t, filepath.Join(pluginDir(e, widget), "scratch"), "x")
		}},
		{StateWrongURL, ActionRefuse, ActionRefuse, "origin", func(t *testing.T, e *Engine, url string, c []string) {
			install(t, e, widget, url, c[0])
			gitIn(t, pluginDir(e, widget), "remote", "set-url", "origin", url+"-fork")
		}},
		{StateNotGit, ActionRefuse, ActionRefuse, "not a git checkout", func(t *testing.T, e *Engine, _ string, _ []string) {
			if err := os.MkdirAll(pluginDir(e, widget), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range tests {
		t.Run(string(tc.state), func(t *testing.T) {
			e, _ := newHost(t)
			url, c := upstream(t, widget)
			tc.setup(t, e, url, c)
			writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1]})
			for _, force := range []bool{false, true} {
				want := tc.want
				if force {
					want = tc.force
				}
				p := mustPlan(t, e, force, false)
				if len(p.Steps) != 1 {
					t.Fatalf("want 1 step, got %+v", p.Steps)
				}
				s := p.Steps[0]
				if s.State != tc.state || s.Action != want {
					t.Errorf("force=%v: got %s/%s, want %s/%s", force, s.State, s.Action, tc.state, want)
				}
				if want == ActionKeep || want == ActionRefuse {
					if !strings.Contains(s.Detail, tc.detail) {
						t.Errorf("force=%v: detail %q lacks %q", force, s.Detail, tc.detail)
					}
				}
				changes := want == ActionInstall || want == ActionUpdate || want == ActionReset
				if p.NeedsConfirm() != changes {
					t.Errorf("force=%v: NeedsConfirm = %v for %s", force, p.NeedsConfirm(), want)
				}
			}
		})
	}
}

func TestPlan_ListErrors(t *testing.T) {
	e, _ := newHost(t)
	if _, err := e.Plan(false, false); err == nil || !strings.Contains(err.Error(), "export") {
		t.Errorf("missing list: error %v should point at export", err)
	}
	writeList(t, e)
	writeFile(t, e.ListPath, `{"version": 9}`)
	if _, err := e.Plan(false, false); err == nil {
		t.Error("an invalid list must be an error")
	}
}

func TestPlan_FetchesUnknownPin(t *testing.T) {
	setup := func(t *testing.T) *Engine {
		e, _ := newHost(t)
		url, c := upstream(t, widget)
		install(t, e, widget, url, c[2])
		writeList(t, e, Plugin{ID: widget, URL: url, Commit: addCommit(t, url, widget, 4)})
		return e
	}
	t.Run("fetched", func(t *testing.T) {
		p := mustPlan(t, setup(t), false, false)
		if s := p.Steps[0]; s.Action != ActionUpdate || s.State != StateBehind {
			t.Errorf("got %s/%s", s.State, s.Action)
		}
	})
	t.Run("dry run", func(t *testing.T) {
		e := setup(t)
		dir := pluginDir(e, widget)
		before := gitIn(t, dir, "for-each-ref")
		p := mustPlan(t, e, false, true)
		if s := p.Steps[0]; s.Action != ActionFetch || s.State != StateDiffers {
			t.Errorf("got %s/%s", s.State, s.Action)
		}
		if after := gitIn(t, dir, "for-each-ref"); after != before {
			t.Errorf("refs changed:\n%s\n%s", before, after)
		}
		if exists(t, filepath.Join(dir, ".git", "FETCH_HEAD")) {
			t.Error("a dry run fetched")
		}
		// A plan that was never resolved must not change anything.
		if o := e.Apply(p)[0]; o.Error == "" {
			t.Errorf("applying a dry-run plan: %+v", o)
		}
	})
	t.Run("server refuses hashes", func(t *testing.T) {
		e := setup(t)
		e.R.(*hostRunner).hook = func(cmd string) error {
			if strings.Contains(cmd, " fetch ") && !strings.HasSuffix(cmd, " origin") {
				return errors.New("server does not allow request for unadvertised object")
			}
			return nil
		}
		if s := mustPlan(t, e, false, false).Steps[0]; s.Action != ActionUpdate {
			t.Errorf("got %+v", s)
		}
	})
}

// One plugin that cannot be read or fetched must not hide the others.
func TestPlan_RefusesWhatItCannotInspect(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, widget)
	install(t, e, widget, url, c[0])
	url2, c2 := upstream(t, "b.two")
	install(t, e, "b.two", url2, c2[0])
	url3, c3 := upstream(t, "c.three")
	h.hook = func(cmd string) error {
		if strings.Contains(cmd, "status") && strings.Contains(cmd, pluginDir(e, widget)+" ") {
			return errors.New("index file corrupt")
		}
		return nil
	}
	writeList(t, e,
		Plugin{ID: widget, URL: url, Commit: c[1]},
		Plugin{ID: "b.two", URL: url2, Commit: strings.Repeat("d", 40)},
		Plugin{ID: "c.three", URL: url3, Commit: c3[1]})

	p := mustPlan(t, e, true, false)
	if s := p.Steps[0]; s.Action != ActionRefuse || !strings.Contains(s.Detail, "index file corrupt") {
		t.Errorf("unreadable checkout: %+v", s)
	}
	if s := p.Steps[1]; s.Action != ActionRefuse || s.State != StateDiffers || s.Detail == "" {
		t.Errorf("pin that is not upstream: %+v", s)
	}
	if s := p.Steps[2]; s.Action != ActionInstall {
		t.Errorf("healthy plugin: %+v", s)
	}
	if o := e.Apply(p); o[0].Error != p.Steps[0].Detail || o[1].Error != p.Steps[1].Detail || o[2].Error != "" {
		t.Errorf("outcomes: %+v", o)
	}
}

func TestPlan_EnableOnlyAtPin(t *testing.T) {
	tests := []struct {
		name  string
		want  bool
		setup func(t *testing.T, e *Engine, h *hostRunner, url string, c []string, p *Plugin)
	}{
		{"missing", true, func(*testing.T, *Engine, *hostRunner, string, []string, *Plugin) {}},
		{"at the pin but off", true, func(t *testing.T, e *Engine, h *hostRunner, url string, c []string, _ *Plugin) {
			install(t, e, widget, url, c[1])
			h.scan()
		}},
		{"behind and off", true, func(t *testing.T, e *Engine, h *hostRunner, url string, c []string, _ *Plugin) {
			install(t, e, widget, url, c[0])
			h.scan()
		}},
		{"keep", false, func(t *testing.T, e *Engine, h *hostRunner, url string, c []string, _ *Plugin) {
			install(t, e, widget, url, c[2])
			h.scan()
		}},
		{"refuse", false, func(t *testing.T, e *Engine, h *hostRunner, url string, c []string, _ *Plugin) {
			install(t, e, widget, url, c[1])
			writeFile(t, filepath.Join(pluginDir(e, widget), "scratch"), "x")
			h.scan()
		}},
		{"already enabled", false, func(t *testing.T, e *Engine, h *hostRunner, url string, c []string, _ *Plugin) {
			install(t, e, widget, url, c[1])
			h.live[widget] = livePlugin{ID: widget, Enabled: true}
		}},
		{"listed disabled", false, func(_ *testing.T, _ *Engine, _ *hostRunner, _ string, _ []string, p *Plugin) {
			p.Enabled = false
		}},
		{"no shell", false, func(_ *testing.T, _ *Engine, h *hostRunner, _ string, _ []string, _ *Plugin) {
			h.shellUp = false
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, h := newHost(t)
			url, c := upstream(t, widget)
			pl := Plugin{ID: widget, URL: url, Commit: c[1], Enabled: true}
			tc.setup(t, e, h, url, c, &pl)
			writeList(t, e, pl)
			p := mustPlan(t, e, false, false)
			if p.Steps[0].Enable != tc.want {
				t.Errorf("Enable = %v, want %v (%+v)", p.Steps[0].Enable, tc.want, p.Steps[0])
			}
			if p.ShellRunning != h.shellUp {
				t.Errorf("ShellRunning = %v", p.ShellRunning)
			}
		})
	}
}

func TestPlan_NeedsConfirmToEnable(t *testing.T) {
	if !(Plan{Steps: []Step{{Action: ActionNone, Enable: true}}}).NeedsConfirm() {
		t.Error("enabling third-party code needs confirmation")
	}
	if (Plan{Steps: []Step{{Action: ActionNone}, {Action: ActionKeep}, {Action: ActionRefuse}}}).NeedsConfirm() {
		t.Error("nothing would change")
	}
}

func TestApply_InstallsAtPin(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, widget)
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1]})
	var validated []string
	h.hook = func(cmd string) error {
		if dir, ok := strings.CutPrefix(cmd, "omarchy plugin validate "); ok {
			validated = append(validated, dir)
			if exists(t, pluginDir(e, widget)) {
				t.Error("the plugin was in place before it was validated")
			}
			if got := gitIn(t, dir, "rev-parse", "HEAD"); got != c[1] {
				t.Errorf("validated commit %s, want the pin", got)
			}
		}
		return nil
	}
	o := applyOne(t, e, false)
	wantClean(t, o)
	if o.Action != ActionInstall || o.Enabled {
		t.Errorf("outcome %+v", o)
	}
	if got := headOf(t, e, widget); got != c[1] {
		t.Errorf("HEAD = %s, want %s", got, c[1])
	}
	if b := gitIn(t, pluginDir(e, widget), "symbolic-ref", "--short", "HEAD"); b != "main" {
		t.Errorf("on branch %q, want main", b)
	}
	if want := []string{filepath.Join(e.PluginsDir, ".dotf-stage-"+widget)}; !reflect.DeepEqual(validated, want) {
		t.Errorf("validated %v, want %v", validated, want)
	}
	if left := stagingLeft(t, e); left != nil {
		t.Errorf("staging left behind: %v", left)
	}
	// The steps `omarchy plugin update` runs must still work.
	gitIn(t, pluginDir(e, widget), "fetch", "-q", "origin", "HEAD")
	gitIn(t, pluginDir(e, widget), "merge", "-q", "--ff-only", "FETCH_HEAD")
	if got := headOf(t, e, widget); got != c[2] {
		t.Errorf("after an update HEAD = %s, want %s", got, c[2])
	}
}

// A pin that was on a branch when exported can be off every branch later.
func TestApply_InstallsPinOffBranches(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, widget)
	gitIn(t, url, "reset", "-q", "--hard", c[0])
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[2]})
	wantClean(t, applyOne(t, e, false))
	if got := headOf(t, e, widget); got != c[2] {
		t.Errorf("HEAD = %s, want %s", got, c[2])
	}
}

func TestApply_CreatesPluginsDir(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, widget)
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1]})
	if exists(t, e.PluginsDir) {
		t.Fatal("the test needs a host without a plugins folder")
	}
	wantClean(t, applyOne(t, e, false))
	if !exists(t, filepath.Join(pluginDir(e, widget), "manifest.json")) {
		t.Error("not installed")
	}
}

func TestApply_InstallFailures(t *testing.T) {
	tests := []struct {
		name, errText string
		setup         func(t *testing.T, h *hostRunner, url string, p *Plugin)
	}{
		{"manifest id differs", "other.id", func(t *testing.T, _ *hostRunner, url string, p *Plugin) {
			writeFile(t, filepath.Join(url, "manifest.json"), `{"id": "other.id", "kinds": ["bar-widget"]}`)
			gitIn(t, url, "commit", "-q", "-a", "-m", "renamed")
			p.Commit = gitIn(t, url, "rev-parse", "HEAD")
		}},
		{"validation rejected", "is invalid", func(_ *testing.T, h *hostRunner, _ string, _ *Plugin) {
			h.invalid[widget] = true
		}},
		{"unreachable url", "git clone", func(_ *testing.T, _ *hostRunner, url string, p *Plugin) {
			p.URL = url + "-gone"
		}},
		{"pin names a tag object", "instead of the pin", func(t *testing.T, _ *hostRunner, url string, p *Plugin) {
			gitIn(t, url, "tag", "-a", "-m", "v1", "v1", p.Commit)
			p.Commit = gitIn(t, url, "rev-parse", "refs/tags/v1")
		}},
		{"pin not upstream", "dddddd", func(_ *testing.T, _ *hostRunner, _ string, p *Plugin) {
			p.Commit = strings.Repeat("d", 40)
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, h := newHost(t)
			url, c := upstream(t, widget)
			bad := Plugin{ID: widget, URL: url, Commit: c[1], Enabled: true}
			tc.setup(t, h, url, &bad)
			url2, c2 := upstream(t, "b.two")
			writeList(t, e, bad, Plugin{ID: "b.two", URL: url2, Commit: c2[1]})

			out := planAndApply(t, e, false)
			if !strings.Contains(out[0].Error, tc.errText) || out[0].Enabled || out[0].Action != ActionNone {
				t.Errorf("outcome %+v should fail with %q", out[0], tc.errText)
			}
			if exists(t, pluginDir(e, widget)) {
				t.Error("a failed install left the plugin in place")
			}
			if left := stagingLeft(t, e); left != nil {
				t.Errorf("staging left behind: %v", left)
			}
			wantClean(t, out[1])
			if got := headOf(t, e, "b.two"); got != c2[1] {
				t.Errorf("the next plugin is at %s", got)
			}
			if slices.ContainsFunc(h.calls, func(c string) bool { return strings.HasPrefix(c, "omarchy bar put") }) {
				t.Errorf("enabled something: %v", h.calls)
			}
		})
	}
}

func TestApply_ClearsStaleStaging(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, widget)
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1]})
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "keep"), "x")
	for _, name := range []string{".dotf-stage-x", ".dotf-stage-" + widget, ".someone-else"} {
		if err := os.MkdirAll(filepath.Join(e.PluginsDir, name, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(e.PluginsDir, ".dotf-stage-link")); err != nil {
		t.Fatal(err)
	}
	wantClean(t, applyOne(t, e, false))
	if left := stagingLeft(t, e); !reflect.DeepEqual(left, []string{".someone-else"}) {
		t.Errorf("hidden folders left: %v", left)
	}
	if !exists(t, filepath.Join(outside, "keep")) {
		t.Error("followed a symlink out of the plugins folder")
	}
}

func TestApply_Updates(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, widget)
	install(t, e, widget, url, c[0])
	h.scan()
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1], Enabled: true})
	o := applyOne(t, e, false)
	wantClean(t, o)
	if o.Action != ActionUpdate || !o.Enabled {
		t.Errorf("outcome %+v", o)
	}
	if got := headOf(t, e, widget); got != c[1] {
		t.Errorf("HEAD = %s, want %s", got, c[1])
	}
	if b := gitIn(t, pluginDir(e, widget), "symbolic-ref", "--short", "HEAD"); b != "main" {
		t.Errorf("on branch %q, want main", b)
	}
}

func TestApply_UpdateRollsBack(t *testing.T) {
	for _, force := range []bool{false, true} { // fast-forward, then reset
		e, h := newHost(t)
		url, c := upstream(t, widget)
		from, pin := c[0], c[1]
		if force {
			from = c[2]
		}
		install(t, e, widget, url, from)
		h.scan()
		h.invalid[widget] = true
		writeList(t, e, Plugin{ID: widget, URL: url, Commit: pin, Enabled: true})

		o := applyOne(t, e, force)
		if !strings.Contains(o.Error, "is invalid") || o.Enabled || o.Action != ActionNone {
			t.Errorf("force=%v: outcome %+v", force, o)
		}
		if got := headOf(t, e, widget); got != from {
			t.Errorf("force=%v: HEAD = %s, want the old commit %s", force, got, from)
		}
		if h.live[widget].Enabled {
			t.Errorf("force=%v: enabled", force)
		}
		if n := count(h.calls, "omarchy-shell shell reloadPlugins"); n != 0 {
			t.Errorf("force=%v: reloaded although nothing changed", force)
		}
	}
}

func TestApply_RollbackFailureIsReported(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, widget)
	install(t, e, widget, url, c[0])
	h.scan()
	h.invalid[widget] = true
	h.hook = func(cmd string) error {
		if strings.Contains(cmd, " reset ") {
			return errors.New("disk full")
		}
		return nil
	}
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1], Enabled: true})
	o := applyOne(t, e, false)
	for _, want := range []string{"is invalid", "disk full", "unvalidated", pluginDir(e, widget)} {
		if !strings.Contains(o.Error, want) {
			t.Errorf("error %q lacks %q", o.Error, want)
		}
	}
	if o.Enabled || h.live[widget].Enabled {
		t.Error("enabled unvalidated code")
	}
	if o.Action != ActionUpdate { // the code did change
		t.Errorf("action %s", o.Action)
	}
	if count(h.calls, "omarchy-shell shell reloadPlugins") != 0 {
		t.Error("told the shell to load unvalidated code")
	}
}

func TestApply_ForceResetsAhead(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, widget)
	install(t, e, widget, url, c[2])
	h.scan()
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1], Enabled: true})

	o := applyOne(t, e, false)
	if o.Action != ActionKeep || o.Error != "" || !strings.Contains(o.Warning, "dotf omarchy plugins export") {
		t.Errorf("without force: %+v", o)
	}
	if !strings.Contains(o.Warning, "not enabled") {
		t.Errorf("warning %q does not say the plugin stays off", o.Warning)
	}
	if got := headOf(t, e, widget); got != c[2] || h.live[widget].Enabled {
		t.Errorf("without force: HEAD %s, enabled %v", got, h.live[widget].Enabled)
	}

	o = applyOne(t, e, true)
	wantClean(t, o)
	if o.Action != ActionReset || !o.Enabled {
		t.Errorf("with force: %+v", o)
	}
	if got := headOf(t, e, widget); got != c[1] {
		t.Errorf("HEAD = %s, want the pin", got)
	}
}

func TestApply_ForceResetsDiverged(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, widget)
	install(t, e, widget, url, c[0])
	local := localCommit(t, e, widget)
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1]})
	if o := applyOne(t, e, false); o.Error == "" || headOf(t, e, widget) != local {
		t.Errorf("without force: %+v", o)
	}
	wantClean(t, applyOne(t, e, true))
	if got := headOf(t, e, widget); got != c[1] {
		t.Errorf("HEAD = %s, want the pin", got)
	}
}

// A reset drops commits, so its step says which HEAD to go back to.
func TestPlan_ResetShowsHead(t *testing.T) {
	for _, diverged := range []bool{false, true} {
		e, h := newHost(t)
		e.PluginsDir = filepath.Join(t.TempDir(), "my plugins")
		h.pluginsDir = e.PluginsDir
		url, c := upstream(t, widget)
		install(t, e, widget, url, c[0])
		pin := c[0]
		if diverged {
			pin = c[1]
		}
		head := localCommit(t, e, widget)
		writeList(t, e, Plugin{ID: widget, URL: url, Commit: pin})
		for _, dryRun := range []bool{true, false} {
			s := mustPlan(t, e, true, dryRun).Steps[0]
			if s.Action != ActionReset || s.Head != head {
				t.Errorf("diverged=%v: step %+v, want a reset from %s", diverged, s, head)
			}
			for _, want := range []string{"drops", "save any edits", "git -C '" + pluginDir(e, widget) + "' reset --hard " + head} {
				if !strings.Contains(s.Detail, want) {
					t.Errorf("diverged=%v: detail %q lacks %q", diverged, s.Detail, want)
				}
			}
		}

		// The advice works.
		wantClean(t, applyOne(t, e, true))
		gitIn(t, pluginDir(e, widget), "reset", "-q", "--hard", head)
		if !exists(t, filepath.Join(pluginDir(e, widget), "local.txt")) {
			t.Errorf("diverged=%v: the dropped commit did not come back", diverged)
		}
	}
}

func TestApply_ForceNeverTouchesLocalWork(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, widget)
	install(t, e, widget, url, c[2])
	scratch := filepath.Join(pluginDir(e, widget), "manifest.json")
	writeFile(t, scratch, "mine")
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[0]})
	if o := applyOne(t, e, true); o.Error == "" || o.Action != ActionRefuse {
		t.Errorf("outcome %+v", o)
	}
	if readFile(t, scratch) != "mine" || headOf(t, e, widget) != c[2] {
		t.Error("local work was changed")
	}
}

// Work saved between the plan and the confirmation is still the user's.
func TestApply_RefusesWhenStateMoved(t *testing.T) {
	const id = widget
	tests := []struct {
		name string
		at   func(c []string) string // "" means missing
		move func(t *testing.T, e *Engine, url string, c []string)
	}{
		{"edited before an update", func(c []string) string { return c[0] }, func(t *testing.T, e *Engine, _ string, _ []string) {
			writeFile(t, filepath.Join(pluginDir(e, id), "manifest.json"), "mine")
		}},
		// merge refuses this by itself; reset --hard would destroy the edit.
		{"edited before a reset", func(c []string) string { return c[2] }, func(t *testing.T, e *Engine, _ string, _ []string) {
			writeFile(t, filepath.Join(pluginDir(e, id), "manifest.json"), "mine")
		}},
		{"appeared before an install", func([]string) string { return "" }, func(t *testing.T, e *Engine, url string, c []string) {
			install(t, e, id, url, c[2])
		}},
		// Still ahead of the pin, but with a commit the user was not told about.
		{"committed before a reset", func(c []string) string { return c[2] }, func(t *testing.T, e *Engine, _ string, _ []string) {
			localCommit(t, e, id)
		}},
		{"edited before enabling", func(c []string) string { return c[1] }, func(t *testing.T, e *Engine, _ string, _ []string) {
			writeFile(t, filepath.Join(pluginDir(e, id), "manifest.json"), "mine")
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, h := newHost(t)
			url, c := upstream(t, id)
			if at := tc.at(c); at != "" {
				install(t, e, id, url, at)
				h.scan()
			}
			writeList(t, e, Plugin{ID: id, URL: url, Commit: c[1], Enabled: true})
			p := mustPlan(t, e, true, false)
			tc.move(t, e, url, c)
			head, manifest := headOf(t, e, id), readFile(t, filepath.Join(pluginDir(e, id), "manifest.json"))

			o := e.Apply(p)[0]
			if o.Error == "" || o.Enabled || h.live[id].Enabled {
				t.Errorf("outcome %+v", o)
			}
			if headOf(t, e, id) != head || readFile(t, filepath.Join(pluginDir(e, id), "manifest.json")) != manifest {
				t.Error("the checkout was changed")
			}
		})
	}
}

// Something that turns up while the clone runs must survive the rename.
func TestApply_InstallNeverReplacesAFolder(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, widget)
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1]})
	h.hook = func(cmd string) error {
		if strings.HasPrefix(cmd, "omarchy plugin validate ") {
			return os.Mkdir(pluginDir(e, widget), 0o700)
		}
		return nil
	}
	if o := applyOne(t, e, false); o.Error == "" {
		t.Errorf("outcome %+v", o)
	}
	entries, err := os.ReadDir(pluginDir(e, widget))
	if err != nil || len(entries) != 0 {
		t.Errorf("folder replaced: %v %v", entries, err)
	}
}

// git treats ignored files as expendable: both merge and reset overwrite one
// silently when the new commit tracks that path, and status never shows it.
func TestApply_KeepsIgnoredFiles(t *testing.T) {
	tests := []struct{ name, local, upstream string }{
		{"same path", "cfg", "cfg"},
		{"local file where upstream has a folder", "cfg", "cfg/new.txt"},
		{"local folder where upstream has a file", "cfg/mine.txt", "cfg"},
	}
	for _, tc := range tests {
		for _, force := range []bool{false, true} {
			t.Run(tc.name, func(t *testing.T) {
				e, _ := newHost(t)
				url, _ := upstream(t, widget)
				writeFile(t, filepath.Join(url, ".gitignore"), "cfg\n")
				gitIn(t, url, "add", ".gitignore")
				gitIn(t, url, "commit", "-q", "-m", "ignore")
				old := gitIn(t, url, "rev-parse", "HEAD")
				up := filepath.Join(url, tc.upstream)
				if err := os.MkdirAll(filepath.Dir(up), 0o755); err != nil {
					t.Fatal(err)
				}
				writeFile(t, up, "theirs")
				gitIn(t, url, "add", "-f", tc.upstream)
				gitIn(t, url, "commit", "-q", "-m", "track cfg")
				pin := gitIn(t, url, "rev-parse", "HEAD")

				install(t, e, widget, url, old)
				if force {
					old = localCommit(t, e, widget) // diverged, so force resets
				}
				mine := filepath.Join(pluginDir(e, widget), tc.local)
				if err := os.MkdirAll(filepath.Dir(mine), 0o755); err != nil {
					t.Fatal(err)
				}
				writeFile(t, mine, "mine")
				writeList(t, e, Plugin{ID: widget, URL: url, Commit: pin})

				o := applyOne(t, e, force)
				if !strings.Contains(o.Error, "cfg") {
					t.Errorf("outcome %+v should name the file", o)
				}
				if readFile(t, mine) != "mine" || headOf(t, e, widget) != old {
					t.Error("local work was changed")
				}
			})
		}
	}
}

func TestApply_PlacesWidgets(t *testing.T) {
	e, h := newHost(t)
	url1, c1 := upstream(t, "a.one")
	url2, c2 := upstream(t, "b.two")
	url3, c3 := upstream(t, "c.three", "menu")
	url4, c4 := upstream(t, "d.four")
	url5, c5 := upstream(t, "e.five", "bar", "bar-widget")
	url6, c6 := upstream(t, "f.six")
	writeList(t, e,
		Plugin{ID: "a.one", URL: url1, Commit: c1[1], Enabled: true, Section: "right", After: "omarchy.tray"},
		Plugin{ID: "b.two", URL: url2, Commit: c2[1], Enabled: true, Section: "right", After: "a.one"},
		Plugin{ID: "c.three", URL: url3, Commit: c3[1], Enabled: true},
		Plugin{ID: "d.four", URL: url4, Commit: c4[1], Enabled: true},
		Plugin{ID: "e.five", URL: url5, Commit: c5[1], Enabled: true},
		Plugin{ID: "f.six", URL: url6, Commit: c6[1], Enabled: true, Section: "left"})
	for _, o := range planAndApply(t, e, false) {
		wantClean(t, o)
		if !o.Enabled {
			t.Errorf("%s was not enabled", o.ID)
		}
	}
	var got []string
	for _, c := range h.changing() {
		if !strings.HasPrefix(c, "omarchy plugin validate ") {
			got = append(got, c)
		}
	}
	want := []string{
		"omarchy-shell shell rescanPlugins",
		"omarchy bar put a.one --section right --after omarchy.tray",
		"omarchy bar put b.two --section right --after a.one",
		"omarchy plugin enable c.three",
		"omarchy bar put d.four",
		"omarchy plugin enable e.five",
		// First in its section: without an index, Omarchy uses its own spot.
		"omarchy bar put f.six --section left --index 0",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestApply_WaitsForScan(t *testing.T) {
	setup := func(t *testing.T) (*Engine, *hostRunner) {
		e, h := newHost(t)
		url, c := upstream(t, widget)
		writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1], Enabled: true})
		return e, h
	}
	t.Run("slow", func(t *testing.T) {
		e, h := setup(t)
		h.scanDelay = 3
		o := applyOne(t, e, false)
		wantClean(t, o)
		if !o.Enabled {
			t.Errorf("outcome %+v", o)
		}
	})
	t.Run("never", func(t *testing.T) {
		e, h := setup(t)
		h.scanDelay = 1000
		o := applyOne(t, e, false)
		if !strings.Contains(o.Error, "not found by the shell") || o.Enabled || o.Action != ActionInstall {
			t.Errorf("outcome %+v", o)
		}
		if n := count(h.calls, "omarchy plugin list --json"); n > 45 {
			t.Errorf("polled %d times", n)
		}
		for _, c := range h.calls {
			if strings.HasPrefix(c, "omarchy bar put") {
				t.Errorf("enabled a plugin the shell never reported: %s", c)
			}
		}
	})
	t.Run("already on after the scan", func(t *testing.T) {
		// shell.json can name a plugin before it is installed here.
		e, h := setup(t)
		p := mustPlan(t, e, false, false)
		h.live[widget] = livePlugin{ID: widget, Kinds: []string{"bar-widget"}, Enabled: true}
		o := e.Apply(p)[0]
		wantClean(t, o)
		if o.Enabled || count(h.calls, "omarchy bar put "+widget) != 0 {
			t.Errorf("a placed widget was put again: %+v %v", o, h.calls)
		}
	})
}

func TestApply_ReloadCalls(t *testing.T) {
	const rescan, reload = "omarchy-shell shell rescanPlugins", "omarchy-shell shell reloadPlugins"
	tests := []struct {
		name           string
		at             []int // commit index per plugin; -1 is missing
		rescan, reload int
	}{
		{"installs", []int{-1, -1}, 1, 0},
		{"updates", []int{0, 0}, 0, 1},
		{"both", []int{0, -1}, 1, 1},
		{"no code change", []int{1, 1}, 0, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, h := newHost(t)
			var plugins []Plugin
			for i, id := range []string{"a.one", "b.two"} {
				url, c := upstream(t, id)
				if tc.at[i] >= 0 {
					install(t, e, id, url, c[tc.at[i]])
				}
				plugins = append(plugins, Plugin{ID: id, URL: url, Commit: c[1], Enabled: true})
			}
			h.scan()
			writeList(t, e, plugins...)
			for _, o := range planAndApply(t, e, false) {
				wantClean(t, o)
				if !o.Enabled {
					t.Errorf("%s was not enabled", o.ID)
				}
			}
			if a, b := count(h.calls, rescan), count(h.calls, reload); a != tc.rescan || b != tc.reload {
				t.Errorf("rescan %d, reload %d; want %d, %d", a, b, tc.rescan, tc.reload)
			}
			if tc.name == "both" && slices.Index(h.calls, rescan) > slices.Index(h.calls, reload) {
				t.Error("reloaded before the rescan")
			}
		})
	}
}

func TestApply_FailedRescanIsAWarning(t *testing.T) {
	e, h := newHost(t)
	url1, c1 := upstream(t, "a.one")
	url2, c2 := upstream(t, "b.two")
	install(t, e, "b.two", url2, c2[1])
	h.scan()
	h.hook = func(cmd string) error {
		if strings.HasPrefix(cmd, "omarchy-shell ") {
			return errors.New("not responding")
		}
		return nil
	}
	writeList(t, e, Plugin{ID: "a.one", URL: url1, Commit: c1[1]}, Plugin{ID: "b.two", URL: url2, Commit: c2[1]})
	out := planAndApply(t, e, false)
	if out[0].Action != ActionInstall || out[0].Error != "" || !strings.Contains(out[0].Warning, "not responding") {
		t.Errorf("installed plugin: %+v", out[0])
	}
	wantClean(t, out[1])
}

func TestApply_EnableFailures(t *testing.T) {
	tests := []struct {
		name, errText string
		setup         func(h *hostRunner)
	}{
		{"command fails", "no room", func(h *hostRunner) {
			h.hook = func(cmd string) error {
				if strings.HasPrefix(cmd, "omarchy bar put a.one") {
					return errors.New("no room")
				}
				return nil
			}
		}},
		// `omarchy bar put` exits 0 when the shell never gave an answer.
		{"put does nothing", "still off", func(h *hostRunner) { h.ignorePut = true }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, h := newHost(t)
			url1, c1 := upstream(t, "a.one")
			url2, c2 := upstream(t, "b.two", "menu")
			writeList(t, e,
				Plugin{ID: "a.one", URL: url1, Commit: c1[1], Enabled: true},
				Plugin{ID: "b.two", URL: url2, Commit: c2[1], Enabled: true})
			tc.setup(h)
			out := planAndApply(t, e, false)
			if !strings.Contains(out[0].Error, tc.errText) || out[0].Enabled {
				t.Errorf("outcome %+v should fail with %q", out[0], tc.errText)
			}
			wantClean(t, out[1])
			if !out[1].Enabled {
				t.Error("the next plugin was not enabled")
			}
		})
	}
}

// A checkout already at the pin was not validated by this run.
func TestApply_ValidatesBeforeEnabling(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, widget)
	install(t, e, widget, url, c[1])
	h.scan()
	h.invalid[widget] = true
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1], Enabled: true})
	if o := applyOne(t, e, false); !strings.Contains(o.Error, "is invalid") || o.Enabled || h.live[widget].Enabled {
		t.Errorf("outcome %+v", o)
	}
}

func TestApply_NoShell(t *testing.T) {
	e, h := newHost(t)
	h.shellUp = false
	url1, c1 := upstream(t, "a.one")
	url2, c2 := upstream(t, "b.two")
	writeList(t, e,
		Plugin{ID: "a.one", URL: url1, Commit: c1[1], Enabled: true},
		Plugin{ID: "b.two", URL: url2, Commit: c2[1]},
		Plugin{ID: "c.three", URL: url1 + "-gone", Commit: c1[1], Enabled: true})
	out := planAndApply(t, e, false)
	if out[2].Error == "" || out[2].Warning != "" {
		t.Errorf("a failed install is not a matter of enabling: %+v", out[2])
	}
	if o := out[0]; o.Action != ActionInstall || o.Error != "" || o.Enabled || !strings.Contains(o.Warning, "not enabled") {
		t.Errorf("outcome %+v", o)
	}
	if got := headOf(t, e, "a.one"); got != c1[1] {
		t.Errorf("HEAD = %s", got)
	}
	wantClean(t, out[1]) // listed disabled: there is nothing to enable

	// The next run, in the session, finishes the job.
	h.shellUp = true
	h.scan()
	out = planAndApply(t, e, false)
	wantClean(t, out[0])
	if out[0].Action != ActionNone || !out[0].Enabled {
		t.Errorf("second run: %+v", out[0])
	}
}

func TestApply_ListedDisabledIsLeftAlone(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, widget)
	install(t, e, widget, url, c[0])
	h.live[widget] = livePlugin{ID: widget, Kinds: []string{"bar-widget"}, Enabled: true}
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1]})
	wantClean(t, applyOne(t, e, false))
	if !h.live[widget].Enabled {
		t.Error("turned off a plugin")
	}
}

func TestApply_SecondRunIsNoop(t *testing.T) {
	e, h := newHost(t)
	var plugins []Plugin
	for i, id := range []string{"a.one", "b.two", "c.three"} {
		url, c := upstream(t, id)
		plugins = append(plugins, Plugin{ID: id, URL: url, Commit: c[1], Enabled: i < 2})
	}
	writeList(t, e, plugins...)
	planAndApply(t, e, false)

	h.calls = nil
	p := mustPlan(t, e, false, false)
	if p.NeedsConfirm() {
		t.Errorf("the second plan needs confirmation: %+v", p.Steps)
	}
	for _, o := range e.Apply(p) {
		wantClean(t, o)
		if o.Action != ActionNone || o.Enabled {
			t.Errorf("second run: %+v", o)
		}
	}
	if calls := h.changing(); calls != nil {
		t.Errorf("second run called %v", calls)
	}
}

func TestApply_ShellStopsMidway(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, widget)
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1], Enabled: true})
	p := mustPlan(t, e, false, false)
	h.shellUp = false
	o := e.Apply(p)[0]
	if o.Action != ActionInstall || o.Error != "" || o.Enabled || !strings.Contains(o.Warning, "not enabled") {
		t.Errorf("outcome %+v", o)
	}
}

// commitFiles commits files in the upstream repository at url.
func commitFiles(t *testing.T, url string, files map[string]string) string {
	t.Helper()
	for _, name := range sortedKeys(files) {
		p := filepath.Join(url, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, p, files[name])
		gitIn(t, url, "add", "--", name)
	}
	gitIn(t, url, "commit", "-q", "-m", "files")
	return gitIn(t, url, "rev-parse", "HEAD")
}

// git stops partway when it cannot write one folder: HEAD stays, but files it
// had already written hold the new version.
func TestApply_HalfDoneMoveIsReported(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to a read-only folder")
	}
	for _, force := range []bool{false, true} { // fast-forward, then reset
		e, h := newHost(t)
		url, _ := upstream(t, widget)
		from := commitFiles(t, url, map[string]string{"a.txt": "1", "sub/x.txt": "1"})
		pin := commitFiles(t, url, map[string]string{"a.txt": "2", "sub/x.txt": "2"})
		if force {
			from, pin = pin, from
		}
		install(t, e, widget, url, from)
		h.scan()
		dir := pluginDir(e, widget)
		before := readFile(t, filepath.Join(dir, "a.txt"))
		sub := filepath.Join(dir, "sub")
		if err := os.Chmod(sub, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(sub, 0o700) })
		writeList(t, e, Plugin{ID: widget, URL: url, Commit: pin, Enabled: true})

		o := applyOne(t, e, force)
		if headOf(t, e, widget) != from || readFile(t, filepath.Join(dir, "a.txt")) == before {
			t.Fatalf("force=%v: the test did not produce a half-done move", force)
		}
		if o.Action == ActionNone || o.Enabled {
			t.Errorf("force=%v: outcome %+v hides the change", force, o)
		}
		status, reset := strings.Index(o.Error, "git -C "+dir+" status"), strings.Index(o.Error, "git -C "+dir+" reset --hard "+from)
		if status < 0 || reset < status || !strings.Contains(o.Error, "half updated") {
			t.Errorf("force=%v: error %q should say how to look first, then recover", force, o.Error)
		}
		if count(h.calls, "omarchy-shell shell reloadPlugins") != 0 {
			t.Errorf("force=%v: told the shell to load mixed code", force)
		}

		// The advice works.
		if err := os.Chmod(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		gitIn(t, dir, "reset", "-q", "--hard", from)
		wantClean(t, applyOne(t, e, force))
		if headOf(t, e, widget) != pin {
			t.Errorf("force=%v: not at the pin after recovering", force)
		}
	}
}

func TestApply_FailedMoveKeepsLateEdit(t *testing.T) {
	for _, edit := range []bool{false, true} {
		e, h := newHost(t)
		url, c := upstream(t, widget)
		install(t, e, widget, url, c[0])
		file := filepath.Join(pluginDir(e, widget), "manifest.json")
		h.hook = func(cmd string) error {
			if !strings.Contains(cmd, " merge ") {
				return nil
			}
			if edit {
				writeFile(t, file, "mine")
			}
			return errors.New("merge refused")
		}
		writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1]})
		o := applyOne(t, e, false)
		if !strings.Contains(o.Error, "merge refused") {
			t.Errorf("edit=%v: outcome %+v", edit, o)
		}
		if edit && readFile(t, file) != "mine" {
			t.Error("a failed move discarded the user's edit")
		}
		if !edit && (o.Action != ActionNone || strings.Contains(o.Error, "half updated")) {
			t.Errorf("nothing changed, but got %+v", o)
		}
	}
}

// The recovery commands are meant to be pasted into a shell.
func TestApply_RecoveryCommandsAreQuoted(t *testing.T) {
	e, h := newHost(t)
	e.PluginsDir = filepath.Join(t.TempDir(), "my plugins")
	h.pluginsDir = e.PluginsDir
	url, c := upstream(t, widget)
	install(t, e, widget, url, c[0])
	dir := pluginDir(e, widget)
	h.hook = func(cmd string) error {
		if !strings.Contains(cmd, " merge ") {
			return nil
		}
		writeFile(t, filepath.Join(dir, "manifest.json"), "half")
		return errors.New("merge failed")
	}
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1]})
	o := applyOne(t, e, false)
	for _, want := range []string{"`git -C '" + dir + "' status`", "`git -C '" + dir + "' reset --hard " + c[0] + "`"} {
		if !strings.Contains(o.Error, want) {
			t.Errorf("error %q lacks %q", o.Error, want)
		}
	}
}

func TestApply_KeepsIgnoredFileWithLeadingSpace(t *testing.T) {
	e, _ := newHost(t)
	url, _ := upstream(t, widget)
	old := commitFiles(t, url, map[string]string{".gitignore": "*cfg\n"})
	// " a cfg" comes first in the list of new files, so " cfg" is not the first
	// name there but is the first local one.
	writeFile(t, filepath.Join(url, " a cfg"), "theirs")
	writeFile(t, filepath.Join(url, " cfg"), "theirs")
	gitIn(t, url, "add", "-f", "--", " a cfg", " cfg")
	gitIn(t, url, "commit", "-q", "-m", "track cfg")
	install(t, e, widget, url, old)
	mine := filepath.Join(pluginDir(e, widget), " cfg")
	writeFile(t, mine, "mine")
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: gitIn(t, url, "rev-parse", "HEAD")})
	if o := applyOne(t, e, false); !strings.Contains(o.Error, " cfg") {
		t.Errorf("outcome %+v should name the file", o)
	}
	if readFile(t, mine) != "mine" {
		t.Error("local work was changed")
	}
}

// The reload returns before the shell has read the new manifest, so for a
// while it still reports the kinds of the old version.
func TestApply_UsesKindsAtThePin(t *testing.T) {
	setup := func(t *testing.T) (*Engine, *hostRunner) {
		e, h := newHost(t)
		url, c := upstream(t, widget, "menu")
		pin := addCommit(t, url, widget, 4) // now a bar widget
		install(t, e, widget, url, c[0])
		h.scan()
		writeList(t, e, Plugin{ID: widget, URL: url, Commit: pin, Enabled: true, Section: "right"})
		return e, h
	}
	const put = "omarchy bar put " + widget + " --section right --index 0"
	t.Run("shell stays stale", func(t *testing.T) {
		e, h := setup(t)
		wantClean(t, applyOne(t, e, false))
		if count(h.calls, put) != 1 || count(h.calls, "omarchy plugin enable "+widget) != 0 {
			t.Errorf("calls %v", h.calls)
		}
	})
	t.Run("shell catches up", func(t *testing.T) {
		e, h := setup(t)
		reloaded, polls := false, 0
		h.hook = func(cmd string) error {
			switch {
			case strings.HasSuffix(cmd, " reloadPlugins"):
				reloaded = true
			case reloaded && cmd == "omarchy plugin list --json":
				if polls++; polls == 3 {
					h.live[widget] = livePlugin{ID: widget, Kinds: []string{"bar-widget"}}
				}
			case cmd == put && polls < 3:
				t.Error("placed the widget before the shell had read the new manifest")
			}
			return nil
		}
		wantClean(t, applyOne(t, e, false))
		if polls > 5 {
			t.Errorf("polled %d times after the shell caught up", polls)
		}
	})
}

// Omarchy knows plugins by manifest id, so a second folder with the same id can
// be the one it runs.
func TestApply_RefusesIDInAnotherFolder(t *testing.T) {
	manifest := `{"id": "` + widget + `", "kinds": ["bar-widget"]}`
	copies := []struct {
		name, folder string
		make         func(t *testing.T, dir string)
		clash        bool
	}{
		{"folder", "my-copy", func(t *testing.T, dir string) {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dir, "manifest.json"), manifest)
		}, true},
		{"symlink", "my-link", func(t *testing.T, dir string) {
			target := t.TempDir()
			writeFile(t, filepath.Join(target, "manifest.json"), manifest)
			if err := os.Symlink(target, dir); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"hidden folder", ".backup", func(t *testing.T, dir string) {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dir, "manifest.json"), manifest)
		}, false},
	}
	for _, tc := range copies {
		for _, at := range []int{-1, 0, 1} { // missing, behind, at the pin
			for _, shellUp := range []bool{true, false} {
				t.Run(tc.name, func(t *testing.T) {
					e, h := newHost(t)
					url, c := upstream(t, widget)
					if err := os.MkdirAll(e.PluginsDir, 0o755); err != nil {
						t.Fatal(err)
					}
					if at >= 0 {
						install(t, e, widget, url, c[at])
						h.scan()
					}
					writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1], Enabled: true})
					h.shellUp = shellUp
					p := mustPlan(t, e, true, false)
					// The copy turns up after the plan, so Apply must look too.
					other := filepath.Join(e.PluginsDir, tc.folder)
					tc.make(t, other)

					o := e.Apply(p)[0]
					if !tc.clash {
						if o.Error != "" || o.Enabled != shellUp {
							t.Errorf("at=%d shell=%v: outcome %+v", at, shellUp, o)
						}
						return
					}
					if o.Enabled || h.live[widget].Enabled {
						t.Errorf("at=%d: enabled an ambiguous id", at)
					}
					if (at < 0 || shellUp) && !strings.Contains(o.Error, other) {
						t.Errorf("at=%d shell=%v: error %q should name %s", at, shellUp, o.Error, other)
					}
					if at < 0 {
						if exists(t, pluginDir(e, widget)) {
							t.Error("installed a second plugin with the same id")
						}
						if s := mustPlan(t, e, true, false).Steps[0]; s.Action != ActionRefuse || s.Enable || !strings.Contains(s.Detail, other) {
							t.Errorf("the next plan should refuse: %+v", s)
						}
					}
					if !exists(t, filepath.Join(other, "manifest.json")) {
						t.Error("the other folder was touched")
					}
				})
			}
		}
	}
}

// The user can save work while Omarchy validates the new code; a rollback must
// not take it with it.
func TestApply_RollbackKeepsLateWork(t *testing.T) {
	tests := []struct {
		name string
		work func(t *testing.T, e *Engine)
		kept string
	}{
		{"edit", func(t *testing.T, e *Engine) {
			writeFile(t, filepath.Join(pluginDir(e, widget), "manifest.json"), "mine")
		}, "manifest.json"},
		{"commit", func(t *testing.T, e *Engine) { localCommit(t, e, widget) }, "local.txt"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, h := newHost(t)
			url, c := upstream(t, widget)
			install(t, e, widget, url, c[0])
			h.scan()
			writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[1], Enabled: true})
			dir := pluginDir(e, widget)
			var kept string
			h.hook = func(cmd string) error {
				if strings.HasPrefix(cmd, "omarchy plugin validate ") {
					tc.work(t, e)
					kept = readFile(t, filepath.Join(dir, tc.kept))
					return errors.New("rejected")
				}
				return nil
			}
			o := applyOne(t, e, false)
			if !exists(t, filepath.Join(dir, tc.kept)) || readFile(t, filepath.Join(dir, tc.kept)) != kept {
				t.Error("the rollback destroyed the user's work")
			}
			if o.Action != ActionUpdate || o.Enabled || h.live[widget].Enabled {
				t.Errorf("outcome %+v", o)
			}
			status, reset := strings.Index(o.Error, "git -C "+dir+" status"), strings.Index(o.Error, "git -C "+dir+" reset --hard "+c[0])
			if !strings.Contains(o.Error, "rejected") || status < 0 || reset < status {
				t.Errorf("error %q should give the reason, then how to look, then how to recover", o.Error)
			}
		})
	}
}

// A pin that names a tag object can never be reached, so nothing is moved.
func TestApply_UpdateRefusesTagObject(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, widget)
	gitIn(t, url, "tag", "-a", "-m", "v1", "v1", c[1])
	install(t, e, widget, url, c[0])
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: gitIn(t, url, "rev-parse", "refs/tags/v1")})
	if o := applyOne(t, e, false); o.Action != ActionNone || !strings.Contains(o.Error, "not a commit") {
		t.Errorf("outcome %+v", o)
	}
	if got := headOf(t, e, widget); got != c[0] {
		t.Errorf("HEAD = %s, want it unmoved", got)
	}
}

func TestApply_ResetKeepsCommitMadeDuringChecks(t *testing.T) {
	e, h := newHost(t)
	url, c := upstream(t, widget)
	install(t, e, widget, url, c[2])
	writeList(t, e, Plugin{ID: widget, URL: url, Commit: c[0]})
	var late string
	h.hook = func(cmd string) error {
		if strings.Contains(cmd, " diff-tree ") {
			late = localCommit(t, e, widget)
		}
		return nil
	}
	o := applyOne(t, e, true)
	if o.Action != ActionNone || !strings.Contains(o.Error, "run apply again") {
		t.Errorf("outcome %+v", o)
	}
	if got := headOf(t, e, widget); late == "" || got != late {
		t.Errorf("HEAD = %s, want the new commit %s", got, late)
	}
}

// Enabling one plugin takes time, in which another can be edited.
func TestApply_RechecksBeforeEachEnable(t *testing.T) {
	e, h := newHost(t)
	url1, c1 := upstream(t, "a.one")
	url2, c2 := upstream(t, "b.two")
	install(t, e, "b.two", url2, c2[1])
	h.scan()
	writeList(t, e,
		Plugin{ID: "a.one", URL: url1, Commit: c1[1], Enabled: true},
		Plugin{ID: "b.two", URL: url2, Commit: c2[1], Enabled: true})
	h.hook = func(cmd string) error {
		if strings.HasPrefix(cmd, "omarchy bar put a.one") {
			writeFile(t, filepath.Join(pluginDir(e, "b.two"), "manifest.json"), "edited")
		}
		return nil
	}
	out := planAndApply(t, e, false)
	wantClean(t, out[0])
	if !out[0].Enabled {
		t.Errorf("first plugin: %+v", out[0])
	}
	if out[1].Enabled || h.live["b.two"].Enabled || !strings.Contains(out[1].Error, "not enabled") {
		t.Errorf("edited plugin: %+v", out[1])
	}
}
