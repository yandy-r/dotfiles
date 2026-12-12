package omarchythemes

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// remoteClone clones url into the themes folder as name, so its origin has
// remote-tracking branches, like `omarchy theme install` leaves it.
func remoteClone(t *testing.T, e *Engine, name, url string) {
	t.Helper()
	install(t, e, name, url, gitIn(t, url, "rev-parse", "HEAD"))
}

func TestExport_RecordsGitThemesAndCurrent(t *testing.T) {
	tests := []struct {
		name        string
		current     string
		wantCurrent string
		wantBuiltin bool
		wantNote    string
	}{
		{"git current", "eva", "eva", false, ""},
		{"builtin current", "nord", "nord", true, ""},
		{"local current", "mine", "", false, "local theme"},
		{"unknown current", "ghost", "", false, "neither installed nor built in"},
		{"no current", "", "", false, "has not recorded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, h := newHost(t)
			urlA, _ := upstream(t, "eva")
			urlB, _ := upstream(t, "abstract")
			remoteClone(t, e, "eva", urlA)
			remoteClone(t, e, "abstract", urlB)
			if err := os.MkdirAll(filepath.Join(e.ThemesDir, "mine"), 0o755); err != nil {
				t.Fatal(err)
			}
			if tt.current != "" {
				setCurrent(t, e, tt.current)
			}

			res, err := e.Export(false, false)
			if err != nil {
				t.Fatal(err)
			}
			if len(h.calls) != 0 {
				t.Errorf("export ran omarchy: %v", h.calls)
			}
			var names []string
			for _, th := range res.List.Themes {
				names = append(names, th.Name)
			}
			want := []string{"abstract", "eva"}
			if tt.wantBuiltin {
				want = []string{"abstract", "eva", "nord"}
			}
			if !slices.Equal(names, want) {
				t.Errorf("themes = %v, want %v", names, want)
			}
			if res.List.Current != tt.wantCurrent {
				t.Errorf("current = %q, want %q", res.List.Current, tt.wantCurrent)
			}
			notes := strings.Join(res.Notes, "\n")
			if (tt.wantNote == "") != (notes == "") || !strings.Contains(notes, tt.wantNote) {
				t.Errorf("notes = %q, want %q", notes, tt.wantNote)
			}
			if !slices.Equal(res.Local, []string{"mine"}) {
				t.Errorf("local = %v", res.Local)
			}
			l, exists, err := LoadList(e.ListPath, e.CheckURL)
			if err != nil || !exists {
				t.Fatalf("written list: %v %v", exists, err)
			}
			if l.Themes[1].URL != urlA || l.Themes[1].Commit != gitIn(t, urlA, "rev-parse", "HEAD") {
				t.Errorf("eva entry = %+v", l.Themes[1])
			}

			again, err := e.Export(false, false)
			if err != nil || again.Changed {
				t.Errorf("second export: changed=%v err=%v", again.Changed, err)
			}
		})
	}
}

func TestExport_Refuses(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, e *Engine, url string)
		want  string
	}{
		{"local changes", func(t *testing.T, e *Engine, url string) {
			remoteClone(t, e, "eva", url)
			if err := os.WriteFile(filepath.Join(e.themeDir("eva"), "new"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}, "local changes"},
		{"unpushed", func(t *testing.T, e *Engine, url string) {
			remoteClone(t, e, "eva", url)
			addCommit(t, e.themeDir("eva"), 7)
		}, "unpushed"},
		{"no origin", func(t *testing.T, e *Engine, url string) {
			remoteClone(t, e, "eva", url)
			gitIn(t, e.themeDir("eva"), "remote", "remove", "origin")
		}, "no origin"},
		{"rejected url", func(t *testing.T, e *Engine, url string) {
			remoteClone(t, e, "eva", url)
			e.CheckURL = func(string) error { return errors.New("url must start with https://") }
		}, "url rejected"},
		{"bad name", func(t *testing.T, e *Engine, url string) {
			remoteClone(t, e, "Eva", url)
		}, "not a valid theme name"},
		{"dropped without prune", func(t *testing.T, e *Engine, url string) {
			writeList(t, e, List{Themes: []Theme{{Name: "gone", URL: url, Commit: gitIn(t, url, "rev-parse", "HEAD")}}})
		}, "--prune"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, _ := newHost(t)
			url, _ := upstream(t, "eva")
			tt.setup(t, e, url)
			before, _ := os.ReadFile(e.ListPath)
			_, err := e.Export(false, false)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			after, _ := os.ReadFile(e.ListPath)
			if string(before) != string(after) {
				t.Error("a refused export changed the list")
			}
		})
	}
}

func TestExport_PruneAndDryRun(t *testing.T) {
	e, _ := newHost(t)
	url, c := upstream(t, "eva")
	remoteClone(t, e, "eva", url)
	writeList(t, e, List{Current: "nord", Themes: []Theme{
		{Name: "gone", URL: url, Commit: c[2]},
		{Name: "nord", Builtin: true},
	}})
	before, _ := os.ReadFile(e.ListPath)

	res, err := e.Export(true, true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Dropped, []string{"gone"}) || !res.Changed {
		t.Errorf("dry run: %+v", res)
	}
	if after, _ := os.ReadFile(e.ListPath); string(after) != string(before) {
		t.Error("dry run wrote the list")
	}

	if _, err := e.Export(true, false); err != nil {
		t.Fatal(err)
	}
	l, _, err := LoadList(e.ListPath, e.CheckURL)
	if err != nil {
		t.Fatal(err)
	}
	// The built-in was only listed as the old current theme; none is recorded now.
	if len(l.Themes) != 1 || l.Themes[0].Name != "eva" || l.Current != "" {
		t.Errorf("pruned list = %+v", l)
	}
}

// TestExport_AfterOmarchyUpdate covers a checkout moved by a fetch that did
// not update the remote-tracking branch: export fetches and accepts it.
func TestExport_AfterUpdateWithoutTrackingRef(t *testing.T) {
	e, _ := newHost(t)
	url, _ := upstream(t, "eva")
	remoteClone(t, e, "eva", url)
	tip := addCommit(t, url, 4)
	dir := e.themeDir("eva")
	gitIn(t, dir, "fetch", "-q", "origin", tip)
	gitIn(t, dir, "merge", "-q", "--ff-only", tip)

	res, err := e.Export(false, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.List.Themes[0].Commit != tip {
		t.Errorf("commit = %s, want %s", res.List.Themes[0].Commit, tip)
	}
}
