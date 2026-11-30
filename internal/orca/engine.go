package orca

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Engine runs export, diff and apply over one resolved profile.
type Engine struct {
	Paths   Paths
	Domains []Domain
	// InUse reports processes holding the DB; apply refuses when any do.
	InUse InUseFunc
	// Backup copies $HOME-relative files into a dotf backup set
	// (symlink.BackupFiles) and returns its dir.
	Backup func(home string, dests []string) (string, error)
	Now    func() time.Time
}

// DomainDiff is the per-key comparison of one domain, repo against live.
type DomainDiff struct {
	Domain string
	// Exported is false when the repo has no <domain>.json yet.
	Exported bool
	// LiveMissing is true when the profile has no row for the domain.
	LiveMissing bool
	// Changed are managed keys whose repo value differs from live.
	Changed []string
	// RepoOnly are repo keys the live document lacks.
	RepoOnly []string
	// LiveOnly are managed live keys the repo file does not carry (export
	// would add them).
	LiveOnly []string
	// Unmanaged are live keys no rule classifies: review them in the table.
	Unmanaged []string
	// Rejected are repo keys apply refuses (not managed, or secret).
	Rejected []string
}

// Drifted reports whether apply would write anything for this domain.
// Rejected keys count: apply refuses the whole run on them, so a clean diff
// must never coexist with a failing apply.
func (d DomainDiff) Drifted() bool { return len(d.Changed)+len(d.RepoOnly)+len(d.Rejected) > 0 }

// Meta is orca/files/meta.json: the shape the export was taken from.
type Meta struct {
	Schema  int                   `json:"schema"`
	Domains map[string]DomainMeta `json:"domains"`
}

// DomainMeta records one exported domain.
type DomainMeta struct {
	DomainVersion int `json:"domainVersion"`
}

const metaSchema = 1

func (e *Engine) domainNames() []string {
	names := make([]string, len(e.Domains))
	for i, d := range e.Domains {
		names[i] = d.Name
	}
	return names
}

func (e *Engine) snapshot() (*Snapshot, error) {
	if !e.Paths.HasDB() {
		return nil, fmt.Errorf("orca: profile %q has no profile-state.db at %s (launch Orca once)", e.Paths.ProfileID, e.Paths.DB)
	}
	return ReadSnapshot(e.Paths.DB, e.domainNames())
}

// readRepo loads a domain's repo file; ok=false when it does not exist.
func (e *Engine) readRepo(name string) (Doc, bool, error) {
	data, err := os.ReadFile(e.Paths.RepoFile(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("orca: read %s: %w", e.Paths.RepoFile(name), err)
	}
	doc, err := DecodeDoc(data)
	if err != nil {
		return nil, false, fmt.Errorf("orca: %s: %w", e.Paths.RepoFile(name), err)
	}
	return doc, true, nil
}

// Report is the read-only comparison of the repo against the live profile.
type Report struct {
	// Fresh is true when the profile has no DB yet (Orca never launched);
	// apply then seeds it.
	Fresh       bool
	Domains     []DomainDiff
	Keybindings KeybindingsState
}

// Drifted reports whether apply would write anything.
func (r *Report) Drifted() bool {
	for _, d := range r.Domains {
		if d.Drifted() {
			return true
		}
	}
	return r.Keybindings.Drifted()
}

// Unmanaged counts live keys no rule classifies.
func (r *Report) Unmanaged() int {
	n := 0
	for _, d := range r.Domains {
		n += len(d.Unmanaged)
	}
	return n
}

// Diff compares every managed domain and the keybindings file, repo against
// live. It only reads: the live DB through a private copy (or not at all on a
// fresh profile), the repo files directly.
func (e *Engine) Diff() (*Report, error) {
	rep := &Report{Fresh: !e.Paths.HasDB()}
	snap := &Snapshot{Rows: map[string]Row{}}
	if !rep.Fresh {
		var err error
		if snap, err = e.snapshot(); err != nil {
			return nil, err
		}
	}
	meta, err := e.readMeta()
	if err != nil {
		return nil, err
	}
	for _, d := range e.Domains {
		dd, err := e.diffDomain(d, snap, rep.Fresh, meta)
		if err != nil {
			return nil, err
		}
		rep.Domains = append(rep.Domains, dd)
	}
	// A fresh profile whose seed is already on disk (applied, Orca not yet
	// launched) has nothing left for apply to do: report it in sync, exactly
	// as PlanApply does.
	if rep.Fresh {
		if seed, err := e.planSeed(meta); err == nil && seed == nil {
			for i := range rep.Domains {
				rep.Domains[i].RepoOnly = nil
			}
		}
	}
	kb, err := e.keybindingsState()
	if err != nil {
		return nil, err
	}
	rep.Keybindings = kb
	return rep, nil
}

// diffDomain mirrors PlanApply's decisions exactly, so diff, status and doctor
// report drift only where apply would act and fail where apply would fail: a
// version mismatch is the same error, and a DB without the row (which apply
// skips) is not drift. On a fresh profile (no DB) apply seeds, so every repo
// key is repo-only.
func (e *Engine) diffDomain(d Domain, snap *Snapshot, fresh bool, meta Meta) (DomainDiff, error) {
	dd := DomainDiff{Domain: d.Name}
	row, ok := snap.Rows[d.Name]
	live := Doc{}
	if !ok {
		dd.LiveMissing = true
	} else {
		if err := checkVersions(d, row, meta); err != nil {
			return dd, err
		}
		var err error
		if live, err = DecodeDoc([]byte(row.Payload)); err != nil {
			return dd, fmt.Errorf("orca: live %s payload: %w", d.Name, err)
		}
	}
	for _, en := range d.Flatten(live) {
		if en.Class == ClassUnmanaged {
			dd.Unmanaged = append(dd.Unmanaged, en.Path)
		}
	}
	repo, exported, err := e.readRepo(d.Name)
	if err != nil {
		return dd, err
	}
	dd.Exported = exported
	if !exported || (dd.LiveMissing && !fresh) {
		return dd, nil
	}

	want, _ := d.Filter(live, e.Paths.Home)
	repoKeys := map[string]bool{}
	for _, en := range d.Flatten(repo) {
		repoKeys[en.Path] = true
		if !en.Class.Managed() {
			dd.Rejected = append(dd.Rejected, en.Path)
			continue
		}
		lv, present := getPath(want, en.Path)
		switch {
		case !present:
			dd.RepoOnly = append(dd.RepoOnly, en.Path)
		case !equalJSON(lv, en.Value):
			dd.Changed = append(dd.Changed, en.Path)
		}
	}
	for _, en := range d.Flatten(want) {
		if !repoKeys[en.Path] {
			dd.LiveOnly = append(dd.LiveOnly, en.Path)
		}
	}
	return dd, nil
}

// ExportResult is one domain written by Export.
type ExportResult struct {
	Domain  string
	File    string
	Keys    int
	Changed bool
	Skipped string // non-empty when the domain was not written, and why
	// Withheld are managed keys left out because their value looks unsafe.
	Withheld []Withheld
	data     []byte
}

// ExportReport is what Export wrote (or would write, under dry run).
type ExportReport struct {
	Domains []ExportResult
	// Keybindings is true when the live keybindings file was (or would be)
	// copied into the repo.
	Keybindings bool
}

// Export writes the managed subset of every live domain into orca/files/,
// plus meta.json, and copies ~/.orca/keybindings.json to the repo when it
// exists and differs. dryRun computes the results without writing.
func (e *Engine) Export(dryRun bool) (*ExportReport, error) {
	snap, err := e.snapshot()
	if err != nil {
		return nil, err
	}
	// Keybindings are checked before any repo write, so a bad live file never
	// leaves the export half-updated.
	kb, err := e.keybindingsState()
	if err != nil {
		return nil, err
	}
	copyKB := kb == KeybindingsLiveOnly || kb == KeybindingsChanged
	if copyKB {
		data, _, err := readOptional(e.Paths.Keybindings)
		if err != nil {
			return nil, err
		}
		if err := validKeybindings(data, e.Paths.Keybindings); err != nil {
			return nil, err
		}
		doc, _ := DecodeDoc(data)
		if reason := unsafeValue(map[string]any(doc), e.Paths.Home, true); reason != "" {
			return nil, fmt.Errorf("orca: %s %s; not exporting it", e.Paths.Keybindings, reason)
		}
	}
	results, err := e.exportDomains(snap, dryRun)
	if err != nil {
		return nil, err
	}
	rep := &ExportReport{Domains: results}
	if copyKB {
		rep.Keybindings = true
		if !dryRun {
			if err := copyKeybindings(e.Paths.Keybindings, e.Paths.RepoKeybindings, 0o644, 0o755); err != nil {
				return nil, err
			}
		}
	}
	return rep, nil
}

func (e *Engine) exportDomains(snap *Snapshot, dryRun bool) ([]ExportResult, error) {
	meta := Meta{Schema: metaSchema, Domains: map[string]DomainMeta{}}
	// A domain skipped this run keeps its earlier entry, so the version
	// cross-check on apply still covers its repo file.
	if prev, err := e.readMeta(); err == nil {
		for k, v := range prev.Domains {
			meta.Domains[k] = v
		}
	}
	fresh := 0
	var out []ExportResult
	// Plan every domain before writing any, so a version mismatch or a bad
	// payload in a later domain never leaves a half-updated export.
	for _, d := range e.Domains {
		res := ExportResult{Domain: d.Name, File: e.Paths.RepoFile(d.Name)}
		row, ok := snap.Rows[d.Name]
		if !ok {
			res.Skipped = "no live row"
			out = append(out, res)
			continue
		}
		if row.DomainVersion != d.DomainVersion {
			return nil, &VersionError{Domain: d.Name, Live: row.DomainVersion, Want: d.DomainVersion}
		}
		live, err := DecodeDoc([]byte(row.Payload))
		if err != nil {
			return nil, fmt.Errorf("orca: live %s payload: %w", d.Name, err)
		}
		filtered, withheld := d.Filter(live, e.Paths.Home)
		if res.data, err = EncodeIndented(filtered); err != nil {
			return nil, err
		}
		res.Withheld = withheld
		res.Keys = len(d.Flatten(filtered))
		prev, readErr := os.ReadFile(res.File)
		res.Changed = readErr != nil || string(prev) != string(res.data)
		meta.Domains[d.Name] = DomainMeta{DomainVersion: row.DomainVersion}
		fresh++
		out = append(out, res)
	}
	if dryRun || fresh == 0 {
		return out, nil
	}
	for _, res := range out {
		if res.Skipped == "" && res.Changed {
			if err := writeFileAtomic(res.File, res.data, 0o644, 0o755); err != nil {
				return nil, err
			}
		}
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return nil, err
	}
	return out, writeFileAtomic(e.Paths.MetaFile(), append(data, '\n'), 0o644, 0o755)
}

// VersionError refuses a domain whose live domain_version differs from the
// version the table (or the export) was written for.
type VersionError struct {
	Domain     string
	Live, Want int
	Source     string // "table" (default) or "export"
}

func (e *VersionError) Error() string {
	src := e.Source
	if src == "" {
		src = "this dotf release"
	}
	return fmt.Sprintf("orca: live %s domain_version is %d but %s expects %d; update dotf (or re-export) before syncing",
		e.Domain, e.Live, src, e.Want)
}

// checkVersions refuses a live row whose domain_version differs from the
// table's, or from the version the export was taken at.
func checkVersions(d Domain, row Row, meta Meta) error {
	if row.DomainVersion != d.DomainVersion {
		return &VersionError{Domain: d.Name, Live: row.DomainVersion, Want: d.DomainVersion}
	}
	if m, ok := meta.Domains[d.Name]; ok && m.DomainVersion != row.DomainVersion {
		return &VersionError{Domain: d.Name, Live: row.DomainVersion, Want: m.DomainVersion, Source: "the export"}
	}
	return nil
}

// ApplyPlan is what Apply will write.
type ApplyPlan struct {
	// Seed replaces Updates on a profile with no DB yet.
	Seed    *SeedPlan
	Updates []Update
	// Keybindings is true when the repo keybindings file replaces the live one.
	Keybindings bool
	// Changed maps a domain to the key paths it changes.
	Changed map[string][]string
	// Review lists changed "domain.key" paths that relax a safety prompt or
	// trust boundary (Domain.Review), for the confirmation to call out.
	Review []string
	// Skipped maps a domain to why it is not applied.
	Skipped map[string]string
}

// Empty reports whether the plan writes nothing.
func (p *ApplyPlan) Empty() bool { return p.Seed == nil && len(p.Updates) == 0 && !p.Keybindings }

// PlanApply merges every exported domain onto the live one, per key, or plans
// a seed file for a profile Orca has never opened. It reads only; Apply
// executes the plan.
func (e *Engine) PlanApply() (*ApplyPlan, error) {
	meta, err := e.readMeta()
	if err != nil {
		return nil, err
	}
	plan := &ApplyPlan{Changed: map[string][]string{}, Skipped: map[string]string{}}
	kb, err := e.keybindingsState()
	if err != nil {
		return nil, err
	}
	if kb.Drifted() {
		data, _, err := readOptional(e.Paths.RepoKeybindings)
		if err != nil {
			return nil, err
		}
		if err := validKeybindings(data, e.Paths.RepoKeybindings); err != nil {
			return nil, err
		}
		plan.Keybindings = true
	}
	if !e.Paths.HasDB() {
		if plan.Seed, err = e.planSeed(meta); err != nil {
			return nil, err
		}
		if plan.Seed != nil {
			plan.Review = append(plan.Review, plan.Seed.Review...)
		}
		return plan, nil
	}
	snap, err := e.snapshot()
	if err != nil {
		return nil, err
	}
	for _, d := range e.Domains {
		repo, exported, err := e.readRepo(d.Name)
		if err != nil {
			return nil, err
		}
		if !exported {
			plan.Skipped[d.Name] = "not exported"
			continue
		}
		row, ok := snap.Rows[d.Name]
		if !ok {
			plan.Skipped[d.Name] = "no live row (launch Orca once)"
			continue
		}
		if err := checkVersions(d, row, meta); err != nil {
			return nil, err
		}
		live, err := DecodeDoc([]byte(row.Payload))
		if err != nil {
			return nil, fmt.Errorf("orca: live %s payload: %w", d.Name, err)
		}
		merged, changed, err := d.Merge(live, repo, e.Paths.Home)
		if err != nil {
			return nil, err
		}
		if len(changed) == 0 {
			continue
		}
		payload, err := EncodeCompact(merged)
		if err != nil {
			return nil, err
		}
		plan.Changed[d.Name] = changed
		for _, k := range changed {
			if d.NeedsReview(k) {
				plan.Review = append(plan.Review, d.Name+"."+k)
			}
		}
		plan.Updates = append(plan.Updates, Update{Domain: d.Name, Payload: string(payload), Expect: row})
	}
	return plan, nil
}

func (e *Engine) readMeta() (Meta, error) {
	var m Meta
	data, err := os.ReadFile(e.Paths.MetaFile())
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, fmt.Errorf("orca: read %s: %w", e.Paths.MetaFile(), err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("orca: parse %s: %w", e.Paths.MetaFile(), err)
	}
	if m.Schema != metaSchema {
		return m, fmt.Errorf("orca: %s schema %d is not supported (want %d)", e.Paths.MetaFile(), m.Schema, metaSchema)
	}
	return m, nil
}

// ApplyResult reports an executed plan.
type ApplyResult struct {
	BackupDir string
}

// Apply executes a plan: refuse while Orca holds the profile, back up every
// live file the plan replaces (the DB with its sidecars, the keybindings
// file) into one dotf backup set, write, then verify the DB write by
// re-reading. An empty plan touches nothing.
func (e *Engine) Apply(plan *ApplyPlan, backup bool) (ApplyResult, error) {
	var res ApplyResult
	if plan.Empty() {
		return res, nil
	}
	notInUse := func() error {
		holders, err := e.InUse(e.Paths.DB)
		if err != nil {
			return err
		}
		if len(holders) > 0 {
			return &InUseError{DB: e.Paths.DB, Holders: holders}
		}
		return nil
	}
	if plan.Seed != nil || len(plan.Updates) > 0 {
		if err := notInUse(); err != nil {
			return res, err
		}
	}
	// Fold the WAL into the DB first, so the backup is one self-contained
	// file rather than a DB/WAL pair that must be restored together.
	if len(plan.Updates) > 0 {
		if err := Checkpoint(e.Paths.DB); err != nil {
			return res, err
		}
	}
	kbTarget := e.Paths.Keybindings
	if resolved, err := filepath.EvalSymlinks(kbTarget); err == nil {
		kbTarget = resolved
	}
	now := e.Now()
	if backup {
		var targets []string
		if len(plan.Updates) > 0 {
			targets = append(targets, e.Paths.DB)
		}
		// A keybindings file apply is about to create has nothing to back up.
		if _, err := os.Stat(kbTarget); plan.Keybindings && err == nil {
			targets = append(targets, kbTarget)
		}
		dests, err := homeRelative(e.Paths.Home, targets)
		if err != nil {
			return res, err
		}
		if len(dests) > 0 {
			if res.BackupDir, err = e.Backup(e.Paths.Home, dests); err != nil {
				return res, fmt.Errorf("orca: back up before apply: %w", err)
			}
		}
	}
	// The profile first, keybindings last: a refused or failed DB write then
	// leaves nothing half-applied.
	switch {
	case plan.Seed != nil:
		if err := writeSeed(plan.Seed); err != nil {
			return res, err
		}
	case len(plan.Updates) > 0:
		if err := WriteRows(e.Paths.DB, e.Paths.ProfileID, plan.Updates, now, notInUse); err != nil {
			return res, err
		}
		after, err := ReadSnapshot(e.Paths.DB, e.domainNames())
		if err != nil {
			return res, fmt.Errorf("orca: verify write: %w", err)
		}
		for _, u := range plan.Updates {
			if after.Rows[u.Domain].Payload != u.Payload {
				return res, fmt.Errorf("orca: verify write: %s row does not hold the applied payload", u.Domain)
			}
		}
	}
	if plan.Keybindings {
		if err := copyKeybindings(e.Paths.RepoKeybindings, kbTarget, 0o600, 0o700); err != nil {
			return res, err
		}
	}
	return res, nil
}

// homeRelative maps absolute paths to $HOME-relative slash form for a backup
// set. A path outside $HOME cannot be restored by `dotf backup restore`, so it
// is an error that points at --no-backup.
func homeRelative(home string, paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		rel, err := filepath.Rel(home, p)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, fmt.Errorf("orca: %s is outside $HOME, so it cannot go in a dotf backup set; re-run with --no-backup", p)
		}
		out = append(out, filepath.ToSlash(rel))
	}
	return out, nil
}

// SortedDomains returns the domain names of a changed map in table order.
func (e *Engine) SortedDomains(m map[string][]string) []string {
	var out []string
	for _, n := range e.domainNames() {
		if _, ok := m[n]; ok {
			out = append(out, n)
		}
	}
	return out
}

// writeFileAtomic writes data with mode perm from the start (no window with a
// looser mode), creating missing parents with dirPerm.
func writeFileAtomic(path string, data []byte, perm, dirPerm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return fmt.Errorf("orca: create %s: %w", filepath.Dir(path), err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("orca: write %s: %w", path, err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("orca: write %s: %w", path, err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("orca: chmod %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("orca: write %s: %w", path, err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("orca: write %s: %w", path, err)
	}
	return nil
}
