package backend

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// AdoptStatus classifies the outcome of Engine.Adopt for one package.
type AdoptStatus int

const (
	// AdoptSkipped means the package was not applicable on this host
	// (!HostAllows), so no verification or receipt write occurred. It is the
	// zero value so an uninitialized AdoptResult never reads as adopted.
	AdoptSkipped AdoptStatus = iota
	// AdoptAdopted means the installed copy was verified against the
	// manifest/lock pin and its receipt was written without replacing files.
	AdoptAdopted
	// AdoptMismatch means the installed copy was inspected and did not match
	// the pinned version or checksum; no receipt was written and no files
	// were replaced.
	AdoptMismatch
)

// AdoptResult is the outcome of Engine.Adopt.
type AdoptResult struct {
	Status AdoptStatus
	// Reason explains AdoptMismatch for human diagnostics (stderr).
	Reason string
}

// adopter is implemented by receipt-backed backends that can verify a
// receipt-less (StateUnknown) install against its manifest/lock pin and record
// a receipt without replacing the installed files.
type adopter interface {
	canAdopt(pkg manifest.Package, info platform.Info) bool
	adopt(pkg manifest.Package, info platform.Info) (AdoptResult, error)
}

// adoptUpdater is implemented by backends whose Update on a receipt-less
// (StateUnknown) install can verify the existing copy first and either seed
// the receipt without replacing files (adopted == true) or replace it in a
// single pass without downloading twice (adopted == false).
type adoptUpdater interface {
	updateOrAdopt(pkg manifest.Package, info platform.Info) (adopted bool, err error)
}

// CanAdopt reports whether pkg's backend can verify a receipt-less install for
// pkg on info (a pinned github-release, download-route font, exact-version
// toolchain package, or pinned-ref git-clone). It is pure/offline and honors
// HostAllows uniformly with Applicable.
func (e *Engine) CanAdopt(pkg manifest.Package, info platform.Info) bool {
	b, ok := e.backends[pkg.Backend]
	if !ok || !HostAllows(pkg, info) {
		return false
	}
	a, ok := b.(adopter)
	return ok && a.canAdopt(pkg, info)
}

// Adopt verifies a receipt-less (StateUnknown) install of pkg against its
// manifest/lock pin and records its receipt without replacing installed files.
// Backends or packages without a verifiable pin yield ActionUnsupportedError.
func (e *Engine) Adopt(pkg manifest.Package, info platform.Info) (AdoptResult, error) {
	b, ok := e.backends[pkg.Backend]
	if !ok {
		return AdoptResult{}, &UnknownBackendError{Backend: pkg.Backend}
	}
	if !HostAllows(pkg, info) {
		return AdoptResult{Status: AdoptSkipped}, nil
	}
	if a, ok := b.(adopter); ok && a.canAdopt(pkg, info) {
		return a.adopt(pkg, info)
	}
	return AdoptResult{}, &ActionUnsupportedError{Action: ActionAdopt, Backend: pkg.Backend, Package: pkg.Name}
}

// UpdateOrAdopt updates a receipt-less (StateUnknown) install: when pkg's
// backend supports verified adoption it checks whether the existing install
// already matches the pin and seeds the receipt without replacing files
// (adopted == true), falling through to an in-place update in a single pass
// when it does not (adopted == false). Backends without adoptUpdater dispatch
// straight to Engine.Update.
func (e *Engine) UpdateOrAdopt(pkg manifest.Package, info platform.Info) (adopted bool, err error) {
	b, ok := e.backends[pkg.Backend]
	if !ok {
		return false, &UnknownBackendError{Backend: pkg.Backend}
	}
	if !HostAllows(pkg, info) {
		return false, nil
	}
	if au, ok := b.(adoptUpdater); ok {
		return au.updateOrAdopt(pkg, info)
	}
	return false, e.Update(pkg, info)
}

// fileSHA256 computes the lowercase hex SHA-256 digest of the file at path.
func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// isValidSHA256Hex reports whether s is a 64-character hex-encoded SHA-256.
func isValidSHA256Hex(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// dirTreesMatch reports whether haveDir contains the exact same set of regular
// files with identical SHA-256 digests as wantDir. Missing directories, extra
// files, or symlinks inside haveDir return (false, nil).
func dirTreesMatch(wantDir, haveDir string) (bool, error) {
	fi, err := os.Lstat(haveDir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return false, nil
	}

	wantFiles, err := hashDirRegularFiles(wantDir)
	if err != nil {
		return false, err
	}
	if len(wantFiles) == 0 {
		return false, nil
	}

	haveFiles := make(map[string]string, len(wantFiles))
	mismatch := false
	err = filepath.WalkDir(haveDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == haveDir {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			mismatch = true
			return filepath.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			mismatch = true
			return filepath.SkipAll
		}
		rel, err := filepath.Rel(haveDir, path)
		if err != nil {
			return err
		}
		wantSum, ok := wantFiles[rel]
		if !ok {
			// fontconfig (e.g. fc-cache on Ubuntu) writes a .uuid file inside
			// font directories; ignore it when the archive itself has none.
			if d.Name() == ".uuid" {
				return nil
			}
			mismatch = true
			return filepath.SkipAll
		}
		sum, err := fileSHA256(path)
		if err != nil {
			return err
		}
		if !strings.EqualFold(sum, wantSum) {
			mismatch = true
			return filepath.SkipAll
		}
		haveFiles[rel] = sum
		return nil
	})
	if err != nil {
		return false, err
	}
	if mismatch || len(haveFiles) != len(wantFiles) {
		return false, nil
	}
	return true, nil
}

func hashDirRegularFiles(root string) (map[string]string, error) {
	files := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		sum, err := fileSHA256(path)
		if err != nil {
			return err
		}
		files[rel] = sum
		return nil
	})
	return files, err
}

// extractHashCache stores the SHA-256 of extracted release binaries keyed by
// the verified archive's SHA-256 and binary name, so repeat adopt/update checks
// for the same pinned archive avoid re-downloading it. Writes are best-effort;
// corrupt or symlinked entries are ignored (fail closed to a fresh download).
type extractHashCache struct {
	dir func() (string, error)
}

func (c extractHashCache) root() (string, error) {
	if c.dir != nil {
		return c.dir()
	}
	return defaultExtractHashCacheDir()
}

func defaultExtractHashCacheDir() (string, error) {
	if cache := os.Getenv("XDG_CACHE_HOME"); filepath.IsAbs(cache) {
		return filepath.Join(cache, "dotf", "extract-hashes"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".cache", "dotf", "extract-hashes"), nil
}

func (c extractHashCache) path(archiveSHA string) (string, string, error) {
	if !isValidSHA256Hex(archiveSHA) {
		return "", "", fmt.Errorf("invalid archive sha256")
	}
	dir, err := c.root()
	if err != nil {
		return "", "", err
	}
	return dir, filepath.Join(dir, strings.ToLower(archiveSHA)+".json"), nil
}

// get returns the cached extracted-binary SHA-256 for (archiveSHA, binary).
func (c extractHashCache) get(archiveSHA, binary string) (string, bool) {
	if binary == "" {
		return "", false
	}
	dir, path, err := c.path(archiveSHA)
	if err != nil {
		return "", false
	}
	if isSymlink(filepath.Dir(dir)) || isSymlink(dir) || isSymlink(path) {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var entries map[string]string
	if err := json.Unmarshal(data, &entries); err != nil {
		return "", false
	}
	sum, ok := entries[binary]
	if !ok || !isValidSHA256Hex(sum) {
		return "", false
	}
	return strings.ToLower(sum), true
}

// put records binarySHA for (archiveSHA, binary) atomically. Errors are ignored
// because caching is strictly an optimization.
func (c extractHashCache) put(archiveSHA, binary, binarySHA string) {
	if binary == "" || !isValidSHA256Hex(binarySHA) {
		return
	}
	dir, path, err := c.path(archiveSHA)
	if err != nil {
		return
	}
	if isSymlink(filepath.Dir(dir)) || isSymlink(dir) || isSymlink(path) {
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	entries := make(map[string]string)
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &entries)
	}
	if entries == nil {
		entries = make(map[string]string)
	}
	entries[binary] = strings.ToLower(binarySHA)
	encoded, err := json.Marshal(entries)
	if err != nil {
		return
	}
	encoded = append(encoded, '\n')

	tmp, err := os.CreateTemp(dir, ".hash-*")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
	}
}

func isSymlink(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}
