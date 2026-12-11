package omarchyplugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yandy-r/dotfiles/internal/rc"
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
		return s.Enable || s.Action == ActionInstall || s.Action == ActionUpdate || s.Action == ActionReset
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
	dir := filepath.Join(e.PluginsDir, p.ID)
	state, head, err := e.inspect(p)
	refuse := func(state State, detail string) Step {
		return Step{Plugin: p, State: state, Head: head, Action: ActionRefuse, Detail: detail}
	}
	if err != nil {
		return refuse(state, err.Error())
	}
	if state == StateDiffers {
		if dryRun {
			return Step{Plugin: p, State: state, Head: head, Action: ActionFetch, Detail: "the pinned commit is not in the checkout; a real run fetches it first"}
		}
		if err := e.fetchPin(dir, p.Commit); err != nil {
			return refuse(state, err.Error())
		}
		if state, head, err = e.inspect(p); err != nil {
			return refuse(state, err.Error())
		}
	}

	s := Step{Plugin: p, State: state, Head: head}
	reset := func() {
		s.Action = ActionReset
		s.Detail = fmt.Sprintf("drops the commits after the pin. HEAD before the reset is %s; to get them back, save any edits you made since, then run `%s`", head, resetCommand(dir, head))
	}
	switch state {
	case StateOK:
		s.Action = ActionNone
	case StateMissing:
		if err := e.checkSoleID(p.ID); err != nil {
			return refuse(state, err.Error())
		}
		s.Action = ActionInstall
	case StateBehind:
		s.Action = ActionUpdate
	case StateAhead:
		if force {
			reset()
			break
		}
		s.Action = ActionKeep
		s.Detail = "newer than its pin: push any local commits and record it with `dotf omarchy plugins export`, or go back to the pin with --force"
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
	return s
}

// resetCommand is the shell command that moves the checkout in dir to commit.
func resetCommand(dir, commit string) string {
	return "git -C " + rc.ShellQuote(dir) + " reset --hard " + commit
}

// Apply carries out a plan and returns one outcome per step, in order. One
// plugin's failure does not stop the others. All code changes come first, then
// the shell picks them up, then plugins are enabled in list order, so a widget
// placed after another listed one finds it on the bar.
func (e *Engine) Apply(p Plan) []Outcome {
	e.clearStaging()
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

// clearStaging removes what an interrupted install left behind. Failing to is
// harmless: the shell ignores the folders, and an install that needs the same
// name reports it.
func (e *Engine) clearStaging() {
	entries, err := os.ReadDir(e.PluginsDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), stagePrefix) {
			_ = os.RemoveAll(filepath.Join(e.PluginsDir, ent.Name()))
		}
	}
}

// changeCode installs, updates or resets one plugin. changed reports whether
// the plugin's code is, or may be, different afterwards; with an error it means
// that the change stopped partway or could not be undone.
func (e *Engine) changeCode(s Step) (changed bool, err error) {
	if s.Action != ActionInstall {
		return e.moveToPin(s)
	}
	if err := e.checkUnchanged(s); err != nil {
		return false, err
	}
	err = e.install(s.Plugin)
	return err == nil, err
}

// checkUnchanged fails when the plugin is no longer as the plan found it: the
// user may have worked in the folder since.
func (e *Engine) checkUnchanged(s Step) error {
	state, head, err := e.inspect(s.Plugin)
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

// install prepares the plugin in a staging folder and renames it into place
// only once it is at the pin and valid.
func (e *Engine) install(p Plugin) error {
	if err := e.checkSoleID(p.ID); err != nil {
		return err
	}
	if err := os.MkdirAll(e.PluginsDir, 0o755); err != nil {
		return err
	}
	stage := filepath.Join(e.PluginsDir, stagePrefix+p.ID)
	defer func() { _ = os.RemoveAll(stage) }()
	if _, err := e.git(e.PluginsDir, "clone", "--quiet", "--", p.URL, stage); err != nil {
		return err
	}
	if !e.hasCommit(stage, p.Commit) {
		if err := e.fetchPin(stage, p.Commit); err != nil {
			return err
		}
	}
	// A reset, not a checkout: it moves the branch, so the plugin stays on one
	// and `omarchy plugin update` keeps working.
	if _, err := e.git(stage, "reset", "--quiet", "--hard", p.Commit); err != nil {
		return err
	}
	if err := e.verify(stage, p); err != nil {
		return err
	}
	// os.Rename refuses to replace a folder, even an empty one, that turned up
	// during the clone.
	return os.Rename(stage, filepath.Join(e.PluginsDir, p.ID))
}

// moveToPin takes an existing clean checkout from the planned HEAD to the pin,
// and back again if the code there is not a valid plugin.
func (e *Engine) moveToPin(s Step) (changed bool, err error) {
	p, head := s.Plugin, s.Head
	dir := filepath.Join(e.PluginsDir, p.ID)
	// A tag object resolves to another commit, so HEAD could never be the pin.
	if target, err := e.git(dir, "rev-parse", "--verify", p.Commit+"^{commit}"); err != nil {
		return false, err
	} else if target != p.Commit {
		return false, fmt.Errorf("the pin %s is not a commit but names %s; left alone", p.Commit, target)
	}
	if err := e.checkOverwrites(dir, head, p.Commit); err != nil {
		return false, err
	}
	// Last, so that work saved during the checks above is seen too.
	if err := e.checkUnchanged(s); err != nil {
		return false, err
	}
	if s.Action == ActionUpdate {
		_, err = e.git(dir, "merge", "--quiet", "--ff-only", p.Commit)
	} else {
		_, err = e.git(dir, "reset", "--quiet", "--hard", p.Commit)
	}
	if err != nil {
		err = fmt.Errorf("could not move %s to its pin: %w", dir, err)
		// git can stop partway, with HEAD unmoved but some files already new.
		if state, now, inspectErr := e.inspect(p); inspectErr == nil && state == s.State && now == head {
			return false, err
		}
		// Not undone here: the move may have failed because the user just
		// saved an edit, which a hard reset would destroy.
		return true, fmt.Errorf("%w\n%s may be half updated. %s. Delete new files the update left behind, then apply again",
			err, dir, recoverySteps(dir, head))
	}
	err = e.verify(dir, p)
	if err == nil {
		return true, nil
	}
	// Validation takes a while; going back must not drop work saved meanwhile.
	if state, _, inspectErr := e.inspect(p); inspectErr != nil || state != StateOK {
		return true, fmt.Errorf("%w\n%s changed during the update, so it was left as it is, with unvalidated code. %s",
			err, dir, recoverySteps(dir, head))
	}
	if _, undoErr := e.git(dir, "reset", "--quiet", "--hard", head); undoErr != nil {
		return true, fmt.Errorf("%w; going back to %s failed too (%w), so unvalidated code is in %s", err, head, undoErr, dir)
	}
	return false, fmt.Errorf("%w; went back to %s", err, head)
}

// recoverySteps says how to take dir back to commit by hand without losing
// work: look first, then reset.
func recoverySteps(dir, commit string) string {
	return fmt.Sprintf("Run `git -C %s status` first and save any edits or commits of your own; then `%s` restores the old version",
		rc.ShellQuote(dir), resetCommand(dir, commit))
}

// checkOverwrites refuses a move that would replace files git does not track.
// Status does not list ignored files, and both merge and reset overwrite them
// without a word when the new commit has something at the same path.
func (e *Engine) checkOverwrites(dir, from, to string) error {
	out, err := e.gitRaw(dir, "diff-tree", "-r", "-z", "--name-only", "--no-renames", "--diff-filter=A", from, to)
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
	out, err = e.gitRaw(dir, "ls-files", "--others", "-z")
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

// verify checks that dir holds the pinned commit of the listed plugin and that
// Omarchy accepts it.
func (e *Engine) verify(dir string, p Plugin) error {
	head, err := e.git(dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return err
	}
	if head != p.Commit { // the pin names a tag object, for example
		return fmt.Errorf("ended at commit %s instead of the pin %s", head, p.Commit)
	}
	if err := e.omarchy("omarchy", "plugin", "validate", dir); err != nil {
		return err
	}
	id, err := readManifestID(dir)
	if err != nil {
		return fmt.Errorf("read the manifest: %w", err)
	}
	if id != p.ID {
		return fmt.Errorf("its manifest has the id %q, not the listed %q", id, p.ID)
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

func (e *Engine) hasCommit(dir, commit string) bool {
	_, err := e.git(dir, "cat-file", "-e", commit+"^{commit}")
	return err == nil
}

// fetchPin gets a commit that is not in the checkout: by hash, which works
// even when no branch has it any more, or with a plain fetch from a server
// that does not serve hashes.
func (e *Engine) fetchPin(dir, commit string) error {
	if _, err := e.git(dir, "fetch", "--quiet", "origin", commit); err == nil && e.hasCommit(dir, commit) {
		return nil
	}
	if _, err := e.git(dir, "fetch", "--quiet", "origin"); err != nil {
		return fmt.Errorf("could not fetch the pinned commit %s: %w", commit, err)
	}
	if !e.hasCommit(dir, commit) {
		return fmt.Errorf("the pinned commit %s is not in the remote repository", commit)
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
	return e.verify(filepath.Join(e.PluginsDir, p.ID), p)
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
