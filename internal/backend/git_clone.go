package backend

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// GitNotFoundError is returned by gitCloneBackend.Install when the git
// executable is absent from PATH. It is a fail-fast typed error (repo policy:
// fail fast at boundaries) rather than a silent not-applicable skip, so a host
// missing git surfaces the missing dependency instead of quietly no-op'ing.
type GitNotFoundError struct {
	// Package names the git-clone package whose install could not find git.
	Package string
}

// Error implements the error interface.
func (e *GitNotFoundError) Error() string {
	return fmt.Sprintf("git-clone: package %q: git executable not found on PATH", e.Package)
}

// gitCloneBackend provisions a package by shallow-cloning a git remote into a
// $HOME-relative destination and running each declared post_install step from
// inside the clone. It has no applicable() method — a git clone runs on every
// host — so a missing git surfaces as *GitNotFoundError from Install, not a
// not-applicable skip.
type gitCloneBackend struct {
	r        exec.Runner
	home     func() (string, error)
	receipts receiptStore
}

// newGitCloneBackend constructs a git-clone backend. The home seam resolves the
// $HOME that Dest is joined onto; tests override it for a hermetic temp home.
func newGitCloneBackend(r exec.Runner) *gitCloneBackend {
	return &gitCloneBackend{
		r:    r,
		home: os.UserHomeDir,
	}
}

// Install clones pkg.URL into the $HOME-relative pkg.Dest at depth 1 (checking
// out pkg.Ref when set), then runs each post_install step from inside the clone.
// It self-guards: when the dest already exists it returns nil BEFORE shelling to
// git, so a re-apply — even under --force, which bypasses the engine's
// Installed() gate — never re-clones into a populated directory. A missing git
// executable is a fail-fast *GitNotFoundError, not a silent skip.
func (b *gitCloneBackend) Install(pkg manifest.Package, _ platform.Info) error {
	dest, err := b.resolveDest(pkg.Dest)
	if err != nil {
		return fmt.Errorf("git-clone: package %q: %w", pkg.Name, err)
	}

	if _, statErr := os.Stat(dest); statErr == nil {
		return nil // already cloned — idempotent no-op
	}

	if _, lookErr := b.r.LookPath("git"); lookErr != nil {
		return &GitNotFoundError{Package: pkg.Name}
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("git-clone: package %q: create parent directory: %w", pkg.Name, err)
	}

	args := []string{"clone", "--depth", "1"}
	if pkg.Ref != "" {
		args = append(args, "--branch", pkg.Ref)
	}
	args = append(args, pkg.URL, dest)
	if err := b.r.Run("git", args...); err != nil {
		return fmt.Errorf("git-clone: package %q: clone %q: %w", pkg.Name, pkg.URL, err)
	}

	// Roll back the freshly-cloned dest if a post_install step fails, so the
	// half-installed directory is not left behind: Installed() and the dest-exists
	// self-guard above both equate dest presence with a COMPLETED install, so a
	// clone-succeeded-but-post_install-failed dir would otherwise report installed
	// forever and never re-run post_install (even under --force). dest was absent
	// before this call (the guard returned early otherwise), so removing it
	// restores the pre-install state and a re-apply re-clones + re-runs post_install.
	if err := b.runPostInstall(pkg, dest); err != nil {
		_ = os.RemoveAll(dest)
		return err
	}

	b.receipts.record(gitCloneReceipt(pkg))
	return nil
}

// gitCloneReceipt is the receipt for a clone of pkg at its declared ref.
func gitCloneReceipt(pkg manifest.Package) Receipt {
	return Receipt{Package: pkg.Name, Backend: manifest.BackendGitClone, Version: pkg.Ref, Source: pkg.URL}
}

// GitCloneDirtyError is returned by Update when the clone has uncommitted
// changes to tracked files: updating would discard them, so dotf refuses.
type GitCloneDirtyError struct {
	Package string
	Dest    string
}

// Error implements the error interface.
func (e *GitCloneDirtyError) Error() string {
	return fmt.Sprintf("git-clone: package %q: %s has local changes; commit or discard them before updating", e.Package, e.Dest)
}

// Update moves an existing clone to the declared url/ref: it fetches the ref
// (the remote's default branch when unset) at depth 1 straight from pkg.URL —
// so a changed url takes effect without rewriting the clone's remotes — resets
// the work tree to it, and re-runs post_install. A clone with uncommitted
// changes to tracked files is refused with *GitCloneDirtyError rather than
// overwritten; untracked files (plugin caches and the like) are kept.
func (b *gitCloneBackend) Update(pkg manifest.Package, _ platform.Info) error {
	dest, err := b.resolveDest(pkg.Dest)
	if err != nil {
		return fmt.Errorf("git-clone: package %q: %w", pkg.Name, err)
	}
	if _, lookErr := b.r.LookPath("git"); lookErr != nil {
		return &GitNotFoundError{Package: pkg.Name}
	}

	ref := pkg.Ref
	if ref == "" {
		ref = "HEAD"
	}
	if strings.HasPrefix(ref, "-") || strings.HasPrefix(pkg.URL, "-") {
		return fmt.Errorf("git-clone: package %q: ref and url must not start with '-'", pkg.Name)
	}

	// dest must be the top of its OWN work tree. `git -C dest` happily walks
	// up to an enclosing repository (a $HOME-rooted dotfiles checkout) when
	// dest lost its .git or is a plain directory, and the reset below would
	// then rewrite that repository instead.
	if err := b.checkOwnWorkTree(pkg, dest); err != nil {
		return err
	}

	out, err := b.r.Output("git", "-C", dest, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return fmt.Errorf("git-clone: package %q: %s is not a git work tree: %w", pkg.Name, dest, err)
	}
	if len(strings.TrimSpace(string(out))) > 0 {
		return &GitCloneDirtyError{Package: pkg.Name, Dest: dest}
	}

	before, _ := b.r.Output("git", "-C", dest, "rev-parse", "HEAD")
	if err := b.r.Run("git", "-C", dest, "fetch", "--depth", "1", pkg.URL, ref); err != nil {
		return fmt.Errorf("git-clone: package %q: fetch %q from %q: %w", pkg.Name, ref, pkg.URL, err)
	}
	if err := b.r.Run("git", "-C", dest, "reset", "--hard", "FETCH_HEAD"); err != nil {
		return fmt.Errorf("git-clone: package %q: check out fetched %q: %w", pkg.Name, ref, err)
	}
	after, _ := b.r.Output("git", "-C", dest, "rev-parse", "HEAD")

	// post_install activates what the clone ships. Skip it only when the
	// checkout did not move AND the receipt says the last activation for this
	// url/ref completed, so an update that changed nothing never repeats a
	// step that is not idempotent, yet a post_install that failed last time
	// (no receipt written) is retried.
	moved := len(before) == 0 || strings.TrimSpace(string(before)) != strings.TrimSpace(string(after))
	activated := b.receipts.state(pkg, receiptPin{Version: pkg.Ref, Source: pkg.URL}, locOwned).State == StateCurrent
	if moved || !activated {
		if err := b.runPostInstall(pkg, dest); err != nil {
			return err
		}
	}
	b.receipts.record(gitCloneReceipt(pkg))
	return nil
}

// checkOwnWorkTree fails unless git reports dest itself as the top level of
// its work tree (after resolving symlinks on both sides).
func (b *gitCloneBackend) checkOwnWorkTree(pkg manifest.Package, dest string) error {
	out, err := b.r.Output("git", "-C", dest, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("git-clone: package %q: %s is not a git work tree: %w", pkg.Name, dest, err)
	}
	top := strings.TrimSpace(string(out))
	want, err := filepath.EvalSymlinks(dest)
	if err != nil {
		return fmt.Errorf("git-clone: package %q: resolve %s: %w", pkg.Name, dest, err)
	}
	if got, err := filepath.EvalSymlinks(top); err == nil {
		top = got
	}
	if filepath.Clean(top) != filepath.Clean(want) {
		return fmt.Errorf("git-clone: package %q: %s is not its own git clone (it belongs to the work tree at %s); remove it and reinstall", pkg.Name, dest, top)
	}
	return nil
}

// state compares the receipt with the declared url/ref. The dest is always
// dotf's own location, so a receipt-less clone there is a dotf install from
// before receipts (unknown) rather than foreign.
func (b *gitCloneBackend) state(pkg manifest.Package, info platform.Info) (PackageState, error) {
	installed, err := b.Installed(pkg, info)
	if err != nil || !installed {
		return PackageState{State: StateMissing}, err
	}
	return b.receipts.state(pkg, receiptPin{Version: pkg.Ref, Source: pkg.URL}, locOwned), nil
}

// Installed reports whether pkg's clone dest already exists on disk. The dest is
// the intrinsic installed-state probe for a git-clone package (no PATH binary,
// no user-declared probe), so a present dest means installed.
func (b *gitCloneBackend) Installed(pkg manifest.Package, _ platform.Info) (bool, error) {
	dest, err := b.resolveDest(pkg.Dest)
	if err != nil {
		return false, fmt.Errorf("git-clone: package %q: %w", pkg.Name, err)
	}
	if _, statErr := os.Stat(dest); statErr != nil {
		return false, nil
	}
	return true, nil
}

// resolveDest joins the $HOME-relative dest onto the resolved home directory,
// re-checking containment at runtime (the same fence validateGitClone enforces
// at load) via containedJoin, so the clone can never land outside $HOME.
func (b *gitCloneBackend) resolveDest(dest string) (string, error) {
	home, err := b.home()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return containedJoin(home, dest)
}

// runPostInstall executes each post_install step from inside the just-cloned
// dest. Every step's Run[0] is resolved RELATIVE TO and contained WITHIN dest
// (containedJoin), so a step can only execute code the clone itself shipped — it
// can never reach a host binary, the repo's bin/install-*.sh, or a shell string.
// This is the fence that keeps git-clone from becoming custom-script v2. The
// exec runs with CWD = dest (via RunDir) because a cloned artifact's own
// installer generally expects to run from the clone root.
func (b *gitCloneBackend) runPostInstall(pkg manifest.Package, dest string) error {
	for _, step := range pkg.PostInstall {
		if len(step.Run) == 0 {
			return fmt.Errorf("git-clone: package %q: post_install step has empty run", pkg.Name)
		}
		exe, err := containedJoin(dest, step.Run[0])
		if err != nil {
			return fmt.Errorf("git-clone: package %q: post_install: %w", pkg.Name, err)
		}
		if err := b.r.RunDir(dest, exe, step.Run[1:]...); err != nil {
			return fmt.Errorf("git-clone: package %q: post_install %q: %w", pkg.Name, exe, err)
		}
	}
	return nil
}

func (b *gitCloneBackend) canAdopt(pkg manifest.Package, _ platform.Info) bool {
	// A receipt for a package with post_install steps also certifies that
	// activation completed (Update skips post_install when HEAD did not move
	// and the receipt is current). Because adopt only inspects the git
	// checkout, packages with post_install steps cannot be safely adopted.
	return pkg.Ref != "" && len(pkg.PostInstall) == 0
}

// adopt verifies that an existing clone is its own clean work tree whose origin
// URL matches pkg.URL and whose HEAD equals the pinned tag refs/tags/<pkg.Ref>.
// On a match it writes the receipt without fetching, resetting, or re-running
// post_install. Packages with post_install steps are rejected so an incomplete
// activation stays retryable on --update.
func (b *gitCloneBackend) adopt(pkg manifest.Package, _ platform.Info) (AdoptResult, error) {
	if pkg.Ref == "" || len(pkg.PostInstall) > 0 {
		return AdoptResult{}, &ActionUnsupportedError{Action: ActionAdopt, Backend: manifest.BackendGitClone, Package: pkg.Name}
	}
	if strings.HasPrefix(pkg.Ref, "-") || strings.HasPrefix(pkg.URL, "-") {
		return AdoptResult{}, fmt.Errorf("git-clone: package %q: ref and url must not start with '-'", pkg.Name)
	}
	dest, err := b.resolveDest(pkg.Dest)
	if err != nil {
		return AdoptResult{}, fmt.Errorf("git-clone: package %q: %w", pkg.Name, err)
	}
	if _, lookErr := b.r.LookPath("git"); lookErr != nil {
		return AdoptResult{}, &GitNotFoundError{Package: pkg.Name}
	}
	if err := b.checkOwnWorkTree(pkg, dest); err != nil {
		return AdoptResult{Status: AdoptMismatch, Reason: err.Error()}, nil
	}
	statusOut, err := b.r.Output("git", "-C", dest, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return AdoptResult{Status: AdoptMismatch, Reason: fmt.Sprintf("%s is not a readable git work tree", dest)}, nil
	}
	if len(strings.TrimSpace(string(statusOut))) > 0 {
		return AdoptResult{Status: AdoptMismatch, Reason: fmt.Sprintf("%s has local changes", dest)}, nil
	}
	remoteOut, err := b.r.Output("git", "-C", dest, "remote", "get-url", "origin")
	if err != nil {
		return AdoptResult{Status: AdoptMismatch, Reason: fmt.Sprintf("%s has no origin remote", dest)}, nil
	}
	gotURL := strings.TrimSuffix(strings.TrimSpace(string(remoteOut)), ".git")
	wantURL := strings.TrimSuffix(strings.TrimSpace(pkg.URL), ".git")
	if gotURL != wantURL {
		return AdoptResult{Status: AdoptMismatch, Reason: fmt.Sprintf("origin URL %q differs from manifest %q", gotURL, wantURL)}, nil
	}
	headOut, err := b.r.Output("git", "-C", dest, "rev-parse", "HEAD")
	if err != nil {
		return AdoptResult{Status: AdoptMismatch, Reason: "could not read clone HEAD"}, nil
	}
	tagOut, err := b.r.Output("git", "-C", dest, "rev-parse", "--verify", "refs/tags/"+pkg.Ref+"^{commit}")
	if err != nil {
		return AdoptResult{Status: AdoptMismatch, Reason: fmt.Sprintf("clone does not have pinned tag %q", pkg.Ref)}, nil
	}
	head, tagCommit := strings.TrimSpace(string(headOut)), strings.TrimSpace(string(tagOut))
	if head == "" || head != tagCommit {
		return AdoptResult{Status: AdoptMismatch, Reason: fmt.Sprintf("clone HEAD does not match pinned tag %q", pkg.Ref)}, nil
	}
	if err := b.receipts.write(gitCloneReceipt(pkg)); err != nil {
		return AdoptResult{}, err
	}
	return AdoptResult{Status: AdoptAdopted}, nil
}

var (
	_ Backend     = (*gitCloneBackend)(nil)
	_ Updater     = (*gitCloneBackend)(nil)
	_ adopter     = (*gitCloneBackend)(nil)
	_ stateProber = (*gitCloneBackend)(nil)
)
