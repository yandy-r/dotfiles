package orca

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// SeedFile is the legacy pre-SQLite JSON store Orca imports on first launch
// when a profile has no profile-state.db: one object keyed by domain name.
const SeedFile = "orca-data.json"

// SeedPlan seeds a never-launched profile instead of writing SQLite.
type SeedPlan struct {
	File    string
	Payload []byte
	// Keys maps each seeded domain to its key count.
	Keys map[string]int
	// Review lists seeded "domain.key" paths that relax a safety prompt or
	// trust boundary, exactly as a DB apply reports them.
	Review []string
}

// SeedBlockedError refuses to seed a profile that already holds state Orca
// would treat as authoritative (or as conflicting with a seed file).
type SeedBlockedError struct{ Path string }

func (e *SeedBlockedError) Error() string {
	return fmt.Sprintf("orca: cannot seed: %s exists, so Orca would not import (or would reject) a seed file; "+
		"launch Orca once, quit it, and re-run apply", e.Path)
}

// seedBlockers returns the first existing file that makes Orca skip or reject
// the legacy import: any profile DB file or backup, the authority marker, an
// existing seed or its import/backup artifacts. Writing orca-data.json next to
// any of them either does nothing or makes Orca refuse to start with an
// ambiguous profile state.
func seedBlockers(profileDir string) (string, error) {
	entries, err := os.ReadDir(profileDir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("orca: read %s: %w", profileDir, err)
	}
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, "profile-state.db") || strings.HasPrefix(n, SeedFile) {
			return filepath.Join(profileDir, n), nil
		}
	}
	return "", nil
}

// planSeed builds the seed document from the repo files: each domain merged
// onto an empty document, so the same key checks and path expansion as a DB
// apply hold.
//
// A seed already on disk with exactly the planned content is in sync (a
// second apply before Orca's first launch is a no-op, not an error); any other
// blocker refuses.
func (e *Engine) planSeed(meta Meta) (*SeedPlan, error) {
	seed := Doc{}
	plan := &SeedPlan{File: filepath.Join(e.Paths.ProfileDir(), SeedFile), Keys: map[string]int{}}
	for _, d := range e.Domains {
		repo, exported, err := e.readRepo(d.Name)
		if err != nil {
			return nil, err
		}
		if !exported {
			continue
		}
		if m, ok := meta.Domains[d.Name]; ok && m.DomainVersion != d.DomainVersion {
			return nil, &VersionError{Domain: d.Name, Live: m.DomainVersion, Want: d.DomainVersion, Source: "this dotf release (the export's version)"}
		}
		merged, changed, err := d.Merge(Doc{}, repo, e.Paths.Home)
		if err != nil {
			return nil, err
		}
		if len(changed) == 0 {
			continue
		}
		seed[d.Name] = merged
		plan.Keys[d.Name] = len(changed)
		for _, k := range changed {
			if d.NeedsReview(k) {
				plan.Review = append(plan.Review, d.Name+"."+k)
			}
		}
	}
	if len(seed) == 0 {
		return nil, nil
	}
	data, err := EncodeIndented(seed)
	if err != nil {
		return nil, err
	}
	plan.Payload = data
	blocker, err := seedBlockers(e.Paths.ProfileDir())
	if err != nil {
		return nil, err
	}
	if blocker != "" {
		if blocker == plan.File {
			if cur, err := os.ReadFile(plan.File); err == nil && string(cur) == string(data) {
				return nil, nil
			}
		}
		return nil, &SeedBlockedError{Path: blocker}
	}
	return plan, nil
}

// writeSeed writes the seed atomically and exclusively: the payload goes to a
// temp file that is then hard-linked into place, which fails if a seed
// appeared since planning. A crash never leaves a truncated orca-data.json
// that Orca would reject and that would block every retry.
func writeSeed(plan *SeedPlan) error {
	dir := filepath.Dir(plan.File)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("orca: create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".dotf-seed-*.tmp")
	if err != nil {
		return fmt.Errorf("orca: write seed in %s: %w", dir, err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(plan.Payload); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("orca: write seed %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("orca: sync seed %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("orca: write seed %s: %w", name, err)
	}
	if err := os.Link(name, plan.File); err != nil {
		return fmt.Errorf("orca: install seed %s: %w", plan.File, err)
	}
	return nil
}
