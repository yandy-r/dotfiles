package omarchyplugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yandy-r/dotfiles/internal/gitpin"
)

// stagePrefix names the hidden folders installs are prepared in. They sit in
// the plugins folder so the final rename stays on one filesystem; the shell
// ignores hidden entries there.
const stagePrefix = ".dotf-stage-"

// The shell scans its plugins in the background, so results are polled for.
const (
	livePolls    = 40
	liveInterval = 50 * time.Millisecond
)

// Action is what apply does about one listed plugin.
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

// Step is what apply will do about one listed plugin.
type Step struct {
	Plugin Plugin `json:"plugin"`
	State  State  `json:"state"` // empty when the checkout could not be inspected
	// Head is the checkout's commit when the plan was made, when there is a
	// usable checkout. Apply refuses to move a checkout that has left it.
	Head   string `json:"head,omitempty"`
	Action Action `json:"action"`
	Enable bool   `json:"enable"` // will be enabled if it ends at its pin
	Detail string `json:"detail,omitempty"`
}

// Plan is one step per listed plugin, in list order.
type Plan struct {
	Steps        []Step
	ShellRunning bool
}

// NeedsConfirm reports whether applying the plan installs, changes or turns on
// any plugin.
func (p Plan) NeedsConfirm() bool {
	return slices.ContainsFunc(p.Steps, func(s Step) bool {
		return s.Enable || s.Action.ChangesCode()
	})
}

// Outcome is what Apply did about one step.
type Outcome struct {
	ID string `json:"id"`
	// Action is what was done: an install or update that failed and was undone
	// is "none" with Error set.
	Action  Action `json:"action"`
	Enabled bool   `json:"enabled_now"`
	Warning string `json:"warning,omitempty"`
	Error   string `json:"error,omitempty"`
}

func (o *Outcome) warn(msg string) {
	if o.Warning != "" {
		o.Warning += "; "
	}
	o.Warning += msg
}

// Plan works out what Apply would do. With force, a checkout ahead of its pin
// or diverged from it is reset to the pin. It changes no plugin, but unless
// dryRun it fetches a pin that is not in a checkout yet. It fails only when the
// list is missing or invalid; a plugin it cannot read becomes a refused step.
func (e *Engine) Plan(force, dryRun bool) (Plan, error) {
	l, exists, err := LoadList(e.ListPath, e.CheckURL)
	if err != nil {
		return Plan{}, err
	}
	if !exists {
		return Plan{}, fmt.Errorf("no plugin list at %s; create it with `dotf omarchy plugins export` on a host that has the plugins", e.ListPath)
	}
	live, running := e.live()
	plan := Plan{Steps: make([]Step, 0, len(l.Plugins)), ShellRunning: running}
	for _, p := range l.Plugins {
		s := e.planStep(p, force, dryRun)
		if p.Enabled && running && !live[p.ID].Enabled {
			switch s.Action {
			case ActionKeep:
				s.Detail += "; it is not enabled, because it is not at its pin"
			case ActionRefuse:
			default:
				s.Enable = true
			}
		}
		plan.Steps = append(plan.Steps, s)
	}
	return plan, nil
}

// planStep decides the action for one plugin, leaving Enable to Plan.
func (e *Engine) planStep(p Plugin, force, dryRun bool) Step {
	r := e.g().PlanCheckout(filepath.Join(e.PluginsDir, p.ID), p.URL, p.Commit, "dotf omarchy plugins export", force, dryRun)
	s := Step{Plugin: p, State: r.State, Head: r.Head, Action: r.Action, Detail: r.Detail}
	if s.Action == ActionInstall {
		if err := e.checkSoleID(p.ID); err != nil {
			s.Action, s.Detail = ActionRefuse, err.Error()
		}
	}
	return s
}

// Apply carries out a plan and returns one outcome per step, in order. One
// plugin's failure does not stop the others. All code changes come first, then
// the shell picks them up, then plugins are enabled in list order, so a widget
// placed after another listed one finds it on the bar.
func (e *Engine) Apply(p Plan) []Outcome {
	gitpin.ClearStaging(e.PluginsDir, stagePrefix)
	out := make([]Outcome, len(p.Steps))
	atPin := make([]bool, len(p.Steps))
	for i, s := range p.Steps {
		o := &out[i]
		*o = Outcome{ID: s.Plugin.ID, Action: ActionNone}
		switch s.Action {
		case ActionNone:
			atPin[i] = true
		case ActionInstall, ActionUpdate, ActionReset:
			changed, err := e.changeCode(s)
			if changed {
				o.Action = s.Action
			}
			if err != nil {
				o.Error = err.Error()
			}
			atPin[i] = err == nil
		case ActionKeep:
			o.Action = ActionKeep
			o.warn(s.Detail)
		case ActionRefuse:
			o.Action = ActionRefuse
			o.Error = s.Detail
		default: // ActionFetch: a dry-run plan was never resolved
			o.Action = ActionRefuse
			o.Error = fmt.Sprintf("cannot apply the action %q from a dry run", s.Action)
		}
	}

	if !p.ShellRunning {
		for i, s := range p.Steps {
			if s.Plugin.Enabled && atPin[i] {
				out[i].warn("not enabled by this run: the Omarchy shell is not running; run apply again in the desktop session")
			}
		}
		return out
	}
	e.refreshShell(out, atPin)
	e.enableAll(p.Steps, out, atPin)
	return out
}

// changeCode installs, updates or resets one plugin. changed reports whether
// the plugin's code is, or may be, different afterwards; with an error it means
// that the change stopped partway or could not be undone.
func (e *Engine) changeCode(s Step) (changed bool, err error) {
	p := s.Plugin
	dir := filepath.Join(e.PluginsDir, p.ID)
	verify := func(d string) error { return e.validatePlugin(d, p.ID) }
	if s.Action != ActionInstall {
		return e.g().MoveToPin(gitpin.MoveOpts{
			Dir: dir, URL: p.URL, Commit: p.Commit,
			State: s.State, Head: s.Head, Action: s.Action, Verify: verify,
		})
	}
	if err := e.g().CheckUnchanged(dir, p.URL, p.Commit, s.State, s.Head); err != nil {
		return false, err
	}
	if err := e.checkSoleID(p.ID); err != nil {
		return false, err
	}
	stage := filepath.Join(e.PluginsDir, stagePrefix+p.ID)
	err = e.g().Install(dir, stage, p.URL, p.Commit, verify)
	return err == nil, err
}

// validatePlugin checks that Omarchy accepts dir and that its manifest id
// matches id.
func (e *Engine) validatePlugin(dir, id string) error {
	if err := e.omarchy("omarchy", "plugin", "validate", dir); err != nil {
		return err
	}
	got, err := readManifestID(dir)
	if err != nil {
		return fmt.Errorf("read the manifest: %w", err)
	}
	if got != id {
		return fmt.Errorf("its manifest has the id %q, not the listed %q", got, id)
	}
	return nil
}

// checkSoleID refuses an id that another folder already provides. Omarchy knows
// plugins by manifest id, not by folder, so with two it may run the code that
// is not at the pin. It looks where Omarchy does: every visible folder in the
// plugins folder, through symlinks.
func (e *Engine) checkSoleID(id string) error {
	entries, err := os.ReadDir(e.PluginsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if ent.Name() == id || strings.HasPrefix(ent.Name(), ".") {
			continue
		}
		dir := filepath.Join(e.PluginsDir, ent.Name())
		// An entry without a readable manifest is not a plugin to Omarchy either.
		if other, err := readManifestID(dir); err == nil && other == id {
			return fmt.Errorf("the plugin id %s is already used by %s; keep only one of them", id, dir)
		}
	}
	return nil
}

// refreshShell tells the shell about changed code: a rescan adds new plugins
// in place, and only updated ones need the reload that rebuilds them all.
func (e *Engine) refreshShell(out []Outcome, atPin []bool) {
	tell := func(method string, actions ...Action) {
		var affected []*Outcome
		for i := range out {
			if atPin[i] && slices.Contains(actions, out[i].Action) {
				affected = append(affected, &out[i])
			}
		}
		if len(affected) == 0 {
			return
		}
		if err := e.omarchy("omarchy-shell", "shell", method); err != nil {
			for _, o := range affected {
				o.warn("the running shell may not have picked it up: " + err.Error())
			}
		}
	}
	tell("rescanPlugins", ActionInstall)
	tell("reloadPlugins", ActionUpdate, ActionReset)
}

// enableAll turns on every planned plugin that is at its pin, in list order.
func (e *Engine) enableAll(steps []Step, out []Outcome, atPin []bool) {
	var pending []int
	kinds := map[int][]string{}
	for i, s := range steps {
		if !s.Enable || !atPin[i] {
			continue
		}
		if err := e.checkSoleID(s.Plugin.ID); err != nil {
			out[i].Error = "not enabled: " + err.Error()
			continue
		}
		if s.Action == ActionNone {
			// This run has not validated it, and time has passed since the plan.
			if err := e.recheck(s.Plugin); err != nil {
				out[i].Error = "not enabled: " + err.Error()
				continue
			}
		}
		// From the manifest, not the shell: after an update the shell reports
		// the old version's kinds until its rescan ends.
		k, err := readManifestKinds(filepath.Join(e.PluginsDir, s.Plugin.ID))
		if err != nil {
			out[i].Error = "not enabled: read the manifest: " + err.Error()
			continue
		}
		kinds[i] = k
		pending = append(pending, i)
	}
	if len(pending) == 0 {
		return
	}

	// Matching kinds show that the shell has read the new manifest. If it never
	// does, a plugin it knows is still enabled below.
	live, running := e.waitLive(func(m map[string]livePlugin) bool {
		return !slices.ContainsFunc(pending, func(i int) bool {
			lp, known := m[steps[i].Plugin.ID]
			return !known || !slices.Equal(lp.Kinds, kinds[i])
		})
	})
	for _, i := range pending {
		p, o := steps[i].Plugin, &out[i]
		lp, known := live[p.ID]
		switch {
		case !running:
			o.warn("not enabled: the Omarchy shell stopped answering; run apply again")
			continue
		case !known:
			o.Error = "not enabled: not found by the shell; run `omarchy-shell shell rescanPlugins`, then apply again"
			continue
		case lp.Enabled: // shell.json already had a place for it
			continue
		}
		// The wait and the plugins before this one took time.
		if err := e.checkAtPin(p); err != nil {
			o.Error = "not enabled: " + err.Error()
			continue
		}
		if err := e.enable(p, kinds[i]); err != nil {
			o.Error = "not enabled: " + err.Error()
			continue
		}
		// `omarchy bar put` also succeeds when the shell never answered it.
		after, ok := e.waitLive(func(m map[string]livePlugin) bool { return m[p.ID].Enabled })
		if !ok || !after[p.ID].Enabled {
			o.Error = "not enabled: Omarchy accepted the request, but the shell reports it still off"
			continue
		}
		o.Enabled = true
	}
}

// readManifestKinds reads the plugin kinds from dir/manifest.json.
func readManifestKinds(dir string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var m struct {
		Kinds []string `json:"kinds"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return m.Kinds, nil
}

// recheck confirms that a plugin that needed no change is still clean, at its
// pin and valid.
func (e *Engine) recheck(p Plugin) error {
	if err := e.checkAtPin(p); err != nil {
		return err
	}
	dir := filepath.Join(e.PluginsDir, p.ID)
	if err := e.g().VerifyHead(dir, p.Commit); err != nil {
		return err
	}
	return e.validatePlugin(dir, p.ID)
}

// checkAtPin confirms that a plugin is still clean and at its pin.
func (e *Engine) checkAtPin(p Plugin) error {
	state, _, err := e.inspect(p)
	if err != nil {
		return err
	}
	if state != StateOK {
		return fmt.Errorf("changed since the plan was made (now %s); run apply again", state)
	}
	return nil
}

// enable turns one plugin on. `bar put` leaves a widget that is already on the
// bar where it is, and falls back to the section when the neighbour is gone. A
// section without a neighbour means first in it; Omarchy needs the index for
// that, because a section alone means its usual spot there. A plugin that is a
// whole bar takes no place in one.
func (e *Engine) enable(p Plugin, kinds []string) error {
	if !slices.Contains(kinds, "bar-widget") || slices.Contains(kinds, "bar") {
		return e.omarchy("omarchy", "plugin", "enable", p.ID)
	}
	args := []string{"bar", "put", p.ID}
	if p.Section != "" {
		args = append(args, "--section", p.Section)
		if p.After == "" {
			args = append(args, "--index", "0")
		}
	}
	if p.After != "" {
		args = append(args, "--after", p.After)
	}
	return e.omarchy("omarchy", args...)
}

// waitLive polls the shell until done accepts its plugins, or gives up and
// returns the last answer. It reports false when that last poll got none.
func (e *Engine) waitLive(done func(map[string]livePlugin) bool) (map[string]livePlugin, bool) {
	for n := 1; ; n++ {
		live, running := e.live()
		if running && done(live) || n == livePolls {
			return live, running
		}
		e.Sleep(liveInterval)
	}
}
