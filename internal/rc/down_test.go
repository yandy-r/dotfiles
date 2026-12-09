package rc_test

import (
	"syscall"
	"testing"

	"github.com/yandy-r/dotfiles/internal/rc"
	"github.com/yandy-r/dotfiles/internal/rc/rctest"
)

func TestDown_StopsServersAndClosesTab(t *testing.T) {
	rc.FastPolls(t)
	origSig := rc.Signal
	t.Cleanup(func() { rc.Signal = origSig })
	gone := map[int]bool{}
	rc.Signal = func(pid int, _ syscall.Signal) error { gone[pid] = true; return nil }
	rc.StubIsServer(t, func(s rc.Server) bool { return !gone[s.PID] })

	f := rctest.NewFakeHerdr()
	f.Workspaces = []rc.Workspace{{ID: "w1", Label: "app"}}
	f.AddTab("w1", "1", "/p/app")
	f.AddTab("w1", rc.DefaultTabLabel, "/p/app")
	rcTab := f.Tabs[1].ID
	p := rc.Plan{Repo: repo(), Running: []rc.Server{{PID: 5, Dir: "/p/app"}}}

	res, err := rc.Down(p, rc.Herdr{R: f}, true)
	if err != nil || len(res.Stopped) != 1 || res.Tab != rcTab || !gone[5] {
		t.Fatalf("rc.Down = %+v, %v (gone=%v)", res, err, gone)
	}
	if !f.Called("herdr tab close "+rcTab) || len(f.Tabs) != 1 {
		t.Errorf("rc tab not closed / other tab touched: tabs=%v", f.Tabs)
	}
}

func TestDown_WithoutHerdrOnlyStopsProcesses(t *testing.T) {
	origSig := rc.Signal
	t.Cleanup(func() { rc.Signal = origSig })
	gone := map[int]bool{}
	rc.Signal = func(pid int, _ syscall.Signal) error { gone[pid] = true; return nil }
	rc.StubIsServer(t, func(s rc.Server) bool { return !gone[s.PID] })

	f := rctest.NewFakeHerdr()
	res, err := rc.Down(rc.Plan{Repo: repo(), Running: []rc.Server{{PID: 9, Dir: "/p/app"}}}, rc.Herdr{R: f}, false)
	if err != nil || len(res.Stopped) != 1 || len(f.Calls) != 0 {
		t.Fatalf("rc.Down = %+v, %v; herdr calls %v", res, err, f.Calls)
	}
}

func TestDown_NoWorkspaceIsNotAnError(t *testing.T) {
	res, err := rc.Down(rc.Plan{Repo: repo()}, rc.Herdr{R: rctest.NewFakeHerdr()}, true)
	if err != nil || res.Tab != "" || len(res.Stopped) != 0 {
		t.Fatalf("rc.Down = %+v, %v", res, err)
	}
}

func TestDown_LeavesAnRcTabOutsideTheRepo(t *testing.T) {
	f := rctest.NewFakeHerdr()
	f.Workspaces = []rc.Workspace{{ID: "w1", Label: "app"}}
	f.AddTab("w1", rc.DefaultTabLabel, "/elsewhere") // user tab named rc, not in the repo
	res, err := rc.Down(rc.Plan{Repo: repo()}, rc.Herdr{R: f}, true)
	if err != nil || res.Tab != "" || f.Called("herdr tab close") {
		t.Fatalf("rc.Down closed a foreign rc tab: %+v, %v, calls=%v", res, err, f.Calls)
	}
}
