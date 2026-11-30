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
	// Domains lists the seeded domains with their key counts.
	Keys map[string]int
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
func (e *Engine) planSeed() (*SeedPlan, error) {
	if blocker, err := seedBlockers(e.Paths.ProfileDir()); err != nil || blocker != "" {
		if err != nil {
			return nil, err
		}
		return nil, &SeedBlockedError{Path: blocker}
	}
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
		merged, changed, err := d.Merge(Doc{}, repo, e.Paths.Home)
		if err != nil {
			return nil, err
		}
		if len(changed) == 0 {
			continue
		}
		seed[d.Name] = merged
		plan.Keys[d.Name] = len(changed)
	}
	if len(seed) == 0 {
		return nil, nil
	}
	data, err := EncodeIndented(seed)
	if err != nil {
		return nil, err
	}
	plan.Payload = data
	return plan, nil
}

// writeSeed writes the seed exclusively (O_EXCL), so a seed file that appeared
// since planning is never overwritten.
func writeSeed(plan *SeedPlan) error {
	if err := os.MkdirAll(filepath.Dir(plan.File), 0o700); err != nil {
		return fmt.Errorf("orca: create %s: %w", filepath.Dir(plan.File), err)
	}
	f, err := os.OpenFile(plan.File, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("orca: write seed %s: %w", plan.File, err)
	}
	if _, err := f.Write(plan.Payload); err != nil {
		_ = f.Close()
		_ = os.Remove(plan.File)
		return fmt.Errorf("orca: write seed %s: %w", plan.File, err)
	}
	return f.Close()
}
