package omarchythemes

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/yandy-r/dotfiles/internal/gitpin"
)

// Action is what apply does about one listed theme.
type Action = gitpin.Action

// The actions.
const (
	ActionNone    = gitpin.ActionNone
	ActionInstall = gitpin.ActionInstall
	ActionUpdate  = gitpin.ActionUpdate // fast-forward to the pin
	ActionReset   = gitpin.ActionReset  // move to the pin, dropping commits it lacks
	ActionFetch   = gitpin.ActionFetch  // dry run only: the pin is not local, so the direction is unknown
	ActionKeep    = gitpin.ActionKeep   // ahead of the pin
	ActionRefuse  = gitpin.ActionRefuse
)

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
	return slices.ContainsFunc(p.Steps, func(s Step) bool { return s.Action.ChangesCode() })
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
		if s, ok := stepOf(here); ok && here != "" && s.Action.ChangesCode() {
			cs.Name, cs.Action = here, CurrentRefresh
			cs.Detail = "the theme in use changes, so Omarchy restages it with `omarchy theme refresh`"
		}
		return cs
	}

	if s, ok := stepOf(here); ok && here != "" && s.Action.ChangesCode() {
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
	if t.Builtin {
		state, _, err := e.inspect(t)
		switch {
		case err != nil:
			return Step{Theme: t, State: state, Action: ActionRefuse, Detail: err.Error()}
		case state == StateOK:
			return Step{Theme: t, State: state, Action: ActionNone}
		case state == StateShadowed:
			return Step{Theme: t, State: state, Action: ActionRefuse, Detail: "the folder " + dir + " hides the built-in theme " + t.Name + ": Omarchy would use it instead; rename or remove it"}
		case state == StateUnavailable:
			return Step{Theme: t, State: state, Action: ActionRefuse, Detail: "this Omarchy has no built-in theme " + t.Name + "; update Omarchy with `omarchy update`"}
		default:
			return Step{Theme: t, State: state, Action: ActionRefuse, Detail: fmt.Sprintf("unexpected state %q", state)}
		}
	}
	r := e.g().PlanCheckout(dir, t.URL, t.Commit, "dotf omarchy themes export", force, dryRun)
	return Step{Theme: t, State: r.State, Head: r.Head, Action: r.Action, Detail: r.Detail}
}

// Apply carries out a plan and returns one outcome per step, in order, and
// what happened to the theme in use. One theme's failure does not stop the
// others. All checkout changes come first, then the current theme.
func (e *Engine) Apply(p Plan) ([]Outcome, CurrentOutcome) {
	gitpin.ClearStaging(e.StageDir, stagePrefix)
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

// changeCode installs, updates or resets one theme. changed reports whether
// the checkout is, or may be, different afterwards.
func (e *Engine) changeCode(s Step) (changed bool, err error) {
	t := s.Theme
	dir := e.themeDir(t.Name)
	if s.Action != ActionInstall {
		return e.g().MoveToPin(gitpin.MoveOpts{
			Dir: dir, URL: t.URL, Commit: t.Commit,
			State: s.State, Head: s.Head, Action: s.Action,
		})
	}
	if err := e.g().CheckUnchanged(dir, t.URL, t.Commit, s.State, s.Head); err != nil {
		return false, err
	}
	stage := filepath.Join(e.StageDir, stagePrefix+t.Name)
	err = e.g().Install(dir, stage, t.URL, t.Commit, nil)
	return err == nil, err
}
