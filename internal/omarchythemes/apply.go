package omarchythemes

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yandy-r/dotfiles/internal/gitpin"
)

// Action is what apply does about one listed theme.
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

// changesCode reports whether a carries out a change to a checkout.
func (a Action) changesCode() bool {
	return a == ActionInstall || a == ActionUpdate || a == ActionReset
}

// CurrentAction is what apply does about the theme in use.
type CurrentAction string

// The current-theme actions.
const (
	CurrentNone CurrentAction = "none"
	// CurrentRefresh restages the theme in use after its checkout changed.
	CurrentRefresh CurrentAction = "refresh"
	// CurrentSet switches to the listed current theme (--set-current).
	CurrentSet CurrentAction = "set"
	// CurrentSkip leaves a different theme in use.
	CurrentSkip CurrentAction = "skip"
)

// Step is what apply will do about one listed theme.
type Step struct {
	Theme Theme `json:"theme"`
	State State `json:"state"` // empty when the checkout could not be inspected
	// Head is the checkout's commit when the plan was made, when there is a
	// usable checkout. Apply refuses to move a checkout that has left it.
	Head   string `json:"head,omitempty"`
	Action Action `json:"action"`
	Detail string `json:"detail,omitempty"`
}

// CurrentStep is what apply will do about the theme in use.
type CurrentStep struct {
	// Name is the theme it is about: the one in use for refresh, otherwise the
	// listed current theme (empty when the list has none).
	Name   string        `json:"name,omitempty"`
	Here   string        `json:"here"`
	Action CurrentAction `json:"action"`
	// RefreshHere is set when the theme in use is not the one the step is
	// about (skip or set) but its checkout changes: if it is still in use
	// afterwards, it is refreshed too.
	RefreshHere bool   `json:"refresh_here,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

// Plan is one step per listed theme, in list order, and the current step.
type Plan struct {
	Steps   []Step
	Current CurrentStep
}

// NeedsConfirm reports whether applying the plan changes a theme or the
// desktop.
func (p Plan) NeedsConfirm() bool {
	if p.Current.Action == CurrentSet || p.Current.Action == CurrentRefresh || p.Current.RefreshHere {
		return true
	}
	return slices.ContainsFunc(p.Steps, func(s Step) bool { return s.Action.changesCode() })
}

// Outcome is what Apply did about one step.
type Outcome struct {
	Name string `json:"name"`
	// Action is what was done: an install or update that failed is "none" with
	// Error set, unless the checkout may have changed.
	Action  Action `json:"action"`
	Warning string `json:"warning,omitempty"`
	Error   string `json:"error,omitempty"`
}

// CurrentOutcome is what Apply did about the theme in use.
type CurrentOutcome struct {
	Name   string        `json:"name,omitempty"`
	Action CurrentAction `json:"action"`
	// Refreshed is the theme in use that was refreshed alongside a skip or a
	// failed switch (see CurrentStep.RefreshHere).
	Refreshed string `json:"refreshed,omitempty"`
	Warning   string `json:"warning,omitempty"`
	Error     string `json:"error,omitempty"`
}

func (o *CurrentOutcome) warn(msg string) {
	if o.Warning != "" {
		o.Warning += "; "
	}
	o.Warning += msg
}

// Plan works out what Apply would do. With force, a checkout ahead of its pin
// or diverged from it is reset to the pin; with setCurrent, the listed current
// theme is switched to. It changes no theme, but unless dryRun it fetches a pin
// that is not in a checkout yet. It fails only when the list is missing or
// invalid or the current theme cannot be read; a theme it cannot read becomes a
// refused step.
func (e *Engine) Plan(force, dryRun, setCurrent bool) (Plan, error) {
	l, exists, err := LoadList(e.ListPath, e.CheckURL)
	if err != nil {
		return Plan{}, err
	}
	if !exists {
		return Plan{}, fmt.Errorf("no theme list at %s; create it with `dotf omarchy themes export` on a host that has the themes", e.ListPath)
	}
	here, err := e.currentHere()
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{Steps: make([]Step, 0, len(l.Themes))}
	for _, t := range l.Themes {
		plan.Steps = append(plan.Steps, e.planStep(t, force, dryRun))
	}
	plan.Current = planCurrent(l.Current, here, plan.Steps, setCurrent)
	return plan, nil
}

// planCurrent decides what happens to the theme in use.
func planCurrent(listed, here string, steps []Step, setCurrent bool) CurrentStep {
	cs := CurrentStep{Name: listed, Here: here, Action: CurrentNone}
	stepOf := func(name string) (Step, bool) {
		i := slices.IndexFunc(steps, func(s Step) bool { return s.Theme.Name == name })
		if i < 0 {
			return Step{}, false
		}
		return steps[i], true
	}
	if listed == "" || listed == here {
		if s, ok := stepOf(here); ok && here != "" && s.Action.changesCode() {
			cs.Name, cs.Action = here, CurrentRefresh
			cs.Detail = "the theme in use changes, so Omarchy restages it with `omarchy theme refresh`"
		}
		return cs
	}

	if s, ok := stepOf(here); ok && here != "" && s.Action.changesCode() {
		cs.RefreshHere = true
	}
	if !setCurrent {
		cs.Action = CurrentSkip
		cs.Detail = fmt.Sprintf("the list's current theme is %s; this host keeps %s. Pass --set-current to switch", listed, inUse(here))
		return cs
	}
	s, _ := stepOf(listed) // ParseList guarantees it is listed
	switch s.Action {
	case ActionKeep, ActionRefuse:
		cs.Action = CurrentSkip
		cs.Detail = fmt.Sprintf("not switching to %s: it will not be at its pin", listed)
	default:
		cs.Action = CurrentSet
		cs.Detail = fmt.Sprintf("switches the desktop from %s to %s", inUse(here), listed)
	}
	return cs
}

func inUse(here string) string {
	if here == "" {
		return "no recorded theme"
	}
	return here
}

// planStep decides the action for one theme.
func (e *Engine) planStep(t Theme, force, dryRun bool) Step {
	dir := e.themeDir(t.Name)
	state, head, err := e.inspect(t)
	refuse := func(state State, detail string) Step {
		return Step{Theme: t, State: state, Head: head, Action: ActionRefuse, Detail: detail}
	}
	if err != nil {
		return refuse(state, err.Error())
	}
	if state == StateDiffers {
		if dryRun {
			return Step{Theme: t, State: state, Head: head, Action: ActionFetch, Detail: "the pinned commit is not in the checkout; a real run fetches it first"}
		}
		if err := e.g().FetchPin(dir, t.Commit); err != nil {
			return refuse(state, err.Error())
		}
		if state, head, err = e.inspect(t); err != nil {
			return refuse(state, err.Error())
		}
	}

	s := Step{Theme: t, State: state, Head: head}
	reset := func() {
		s.Action = ActionReset
		s.Detail = fmt.Sprintf("drops the commits after the pin. HEAD before the reset is %s; to get them back, save any edits you made since, then run `%s`",
			head, gitpin.ResetCommand(dir, head))
	}
	switch state {
	case StateOK:
		s.Action = ActionNone
	case StateMissing:
		s.Action = ActionInstall
	case StateBehind:
		s.Action = ActionUpdate
	case StateAhead:
		if force {
			reset()
			break
		}
		s.Action = ActionKeep
		s.Detail = "newer than its pin: push any local commits and record it with `dotf omarchy themes export`, or go back to the pin with --force"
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
	case StateShadowed:
		return refuse(state, "the folder "+dir+" hides the built-in theme "+t.Name+": Omarchy would use it instead; rename or remove it")
	case StateUnavailable:
		return refuse(state, "this Omarchy has no built-in theme "+t.Name+"; update Omarchy with `omarchy update`")
	default:
		return refuse(state, fmt.Sprintf("unexpected state %q", state))
	}
	return s
}

// Apply carries out a plan and returns one outcome per step, in order, and
// what happened to the theme in use. One theme's failure does not stop the
// others. All checkout changes come first, then the current theme.
func (e *Engine) Apply(p Plan) ([]Outcome, CurrentOutcome) {
	e.clearStaging()
	out := make([]Outcome, len(p.Steps))
	atPin := make(map[string]bool, len(p.Steps))
	changed := make(map[string]bool, len(p.Steps))
	for i, s := range p.Steps {
		o := &out[i]
		*o = Outcome{Name: s.Theme.Name, Action: ActionNone}
		switch s.Action {
		case ActionNone:
			atPin[s.Theme.Name] = true
		case ActionInstall, ActionUpdate, ActionReset:
			did, err := e.changeCode(s)
			if did {
				o.Action = s.Action
				changed[s.Theme.Name] = true
			}
			if err != nil {
				o.Error = err.Error()
			}
			atPin[s.Theme.Name] = err == nil
		case ActionKeep:
			o.Action = ActionKeep
			o.Warning = s.Detail
		case ActionRefuse:
			o.Action = ActionRefuse
			o.Error = s.Detail
		default: // ActionFetch: a dry-run plan was never resolved
			o.Action = ActionRefuse
			o.Error = fmt.Sprintf("cannot apply the action %q from a dry run", s.Action)
		}
	}
	return out, e.applyCurrent(p, atPin, changed)
}

// applyCurrent refreshes or switches the theme in use, as planned.
func (e *Engine) applyCurrent(p Plan, atPin, changed map[string]bool) CurrentOutcome {
	cs := p.Current
	co := CurrentOutcome{Name: cs.Name, Action: CurrentNone}
	switch cs.Action {
	case CurrentRefresh:
		if e.refresh(&co, cs.Name, atPin, changed) {
			co.Action = CurrentRefresh
		}
		return co
	case CurrentSet:
		switch {
		case !atPin[cs.Name]:
			co.Error = fmt.Sprintf("not switched to %s: it is not at its pin", cs.Name)
		default:
			if err := e.checkAtPin(cs.Name, p.Steps); err != nil {
				co.Error = fmt.Sprintf("not switched to %s: %v", cs.Name, err)
			} else if err := e.omarchy("theme", "set", cs.Name); err != nil {
				co.Error = fmt.Sprintf("could not switch to %s: %v", cs.Name, err)
			} else {
				co.Action = CurrentSet
				return co // the theme in use is now another one
			}
		}
	case CurrentSkip:
		co.Action = CurrentSkip
		co.warn(cs.Detail)
	}
	// No switch happened, so the theme in use stays; refresh it if it changed.
	if cs.RefreshHere && e.refresh(&co, cs.Here, atPin, changed) {
		co.Refreshed = cs.Here
	}
	return co
}

// refresh restages the theme in use, name, when this run changed its
// checkout and left it at its pin: restaging a half-updated checkout would
// show broken files. A failure is a warning: the checkout itself is right.
func (e *Engine) refresh(co *CurrentOutcome, name string, atPin, changed map[string]bool) bool {
	if !changed[name] || !atPin[name] {
		return false
	}
	if err := e.omarchy("theme", "refresh"); err != nil {
		co.warn("the theme in use (" + name + ") changed, but Omarchy could not restage it (" + err.Error() + "); run `omarchy theme refresh` in the desktop session")
		return false
	}
	return true
}

// checkAtPin confirms, just before a switch, that the named theme is still as
// listed: time has passed since the plan.
func (e *Engine) checkAtPin(name string, steps []Step) error {
	i := slices.IndexFunc(steps, func(s Step) bool { return s.Theme.Name == name })
	if i < 0 {
		return fmt.Errorf("%s is not listed", name)
	}
	state, _, err := e.inspect(steps[i].Theme)
	if err != nil {
		return err
	}
	if state != StateOK {
		return fmt.Errorf("changed since the plan was made (now %s); run apply again", state)
	}
	return nil
}

// clearStaging removes what an interrupted install left behind. Failing to is
// harmless: an install that needs the same folder clears it again.
func (e *Engine) clearStaging() {
	entries, err := os.ReadDir(e.StageDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), stagePrefix) {
			_ = os.RemoveAll(filepath.Join(e.StageDir, ent.Name()))
		}
	}
}

// changeCode installs, updates or resets one theme. changed reports whether
// the checkout is, or may be, different afterwards.
func (e *Engine) changeCode(s Step) (changed bool, err error) {
	if s.Action != ActionInstall {
		return e.moveToPin(s)
	}
	if err := e.checkUnchanged(s); err != nil {
		return false, err
	}
	err = e.install(s.Theme)
	return err == nil, err
}

// checkUnchanged fails when the theme is no longer as the plan found it: the
// user may have worked in the folder since.
func (e *Engine) checkUnchanged(s Step) error {
	state, head, err := e.inspect(s.Theme)
	if err != nil {
		return err
	}
	if state != s.State {
		return fmt.Errorf("changed since the plan was made (was %s, now %s); run apply again", s.State, state)
	}
	// The state alone would miss a commit made since then, which a reset drops.
	if head != s.Head {
		return fmt.Errorf("changed since the plan was made (HEAD was %s, now %s); run apply again", s.Head, head)
	}
	return nil
}

// install prepares the theme in a staging folder outside the themes folder
// and renames it into place only once it is at the pin.
func (e *Engine) install(t Theme) error {
	if err := os.MkdirAll(e.ThemesDir, 0o755); err != nil {
		return err
	}
	stage := filepath.Join(e.StageDir, stagePrefix+t.Name)
	if err := os.RemoveAll(stage); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if _, err := e.git(e.StageDir, "clone", "--quiet", "--", t.URL, stage); err != nil {
		return err
	}
	if !e.g().HasCommit(stage, t.Commit) {
		if err := e.g().FetchPin(stage, t.Commit); err != nil {
			return err
		}
	}
	// A reset, not a checkout: it moves the branch, so the theme stays on one
	// and `omarchy theme update` keeps working.
	if _, err := e.git(stage, "reset", "--quiet", "--hard", t.Commit); err != nil {
		return err
	}
	if err := e.verifyHead(stage, t); err != nil {
		return err
	}
	// os.Rename refuses to replace a folder, even an empty one, that turned up
	// during the clone.
	return os.Rename(stage, e.themeDir(t.Name))
}

// moveToPin takes an existing clean checkout from the planned HEAD to the pin.
func (e *Engine) moveToPin(s Step) (changed bool, err error) {
	t, head := s.Theme, s.Head
	dir := e.themeDir(t.Name)
	// A tag object resolves to another commit, so HEAD could never be the pin.
	if target, err := e.git(dir, "rev-parse", "--verify", t.Commit+"^{commit}"); err != nil {
		return false, err
	} else if target != t.Commit {
		return false, fmt.Errorf("the pin %s is not a commit but names %s; left alone", t.Commit, target)
	}
	if err := e.g().CheckOverwrites(dir, head, t.Commit); err != nil {
		return false, err
	}
	// Last, so that work saved during the checks above is seen too.
	if err := e.checkUnchanged(s); err != nil {
		return false, err
	}
	if s.Action == ActionUpdate {
		_, err = e.git(dir, "merge", "--quiet", "--ff-only", t.Commit)
	} else {
		_, err = e.git(dir, "reset", "--quiet", "--hard", t.Commit)
	}
	if err != nil {
		err = fmt.Errorf("could not move %s to its pin: %w", dir, err)
		// git can stop partway, with HEAD unmoved but some files already new.
		if state, now, inspectErr := e.inspect(t); inspectErr == nil && state == s.State && now == head {
			return false, err
		}
		// Not undone here: the move may have failed because the user just
		// saved an edit, which a hard reset would destroy.
		return true, fmt.Errorf("%w\n%s may be half updated. %s. Delete new files the update left behind, then apply again",
			err, dir, gitpin.RecoverySteps(dir, head))
	}
	return true, e.verifyHead(dir, t)
}

// verifyHead checks that dir holds the pinned commit.
func (e *Engine) verifyHead(dir string, t Theme) error {
	head, err := e.git(dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return err
	}
	if head != t.Commit {
		return fmt.Errorf("ended at commit %s instead of the pin %s", head, t.Commit)
	}
	return nil
}
