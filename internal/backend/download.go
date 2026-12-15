package backend

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// httpGet is the HTTP fetch entry point; tests may replace it to aim at an
// httptest.Server. The production fetch copies http.DefaultClient AT CALL TIME
// (so a test-installed client/transport — e.g. one trusting an httptest TLS
// cert — is honored) and layers a fail-closed CheckRedirect on top: a redirect
// to a non-https target (https → http downgrade, or an http hop after the
// first) is rejected, and the chain is capped at 5 redirects, so a misbehaving
// mirror cannot loop or strip TLS.
var httpGet = func(url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(downloadCtx(), http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	// The client is copied from http.DefaultClient AT CALL TIME (test-installed
	// transports honored); only the request is context-bound, so redirect
	// handling and the default transport are unchanged.
	c := *http.DefaultClient
	c.CheckRedirect = checkRedirect
	return c.Do(req)
}

// downloadCtxMu guards downloadCtxVar: WithDownloadContext is a package-level
// restore-function seam, so concurrent mutation must not race. The CLI sets it
// once per run; tests are non-parallel but stay race-detector-clean anyway.
var downloadCtxMu sync.Mutex

// downloadCtxVar is the context every backend HTTP fetch is bound to. nil
// behaves exactly like context.Background(): no cancellation, identical wire
// behavior to the previous plain c.Get(url).
var downloadCtxVar context.Context

// downloadCtx returns the active download context (Background when unset).
func downloadCtx() context.Context {
	downloadCtxMu.Lock()
	defer downloadCtxMu.Unlock()
	if downloadCtxVar == nil {
		return context.Background()
	}
	return downloadCtxVar
}

// WithDownloadContext binds all subsequent backend HTTP fetches to ctx:
// canceling ctx aborts the in-flight request (NewRequestWithContext). The
// returned func restores the previous binding (Background when none). The
// transport and redirect policy are untouched — only request lifetime changes.
func WithDownloadContext(ctx context.Context) func() {
	downloadCtxMu.Lock()
	prev := downloadCtxVar
	downloadCtxVar = ctx
	downloadCtxMu.Unlock()
	return func() {
		downloadCtxMu.Lock()
		downloadCtxVar = prev
		downloadCtxMu.Unlock()
	}
}

// checkRedirect is the shared fail-closed redirect policy: max 5 hops, and any
// hop after the first must stay on https.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return fmt.Errorf("stopped after 5 redirects")
	}
	if req.URL.Scheme != "https" && len(via) > 0 {
		return fmt.Errorf("reject redirect to non-https URL %q", req.URL)
	}
	return nil
}

// fetchVerifyFile downloads url to a mode-0600 temp file, streaming through
// io.TeeReader so the hasher sees every byte, and verifies the SHA-256 digest
// when wantSHA256 is non-empty (empty skips the check). It performs NO
// extraction; the caller removes the returned path.
func fetchVerifyFile(url, wantSHA256, dir, name string) (string, error) {
	resp, err := httpGet(url)
	if err != nil {
		return "", fmt.Errorf("download %q: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %q: unexpected status %s", url, resp.Status)
	}

	tmp, err := os.CreateTemp(dir, name)
	if err != nil {
		return "", fmt.Errorf("create temp download file: %w", err)
	}
	tmpPath := tmp.Name()
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("chmod temp download file: %w", err)
	}

	hasher := sha256.New()
	tee := io.TeeReader(resp.Body, hasher)

	if _, err := io.Copy(tmp, tee); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write temp download file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close temp download file: %w", err)
	}

	if err := VerifySHA256(hasher, wantSHA256); err != nil {
		return "", err
	}

	removeTmp = false
	return tmpPath, nil
}

// fetchVerifyExtract downloads url, verifies its SHA-256 digest when
// wantSHA256 is non-empty, and extracts (or places) the artifact into destDir.
//
// Verification runs before any byte is written to destDir
// (verify-before-execute). The artifact FORMAT is decided by magic bytes
// (detectFormat), not the URL suffix: gzip → tar.gz or single-file .gz, bzip2
// → tar.bz2 or single-file .bz2, zip → .zip, and an ELF/Mach-O/shebang file is
// a bare binary. xz, zstd and 7z, and any other unrecognized content, fail
// closed with an *UnsupportedFormatError rather than being installed verbatim.
// assetName names the output for the single-file and bare-binary cases (a
// trailing ".gz"/".bz2" is stripped); it is unused for tar/zip archives, whose
// entry names come from the archive.
func fetchVerifyExtract(url, wantSHA256, destDir, assetName string) error {
	tmpPath, err := fetchVerifyFile(url, wantSHA256, "", "dotf-dl-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmpPath) }()

	format, err := detectFormat(tmpPath)
	if err != nil {
		return err
	}

	switch format {
	case "tar.gz":
		return ExtractTarGz(tmpPath, destDir)
	case "zip":
		return extractZip(tmpPath, destDir)
	case "gz":
		return extractGz(tmpPath, destDir, gzOutputName(assetName))
	case "tar.bz2":
		return extractTarBz2(tmpPath, destDir)
	case "bz2":
		return extractBz2(tmpPath, destDir, bz2OutputName(assetName))
	case "binary":
		return placeBinary(tmpPath, destDir, outputName(assetName))
	default:
		return &UnsupportedFormatError{Asset: outputName(assetName), Format: format}
	}
}

// UnsupportedFormatError reports a verified download whose content is neither
// an archive dotf can extract nor a recognizable executable. Format names the
// detected container ("xz", "zstd", "7z") or "unknown". The artifact is never
// placed on disk, so a still-compressed file cannot be installed as a binary.
type UnsupportedFormatError struct {
	// Asset is the asset's file name.
	Asset string
	// Format is the detected (unsupported) format.
	Format string
}

func (e *UnsupportedFormatError) Error() string {
	if e.Format == "unknown" {
		return fmt.Sprintf("unsupported artifact %q: not a tar.gz, tar.bz2, zip, gz or bz2 archive, nor an ELF, Mach-O or script executable", e.Asset)
	}
	return fmt.Sprintf("unsupported archive format %q for %q: dotf extracts tar.gz, tar.bz2, zip, gz and bz2 (pin a different asset)", e.Format, e.Asset)
}

// fetchSHA256 downloads url and returns the hex-encoded sha256 of its body,
// performing NO extraction and writing no temp file (the bytes are streamed
// straight through the hasher). It is the record side of the lock workflow:
// `dotf lock` calls it via a backend Resolve to freeze an artifact's checksum.
func fetchSHA256(url string) (string, error) {
	resp, err := httpGet(url)
	if err != nil {
		return "", fmt.Errorf("download %q: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %q: unexpected status %s", url, resp.Status)
	}

	hasher := sha256.New()
	if _, err := io.Copy(hasher, resp.Body); err != nil {
		return "", fmt.Errorf("hash download %q: %w", url, err)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// VerifySHA256 compares hasher's accumulated digest against the hex-encoded
// wantSHA256 in constant time, returning nil on a match and a typed mismatch
// error otherwise. An EMPTY wantSHA256 SKIPS verification and returns nil, so
// callers that must fail closed (e.g. self-update) MUST reject an empty want
// BEFORE calling this. It is exported so internal/selfupdate reuses the exact
// same digest-compare primitive bootstrap.sh mirrors, keeping the checksum
// contract in one Go place (issue #53).
func VerifySHA256(hasher hash.Hash, wantSHA256 string) error {
	if wantSHA256 == "" {
		return nil
	}

	want, err := hex.DecodeString(wantSHA256)
	if err != nil {
		return fmt.Errorf("decode expected SHA256: %w", err)
	}
	if len(want) != sha256.Size {
		return fmt.Errorf("expected SHA256 length %d, got %d", sha256.Size, len(want))
	}

	got := hasher.Sum(nil)
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return fmt.Errorf("SHA256 mismatch: verification failed")
	}
	return nil
}

// detectFormat classifies the downloaded artifact at path by magic bytes:
// gzip (1f 8b) resolves to "tar.gz" when the decompressed stream carries the
// tar "ustar" magic, else single-file "gz"; bzip2 ("BZh") likewise to "tar.bz2"
// or "bz2"; zip (50 4b 03 04) is "zip"; xz, zstd and 7z are reported by name so
// the caller fails closed; an ELF, Mach-O or "#!" script is a bare "binary";
// anything else is "unknown". The extension is deliberately ignored — a
// mislabeled or extension-less asset is classified by its contents.
func detectFormat(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open download for sniffing: %w", err)
	}
	defer func() { _ = f.Close() }()

	buf := make([]byte, 6)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return "", fmt.Errorf("read download magic bytes: %w", err)
	}
	magic := buf[:n]

	switch {
	case bytes.HasPrefix(magic, []byte{0x1f, 0x8b}):
		if gzIsTar(path) {
			return "tar.gz", nil
		}
		return "gz", nil
	case bytes.HasPrefix(magic, []byte("BZh")):
		if bz2IsTar(path) {
			return "tar.bz2", nil
		}
		return "bz2", nil
	case bytes.HasPrefix(magic, []byte{0x50, 0x4b, 0x03, 0x04}):
		return "zip", nil
	case bytes.HasPrefix(magic, []byte{0xfd, '7', 'z', 'X', 'Z', 0x00}):
		return "xz", nil
	case bytes.HasPrefix(magic, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		return "zstd", nil
	case bytes.HasPrefix(magic, []byte{'7', 'z', 0xbc, 0xaf, 0x27, 0x1c}):
		return "7z", nil
	case isExecutableMagic(magic):
		return "binary", nil
	default:
		return "unknown", nil
	}
}

// isExecutableMagic reports whether magic opens an ELF object, a Mach-O image
// (32/64-bit, either byte order, or a universal "fat" binary), or a "#!"
// script — the only contents placed verbatim as a bare binary.
func isExecutableMagic(magic []byte) bool {
	if bytes.HasPrefix(magic, []byte{0x7f, 'E', 'L', 'F'}) || bytes.HasPrefix(magic, []byte("#!")) {
		return true
	}
	for _, m := range [][]byte{
		{0xfe, 0xed, 0xfa, 0xce}, {0xce, 0xfa, 0xed, 0xfe}, // Mach-O 32-bit
		{0xfe, 0xed, 0xfa, 0xcf}, {0xcf, 0xfa, 0xed, 0xfe}, // Mach-O 64-bit
		{0xca, 0xfe, 0xba, 0xbe}, // universal (fat)
	} {
		if bytes.HasPrefix(magic, m) {
			return true
		}
	}
	return false
}

// gzIsTar reports whether the gzip stream at path decompresses to a tar archive,
// by checking for the "ustar" magic at offset 257 of the first (512-byte) tar
// header block. A stream that decompresses to fewer than 262 bytes is treated as
// a single-file gzip (not a tar).
func gzIsTar(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return false
	}
	defer func() { _ = gz.Close() }()

	buf := make([]byte, 262)
	if _, err := io.ReadFull(gz, buf); err != nil {
		return false
	}
	return string(buf[257:262]) == "ustar"
}

// bz2IsTar is gzIsTar for a bzip2 stream.
func bz2IsTar(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()

	buf := make([]byte, 262)
	if _, err := io.ReadFull(bzip2.NewReader(f), buf); err != nil {
		return false
	}
	return string(buf[257:262]) == "ustar"
}

// extractTarBz2 extracts the bzip2-compressed tar archive at archivePath into
// destDir through the shared extractTar traversal guard.
func extractTarBz2(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open tar.bz2 archive: %w", err)
	}
	defer func() { _ = f.Close() }()

	return extractTar(tar.NewReader(bzip2.NewReader(f)), destDir)
}

// extractBz2 decompresses a single-file bzip2 artifact into destDir under
// outName, executable, exactly as extractGz does for gzip.
func extractBz2(archivePath, destDir, outName string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open bz2 artifact: %w", err)
	}
	defer func() { _ = f.Close() }()

	return writeExecutable(bzip2.NewReader(f), destDir, outName)
}

// extractGz gunzips a single-file gzip artifact at archivePath into destDir
// under outName, marking it executable (0o755). The output path is guarded by
// safeExtractPath just like archive entries.
func extractGz(archivePath, destDir, outName string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open gz artifact: %w", err)
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("gzip reader: %w", err)
	}
	defer func() { _ = gz.Close() }()

	return writeExecutable(gz, destDir, outName)
}

// writeExecutable streams r into destDir/outName with mode 0o755, guarding the
// output path with safeExtractPath like every archive entry.
func writeExecutable(r io.Reader, destDir, outName string) error {
	target, err := safeExtractPath(filepath.Clean(destDir), outName)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("create parent directory for %q: %w", target, err)
	}

	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("create file %q: %w", target, err)
	}
	if _, err := io.Copy(out, r); err != nil {
		_ = out.Close()
		return fmt.Errorf("write file %q: %w", target, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close file %q: %w", target, err)
	}
	return nil
}

// placeBinary copies a bare-binary artifact at srcPath into destDir under
// outName with mode 0o755. The output path is guarded by safeExtractPath.
func placeBinary(srcPath, destDir, outName string) error {
	target, err := safeExtractPath(filepath.Clean(destDir), outName)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("create parent directory for %q: %w", target, err)
	}
	return copyFile(srcPath, target, 0o755)
}

// outputName derives the on-disk name for a gz/bare artifact from assetName,
// falling back to a generic name when assetName is empty or path-only.
func outputName(assetName string) string {
	base := filepath.Base(assetName)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "artifact"
	}
	return base
}

// gzOutputName is outputName with a single trailing ".gz" stripped, so a
// "lefthook_..._Linux_x86_64.gz" artifact lands as "lefthook_..._Linux_x86_64".
func gzOutputName(assetName string) string {
	return strings.TrimSuffix(outputName(assetName), ".gz")
}

// bz2OutputName is gzOutputName for a single-file ".bz2" artifact.
func bz2OutputName(assetName string) string {
	return strings.TrimSuffix(outputName(assetName), ".bz2")
}

// ExtractTarGz extracts the gzip-compressed tar archive at archivePath into
// destDir, applying the same path-traversal guard (safeExtractPath) as every
// other extractor here. It is exported so internal/selfupdate reuses this exact
// extraction primitive rather than duplicating archive handling (issue #53).
func ExtractTarGz(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open tar.gz archive: %w", err)
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("gzip reader: %w", err)
	}
	defer func() { _ = gz.Close() }()

	return extractTar(tar.NewReader(gz), destDir)
}

func extractTar(tr *tar.Reader, destDir string) error {
	destDir = filepath.Clean(destDir)

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read tar entry: %w", err)
		}

		target, err := safeExtractPath(destDir, hdr.Name)
		if err != nil {
			return err
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return fmt.Errorf("create directory %q: %w", target, err)
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return fmt.Errorf("create parent directory for %q: %w", target, err)
			}

			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, hdr.FileInfo().Mode().Perm())
			if err != nil {
				return fmt.Errorf("create file %q: %w", target, err)
			}

			if _, err := io.Copy(out, tr); err != nil {
				_ = out.Close()
				return fmt.Errorf("write file %q: %w", target, err)
			}
			if err := out.Close(); err != nil {
				return fmt.Errorf("close file %q: %w", target, err)
			}

			if hdr.FileInfo().Mode()&0o111 != 0 {
				if err := os.Chmod(target, 0o755); err != nil {
					return fmt.Errorf("chmod binary %q: %w", target, err)
				}
			}
		default:
			// Skip symlinks, hard links, and other special entries.
			continue
		}
	}
}

func extractZip(archivePath, destDir string) error {
	info, err := os.Stat(archivePath)
	if err != nil {
		return fmt.Errorf("stat zip archive: %w", err)
	}

	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open zip archive: %w", err)
	}
	defer func() { _ = f.Close() }()

	zr, err := zip.NewReader(f, info.Size())
	if err != nil {
		return fmt.Errorf("zip reader: %w", err)
	}

	destDir = filepath.Clean(destDir)

	for _, entry := range zr.File {
		target, err := safeExtractPath(destDir, entry.Name)
		if err != nil {
			return err
		}

		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return fmt.Errorf("create directory %q: %w", target, err)
			}
			continue
		}

		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("create parent directory for %q: %w", target, err)
		}

		mode := entry.Mode().Perm()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return fmt.Errorf("create file %q: %w", target, err)
		}

		rc, err := entry.Open()
		if err != nil {
			_ = out.Close()
			return fmt.Errorf("open zip entry %q: %w", entry.Name, err)
		}

		if _, err := io.Copy(out, rc); err != nil {
			_ = rc.Close()
			_ = out.Close()
			return fmt.Errorf("write zip entry %q: %w", entry.Name, err)
		}
		if err := rc.Close(); err != nil {
			_ = out.Close()
			return fmt.Errorf("close zip entry %q: %w", entry.Name, err)
		}
		if err := out.Close(); err != nil {
			return fmt.Errorf("close file %q: %w", target, err)
		}

		if entry.Mode()&0o111 != 0 {
			if err := os.Chmod(target, 0o755); err != nil {
				return fmt.Errorf("chmod binary %q: %w", target, err)
			}
		}
	}

	return nil
}

func safeExtractPath(destDir, name string) (string, error) {
	cleanName := filepath.Clean(name)
	if filepath.IsAbs(cleanName) {
		return "", fmt.Errorf("reject absolute archive path %q", name)
	}
	if cleanName == ".." || strings.HasPrefix(cleanName, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("reject path traversal in archive entry %q", name)
	}

	target := filepath.Clean(filepath.Join(destDir, cleanName))
	rel, err := filepath.Rel(destDir, target)
	if err != nil {
		return "", fmt.Errorf("resolve archive entry %q: %w", name, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("reject path traversal in archive entry %q", name)
	}

	return target, nil
}
