package gitpin

import (
	"bytes"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec"
)

func TestCheckURL(t *testing.T) {
	tests := []struct {
		url    string
		reject string // substring of the error; empty means accepted
	}{
		{"https://github.com/a/b.git", ""},
		{"https://github.com/a/b", ""},
		{"http://github.com/a/b", "https://"},
		{"git@github.com:a/b.git", "https://"},
		{"ext::sh -c id", "https://"},
		{"--upload-pack=x", "https://"},
		{"", "https://"},
		{"https://", "no host"},
		{"https://user:secret@github.com/a/b", "credentials"},
		{"https://secret@github.com/a/b", "credentials"},
		{"https://github.com/a b", "whitespace"},
		{"https:///path", "no host"},
		{"https://gith ub.com/%zz", "whitespace"},
		{"https://github.com/%zz", "not a valid"},
	}
	for _, tt := range tests {
		err := CheckURL(tt.url)
		switch {
		case tt.reject == "" && err != nil:
			t.Errorf("CheckURL(%q) = %v, want accepted", tt.url, err)
		case tt.reject != "" && (err == nil || !strings.Contains(err.Error(), tt.reject)):
			t.Errorf("CheckURL(%q) = %v, want an error about %q", tt.url, err, tt.reject)
		case err != nil && strings.Contains(err.Error(), "secret"):
			t.Errorf("CheckURL(%q) repeats the credentials: %v", tt.url, err)
		}
	}
}

func TestNormalizeURL(t *testing.T) {
	same := [][2]string{
		{"https://h/a/b.git", "https://h/a/b"},
		{"https://h/a/b/", "https://h/a/b"},
		{"https://h/a/b.git/", "https://h/a/b"},
	}
	for _, p := range same {
		if NormalizeURL(p[0]) != NormalizeURL(p[1]) {
			t.Errorf("%q and %q should compare equal", p[0], p[1])
		}
	}
	if NormalizeURL("https://h/a/b") == NormalizeURL("https://h/a/c") {
		t.Error("different repositories compare equal")
	}
}

// repo returns a git repository with n commits (oldest first) and an isolated
// git configuration for the rest of the test.
func repo(t *testing.T, n int) (string, []string) {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, []byte("[user]\n\tname = T\n\temail = t@example.test\n[commit]\n\tgpgsign = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, name := range LocationVars {
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
	}
	dir := t.TempDir()
	run(t, dir, "init", "-q", "-b", "main")
	var commits []string
	for i := 1; i <= n; i++ {
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte{byte('0' + i)}, 0o644); err != nil {
			t.Fatal(err)
		}
		run(t, dir, "add", "f")
		run(t, dir, "commit", "-q", "-m", "c")
		commits = append(commits, run(t, dir, "rev-parse", "HEAD"))
	}
	return dir, commits
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := osexec.Command("git", append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

func TestInspect(t *testing.T) {
	g := Git{R: exec.New()}
	const url = "https://example.test/theme.git"
	tests := []struct {
		name  string
		setup func(t *testing.T) (dir, commit string)
		want  State
	}{
		{"missing", func(t *testing.T) (string, string) {
			return filepath.Join(t.TempDir(), "nope"), ""
		}, StateMissing},
		{"not a checkout", func(t *testing.T) (string, string) { return t.TempDir(), "" }, StateNotGit},
		{"symlink", func(t *testing.T) (string, string) {
			dir, c := repo(t, 1)
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(dir, link); err != nil {
				t.Fatal(err)
			}
			return link, c[0]
		}, StateNotGit},
		{"wrong url", func(t *testing.T) (string, string) {
			dir, c := repo(t, 1)
			run(t, dir, "remote", "add", "origin", "https://example.test/other.git")
			return dir, c[0]
		}, StateWrongURL},
		{"modified", func(t *testing.T) (string, string) {
			dir, c := repo(t, 1)
			run(t, dir, "remote", "add", "origin", url)
			if err := os.WriteFile(filepath.Join(dir, "new"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			return dir, c[0]
		}, StateModified},
		{"ok", func(t *testing.T) (string, string) {
			dir, c := repo(t, 2)
			run(t, dir, "remote", "add", "origin", url+"/") // another spelling of the URL
			return dir, c[1]
		}, StateOK},
		{"behind", func(t *testing.T) (string, string) {
			dir, c := repo(t, 2)
			run(t, dir, "remote", "add", "origin", url)
			run(t, dir, "reset", "-q", "--hard", c[0])
			return dir, c[1]
		}, StateBehind},
		{"ahead", func(t *testing.T) (string, string) {
			dir, c := repo(t, 2)
			run(t, dir, "remote", "add", "origin", url)
			return dir, c[0]
		}, StateAhead},
		{"diverged", func(t *testing.T) (string, string) {
			dir, c := repo(t, 2)
			run(t, dir, "remote", "add", "origin", url)
			run(t, dir, "reset", "-q", "--hard", c[0])
			if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			run(t, dir, "commit", "-q", "-am", "local")
			return dir, c[1]
		}, StateDiverged},
		{"differs", func(t *testing.T) (string, string) {
			dir, _ := repo(t, 1)
			run(t, dir, "remote", "add", "origin", url)
			return dir, strings.Repeat("a", 40)
		}, StateDiffers},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, commit := tt.setup(t)
			got, _, err := g.Inspect(dir, url, commit)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("state = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestCheckOverwrites(t *testing.T) {
	g := Git{R: exec.New()}
	dir, c := repo(t, 1)
	if err := os.WriteFile(filepath.Join(dir, "added"), []byte("upstream"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", "added")
	run(t, dir, "commit", "-q", "-m", "add")
	pin := run(t, dir, "rev-parse", "HEAD")
	run(t, dir, "reset", "-q", "--hard", c[0])

	if err := g.CheckOverwrites(dir, c[0], pin); err != nil {
		t.Fatalf("clean move refused: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "added"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := g.CheckOverwrites(dir, c[0], pin); err == nil || !strings.Contains(err.Error(), "overwrite the local file") {
		t.Fatalf("err = %v, want a refusal to overwrite", err)
	}
}

func TestResetCommandQuotes(t *testing.T) {
	got := ResetCommand("/home/a b/x", "abc")
	if got != "git -C '/home/a b/x' reset --hard abc" {
		t.Errorf("ResetCommand = %q", got)
	}
}

func TestListHelpers(t *testing.T) {
	type sample struct {
		Version int      `json:"version"`
		Items   []string `json:"items"`
	}
	encoded, err := EncodeList(sample{Version: 1, Items: []string{"a"}}, "sample list")
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"version\": 1,\n  \"items\": [\n    \"a\"\n  ]\n}\n"
	if string(encoded) != want {
		t.Fatalf("EncodeList = %q, want %q", encoded, want)
	}
	got, err := DecodeList[sample](encoded, "sample list")
	if err != nil || got.Version != 1 || !slices.Equal(got.Items, []string{"a"}) {
		t.Fatalf("DecodeList = %+v, %v", got, err)
	}
	if _, err := DecodeList[sample]([]byte(`{"version":1,"items":[],"extra":true}`), "sample list"); err == nil || !strings.Contains(err.Error(), "sample list") {
		t.Errorf("unknown field err = %v", err)
	}
	if _, err := DecodeList[sample](append(encoded, []byte(" {}")...), "sample list"); err == nil || !strings.Contains(err.Error(), "trailing data") {
		t.Errorf("trailing data err = %v", err)
	}

	dir := t.TempDir()
	parse := func(b []byte) (sample, error) { return DecodeList[sample](b, "sample list") }
	if _, exists, err := LoadList(filepath.Join(dir, "missing.json"), parse); err != nil || exists {
		t.Errorf("missing: exists=%v err=%v", exists, err)
	}
	path := filepath.Join(dir, "list.json")
	if err := os.WriteFile(path, encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	if loaded, exists, err := LoadList(path, parse); err != nil || !exists || loaded.Version != 1 {
		t.Errorf("LoadList valid = %+v, %v, %v", loaded, exists, err)
	}
	if _, exists, err := LoadList(dir, parse); err == nil || !exists {
		t.Errorf("LoadList dir: exists=%v err=%v", exists, err)
	}
}

func TestReadPin(t *testing.T) {
	g := Git{R: exec.New()}
	up, commits := repo(t, 2)
	cloneDir := filepath.Join(t.TempDir(), "checkout")
	run(t, filepath.Dir(cloneDir), "clone", "-q", up, cloneDir)

	pin, issues := g.ReadPin(cloneDir, func(string) error { return nil })
	if !pin.Usable || !pin.URLValid || pin.Commit != commits[1] || pin.URL != up || len(issues) != 0 {
		t.Fatalf("clean pushed checkout: pin=%+v issues=%v", pin, issues)
	}

	// Production CheckURL rejects local path and skips CheckPushed.
	pin, issues = g.ReadPin(cloneDir, nil)
	if !pin.Usable || pin.URLValid || len(issues) != 1 || !strings.Contains(issues[0], "url rejected") {
		t.Errorf("rejected url: pin=%+v issues=%v", pin, issues)
	}

	// Local change + unpushed commit are both reported.
	if err := os.WriteFile(filepath.Join(cloneDir, "f"), []byte("local"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, cloneDir, "commit", "-q", "-am", "unpushed")
	if err := os.WriteFile(filepath.Join(cloneDir, "dirty"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	pin, issues = g.ReadPin(cloneDir, func(string) error { return nil })
	joined := strings.Join(issues, "; ")
	if !pin.Usable || !strings.Contains(joined, "has local changes") || !strings.Contains(joined, "unpushed") {
		t.Errorf("dirty+unpushed: pin=%+v issues=%v", pin, issues)
	}

	// Unusable directory returns Usable=false immediately.
	pin, issues = g.ReadPin(t.TempDir(), nil)
	if pin.Usable || len(issues) != 1 || !strings.Contains(issues[0], "not a usable git checkout") {
		t.Errorf("non-git dir: pin=%+v issues=%v", pin, issues)
	}
}

func TestPlanCheckout_Install_MoveToPin(t *testing.T) {
	g := Git{R: exec.New()}
	up, commits := repo(t, 3)
	root := t.TempDir()
	dest := filepath.Join(root, "item")
	stage := filepath.Join(root, ".stage-item")

	// Missing -> ActionInstall -> Install at commits[1].
	plan := g.PlanCheckout(dest, up, commits[1], "dotf export", false, false)
	if plan.Action != ActionInstall || !plan.Action.ChangesCode() {
		t.Fatalf("missing plan = %+v", plan)
	}
	if err := g.Install(dest, stage, up, commits[1], nil); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if err := g.VerifyHead(dest, commits[1]); err != nil {
		t.Fatalf("VerifyHead after Install: %v", err)
	}

	// Behind -> ActionUpdate -> MoveToPin to commits[2].
	plan = g.PlanCheckout(dest, up, commits[2], "dotf export", false, false)
	if plan.Action != ActionUpdate || plan.Head != commits[1] {
		t.Fatalf("behind plan = %+v", plan)
	}
	// Verify failure rolls back cleanly when Verify is set.
	changed, err := g.MoveToPin(MoveOpts{
		Dir: dest, URL: up, Commit: commits[2], State: plan.State, Head: plan.Head, Action: plan.Action,
		Verify: func(string) error { return errors.New("rejected") },
	})
	if changed || err == nil || !strings.Contains(err.Error(), "went back to "+commits[1]) {
		t.Fatalf("rollback = (%v, %v)", changed, err)
	}
	if err := g.VerifyHead(dest, commits[1]); err != nil {
		t.Fatalf("HEAD not rolled back: %v", err)
	}

	// Successful update moves to commits[2].
	changed, err = g.MoveToPin(MoveOpts{
		Dir: dest, URL: up, Commit: commits[2], State: plan.State, Head: plan.Head, Action: plan.Action,
	})
	if !changed || err != nil {
		t.Fatalf("update = (%v, %v)", changed, err)
	}
	if err := g.VerifyHead(dest, commits[2]); err != nil {
		t.Fatalf("VerifyHead after update: %v", err)
	}

	// Tag object pin is refused without moving HEAD.
	run(t, up, "tag", "-a", "-m", "v1", "v1", commits[0])
	tagHash := run(t, up, "rev-parse", "refs/tags/v1")
	run(t, dest, "fetch", "-q", "--tags", "origin")
	changed, err = g.MoveToPin(MoveOpts{
		Dir: dest, URL: up, Commit: tagHash, State: StateAhead, Head: commits[2], Action: ActionReset,
	})
	if changed || err == nil || !strings.Contains(err.Error(), "not a commit") {
		t.Fatalf("tag pin = (%v, %v)", changed, err)
	}
	if err := g.VerifyHead(dest, commits[2]); err != nil {
		t.Fatalf("HEAD moved on tag pin: %v", err)
	}

	// Unrecognized action fails closed before running git reset --hard.
	changed, err = g.MoveToPin(MoveOpts{
		Dir: dest, URL: up, Commit: commits[0], State: StateAhead, Head: commits[2], Action: ActionNone,
	})
	if changed || err == nil || !strings.Contains(err.Error(), "unexpected move action") {
		t.Fatalf("unexpected action = (%v, %v)", changed, err)
	}
	if err := g.VerifyHead(dest, commits[2]); err != nil {
		t.Fatalf("HEAD moved on unexpected action: %v", err)
	}

	// StateAhead without force -> ActionKeep; with force -> ActionReset -> MoveToPin resets to commits[0].
	keep := g.PlanCheckout(dest, up, commits[0], "dotf export", false, false)
	if keep.Action != ActionKeep || !strings.Contains(keep.Detail, "dotf export") {
		t.Fatalf("ahead keep plan = %+v", keep)
	}
	rst := g.PlanCheckout(dest, up, commits[0], "dotf export", true, false)
	if rst.Action != ActionReset || rst.Head != commits[2] {
		t.Fatalf("ahead force plan = %+v", rst)
	}
	// Concurrent edit during Verify suppresses rollback so user edits are not lost.
	changed, err = g.MoveToPin(MoveOpts{
		Dir: dest, URL: up, Commit: commits[0], State: rst.State, Head: rst.Head, Action: rst.Action,
		Verify: func(d string) error {
			if werr := os.WriteFile(filepath.Join(d, "user-edit"), []byte("keep"), 0o644); werr != nil {
				t.Fatal(werr)
			}
			return errors.New("rejected")
		},
	})
	if !changed || err == nil || !strings.Contains(err.Error(), "changed during the update") {
		t.Fatalf("edit during verify = (%v, %v)", changed, err)
	}
	if err := os.Remove(filepath.Join(dest, "user-edit")); err != nil {
		t.Fatal(err)
	}

	// CheckUnchanged rejects a checkout whose state changed since planning.
	if err := g.CheckUnchanged(dest, up, commits[0], StateAhead, commits[2]); err == nil || !strings.Contains(err.Error(), "changed since the plan was made") {
		t.Fatalf("CheckUnchanged = %v, want changed error", err)
	}

	// PlanCheckout on StateDiffers: dryRun returns ActionFetch; real run fetches and resolves ActionUpdate.
	if err := os.WriteFile(filepath.Join(up, "f"), []byte("4"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, up, "add", "f")
	run(t, up, "commit", "-q", "-m", "c4")
	commit4 := run(t, up, "rev-parse", "HEAD")
	dry := g.PlanCheckout(dest, up, commit4, "dotf export", false, true)
	if dry.State != StateDiffers || dry.Action != ActionFetch {
		t.Fatalf("differs dryRun = %+v", dry)
	}
	realPlan := g.PlanCheckout(dest, up, commit4, "dotf export", false, false)
	if realPlan.State != StateBehind || realPlan.Action != ActionUpdate {
		t.Fatalf("differs real = %+v", realPlan)
	}

	// Install with stageDir != destDir rejects verify failure and cleans up staging; tag object rejected too.
	otherDest := filepath.Join(root, "sub", "item2")
	otherStage := filepath.Join(root, ".stage-item2")
	if err := g.Install(otherDest, otherStage, up, commits[0], func(string) error { return errors.New("bad") }); err == nil {
		t.Fatal("Install with failing verify succeeded")
	}
	if _, err := os.Stat(otherDest); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("otherDest created despite verify failure: %v", err)
	}
	if _, err := os.Stat(otherStage); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("otherStage left behind: %v", err)
	}
	if err := g.Install(otherDest, otherStage, up, tagHash, nil); err == nil || !strings.Contains(err.Error(), "instead of the pin") {
		t.Fatalf("Install with tag hash = %v, want pin mismatch", err)
	}

	// ClearStaging removes only prefix-matching entries.
	for _, name := range []string{".stage-a", ".other"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ClearStaging(root, ".stage-")
	if _, err := os.Stat(filepath.Join(root, ".stage-a")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".stage-a not cleared: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".other")); err != nil {
		t.Errorf(".other removed unexpectedly: %v", err)
	}
}

func TestRemedies(t *testing.T) {
	got := Remedies(RemedyInput{
		CommandPrefix: "dotf omarchy plugins",
		Apply:         true,
		Ahead:         []string{"a"},
		Diverged:      []string{"d"},
		Look:          []string{"/x (modified)", "/y (not-git)"},
		Unlisted:      []string{"u"},
	})
	if len(got) != 4 {
		t.Fatalf("got %d remedies: %v", len(got), got)
	}
	if got[0] != "run `dotf omarchy plugins apply`" ||
		!strings.Contains(got[1], "export` to record a, u") ||
		!strings.Contains(got[2], "apply --force` to reset d") ||
		!strings.Contains(got[2], "also those of a") ||
		!strings.HasSuffix(got[3], "touch them") {
		t.Errorf("unexpected remedies: %#v", got)
	}
}
