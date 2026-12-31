package gitpin

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Action is what apply does about one listed checkout.
type Action string

// The actions.
const (
	ActionNone    Action = "none"
	ActionInstall Action = "install"
	ActionUpdate  Action = "update" // fast-forward to the pin
	ActionReset   Action = "reset"  // move to the pin, dropping commits it lacks
	ActionFetch   Action = "fetch"  // dry run only: the pin is not local, so the direction is unknown
	ActionKeep    Action = "keep"   // ahead of the pin
	ActionRefuse  Action = "refuse"
)

// ChangesCode reports whether a carries out a change to a checkout.
func (a Action) ChangesCode() bool {
	return a == ActionInstall || a == ActionUpdate || a == ActionReset
}

// PlanResult is the inspected state and planned action for one git-pinned
// checkout.
type PlanResult struct {
	State  State
	Head   string
	Action Action
	Detail string
}

// PlanCheckout inspects dir against url and commit and decides the apply
// action. Unless dryRun, a checkout in StateDiffers fetches the pin and
// re-inspects. With force, StateAhead and StateDiverged become ActionReset.
// exportCmd is named in the StateAhead keep detail (for example
// "dotf omarchy plugins export").
func (g Git) PlanCheckout(dir, url, commit, exportCmd string, force, dryRun bool) PlanResult {
	state, head, err := g.Inspect(dir, url, commit)
	refuse := func(state State, detail string) PlanResult {
		return PlanResult{State: state, Head: head, Action: ActionRefuse, Detail: detail}
	}
	if err != nil {
		return refuse(state, err.Error())
	}
	if state == StateDiffers {
		if dryRun {
			return PlanResult{State: state, Head: head, Action: ActionFetch, Detail: "the pinned commit is not in the checkout; a real run fetches it first"}
		}
		if err := g.FetchPin(dir, commit); err != nil {
			return refuse(state, err.Error())
		}
		if state, head, err = g.Inspect(dir, url, commit); err != nil {
			return refuse(state, err.Error())
		}
	}

	r := PlanResult{State: state, Head: head}
	reset := func() {
		r.Action = ActionReset
		r.Detail = fmt.Sprintf("drops the commits after the pin. HEAD before the reset is %s; to get them back, save any edits you made since, then run `%s`",
			head, ResetCommand(dir, head))
	}
	switch state {
	case StateOK:
		r.Action = ActionNone
	case StateMissing:
		r.Action = ActionInstall
	case StateBehind:
		r.Action = ActionUpdate
	case StateAhead:
		if force {
			reset()
			break
		}
		r.Action = ActionKeep
		r.Detail = fmt.Sprintf("newer than its pin: push any local commits and record it with `%s`, or go back to the pin with --force", exportCmd)
	case StateDiverged:
		if force {
			reset()
			break
		}
		return refuse(state, "has commits the pin lacks, and lacks some the pin has; --force resets it to the pin")
	case StateModified:
		return refuse(state, "has local changes in "+dir)
	case StateWrongURL:
		return refuse(state, "its origin is not the listed URL: "+dir)
	case StateNotGit:
		return refuse(state, "is not a git checkout: "+dir)
	default:
		return refuse(state, fmt.Sprintf("unexpected state %q", state))
	}
	return r
}

// ClearStaging removes hidden staging folders left behind by an interrupted
// install. Failing to is harmless: an install that needs the same name clears
// or reports it.
func ClearStaging(dir, prefix string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), prefix) {
			_ = os.RemoveAll(filepath.Join(dir, ent.Name()))
		}
	}
}

// VerifyHead checks that dir holds the pinned commit.
func (g Git) VerifyHead(dir, commit string) error {
	head, err := g.Run(dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return err
	}
	if head != commit { // the pin names a tag object, for example
		return fmt.Errorf("ended at commit %s instead of the pin %s", head, commit)
	}
	return nil
}

// CheckUnchanged fails when the checkout at dir is no longer in wantState at
// wantHead: the user may have worked in the folder since the plan was made.
func (g Git) CheckUnchanged(dir, url, commit string, wantState State, wantHead string) error {
	state, head, err := g.Inspect(dir, url, commit)
	if err != nil {
		return err
	}
	if state != wantState {
		return fmt.Errorf("changed since the plan was made (was %s, now %s); run apply again", wantState, state)
	}
	// The state alone would miss a commit made since then, which a reset drops.
	if head != wantHead {
		return fmt.Errorf("changed since the plan was made (HEAD was %s, now %s); run apply again", wantHead, head)
	}
	return nil
}

// Install prepares a checkout in stage and renames it into dest only once it
// is at commit and passes VerifyHead (plus verify when non-nil).
func (g Git) Install(dest, stage, url, commit string, verify func(stage string) error) error {
	destDir := filepath.Dir(dest)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	stageDir := filepath.Dir(stage)
	if stageDir != destDir {
		if err := os.MkdirAll(stageDir, 0o755); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(stage); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if _, err := g.Run(stageDir, "clone", "--quiet", "--", url, stage); err != nil {
		return err
	}
	if !g.HasCommit(stage, commit) {
		if err := g.FetchPin(stage, commit); err != nil {
			return err
		}
	}
	// A reset, not a checkout: it moves the branch, so the checkout stays on
	// one and Omarchy's own update command keeps working.
	if _, err := g.Run(stage, "reset", "--quiet", "--hard", commit); err != nil {
		return err
	}
	if err := g.VerifyHead(stage, commit); err != nil {
		return err
	}
	if verify != nil {
		if err := verify(stage); err != nil {
			return err
		}
	}
	// os.Rename refuses to replace a folder, even an empty one, that turned up
	// during the clone.
	return os.Rename(stage, dest)
}

// MoveOpts describes moving an existing clean checkout from its planned state
// and HEAD to a pinned commit.
type MoveOpts struct {
	Dir    string
	URL    string
	Commit string
	State  State
	Head   string
	Action Action // ActionUpdate (ff-only merge) or ActionReset (hard reset)
	// Verify, when non-nil, validates the checkout at Commit after VerifyHead
	// succeeds. If Verify fails while the checkout is still clean at Commit,
	// MoveToPin rolls back to Head.
	Verify func(dir string) error
}

// MoveToPin takes an existing clean checkout from opts.Head to opts.Commit,
// and rolls back to opts.Head if opts.Verify rejects the code while the
// checkout is still clean. changed reports whether the checkout's code is, or
// may be, different afterwards.
func (g Git) MoveToPin(opts MoveOpts) (changed bool, err error) {
	if opts.Action != ActionUpdate && opts.Action != ActionReset {
		return false, fmt.Errorf("unexpected move action %q", opts.Action)
	}
	dir, head, commit := opts.Dir, opts.Head, opts.Commit
	// A tag object resolves to another commit, so HEAD could never be the pin.
	if target, err := g.Run(dir, "rev-parse", "--verify", commit+"^{commit}"); err != nil {
		return false, err
	} else if target != commit {
		return false, fmt.Errorf("the pin %s is not a commit but names %s; left alone", commit, target)
	}
	if err := g.CheckOverwrites(dir, head, commit); err != nil {
		return false, err
	}
	// Last, so that work saved during the checks above is seen too.
	if err := g.CheckUnchanged(dir, opts.URL, commit, opts.State, head); err != nil {
		return false, err
	}
	if opts.Action == ActionUpdate {
		_, err = g.Run(dir, "merge", "--quiet", "--ff-only", commit)
	} else {
		_, err = g.Run(dir, "reset", "--quiet", "--hard", commit)
	}
	if err != nil {
		err = fmt.Errorf("could not move %s to its pin: %w", dir, err)
		// git can stop partway, with HEAD unmoved but some files already new.
		if state, now, inspectErr := g.Inspect(dir, opts.URL, commit); inspectErr == nil && state == opts.State && now == head {
			return false, err
		}
		// Not undone here: the move may have failed because the user just
		// saved an edit, which a hard reset would destroy.
		return true, fmt.Errorf("%w\n%s may be half updated. %s. Delete new files the update left behind, then apply again",
			err, dir, RecoverySteps(dir, head))
	}
	err = g.VerifyHead(dir, commit)
	if err == nil && opts.Verify != nil {
		err = opts.Verify(dir)
	}
	if err == nil {
		return true, nil
	}
	if opts.Verify == nil {
		return true, err
	}
	// Validation takes a while; going back must not drop work saved meanwhile.
	if state, _, inspectErr := g.Inspect(dir, opts.URL, commit); inspectErr != nil || state != StateOK {
		return true, fmt.Errorf("%w\n%s changed during the update, so it was left as it is, with unvalidated code. %s",
			err, dir, RecoverySteps(dir, head))
	}
	if _, undoErr := g.Run(dir, "reset", "--quiet", "--hard", head); undoErr != nil {
		return true, fmt.Errorf("%w; going back to %s failed too (%w), so unvalidated code is in %s", err, head, undoErr, dir)
	}
	return false, fmt.Errorf("%w; went back to %s", err, head)
}
