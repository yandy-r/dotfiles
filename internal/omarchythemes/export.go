package omarchythemes

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/yandy-r/dotfiles/internal/omarchy"
)

// ExportResult is what Export found, and wrote unless it was a dry run.
type ExportResult struct {
	List List
	// Dropped are listed git themes that are not installed here.
	Dropped []string
	// Local are the themes in the themes folder that are not git checkouts
	// (symlinks or plain folders): they cannot be recorded.
	Local []string
	// Notes explain what could not be recorded, such as the current theme.
	Notes []string
	// Changed reports that the file's bytes differ; true in a dry run too.
	Changed bool
}

// Export writes the list from the git themes installed on this host and the
// theme in use. Nothing is written if any checkout cannot be recorded exactly:
// every such problem is collected and returned together. A listed git theme
// that is not installed here is dropped only with prune, so an export on a new
// host cannot empty the list. A dry run does everything but write the file; it
// may still fetch, which changes only git's remote-tracking refs.
func (e *Engine) Export(prune, dryRun bool) (ExportResult, error) {
	old, oldExists, err := LoadList(e.ListPath, e.CheckURL)
	if err != nil {
		return ExportResult{}, err
	}
	gitNames, local, err := e.userThemes()
	if err != nil {
		return ExportResult{}, err
	}

	var problems []string
	themes := make([]Theme, 0, len(gitNames)+1)
	found := make(map[string]bool, len(gitNames))
	for _, name := range gitNames {
		found[name] = true
		t, issues := e.exportOne(name)
		for _, msg := range issues {
			problems = append(problems, fmt.Sprintf("theme %s: %s", name, msg))
		}
		themes = append(themes, t)
	}

	var dropped []string
	for _, t := range old.Themes {
		if !t.Builtin && !found[t.Name] {
			dropped = append(dropped, t.Name)
		}
	}
	slices.Sort(dropped)
	if len(dropped) > 0 && !prune {
		problems = append(problems, fmt.Sprintf("listed but not installed here: %s (pass --prune to drop them from the list)", strings.Join(dropped, ", ")))
	}
	if len(problems) > 0 {
		return ExportResult{}, fmt.Errorf("export refused, nothing written:\n  %s", strings.Join(problems, "\n  "))
	}

	res := ExportResult{Dropped: dropped, Local: local}
	current, builtin, note, err := e.exportCurrent(found, local)
	if err != nil {
		return ExportResult{}, err
	}
	if note != "" {
		res.Notes = append(res.Notes, note)
	}
	if builtin {
		themes = append(themes, Theme{Name: current, Builtin: true})
	}
	slices.SortFunc(themes, func(a, b Theme) int { return strings.Compare(a.Name, b.Name) })
	l := List{Version: listVersion, Current: current, Themes: themes}

	data, err := l.Encode()
	if err != nil {
		return ExportResult{}, err
	}
	// Whatever is written must be a list apply accepts.
	if _, err := ParseList(data, e.CheckURL); err != nil {
		return ExportResult{}, fmt.Errorf("export would write a list that is not valid: %w", err)
	}
	res.List = l
	if !oldExists {
		res.Changed = true
	} else if cur, err := os.ReadFile(e.ListPath); err != nil || !bytes.Equal(cur, data) {
		res.Changed = true
	}
	if !dryRun {
		if _, err := omarchy.WriteFileAtomic(e.ListPath, data, 0o644); err != nil {
			return ExportResult{}, err
		}
	}
	return res, nil
}

// exportCurrent decides what the list records as the current theme: a git
// theme being exported, or a built-in (builtin=true, to be added to the list).
// A theme that cannot be reproduced elsewhere is left out with a note.
func (e *Engine) exportCurrent(gitThemes map[string]bool, local []string) (name string, builtin bool, note string, err error) {
	here, err := e.currentHere()
	if err != nil {
		return "", false, "", err
	}
	switch {
	case here == "":
		return "", false, "Omarchy has not recorded a current theme here, so the list has none", nil
	case gitThemes[here]:
		return here, false, "", nil
	case slices.Contains(local, here):
		return "", false, fmt.Sprintf("the current theme %s is a local theme with no git source, so the list has no current theme", here), nil
	case !ValidName(here):
		return "", false, fmt.Sprintf("the current theme %q is not a valid theme name, so the list has no current theme", here), nil
	}
	ok, err := e.builtinAvailable(here)
	if err != nil {
		return "", false, "", err
	}
	if !ok {
		return "", false, fmt.Sprintf("the current theme %s is neither installed nor built in, so the list has no current theme", here), nil
	}
	return here, true, "", nil
}

// exportOne reads the checkout of name and returns the theme to record, plus
// every reason it cannot be recorded. It may fetch from origin once.
func (e *Engine) exportOne(name string) (Theme, []string) {
	var issues []string
	t := Theme{Name: name}
	dir := e.themeDir(name)
	if !ValidName(name) {
		issues = append(issues, "its folder name is not a valid theme name")
	}

	head, err := e.git(dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return t, append(issues, "not a usable git checkout")
	}
	t.Commit = head

	origin, err := e.g().Origin(dir)
	if err != nil || origin == "" {
		issues = append(issues, "has no origin remote")
	}
	t.URL = origin
	urlOK := origin != ""
	if urlOK {
		if err := e.CheckURL(origin); err != nil {
			issues = append(issues, "url rejected: "+err.Error())
			urlOK = false
		}
	}

	if dirty, err := e.g().LocalChanges(dir); err != nil {
		issues = append(issues, "cannot read git status")
	} else if dirty != "" {
		issues = append(issues, "has local changes")
	}

	if urlOK {
		if msg := e.g().CheckPushed(dir, t.Commit); msg != "" {
			issues = append(issues, msg)
		}
	}
	return t, issues
}
