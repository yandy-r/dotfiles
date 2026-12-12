package gitpin

import (
	"bytes"
	"os"
	osexec "os/exec"
	"path/filepath"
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
		{"https://user:secret@github.com/a/b", "credentials"},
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
