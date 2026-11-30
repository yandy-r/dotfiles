package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/yandy-r/dotfiles/internal/t3config"
)

// t3Report is the `dotf t3 --json` document.
type t3Report struct {
	Command         string            `json:"command"`
	Verb            string            `json:"verb"`
	DryRun          bool              `json:"dry_run"`
	App             t3config.AppState `json:"app,omitempty"`
	Exported        bool              `json:"exported"`
	Version         string            `json:"version,omitempty"`
	ExportedVersion string            `json:"exported_version,omitempty"`
	Files           []t3FileReport    `json:"files"`
	Actions         []t3ActionReport  `json:"actions,omitempty"`
	BackupDir       string            `json:"backup_dir,omitempty"`
	Error           string            `json:"error,omitempty"`
}

type t3FileReport struct {
	Path      string     `json:"path"`
	Live      bool       `json:"live"`
	Repo      bool       `json:"repo"`
	Drifted   bool       `json:"drifted"`
	Changes   []t3Change `json:"changes,omitempty"`
	LiveOnly  []string   `json:"live_only,omitempty"`
	Unmanaged []string   `json:"unmanaged,omitempty"`
	Rejected  []string   `json:"rejected,omitempty"`
}

// t3Change is one value apply writes. Have is absent when the live side lacks
// the key or its value failed a content guard.
type t3Change struct {
	Key  string `json:"key"`
	Have any    `json:"have,omitempty"`
	Want any    `json:"want"`
}

type t3ActionReport struct {
	Path    string   `json:"path"`
	Kind    string   `json:"kind"`
	Reason  string   `json:"reason,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

func (r *t3Report) addFile(st *t3config.FileState) {
	f := t3FileReport{
		Path: st.Spec.Path, Live: st.LivePresent, Repo: st.RepoPresent, Drifted: st.Drifted(),
		LiveOnly: st.LiveOnly, Unmanaged: st.Unmanaged, Rejected: st.Rejected,
	}
	if st.Drifted() {
		for _, c := range st.Changes {
			f.Changes = append(f.Changes, t3Change{Key: t3config.Name(c.Path), Have: st.Shown(c), Want: c.Want})
		}
	}
	r.Files = append(r.Files, f)
}

func (r *t3Report) setActions(acts []t3config.Action) {
	for _, a := range acts {
		r.Actions = append(r.Actions, t3ActionReport{Path: a.Path, Kind: a.Kind, Reason: a.Reason, Removed: a.Removed})
	}
}

func writeLines(w io.Writer, lines []string) error {
	if len(lines) == 0 {
		return nil
	}
	_, err := io.WriteString(w, strings.Join(lines, "\n")+"\n")
	return err
}

func t3HeaderLines(r *t3Report) []string {
	var lines []string
	if r.DryRun {
		lines = append(lines, "dry-run=true")
	}
	lines = append(lines, "t3.verb="+r.Verb, "t3.app="+string(r.App), fmt.Sprintf("t3.exported=%t", r.Exported))
	if r.Version != "" {
		lines = append(lines, "t3.version="+r.Version)
	}
	if r.ExportedVersion != "" {
		lines = append(lines, "t3.version.exported="+r.ExportedVersion)
	}
	return lines
}

// t3ActionLines renders one "t3.<kind>=" line per non-empty kind, then the keys
// apply writes. Shared by `dotf t3` and `dotf apply`.
func t3ActionLines(acts []t3config.Action) []string {
	buckets := map[string][]string{}
	var changes, removed []string
	for _, a := range acts {
		buckets[a.Kind] = append(buckets[a.Kind], plasmaToken(a.Path))
		for _, c := range a.Changes {
			changes = append(changes, t3KeyRef(a.Path, t3config.Name(c.Path)))
		}
	}
	for _, a := range acts {
		for _, n := range a.Removed {
			removed = append(removed, t3KeyRef(a.Path, n))
		}
	}
	var lines []string
	for _, kind := range []string{"export", "create", "merge", "skip"} {
		lines = appendList(lines, "t3."+kind, buckets[kind])
	}
	lines = appendList(lines, "t3.change", changes)
	return appendList(lines, "t3.removed", removed)
}

// t3KeyRef takes a t3config.Name, which is already one encoded token.
func t3KeyRef(file, name string) string { return plasmaToken(file) + ":" + name }

func appendList(lines []string, key string, values []string) []string {
	if len(values) == 0 {
		return lines
	}
	return append(lines, key+"="+strings.Join(values, ","))
}

// t3DiffLines renders one "t3.drift.<file>:<key>=<have> -> <want>" line per
// value apply would change, then the live-side keys that do not count as drift.
func t3DiffLines(states []*t3config.FileState) []string {
	var lines []string
	for _, st := range states {
		if !st.Drifted() {
			continue
		}
		for _, c := range st.Changes {
			lines = append(lines, fmt.Sprintf("t3.drift.%s=%s -> %s",
				t3KeyRef(st.Spec.Path, t3config.Name(c.Path)), t3Value(c.Present, st.Shown(c)), t3Value(true, c.Want)))
		}
	}
	return append(lines, t3KeyLines(states, true)...)
}

// t3KeyLines lists the live keys that stay on this machine and why. Export
// leaves live-only out: it has just captured those.
func t3KeyLines(states []*t3config.FileState, withLiveOnly bool) []string {
	var liveOnly, unmanaged, rejected []string
	for _, st := range states {
		for _, n := range st.LiveOnly {
			liveOnly = append(liveOnly, t3KeyRef(st.Spec.Path, n))
		}
		for _, n := range st.Unmanaged {
			unmanaged = append(unmanaged, t3KeyRef(st.Spec.Path, n))
		}
		for _, n := range st.Rejected {
			rejected = append(rejected, t3KeyRef(st.Spec.Path, n))
		}
	}
	var lines []string
	if withLiveOnly {
		lines = appendList(lines, "t3.live-only", liveOnly)
	}
	lines = appendList(lines, "t3.unmanaged", unmanaged)
	return appendList(lines, "t3.rejected", rejected)
}

func t3StatusLines(states []*t3config.FileState) []string {
	var live, repo, lines []string
	files, keys := 0, 0
	for _, st := range states {
		if st.LivePresent {
			live = append(live, st.Spec.Path)
		}
		if st.RepoPresent {
			repo = append(repo, st.Spec.Path)
		}
		if st.Drifted() {
			files++
			keys += len(st.Changes)
		}
	}
	lines = appendList(lines, "t3.live", live)
	lines = appendList(lines, "t3.repo", repo)
	lines = append(lines, fmt.Sprintf("t3.drift.files=%d", files), fmt.Sprintf("t3.drift.keys=%d", keys))
	return append(lines, t3KeyLines(states, true)...)
}

// t3Value renders a value as one line of JSON.
func t3Value(present bool, v any) string {
	if !present {
		return "(unset)"
	}
	if v == nil {
		return "(hidden or null)"
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "(unprintable)"
	}
	return strings.TrimSpace(buf.String())
}
