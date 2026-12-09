package rc_test

import (
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yandy-r/dotfiles/internal/rc"
	"github.com/yandy-r/dotfiles/internal/rc/rctest"
)

func repo() rc.Resolved {
	return rc.Resolved{Name: "app", Path: "/p/app", PermissionMode: "auto", Spawn: "worktree", AllowBypass: true, Claude: "claude"}
}

func TestEnsureServer(t *testing.T) {
	rc.FastPolls(t)
	f := rctest.NewFakeHerdr()
	if started, err := (rc.Herdr{R: f}).EnsureServer(time.Second); started || err != nil {
		t.Fatalf("running server: started=%v err=%v", started, err)
	}

	orig := rc.StartDetached
	t.Cleanup(func() { rc.StartDetached = orig })
	f.Running = false
	rc.StartDetached = func(bin string) error {
		if bin != "/fake/bin/herdr" {
			t.Errorf("StartDetached(%q)", bin)
		}
		f.Running = true
		return nil
	}
	if started, err := (rc.Herdr{R: f}).EnsureServer(time.Second); !started || err != nil {
		t.Fatalf("stopped server: started=%v err=%v", started, err)
	}

	f.Running = false
	rc.StartDetached = func(string) error { return nil } // never comes up
	if _, err := (rc.Herdr{R: f}).EnsureServer(5 * time.Millisecond); err == nil {
		t.Fatal("EnsureServer did not time out")
	}
}

func TestStarter_FreshRepo(t *testing.T) {
	rc.FastPolls(t)
	f := rctest.NewFakeHerdr()
	s := rc.Starter{H: rc.Herdr{R: f}}
	p := rc.Plan{Repo: repo()}
	ws, created, err := s.Prepare(&p)
	if err != nil || !created || ws.Label != "app" || p.TabExists {
		t.Fatalf("Prepare = %+v created=%v err=%v tabExists=%v", ws, created, err, p.TabExists)
	}
	res, err := s.Apply(p, ws, false)
	if err != nil || !res.TabCreated || res.Tab.Label != rc.DefaultTabLabel {
		t.Fatalf("Apply = %+v, %v", res, err)
	}
	pane, _ := s.H.TabPane(res.Tab)
	if typed := f.Typed[pane.ID]; len(typed) != 1 || typed[0] != p.Repo.ShellLine() {
		t.Errorf("typed into %s = %q", pane.ID, typed)
	}
	if !f.Called("herdr pane read " + pane.ID) {
		t.Error("a new tab was not waited on before typing")
	}
}

func TestStarter_ReusesWorkspaceByCwdAndIdleTab(t *testing.T) {
	rc.FastPolls(t)
	f := rctest.NewFakeHerdr()
	f.Workspaces = []rc.Workspace{{ID: "w9", Label: "renamed"}}
	f.AddTab("w9", "1", "/p/app")
	f.AddTab("w9", rc.DefaultTabLabel, "/p/app")
	s := rc.Starter{H: rc.Herdr{R: f}}
	p := rc.Plan{Repo: repo()}
	ws, created, err := s.Prepare(&p)
	if err != nil || created || ws.ID != "w9" || !p.TabExists {
		t.Fatalf("Prepare = %+v created=%v err=%v tabExists=%v", ws, created, err, p.TabExists)
	}
	res, err := s.Apply(p, ws, false)
	if err != nil || res.TabCreated || f.Called("herdr tab close") || f.Called("herdr workspace create") {
		t.Fatalf("idle tab not reused: %+v, %v, calls=%v", res, err, f.Calls)
	}
}

func TestStarter_RestartStopsClosesAndRecreates(t *testing.T) {
	rc.FastPolls(t)
	origSig := rc.Signal
	t.Cleanup(func() { rc.Signal = origSig })
	var killed []int
	gone := map[int]bool{}
	rc.Signal = func(pid int, _ syscall.Signal) error { killed = append(killed, pid); gone[pid] = true; return nil }
	rc.StubIsServer(t, func(s rc.Server) bool { return !gone[s.PID] })

	f := rctest.NewFakeHerdr()
	f.Workspaces = []rc.Workspace{{ID: "w1", Label: "app"}}
	f.AddTab("w1", rc.DefaultTabLabel, "/p/app")
	oldTab := f.Tabs[0].ID
	s := rc.Starter{H: rc.Herdr{R: f}}
	p := rc.Plan{Repo: repo(), Running: []rc.Server{{PID: 41, Dir: "/p/app"}, {PID: 42, Dir: "/p/app"}}}
	ws, _, err := s.Prepare(&p)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Busy(true) {
		t.Fatal("plan with running servers is not Busy")
	}
	res, err := s.Apply(p, ws, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(killed) != 2 || len(res.Stopped) != 2 {
		t.Errorf("killed=%v stopped=%v", killed, res.Stopped)
	}
	if !f.Called("herdr tab close "+oldTab) || !res.TabCreated || res.Tab.ID == oldTab {
		t.Errorf("old tab not replaced: res=%+v calls=%v", res, f.Calls)
	}
}

func TestCreateTab_PicksTheNewTabNotAnOldSameLabel(t *testing.T) {
	f := rctest.NewFakeHerdr()
	f.Workspaces = []rc.Workspace{{ID: "w1", Label: "app"}}
	f.AddTab("w1", rc.DefaultTabLabel, "/p/app") // a user-made tab with the same label
	old := f.Tabs[0].ID
	got, err := (rc.Herdr{R: f}).CreateTab("w1", "/p/app", rc.DefaultTabLabel)
	if err != nil || got.ID == old {
		t.Fatalf("CreateTab = %+v, %v; must not return the pre-existing %s", got, err, old)
	}
}

func TestRepoTab_RequiresThePaneInTheRepo(t *testing.T) {
	f := rctest.NewFakeHerdr()
	f.Workspaces = []rc.Workspace{{ID: "w1", Label: "app"}}
	f.AddTab("w1", rc.DefaultTabLabel, "/elsewhere")
	h := rc.Herdr{R: f}
	if _, ok, _ := h.RepoTab("w1", "/p/app"); ok {
		t.Fatal("RepoTab matched an rc tab whose pane is not in the repo")
	}
	f.Panes[0].ForegroundCwd = "/p/app"
	if _, ok, _ := h.RepoTab("w1", "/p/app"); !ok {
		t.Fatal("RepoTab ignored a pane whose foreground cwd is the repo")
	}
}

func TestPlan_Busy(t *testing.T) {
	if (rc.Plan{TabExists: true}).Busy(true) {
		t.Error("an idle rc tab on a procfs host must not need a restart decision")
	}
	if !(rc.Plan{TabExists: true}).Busy(false) {
		t.Error("without procfs an existing rc tab must be treated as possibly running")
	}
}

func TestHerdr_ErrorsPropagate(t *testing.T) {
	f := rctest.NewFakeHerdr()
	f.FailOn = "herdr workspace list"
	if _, _, err := (rc.Herdr{R: f}).EnsureWorkspace("a", "/a"); err == nil || !strings.Contains(err.Error(), "workspace list") {
		t.Fatalf("EnsureWorkspace err = %v", err)
	}
}

func TestPlanRepos_MissingDir(t *testing.T) {
	dir := t.TempDir()
	plans := rc.PlanRepos([]rc.Resolved{{Name: "ok", Path: dir}, {Name: "gone", Path: dir + "/nope"}}, nil)
	if plans[0].Reason != "" || plans[1].Reason == "" {
		t.Errorf("reasons = %q, %q", plans[0].Reason, plans[1].Reason)
	}
}
