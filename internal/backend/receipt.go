package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

// Receipt records what dotf installed for one package, so a later probe can
// tell a current install from an outdated one (the manifest or lock moved) or a
// foreign one (on the host, but not installed by dotf). It is written after a
// successful install or update by the backends whose installed-state probe
// cannot see a version on its own: github-release, script-url, git-clone, and
// the font download route.
type Receipt struct {
	// Package is the manifest package name.
	Package string `json:"package"`
	// Backend is the backend that installed it.
	Backend manifest.Backend `json:"backend"`
	// Version is the installed pin: the release tag (github-release, font),
	// the installer URL (script-url) or the ref (git-clone; "" for the
	// remote's default branch).
	Version string `json:"version"`
	// Source is the origin the version came from when it is not implied by
	// Version: the clone URL for git-clone. Empty otherwise.
	Source string `json:"source,omitempty"`
	// SHA256 is the verified checksum of the installed artifact, when one was
	// known at install time.
	SHA256 string `json:"sha256,omitempty"`
	// Asset is the release asset that was installed (github-release, font).
	// Empty for the other backends and in receipts that predate the field.
	Asset string `json:"asset,omitempty"`
	// InstalledAt is when the install or update finished, in UTC.
	InstalledAt time.Time `json:"installed_at"`
}

// receiptStore reads and writes install receipts under one directory. Each
// receipt-writing backend holds one, so a test can point it at a temp dir
// without touching shared state; the zero value uses the XDG state directory.
type receiptStore struct {
	dir func() (string, error)
}

func (s receiptStore) root() (string, error) {
	if s.dir != nil {
		return s.dir()
	}
	return defaultReceiptDir()
}

// defaultReceiptDir is $XDG_STATE_HOME/dotf/receipts when XDG_STATE_HOME is
// absolute (the spec says to ignore a relative value), else
// ~/.local/state/dotf/receipts.
func defaultReceiptDir() (string, error) {
	if state := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(state) {
		return filepath.Join(state, "dotf", "receipts"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".local", "state", "dotf", "receipts"), nil
}

// path is the receipt file for the named package. The name becomes a
// file name, so anything that could escape the receipt directory is rejected.
func (s receiptStore) path(name string) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`+"\x00") {
		return "", fmt.Errorf("receipt: invalid package name %q", name)
	}
	dir, err := s.root()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name+".json"), nil
}

// read loads the receipt for name. A missing receipt is (Receipt{},
// false, nil). An unreadable or corrupt one is an error, which callers treat
// as "no usable receipt" rather than trusting a partial record.
func (s receiptStore) read(name string) (Receipt, bool, error) {
	path, err := s.path(name)
	if err != nil {
		return Receipt{}, false, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Receipt{}, false, nil
	}
	if err != nil {
		return Receipt{}, false, fmt.Errorf("read receipt %q: %w", path, err)
	}
	var rec Receipt
	if err := json.Unmarshal(data, &rec); err != nil {
		return Receipt{}, false, fmt.Errorf("parse receipt %q: %w", path, err)
	}
	if rec.Package != name {
		return Receipt{}, false, fmt.Errorf("receipt %q names package %q", path, rec.Package)
	}
	return rec, true, nil
}

// all loads every receipt in the store. A missing receipt directory is
// (nil, nil); a corrupt receipt is an error, so a caller deciding whether a
// recorded asset is still in use can fail closed instead of trusting a
// partial scan.
func (s receiptStore) all() ([]Receipt, error) {
	dir, err := s.root()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read receipt directory %q: %w", dir, err)
	}
	var recs []Receipt
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".json")
		rec, ok, err := s.read(name)
		if err != nil {
			return nil, err
		}
		if ok {
			recs = append(recs, rec)
		}
	}
	return recs, nil
}

// write stores rec atomically: a temp file in the same directory is
// renamed over the old receipt, so a crash never leaves a half-written one.
func (s receiptStore) write(rec Receipt) error {
	path, err := s.path(rec.Package)
	if err != nil {
		return err
	}
	if rec.InstalledAt.IsZero() {
		rec.InstalledAt = time.Now().UTC()
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("encode receipt: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create receipt directory %q: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".receipt-*")
	if err != nil {
		return fmt.Errorf("create receipt temp file: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write receipt %q: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close receipt %q: %w", path, err)
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("chmod receipt %q: %w", path, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("store receipt %q: %w", path, err)
	}
	return nil
}

// record writes the receipt after a successful install or update. The
// artifact is already on disk, so a failed write (read-only or full state
// directory) only warns: failing here would report a working install as
// failed and fail every package that requires it, while a missing receipt
// merely degrades the next probe to "unknown".
func (s receiptStore) record(rec Receipt) error {
	if err := s.write(rec); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "dotf: warning: installed %q but could not record its receipt: %v\n", rec.Package, err)
	}
	return nil
}

// remove deletes the receipt for name; a missing one is not an error.
func (s receiptStore) remove(name string) error {
	path, err := s.path(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove receipt %q: %w", path, err)
	}
	return nil
}

// forget removes the receipt after a successful remove. Like record, a
// failure only warns: the package is already gone.
func (s receiptStore) forget(name string) error {
	if err := s.remove(name); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "dotf: warning: removed %q but could not delete its receipt: %v\n", name, err)
	}
	return nil
}

// location is what a backend knows about where an installed package lives.
type location int

const (
	// locUnknown: the backend cannot tell where the package came from (a
	// vendor installer puts its binary wherever it likes).
	locUnknown location = iota
	// locOwned: the package sits where dotf itself installs it.
	locOwned
	// locElsewhere: the package is present, but not where dotf installs it.
	locElsewhere
)

// receiptPin is what the manifest/lock pins now, for comparison with a
// receipt. Version is always compared; Source, SHA256 and Asset only when set
// (a checksum or an auto-detected asset may not be known without the network).
type receiptPin struct {
	Version string
	Source  string
	SHA256  string
	Asset   string
}

// state classifies an installed package against the receipt dotf recorded
// for it. A receipt without an asset name predates the field, so its asset is
// not compared.
//
// A package found away from dotf's install location is foreign whether or not
// a receipt exists (the receipt outlived a dotf install that was replaced by
// another route). Without a receipt, a package at dotf's location, or one
// whose location the backend cannot know, predates receipts: unknown.
func (s receiptStore) state(pkg manifest.Package, want receiptPin, loc location) PackageState {
	ps := PackageState{Want: want.Version}
	if loc == locElsewhere {
		ps.State = StateForeign
		return ps
	}
	rec, ok, err := s.read(pkg.Name)
	if err != nil || !ok || rec.Backend != pkg.Backend {
		ps.State = StateUnknown
		return ps
	}
	ps.Have = rec.Version
	switch {
	case rec.Version != want.Version,
		want.Source != "" && rec.Source != want.Source,
		want.SHA256 != "" && !strings.EqualFold(rec.SHA256, want.SHA256),
		want.Asset != "" && rec.Asset != "" && rec.Asset != want.Asset:
		ps.State = StateOutdated
	default:
		ps.State = StateCurrent
	}
	return ps
}
