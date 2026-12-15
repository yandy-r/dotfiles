package backend

import (
	"bytes"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Fixtures made with Python's bz2/tarfile (the Go stdlib has no bzip2 writer):
// a USTAR tar holding "tool" (mode 0755, "#!/bin/sh\necho bz\n"), bzip2'd; and
// a single-file bzip2 of "#!/bin/sh\necho single\n".
const (
	tarBz2Hex    = "425a68393141592653598f362ed00000797b80ca9040006800d78000047a659e10080820005446a9ea019000f480dea4125268641a00001a477ac91081d2a10887573c6d2f9d02181f70d3bbe38798d027310241422f17ecd9c16aac1e5ff318c772cae2f95a64ec40089f8bb9229c2848479b176800"
	singleBz2Hex = "425a6839314159265359e5d051de0000025180001068009ae58800200022830837a50a60002784341b91d95564563abe2ee48a70a121cba0a3bc"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("hex fixture: %v", err)
	}
	return b
}

// serveVerified serves payload at /<asset> and runs fetchVerifyExtract with
// the payload's real checksum, so any failure is about the format, never the
// digest.
func serveVerified(t *testing.T, payload []byte, asset string) (string, error) {
	t.Helper()
	destDir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	return destDir, fetchVerifyExtract(srv.URL+"/"+asset, sha256Hex(payload), destDir, asset)
}

// TestDownload_UnsupportedArchiveFailsClosed is the YAN-1409 regression: an
// xz/zstd/7z archive (or unrecognized content) used to be classified "binary"
// and installed verbatim, still compressed, as an executable. It must now fail
// with *UnsupportedFormatError and leave nothing in destDir.
func TestDownload_UnsupportedArchiveFailsClosed(t *testing.T) {
	cases := []struct {
		name, asset, format string
		payload             []byte
	}{
		{"xz", "tool-1.0-x86_64-unknown-linux-gnu.tar.xz", "xz", []byte("\xfd7zXZ\x00\x00\x04\xe6\xd6\xb4\x46 rest")},
		{"zstd", "tool-linux-amd64.tar.zst", "zstd", []byte("\x28\xb5\x2f\xfd\x04\x00 rest")},
		{"7z", "tool-linux-amd64.7z", "7z", []byte("7z\xbc\xaf\x27\x1c\x00\x04 rest")},
		{"unknown", "tool-linux-amd64", "unknown", []byte("just some text, not an executable\n")},
		{"empty", "tool-linux-amd64", "unknown", []byte{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			destDir, err := serveVerified(t, tc.payload, tc.asset)
			var ufe *UnsupportedFormatError
			if !errors.As(err, &ufe) {
				t.Fatalf("fetchVerifyExtract() error = %v, want *UnsupportedFormatError", err)
			}
			if ufe.Format != tc.format {
				t.Errorf("Format = %q, want %q", ufe.Format, tc.format)
			}
			entries, rerr := os.ReadDir(destDir)
			if rerr != nil {
				t.Fatalf("ReadDir() error = %v", rerr)
			}
			if len(entries) != 0 {
				t.Errorf("destDir has %d entries, want none placed", len(entries))
			}
		})
	}
}

// TestDownload_TarBz2 extracts a bzip2-compressed tar through the shared
// traversal-guarded tar extractor.
func TestDownload_TarBz2(t *testing.T) {
	destDir, err := serveVerified(t, mustHex(t, tarBz2Hex), "tool-linux-amd64.tar.bz2")
	if err != nil {
		t.Fatalf("fetchVerifyExtract() error = %v, want nil", err)
	}
	got, err := os.ReadFile(filepath.Join(destDir, "tool"))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if want := []byte("#!/bin/sh\necho bz\n"); !bytes.Equal(got, want) {
		t.Errorf("extracted = %q, want %q", got, want)
	}
}

// TestDownload_SingleBz2 decompresses a single-file .bz2 under the asset name
// minus ".bz2", executable.
func TestDownload_SingleBz2(t *testing.T) {
	destDir, err := serveVerified(t, mustHex(t, singleBz2Hex), "tool_Linux_x86_64.bz2")
	if err != nil {
		t.Fatalf("fetchVerifyExtract() error = %v, want nil", err)
	}
	out := filepath.Join(destDir, "tool_Linux_x86_64")
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if want := []byte("#!/bin/sh\necho single\n"); !bytes.Equal(got, want) {
		t.Errorf("decompressed = %q, want %q", got, want)
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Errorf("bz2 output mode = %o, want executable", info.Mode().Perm())
	}
}

// TestDetectFormat_Executables covers the contents still placed verbatim.
func TestDetectFormat_Executables(t *testing.T) {
	for name, magic := range map[string][]byte{
		"elf":       []byte("\x7fELF\x02\x01"),
		"macho64le": {0xcf, 0xfa, 0xed, 0xfe, 0x07, 0x00},
		"macho32be": {0xfe, 0xed, 0xfa, 0xce, 0x00, 0x00},
		"fat":       {0xca, 0xfe, 0xba, 0xbe, 0x00, 0x00},
		"script":    []byte("#!/bin/sh\n"),
	} {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "a")
			if err := os.WriteFile(p, magic, 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := detectFormat(p)
			if err != nil || got != "binary" {
				t.Errorf("detectFormat() = %q, %v; want \"binary\"", got, err)
			}
		})
	}
}

// TestNotInstallable_UnsupportedArchives keeps the auto-matcher from picking an
// archive fetchVerifyExtract cannot extract, while tar.bz2 stays eligible.
func TestNotInstallable_UnsupportedArchives(t *testing.T) {
	for _, name := range []string{
		"tool-1.0-x86_64-unknown-linux-gnu.tar.xz", "tool-linux-amd64.txz",
		"tool-linux-amd64.tar.zst", "tool-linux-amd64.tzst", "tool-linux-amd64.7z",
	} {
		if !notInstallable(name, nil) {
			t.Errorf("notInstallable(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"tool-linux-amd64.tar.bz2", "tool-linux-amd64.tar.gz", "tool-linux-amd64.zip"} {
		if notInstallable(name, nil) {
			t.Errorf("notInstallable(%q) = true, want false", name)
		}
	}
}
