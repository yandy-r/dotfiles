package selfupdate

import (
	"bufio"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/yandy-r/dotfiles/internal/backend"
	"github.com/yandy-r/dotfiles/internal/httpx"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// httpGet is the artifact-download seam (tarball + checksums.txt). Tests replace
// it to aim at an httptest.Server. The default bounds connect and idle time and
// honors Ctrl+C (see httpx).
var httpGet = httpx.Get

// executablePath is the running-binary seam so tests can point the replace at a
// temp file instead of the test binary itself.
var executablePath = os.Executable

// replaceBinary performs the verify-before-replace flow for the running dotf
// binary: resolve its real path, fetch and parse checksums.txt (fail-fast when
// the asset line is missing or empty), stream+verify+extract the tarball into a
// staging dir, then swap it in, keeping the old one as dotf.prev. It
// returns the resolved target path (populated even on failure, for reporting)
// and the first error encountered. The original binary is untouched on any
// pre-rename error (rollback-by-construction).
func replaceBinary(repo, tag string, info platform.Info) (string, error) {
	exe, err := resolveUpdateTarget()
	if err != nil {
		return exe, err
	}
	asset := AssetName(info)

	// Fail-fast on a missing/empty checksum BEFORE any download: VerifySHA256
	// SKIPS verification on an empty want, so an unverified replace must be
	// impossible (issue #53 security corrective).
	wantSHA, err := fetchChecksum(repo, tag, asset)
	if err != nil {
		return exe, err
	}

	staging, err := os.MkdirTemp("", "dotf-selfupdate-*")
	if err != nil {
		return exe, fmt.Errorf("self-update: create staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	if err := downloadVerifyExtract(repo, tag, asset, wantSHA, staging); err != nil {
		return exe, err
	}

	newBinary, err := findBinary(staging, binaryName)
	if err != nil {
		return exe, err
	}

	// Last exit before the binary changes: a Ctrl+C during extraction lands here.
	if err := httpx.Context().Err(); err != nil {
		return exe, fmt.Errorf("self-update: %w", err)
	}
	return exe, swapBinary(exe, newBinary)
}

// resolveExecutable returns the real path of the running binary, following a
// symlink (e.g. ~/.local/bin/dotf → the actual file) so the rename swaps the
// concrete file, not the link.
func resolveExecutable() (string, error) {
	exe, err := executablePath()
	if err != nil {
		return "", fmt.Errorf("self-update: locate running binary: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return exe, fmt.Errorf("self-update: resolve running binary %q: %w", exe, err)
	}
	return resolved, nil
}

// resolveUpdateTarget is resolveExecutable for an update. It refuses dotf.prev:
// updating from it would overwrite the known-good copy with the binary the user
// is presumably running .prev to get away from.
func resolveUpdateTarget() (string, error) {
	exe, err := resolveExecutable()
	if err == nil && strings.HasSuffix(exe, prevSuffix) {
		err = fmt.Errorf("self-update: %s is the kept previous binary; "+
			"run it with `self-update --rollback` first, then update", exe)
	}
	return exe, err
}

// fetchChecksum downloads checksums.txt for repo@tag and returns the hex sha256
// recorded for asset. A missing asset line, an empty checksum, or a read error
// is a typed error — the caller never proceeds to replace with an empty want.
func fetchChecksum(repo, tag, asset string) (string, error) {
	checksumsURL := releaseAssetURL(repo, tag, ChecksumsAsset)
	resp, err := httpGet(checksumsURL)
	if err != nil {
		return "", fmt.Errorf("self-update: fetch %s: %w", ChecksumsAsset, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("self-update: fetch %s: unexpected status %s", ChecksumsAsset, resp.Status)
	}
	return parseChecksum(resp.Body, asset)
}

// parseChecksum scans a coreutils sha256sum file ("<sha256>␠␠<filename>", a
// single space and an optional "*" binary-mode marker tolerated) for asset and
// returns its checksum. A leading path on the filename is stripped to its base.
// A missing line or an empty checksum is a typed error (fail closed).
func parseChecksum(r io.Reader, asset string) (string, error) {
	want := path.Base(asset)
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		if path.Base(strings.TrimPrefix(fields[1], "*")) != want {
			continue
		}
		if fields[0] == "" {
			return "", fmt.Errorf("self-update: %s has an empty checksum for asset %q", ChecksumsAsset, want)
		}
		return fields[0], nil
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("self-update: read %s: %w", ChecksumsAsset, err)
	}
	return "", fmt.Errorf("self-update: %s has no line for asset %q", ChecksumsAsset, want)
}

// downloadVerifyExtract streams the release tarball into a 0600 temp file
// through a sha256 TeeReader, verifies the digest against wantSHA BEFORE any
// extraction (verify-before-execute), then extracts the tar.gz into destDir
// using the shared backend primitives so the checksum/extraction contract lives
// in one Go place.
func downloadVerifyExtract(repo, tag, asset, wantSHA, destDir string) error {
	assetURL := releaseAssetURL(repo, tag, asset)
	resp, err := httpGet(assetURL)
	if err != nil {
		return fmt.Errorf("self-update: download %q: %w", assetURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("self-update: download %q: unexpected status %s", assetURL, resp.Status)
	}

	tmp, err := os.CreateTemp("", "dotf-selfupdate-dl-*")
	if err != nil {
		return fmt.Errorf("self-update: create temp download file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("self-update: chmod temp download file: %w", err)
	}

	hasher := sha256.New()
	if _, err := io.Copy(tmp, io.TeeReader(resp.Body, hasher)); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("self-update: write temp download file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("self-update: close temp download file: %w", err)
	}

	if err := backend.VerifySHA256(hasher, wantSHA); err != nil {
		return err
	}
	return backend.ExtractTarGz(tmpPath, destDir)
}

// stageFile copies src to a temp file in exe's directory (the SAME filesystem,
// so a later rename onto exe or its .prev sibling is atomic), with mode and an
// fsync, and returns the temp path. A permission failure becomes the fail-fast
// unprivileged-reinstall hint (self-update never escalates to sudo).
func stageFile(exe, src string, mode os.FileMode) (_ string, err error) {
	in, err := os.Open(src)
	if err != nil {
		return "", fmt.Errorf("self-update: open %q: %w", src, err)
	}
	defer func() { _ = in.Close() }()

	tmp, err := os.CreateTemp(filepath.Dir(exe), ".dotf-update-*")
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return "", permissionDeniedErr(exe)
		}
		return "", fmt.Errorf("self-update: stage replacement next to %q: %w", exe, err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()

	if _, err := io.Copy(tmp, in); err != nil {
		return "", fmt.Errorf("self-update: stage copy of %q: %w", src, err)
	}
	if err := tmp.Chmod(mode); err != nil {
		return "", fmt.Errorf("self-update: chmod staged binary: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return "", fmt.Errorf("self-update: sync staged binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("self-update: close staged binary: %w", err)
	}
	return tmp.Name(), nil
}

// swapBinary atomically replaces exe with a copy of newBinary, keeping exe's
// mode, and keeps the replaced binary at previousPath(exe). Both copies are
// staged before either rename, so any failure up to that point changes nothing.
// exe is renamed first: newBinary may BE the .prev file (Rollback), which must
// survive until exe holds its content. If the old binary cannot be kept, it is
// put back, so a completed swap can always be rolled back.
func swapBinary(exe, newBinary string) error {
	fi, err := os.Stat(exe)
	if err != nil {
		return fmt.Errorf("self-update: stat %q: %w", exe, err)
	}
	mode := fi.Mode().Perm()

	staged, err := stageFile(exe, newBinary, mode)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(staged) }() // gone already once renamed
	old, err := stageFile(exe, exe, mode)
	if err != nil {
		return err
	}
	keepOld := false
	defer func() {
		if !keepOld {
			_ = os.Remove(old)
		}
	}()

	if err := os.Rename(staged, exe); err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return permissionDeniedErr(exe)
		}
		return fmt.Errorf("self-update: replace %q: %w", exe, err)
	}
	if err := os.Rename(old, previousPath(exe)); err != nil {
		err = fmt.Errorf("self-update: keep the previous binary: %w", err)
		if undoErr := os.Rename(old, exe); undoErr != nil {
			keepOld = true // the only copy left of the replaced binary
			return errors.Join(err, fmt.Errorf("self-update: restore %q: %w; the replaced binary is at %s",
				exe, undoErr, old))
		}
		return err
	}
	return nil
}

// permissionDeniedErr reports that the running binary lives in a location the
// current user cannot write, and points at a manual reinstall. Self-update is
// deliberately unprivileged — it never invokes sudo — so a root-owned path is a
// hard stop, not an escalation.
func permissionDeniedErr(exe string) error {
	return fmt.Errorf("self-update: permission denied replacing %s; reinstall manually as the owner of that path "+
		"(e.g. re-run the bootstrap installer) — self-update does not use sudo", exe)
}

// findBinary walks root for a regular file whose basename equals name (the dotf
// binary among the tar.gz's LICENSE/README siblings), returning its path.
func findBinary(root, name string) (string, error) {
	var found string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type().IsRegular() && filepath.Base(p) == name {
			found = p
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("self-update: search extracted archive: %w", err)
	}
	if found == "" {
		return "", fmt.Errorf("self-update: binary %q not found in release archive", name)
	}
	return found, nil
}

// releaseAssetURL builds the download URL for an asset of the pinned release
// tag. self-update owns this builder (rather than depending on an unexported
// backend helper) so its release-URL shape is explicit and testable.
func releaseAssetURL(repo, tag, asset string) string {
	return fmt.Sprintf("https://github.com/%s/releases/download/%s/%s",
		repo, url.PathEscape(tag), url.PathEscape(asset))
}
