package omarchythemes

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/yandy-r/dotfiles/internal/gitpin"
)

// State is how one listed theme compares with this host: a gitpin state for a
// git theme, or ok / unavailable for a built-in.
type State = gitpin.State

// The states.
const (
	StateOK       = gitpin.StateOK
	StateMissing  = gitpin.StateMissing
	StateBehind   = gitpin.StateBehind
	StateAhead    = gitpin.StateAhead
	StateDiverged = gitpin.StateDiverged
	StateDiffers  = gitpin.StateDiffers
	StateModified = gitpin.StateModified
	StateWrongURL = gitpin.StateWrongURL
	StateNotGit   = gitpin.StateNotGit
	// StateUnavailable is a built-in theme this Omarchy does not ship.
	StateUnavailable State = "unavailable"
	// StateShadowed is a built-in theme hidden by a folder of the same name in
	// the themes folder: Omarchy uses that folder instead.
	StateShadowed State = "shadowed"
)

// Item is one listed theme as found on this host.
type Item struct {
	Theme Theme `json:"theme"`
	State State `json:"state"`
	// Head is the checkout's commit, when there is a usable checkout.
	Head string `json:"head,omitempty"`
}

// Drifted reports whether the theme is not as listed.
func (i Item) Drifted() bool { return i.State != StateOK }

// Report is the result of Status.
type Report struct {
	// Exists is whether the list file exists.
	Exists bool
	// Items are the listed themes, in list order.
	Items []Item
	// Current is the listed current theme, CurrentHere the one in use here;
	// either may be empty.
	Current     string
	CurrentHere string
	// Unlisted are the names, sorted, of git themes that are not in the list.
	Unlisted []string
}

// CurrentDrifted reports whether the list names a current theme and this host
// uses another one.
func (r Report) CurrentDrifted() bool { return r.Current != "" && r.Current != r.CurrentHere }

// DriftCount is the number of listed themes that differ, plus one for a
// different current theme. Unlisted themes are not drift: the list does not
// claim them.
func (r Report) DriftCount() int {
	n := 0
	for _, it := range r.Items {
		if it.Drifted() {
			n++
		}
	}
	if r.CurrentDrifted() {
		n++
	}
	return n
}

// Status compares the list with this host. It is read-only and offline: it
// never fetches, and it asks git not to refresh the index.
func (e *Engine) Status() (Report, error) {
	l, exists, err := LoadList(e.ListPath, e.CheckURL)
	if err != nil {
		return Report{}, err
	}
	here, err := e.currentHere()
	if err != nil {
		return Report{}, err
	}
	rep := Report{Exists: exists, Items: make([]Item, 0, len(l.Themes)), Current: l.Current, CurrentHere: here}
	listed := make(map[string]bool, len(l.Themes))
	for _, t := range l.Themes {
		listed[t.Name] = true
		state, head, err := e.inspect(t)
		if err != nil {
			return Report{}, fmt.Errorf("theme %s: %w", t.Name, err)
		}
		rep.Items = append(rep.Items, Item{Theme: t, State: state, Head: head})
	}
	gitNames, _, err := e.userThemes()
	if err != nil {
		return Report{}, err
	}
	for _, name := range gitNames {
		if !listed[name] {
			rep.Unlisted = append(rep.Unlisted, name)
		}
	}
	return rep, nil
}

// inspect classifies one listed theme on this host. It never fetches.
func (e *Engine) inspect(t Theme) (State, string, error) {
	if t.Builtin {
		// Omarchy prefers a user folder of the same name over the built-in.
		if _, err := os.Lstat(e.themeDir(t.Name)); err == nil {
			return StateShadowed, "", nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", "", err
		}
		ok, err := e.builtinAvailable(t.Name)
		if err != nil {
			return "", "", err
		}
		if !ok {
			return StateUnavailable, "", nil
		}
		return StateOK, "", nil
	}
	return e.g().Inspect(e.themeDir(t.Name), t.URL, t.Commit)
}

// Remedies says how to settle the differences in rep: one phrase per kind of
// fix, each given once. Status and doctor both use it.
func (e *Engine) Remedies(rep Report) []string {
	apply := false
	var ahead, diverged, look, unavailable []string
	for _, it := range rep.Items {
		switch it.State {
		case StateOK:
		case StateAhead:
			ahead = append(ahead, it.Theme.Name)
		case StateDiverged:
			diverged = append(diverged, it.Theme.Name)
		case StateModified, StateWrongURL, StateNotGit, StateShadowed:
			look = append(look, fmt.Sprintf("%s (%s)", e.themeDir(it.Theme.Name), it.State))
		case StateUnavailable:
			unavailable = append(unavailable, it.Theme.Name)
		default: // missing, behind, differs
			apply = true
		}
	}

	var out []string
	if apply {
		out = append(out, "run `dotf omarchy themes apply`")
	}
	if record := slices.Concat(ahead, rep.Unlisted); len(record) > 0 {
		remedy := "run `dotf omarchy themes export` to record " + strings.Join(record, ", ")
		if len(ahead) > 0 {
			remedy += fmt.Sprintf(" (first push any local commits in %s: export refuses unpushed ones)", strings.Join(ahead, ", "))
		}
		out = append(out, remedy)
	}
	if len(diverged) > 0 {
		drops := "this drops local commits"
		if len(ahead) > 0 { // --force resets these as well
			drops += ", also those of " + strings.Join(ahead, ", ")
		}
		out = append(out, fmt.Sprintf("run `dotf omarchy themes apply --force` to reset %s to the pin (%s)", strings.Join(diverged, ", "), drops))
	}
	if len(look) > 0 {
		them := "it"
		if len(look) > 1 {
			them = "them"
		}
		out = append(out, fmt.Sprintf("check %s yourself, apply will not touch %s", strings.Join(look, ", "), them))
	}
	if len(unavailable) > 0 {
		out = append(out, fmt.Sprintf("this Omarchy has no built-in theme %s: update Omarchy with `omarchy update`", strings.Join(unavailable, ", ")))
	}
	if rep.CurrentDrifted() {
		here := rep.CurrentHere
		if here == "" {
			here = "none recorded"
		}
		out = append(out, fmt.Sprintf("the list's current theme is %s and this host uses %s: run `dotf omarchy themes apply --set-current` to switch, or `dotf omarchy themes export` to record this host's",
			rep.Current, here))
	}
	return out
}
