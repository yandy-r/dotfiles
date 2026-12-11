package omarchyplugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yandy-r/dotfiles/internal/omarchy"
)

// ExportResult is what Export found, and wrote unless it was a dry run.
type ExportResult struct {
	List    List
	Dropped []string // listed before, not installed here
	Changed bool     // the file's bytes differ; true in a dry run too
}

// exported is one plugin ready for the list, with its place on the bar for
// ordering.
type exported struct {
	plugin  Plugin
	section int // index into Sections, or -1 when not on the bar
	pos     int // index within the layout section
}

// Export writes the list from the git checkouts installed on this host. The
// enabled state comes from the running shell and the bar position from
// shell.json. Nothing is written if any checkout cannot be recorded exactly:
// every such problem is collected and returned together. A listed plugin that
// is not installed here is dropped only with prune, so an export on a new host
// cannot empty the list. A dry run does everything but write the file; it may
// still fetch, which changes only git's remote-tracking refs.
func (e *Engine) Export(prune, dryRun bool) (ExportResult, error) {
	live, running := e.live()
	if !running {
		return ExportResult{}, errors.New("the Omarchy shell is not running: export needs it to tell which plugins are enabled")
	}
	old, oldExists, err := LoadList(e.ListPath, e.CheckURL)
	if err != nil {
		return ExportResult{}, err
	}
	layout, err := e.layout()
	if err != nil {
		return ExportResult{}, err
	}
	// The checkouts are the folders Status calls unlisted when nothing is listed.
	ids, err := e.unlisted(map[string]bool{})
	if err != nil {
		return ExportResult{}, err
	}

	var problems []string
	found := make(map[string]bool, len(ids))
	items := make([]exported, 0, len(ids))
	for _, id := range ids {
		found[id] = true
		item, issues := e.exportOne(id, live, layout)
		for _, msg := range issues {
			problems = append(problems, fmt.Sprintf("plugin %s: %s", id, msg))
		}
		items = append(items, item)
	}

	var dropped []string
	for _, p := range old.Plugins {
		if !found[p.ID] {
			dropped = append(dropped, p.ID)
		}
	}
	slices.Sort(dropped)
	if len(dropped) > 0 && !prune {
		problems = append(problems, fmt.Sprintf("listed but not installed here: %s (pass --prune to drop them from the list)", strings.Join(dropped, ", ")))
	}
	if len(problems) > 0 {
		return ExportResult{}, fmt.Errorf("export refused, nothing written:\n  %s", strings.Join(problems, "\n  "))
	}

	slices.SortFunc(items, compareExported)
	l := List{Version: listVersion, Plugins: make([]Plugin, 0, len(items))}
	for _, it := range items {
		l.Plugins = append(l.Plugins, it.plugin)
	}
	data, err := l.Encode()
	if err != nil {
		return ExportResult{}, err
	}
	// Whatever is written must be a list apply accepts.
	if _, err := ParseList(data, e.CheckURL); err != nil {
		return ExportResult{}, fmt.Errorf("export would write a list that is not valid: %w", err)
	}

	res := ExportResult{List: l, Dropped: dropped}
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

// compareExported orders bar widgets first, by section and position, then the
// rest by id.
func compareExported(a, b exported) int {
	switch {
	case a.section >= 0 && b.section >= 0:
		if a.section != b.section {
			return a.section - b.section
		}
		return a.pos - b.pos
	case a.section >= 0:
		return -1
	case b.section >= 0:
		return 1
	}
	return strings.Compare(a.plugin.ID, b.plugin.ID)
}

// exportOne reads the checkout at id and returns the plugin to record, plus
// every reason it cannot be recorded. It may fetch from origin once.
func (e *Engine) exportOne(id string, live map[string]livePlugin, layout map[string][]string) (exported, []string) {
	var issues []string
	p := Plugin{ID: id}
	dir := filepath.Join(e.PluginsDir, id)

	if mid, err := readManifestID(dir); err != nil {
		issues = append(issues, "manifest.json is missing or unreadable")
	} else if mid != id {
		issues = append(issues, fmt.Sprintf("manifest id %q differs from its folder name %q", mid, id))
	}
	lp, known := live[id]
	if !known {
		issues = append(issues, "the shell does not know this plugin, so whether it is enabled is unknown")
	}
	p.Enabled = known && lp.Enabled

	head, err := e.git(dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return exported{plugin: p, section: -1}, append(issues, "not a usable git checkout")
	}
	p.Commit = head

	origin, err := e.git(dir, "config", "--get", "remote.origin.url")
	if err != nil || origin == "" {
		issues = append(issues, "has no origin remote")
	}
	p.URL = origin
	urlOK := origin != ""
	if urlOK {
		if err := e.CheckURL(origin); err != nil {
			issues = append(issues, "url rejected: "+err.Error())
			urlOK = false
		}
	}

	if dirty, err := e.localChanges(dir); err != nil {
		issues = append(issues, "cannot read git status")
	} else if dirty != "" {
		issues = append(issues, "has local changes")
	}

	if urlOK {
		if msg := e.checkPushed(dir, p.Commit); msg != "" {
			issues = append(issues, msg)
		}
	}

	it := exported{plugin: p, section: -1}
	if p.Enabled {
		for si, section := range Sections {
			if idx := slices.Index(layout[section], id); idx >= 0 {
				it.plugin.Section, it.section, it.pos = section, si, idx
				if idx > 0 {
					it.plugin.After = layout[section][idx-1]
				}
				break
			}
		}
	}
	if err := validatePlugin(it.plugin, e.CheckURL); err != nil && urlOK {
		issues = append(issues, err.Error())
	}
	return it, issues
}

// checkPushed reports a problem when commit, the one the list will record, is
// on no remote-tracking branch of origin, the remote whose URL is recorded: a
// commit pushed only to another remote could not be installed from that URL.
// `omarchy plugin update` fetches without moving the remote-tracking branch,
// so an updated checkout looks unpushed; fetch once and look again before
// refusing. The fetch's own error is not repeated: it can carry the URL.
func (e *Engine) checkPushed(dir, commit string) string {
	contained := func() (bool, error) {
		out, err := e.git(dir, "branch", "-r", "--contains", commit, "--list", "origin/*")
		return out != "", err
	}
	ok, err := contained()
	if err != nil {
		return "cannot tell whether its commit is on a branch of origin"
	}
	if ok {
		return ""
	}
	if _, err := e.git(dir, "fetch", "--quiet", "origin"); err != nil {
		return "its commit is not on a branch of origin, and the fetch from origin to check again failed"
	}
	if ok, err := contained(); err != nil {
		return "cannot tell whether its commit is on a branch of origin"
	} else if !ok {
		return "its commit is not on any branch of origin (unpushed)"
	}
	return ""
}

// readManifestID reads the id from dir/manifest.json.
func readManifestID(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return "", err
	}
	var m struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return "", err
	}
	return m.ID, nil
}
