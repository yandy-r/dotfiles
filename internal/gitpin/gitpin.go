// Package gitpin works with git checkouts of third-party code that a list in
// the repo pins to a commit: Omarchy shell plugins (internal/omarchyplugins)
// and Omarchy themes (internal/omarchythemes). It runs git without prompts,
// vets the URLs a list may clone, decodes and encodes pinned lists strictly,
// classifies and plans checkouts against their pins, reads checkouts for
// export, and stages installs or moves clean checkouts to their pins without
// losing local work.
//
// Every subprocess goes through an exec.Runner, so tests can stand in for git.
package gitpin

import (
	"errors"
	"fmt"
	"net/url"
	osexec "os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/rc"
)

// CommitPattern is a full, lowercase commit hash: the only form a list records.
var CommitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// LocationVars point git at a repository and win over -C. git sets them for
// its hooks, so dotf can inherit them; every call unsets them.
var LocationVars = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_COMMON_DIR", "GIT_NAMESPACE"}

// Git runs git through R.
type Git struct {
	R exec.Runner
}

// Run runs git in dir and returns its trimmed stdout. It never prompts: a
// credential or host-key question fails instead of hanging. It works on the
// repository in dir whatever the environment says. The error wraps the
// runner's (so ExitCode still works) and carries git's stderr.
func (g Git) Run(dir string, args ...string) (string, error) {
	out, err := g.Raw(dir, args...)
	return strings.TrimSpace(out), err
}

// Raw is Run with stdout untouched, for -z lists: a file name may start with a
// space.
func (g Git) Raw(dir string, args ...string) (string, error) {
	full := make([]string, 0, 2*len(LocationVars)+5+len(args))
	for _, name := range LocationVars {
		full = append(full, "-u", name)
	}
	full = append(full, "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -oBatchMode=yes", "git", "-C", dir)
	full = append(full, args...)
	out, err := g.R.Output("env", full...)
	if err != nil {
		verb := "command"
		for _, a := range args {
			if !strings.HasPrefix(a, "-") {
				verb = a
				break
			}
		}
		return "", CommandError("git "+verb, err)
	}
	return string(out), nil
}

// CommandError wraps a runner error with what was run and, when the command
// said why it failed, its stderr.
func CommandError(what string, err error) error {
	var ee *osexec.ExitError
	if errors.As(err, &ee) {
		if msg := strings.TrimSpace(string(ee.Stderr)); msg != "" {
			return fmt.Errorf("%s: %w: %s", what, err, msg)
		}
	}
	return fmt.Errorf("%s: %w", what, err)
}

// ExitCode is the exit status of a failed command, or -1 when err is not about
// a command that ran and exited (it never started, for example).
func ExitCode(err error) int {
	var ee *osexec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// CheckURL accepts a plain https URL with a host and no credentials. Its
// errors never repeat the URL, which may carry a secret; the caller names the
// entry instead.
func CheckURL(raw string) error {
	if !strings.HasPrefix(raw, "https://") {
		return errors.New("url must start with https://")
	}
	for _, r := range raw {
		if r <= ' ' || r == 0x7f {
			return errors.New("url contains whitespace or a control character")
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		// url.Error repeats the input, which may hold credentials.
		return errors.New("url is not a valid https URL")
	}
	if u.User != nil {
		return errors.New("url must not contain credentials")
	}
	if u.Hostname() == "" {
		return errors.New("url has no host")
	}
	return nil
}

// NormalizeURL makes two spellings of one remote compare equal: git accepts a
// URL with or without the trailing ".git" and "/".
func NormalizeURL(u string) string {
	u = strings.TrimRight(u, "/")
	u = strings.TrimSuffix(u, ".git")
	return strings.TrimRight(u, "/")
}

// LocalChanges is git's list of changed and untracked files, empty for a clean
// checkout. The flag overrides status.showUntrackedFiles, which can hide files.
func (g Git) LocalChanges(dir string) (string, error) {
	return g.Run(dir, "--no-optional-locks", "status", "--porcelain", "--untracked-files=normal")
}

// IsAncestor reports whether commit a is an ancestor of b (or equal to it).
func (g Git) IsAncestor(dir, a, b string) (bool, error) {
	_, err := g.Run(dir, "merge-base", "--is-ancestor", a, b)
	switch {
	case err == nil:
		return true, nil
	case ExitCode(err) == 1:
		return false, nil
	default:
		return false, err
	}
}

// HasCommit reports whether commit is in the repository at dir.
func (g Git) HasCommit(dir, commit string) bool {
	_, err := g.Run(dir, "cat-file", "-e", commit+"^{commit}")
	return err == nil
}

// FetchPin gets a commit that is not in the checkout: by hash, which works
// even when no branch has it any more, or with a plain fetch from a server
// that does not serve hashes.
func (g Git) FetchPin(dir, commit string) error {
	if _, err := g.Run(dir, "fetch", "--quiet", "origin", commit); err == nil && g.HasCommit(dir, commit) {
		return nil
	}
	if _, err := g.Run(dir, "fetch", "--quiet", "origin"); err != nil {
		return fmt.Errorf("could not fetch the pinned commit %s: %w", commit, err)
	}
	if !g.HasCommit(dir, commit) {
		return fmt.Errorf("the pinned commit %s is not in the remote repository", commit)
	}
	return nil
}

// CheckPushed reports a problem when commit, the one a list will record, is on
// no remote-tracking branch of origin, the remote whose URL is recorded: a
// commit pushed only to another remote could not be installed from that URL.
// Omarchy's update commands can fetch without moving the remote-tracking
// branch, so an updated checkout looks unpushed; fetch once and look again
// before refusing. The fetch's own error is not repeated: it can carry the URL.
func (g Git) CheckPushed(dir, commit string) string {
	contained := func() (bool, error) {
		out, err := g.Run(dir, "branch", "-r", "--contains", commit, "--list", "origin/*")
		return out != "", err
	}
	ok, err := contained()
	if err != nil {
		return "cannot tell whether its commit is on a branch of origin"
	}
	if ok {
		return ""
	}
	if _, err := g.Run(dir, "fetch", "--quiet", "origin"); err != nil {
		return "its commit is not on a branch of origin, and the fetch from origin to check again failed"
	}
	if ok, err := contained(); err != nil {
		return "cannot tell whether its commit is on a branch of origin"
	} else if !ok {
		return "its commit is not on any branch of origin (unpushed)"
	}
	return ""
}

// CheckOverwrites refuses a move that would replace files git does not track.
// Status does not list ignored files, and both merge and reset overwrite them
// without a word when the new commit has something at the same path.
func (g Git) CheckOverwrites(dir, from, to string) error {
	out, err := g.Raw(dir, "diff-tree", "-r", "-z", "--name-only", "--no-renames", "--diff-filter=A", from, to)
	if err != nil {
		return err
	}
	if out == "" {
		return nil
	}
	added, folders := map[string]bool{}, map[string]bool{}
	for _, f := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		added[f] = true
		for d := path.Dir(f); d != "."; d = path.Dir(d) {
			folders[d] = true
		}
	}
	// Without an exclude option, --others lists ignored files as well.
	out, err = g.Raw(dir, "ls-files", "--others", "-z")
	if err != nil {
		return err
	}
	for _, f := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		f = strings.TrimSuffix(f, "/") // a nested repository
		if f == "" {
			continue
		}
		clash := added[f] || folders[f]
		for d := path.Dir(f); d != "." && !clash; d = path.Dir(d) {
			clash = added[d]
		}
		if clash {
			return fmt.Errorf("the pinned commit would overwrite the local file %s; left alone", filepath.Join(dir, f))
		}
	}
	return nil
}

// ResetCommand is the shell command that moves the checkout in dir to commit.
func ResetCommand(dir, commit string) string {
	return "git -C " + rc.ShellQuote(dir) + " reset --hard " + commit
}

// RecoverySteps says how to take dir back to commit by hand without losing
// work: look first, then reset.
func RecoverySteps(dir, commit string) string {
	return fmt.Sprintf("Run `git -C %s status` first and save any edits or commits of your own; then `%s` restores the old version",
		rc.ShellQuote(dir), ResetCommand(dir, commit))
}
