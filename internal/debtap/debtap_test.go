package debtap

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
)

// debFixture returns the bytes of a minimal but structurally valid .deb: the ar
// global header followed by a first member named "debian-binary". Only the
// header is meaningful to validateDeb, which is the point — the file is a .deb
// because of its structure, not its name.
func debFixture() []byte {
	var b []byte
	b = append(b, arMagic...)
	b = append(b, []byte("debian-binary   ")...) // 16-byte name field, space padded
	b = append(b, []byte("1700000000  0     0     100644  4         `\n")...)
	b = append(b, []byte("2.0\n")...)
	return b
}

// writeFixture writes content into a fresh temp file named name and returns its
// path.
func writeFixture(t *testing.T, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return path
}

// serveBytes starts a TLS httptest server returning body, and points the
// package's httpGet seam at a client that trusts it.
//
// It must be a TLS server: Acquire refuses plaintext http outright, so a
// cleartext test server would exercise the refusal rather than the download.
func serveBytes(t *testing.T, body []byte) string {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	orig := httpGet
	httpGet = srv.Client().Get
	t.Cleanup(func() { httpGet = orig })
	return srv.URL + "/app.deb"
}

// TestAcquire_URL_DownloadsAndVerifiesDigest walks the whole acquisition stage
// over real HTTP: the body is streamed to disk, hashed, structurally validated,
// and compared against a matching --sha256.
func TestAcquire_URL_DownloadsAndVerifiesDigest(t *testing.T) {
	body := debFixture()
	sum := sha256.Sum256(body)
	want := hex.EncodeToString(sum[:])

	url := serveBytes(t, body)
	c := New(nil, Dirs{Cache: t.TempDir(), DB: t.TempDir(), Pkgfile: t.TempDir()})

	path, source, got, err := c.Acquire(Options{Input: url, SHA256: want})
	if err != nil {
		t.Fatalf("Acquire() error = %v, want nil", err)
	}
	if source != SourceURL {
		t.Errorf("source = %q, want %q", source, SourceURL)
	}
	if got != want {
		t.Errorf("sha256 = %q, want %q", got, want)
	}

	// The digest must describe what actually landed on disk, not what the
	// server claimed to send.
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if string(onDisk) != string(body) {
		t.Errorf("downloaded %d bytes, want %d", len(onDisk), len(body))
	}
}

// TestAcquire_URL_FailsClosedOnDigestMismatch proves --sha256 is a gate, not a
// report: a body that hashes to something else is rejected.
func TestAcquire_URL_FailsClosedOnDigestMismatch(t *testing.T) {
	url := serveBytes(t, debFixture())
	c := New(nil, Dirs{Cache: t.TempDir(), DB: t.TempDir(), Pkgfile: t.TempDir()})

	_, _, got, err := c.Acquire(Options{
		Input:  url,
		SHA256: "0000000000000000000000000000000000000000000000000000000000000000",
	})
	if err == nil {
		t.Fatal("Acquire() error = nil, want a checksum mismatch")
	}
	if !strings.Contains(err.Error(), "checksum") {
		t.Errorf("Acquire() error = %v, want it to mention the checksum", err)
	}
	// The computed digest is still reported, so a caller can see what it got.
	if got == "" {
		t.Error("sha256 = \"\", want the computed digest even on mismatch")
	}
}

// TestAcquire_RejectsPlaintextHTTP proves the http:// refusal has no escape
// hatch: the artifact is destined to be installed as root.
func TestAcquire_RejectsPlaintextHTTP(t *testing.T) {
	c := New(nil, Dirs{Cache: t.TempDir(), DB: t.TempDir(), Pkgfile: t.TempDir()})

	_, _, _, err := c.Acquire(Options{Input: "http://example.com/app.deb"})
	if !errors.Is(err, ErrInsecureURL) {
		t.Errorf("Acquire() error = %v, want ErrInsecureURL", err)
	}
}

// TestAcquire_RejectsNonDebByMagicBytes proves classification is by structure,
// not by extension: an HTML error page saved as "app.deb" is caught here rather
// than confusing debtap later.
func TestAcquire_RejectsNonDebByMagicBytes(t *testing.T) {
	path := writeFixture(t, "app.deb", []byte("<!doctype html><title>404</title>"))
	c := New(nil, Dirs{Cache: t.TempDir(), DB: t.TempDir(), Pkgfile: t.TempDir()})

	_, source, sum, err := c.Acquire(Options{Input: path})
	if !errors.Is(err, ErrNotDeb) {
		t.Fatalf("Acquire() error = %v, want ErrNotDeb", err)
	}
	if source != SourceFile {
		t.Errorf("source = %q, want %q", source, SourceFile)
	}
	if sum == "" {
		t.Error("sha256 = \"\", want the computed digest even for a rejected file")
	}
}

// TestParseControl_SkipsContinuationLines proves an indented "Package:" inside
// a long Description cannot be mistaken for the real field.
func TestParseControl_SkipsContinuationLines(t *testing.T) {
	ctl := parseControl(strings.Join([]string{
		"Package: slack-desktop",
		"Version: 4.36.140",
		"Description: a chat app",
		" Package: not-the-real-field",
		" continued prose",
		"Architecture: amd64",
	}, "\n"))

	if ctl.Package != "slack-desktop" {
		t.Errorf("Package = %q, want %q", ctl.Package, "slack-desktop")
	}
	if ctl.Version != "4.36.140" {
		t.Errorf("Version = %q, want %q", ctl.Version, "4.36.140")
	}
}

// TestFlagLikeMetadataNeverReachesPacmanArgv is an argument-injection
// regression test.
//
// A .deb's control data and the built package's .PKGINFO are attacker
// controlled, and pacman parses any operand beginning with "-" as a FLAG with
// no reliable "--" terminator. A crafted `depend = --dbpath=…` must therefore
// never reach an argv, or it would redirect the dependency check at a database
// the attacker supplied and make it report that everything is satisfied.
func TestFlagLikeMetadataNeverReachesPacmanArgv(t *testing.T) {
	const evil = "--dbpath=/tmp/evil"

	f := exectest.NewFake()
	// Only the benign dependency may be queried.
	f.AddCommand("pacman", []string{"-T", "gtk3"}, nil, nil)

	c := New(f, Dirs{Cache: t.TempDir(), DB: t.TempDir(), Pkgfile: t.TempDir()})

	_, unresolvable, err := c.CheckDeps([]string{"gtk3", evil})
	if err != nil {
		t.Fatalf("CheckDeps() error = %v, want nil", err)
	}
	if !slices.Contains(unresolvable, evil) {
		t.Errorf("unresolvable = %v, want it to contain %q", unresolvable, evil)
	}

	// A flag-like name has no native counterpart and is never installed.
	got, perr := c.Precedence(evil)
	if perr != nil {
		t.Fatalf("Precedence() error = %v, want nil", perr)
	}
	if got != PrecedenceNone {
		t.Errorf("Precedence(%q) = %q, want %q", evil, got, PrecedenceNone)
	}
	if installed, _ := c.VerifyInstalled(evil); installed {
		t.Errorf("VerifyInstalled(%q) = true, want false", evil)
	}

	// The decisive assertion: the hostile string is in no argv, anywhere.
	for _, call := range f.CallsSnapshot() {
		for _, arg := range call.Args {
			if strings.Contains(arg, evil) {
				t.Fatalf("hostile value reached argv: %s %v", call.Name, call.Args)
			}
		}
	}
}

// TestPrecedence_AURHitUsesBareName proves the AUR advisory can fire: paru/yay
// don't regex-match by default, so the helper must be queried with the bare
// name (not "^name$") and its substring results filtered to an exact match.
func TestPrecedence_AURHitUsesBareName(t *testing.T) {
	f := exectest.NewFake()
	f.AddCommand("pacman", []string{"-Ssq", "^yay$"}, []byte(""), nil)
	f.AddPath("paru", "/usr/bin/paru")
	f.AddCommand("paru", []string{"-Ssq", "yay"}, []byte("yay\nyay-bin\n"), nil)
	c := New(f, Dirs{
		Cache:      t.TempDir(),
		DB:         t.TempDir(),
		Pkgfile:    t.TempDir(),
		PacmanSync: populatedSyncDir(t),
	})

	got, err := c.Precedence("yay")
	if err != nil {
		t.Fatalf("Precedence() error = %v, want nil", err)
	}
	if got != PrecedenceAUR {
		t.Errorf("Precedence(yay) = %q, want %q", got, PrecedenceAUR)
	}
	for _, call := range f.CallsSnapshot() {
		if call.Name == "paru" && (len(call.Args) != 2 || call.Args[1] != "yay") {
			t.Errorf("paru call = %v, want [-Ssq yay]", call.Args)
		}
	}
}

// TestPrecedence_AURSubstringOnlyIsNotHit proves bare-name AUR results are
// still filtered to exact names: a substring-only hit is not an advisory.
func TestPrecedence_AURSubstringOnlyIsNotHit(t *testing.T) {
	f := exectest.NewFake()
	f.AddCommand("pacman", []string{"-Ssq", "^yay$"}, []byte(""), nil)
	f.AddPath("paru", "/usr/bin/paru")
	f.AddCommand("paru", []string{"-Ssq", "yay"}, []byte("yay-bin\nyay-git\n"), nil)
	c := New(f, Dirs{
		Cache:      t.TempDir(),
		DB:         t.TempDir(),
		Pkgfile:    t.TempDir(),
		PacmanSync: populatedSyncDir(t),
	})

	got, err := c.Precedence("yay")
	if err != nil {
		t.Fatalf("Precedence() error = %v, want nil", err)
	}
	if got != PrecedenceNone {
		t.Errorf("Precedence(yay) = %q, want %q", got, PrecedenceNone)
	}
}

// TestPrecedence_AURHitViaYay proves yay gets the same bare-name query when
// paru is absent.
func TestPrecedence_AURHitViaYay(t *testing.T) {
	f := exectest.NewFake()
	f.AddCommand("pacman", []string{"-Ssq", "^yay$"}, []byte(""), nil)
	f.AddPath("yay", "/usr/bin/yay")
	f.AddCommand("yay", []string{"-Ssq", "yay"}, []byte("yay\n"), nil)
	c := New(f, Dirs{
		Cache:      t.TempDir(),
		DB:         t.TempDir(),
		Pkgfile:    t.TempDir(),
		PacmanSync: populatedSyncDir(t),
	})

	got, err := c.Precedence("yay")
	if err != nil {
		t.Fatalf("Precedence() error = %v, want nil", err)
	}
	if got != PrecedenceAUR {
		t.Errorf("Precedence(yay) = %q, want %q", got, PrecedenceAUR)
	}
}

// TestPrecedence_RepoHitStillUsesAnchoredRegex proves pacman keeps the
// anchored, quoted regex query.
func TestPrecedence_RepoHitStillUsesAnchoredRegex(t *testing.T) {
	f := exectest.NewFake()
	f.AddCommand("pacman", []string{"-Ssq", `^libstdc\+\+6$`}, []byte("libstdc++6\n"), nil)
	c := New(f, Dirs{Cache: t.TempDir(), DB: t.TempDir(), Pkgfile: t.TempDir()})

	got, err := c.Precedence("libstdc++6")
	if err != nil {
		t.Fatalf("Precedence() error = %v, want nil", err)
	}
	if got != PrecedenceRepo {
		t.Errorf("Precedence(libstdc++6) = %q, want %q", got, PrecedenceRepo)
	}
}

// fakeExitError produces a real *osexec.ExitError with the requested exit
// status and stderr payload, matching what os/exec.Cmd.Output populates when a
// subprocess fails.
func fakeExitError(t *testing.T, code int, stderr string) error {
	t.Helper()
	err := osexec.Command("sh", "-c", "exit $1", "--", strconv.Itoa(code)).Run()
	var ee *osexec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("expected *exec.ExitError for exit %d, got %T (%v)", code, err, err)
	}
	ee.Stderr = []byte(stderr)
	return ee
}

// populatedSyncDir creates a temp directory containing a readable core.db file
// representing a synced pacman database directory.
func populatedSyncDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "core.db"), []byte("db"), 0o600); err != nil {
		t.Fatalf("write core.db fixture: %v", err)
	}
	return dir
}

// TestPrecedence_MissingSyncDBStderrAborts proves that pacman exiting 1 with
// stderr (such as a missing sync DB warning on a host that never ran
// `pacman -Sy`) aborts the repo-precedence gate rather than returning
// PrecedenceNone.
func TestPrecedence_MissingSyncDBStderrAborts(t *testing.T) {
	tests := []struct {
		name   string
		stderr string
		want   string
	}{
		{
			name:   "missing sync db warning",
			stderr: "warning: database file for 'core' does not exist\n",
			want:   "database file for 'core' does not exist",
		},
		{
			name:   "localized missing sync db warning",
			stderr: "advertencia: el archivo de la base de datos para «core» no existe\n",
			want:   "base de datos",
		},
		{
			name:   "unreadable sync db error",
			stderr: "error: could not open file /var/lib/pacman/sync/core.db: Permission denied\n",
			want:   "Permission denied",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := exectest.NewFake()
			f.AddCommand("pacman", []string{"-Ssq", "^bash$"}, nil,
				fakeExitError(t, 1, tt.stderr))
			f.AddPath("paru", "/usr/bin/paru")
			// Even if the sync dir has a readable core.db, stderr from pacman
			// (e.g. a second repo DB missing or unreadable) must still abort.
			c := New(f, Dirs{
				Cache:      t.TempDir(),
				DB:         t.TempDir(),
				Pkgfile:    t.TempDir(),
				PacmanSync: populatedSyncDir(t),
			})

			got, err := c.Precedence("bash")
			if err == nil {
				t.Fatalf("Precedence(bash) = (%q, nil), want error", got)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err.Error(), tt.want)
			}
			for _, call := range f.CallsSnapshot() {
				if call.Name == "paru" {
					t.Errorf("AUR helper %q ran after pacman query failure", call.Name)
				}
			}
		})
	}
}

// TestPrecedence_Exit1EmptyStderr_ChecksSyncDB proves that before trusting an
// exit-1 "no match" with empty stderr, Precedence verifies that pacman's sync
// database directory exists and contains readable *.db files.
func TestPrecedence_Exit1EmptyStderr_ChecksSyncDB(t *testing.T) {
	t.Run("missing sync dir aborts", func(t *testing.T) {
		f := exectest.NewFake()
		f.AddCommand("pacman", []string{"-Ssq", "^bash$"}, nil, fakeExitError(t, 1, ""))
		missing := filepath.Join(t.TempDir(), "does-not-exist")
		c := New(f, Dirs{
			Cache:      t.TempDir(),
			DB:         t.TempDir(),
			Pkgfile:    t.TempDir(),
			PacmanSync: missing,
		})

		got, err := c.Precedence("bash")
		if err == nil {
			t.Fatalf("Precedence(bash) = (%q, nil), want error for missing sync dir", got)
		}
		if !strings.Contains(err.Error(), "missing or unreadable") {
			t.Errorf("error = %q, want it to mention missing or unreadable", err.Error())
		}
	})

	t.Run("empty sync dir aborts", func(t *testing.T) {
		f := exectest.NewFake()
		f.AddCommand("pacman", []string{"-Ssq", "^bash$"}, nil, fakeExitError(t, 1, ""))
		c := New(f, Dirs{
			Cache:      t.TempDir(),
			DB:         t.TempDir(),
			Pkgfile:    t.TempDir(),
			PacmanSync: t.TempDir(),
		})

		got, err := c.Precedence("bash")
		if err == nil {
			t.Fatalf("Precedence(bash) = (%q, nil), want error for empty sync dir", got)
		}
		if !strings.Contains(err.Error(), "no *.db files") {
			t.Errorf("error = %q, want it to mention no *.db files", err.Error())
		}
	})

	t.Run("unreadable db file aborts", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses file permission checks")
		}
		syncDir := populatedSyncDir(t)
		badDB := filepath.Join(syncDir, "extra.db")
		if err := os.WriteFile(badDB, []byte("db"), 0o000); err != nil {
			t.Fatalf("write unreadable extra.db: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(badDB, 0o600) })

		f := exectest.NewFake()
		f.AddCommand("pacman", []string{"-Ssq", "^bash$"}, nil, fakeExitError(t, 1, ""))
		c := New(f, Dirs{
			Cache:      t.TempDir(),
			DB:         t.TempDir(),
			Pkgfile:    t.TempDir(),
			PacmanSync: syncDir,
		})

		got, err := c.Precedence("bash")
		if err == nil {
			t.Fatalf("Precedence(bash) = (%q, nil), want error for unreadable db file", got)
		}
		if !strings.Contains(err.Error(), "unreadable") {
			t.Errorf("error = %q, want it to mention unreadable", err.Error())
		}
	})

	t.Run("zero-byte db file aborts", func(t *testing.T) {
		syncDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(syncDir, "core.db"), nil, 0o600); err != nil {
			t.Fatalf("write empty core.db: %v", err)
		}
		f := exectest.NewFake()
		f.AddCommand("pacman", []string{"-Ssq", "^bash$"}, nil, fakeExitError(t, 1, ""))
		c := New(f, Dirs{
			Cache:      t.TempDir(),
			DB:         t.TempDir(),
			Pkgfile:    t.TempDir(),
			PacmanSync: syncDir,
		})

		got, err := c.Precedence("bash")
		if err == nil {
			t.Fatalf("Precedence(bash) = (%q, nil), want error for zero-byte db file", got)
		}
		if !strings.Contains(err.Error(), "empty") {
			t.Errorf("error = %q, want it to mention empty", err.Error())
		}
	})

	t.Run("dotfile, directories, and dir symlinks do not satisfy db check", func(t *testing.T) {
		syncDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(syncDir, ".db"), []byte("x"), 0o600); err != nil {
			t.Fatalf("write .db: %v", err)
		}
		if err := os.Mkdir(filepath.Join(syncDir, "core.db"), 0o700); err != nil {
			t.Fatalf("mkdir core.db: %v", err)
		}
		targetDir := t.TempDir()
		if err := os.Symlink(targetDir, filepath.Join(syncDir, "extra.db")); err != nil {
			t.Fatalf("symlink extra.db: %v", err)
		}
		f := exectest.NewFake()
		f.AddCommand("pacman", []string{"-Ssq", "^bash$"}, nil, fakeExitError(t, 1, ""))
		c := New(f, Dirs{
			Cache:      t.TempDir(),
			DB:         t.TempDir(),
			Pkgfile:    t.TempDir(),
			PacmanSync: syncDir,
		})

		if got, err := c.Precedence("bash"); err == nil {
			t.Fatalf("Precedence(bash) = (%q, nil), want error when no real *.db files exist", got)
		}
	})

	t.Run("broken db symlink aborts", func(t *testing.T) {
		syncDir := populatedSyncDir(t)
		if err := os.Symlink(filepath.Join(syncDir, "missing-target"), filepath.Join(syncDir, "extra.db")); err != nil {
			t.Fatalf("symlink broken extra.db: %v", err)
		}
		f := exectest.NewFake()
		f.AddCommand("pacman", []string{"-Ssq", "^bash$"}, nil, fakeExitError(t, 1, ""))
		c := New(f, Dirs{
			Cache:      t.TempDir(),
			DB:         t.TempDir(),
			Pkgfile:    t.TempDir(),
			PacmanSync: syncDir,
		})

		if got, err := c.Precedence("bash"); err == nil {
			t.Fatalf("Precedence(bash) = (%q, nil), want error for broken db symlink", got)
		}
	})

	t.Run("unused FIFO db entry aborts without blocking", func(t *testing.T) {
		syncDir := populatedSyncDir(t)
		fifoPath := filepath.Join(syncDir, "old.db")
		if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
			t.Fatalf("mkfifo %s: %v", fifoPath, err)
		}
		f := exectest.NewFake()
		f.AddCommand("pacman", []string{"-Ssq", "^bash$"}, nil, fakeExitError(t, 1, ""))
		c := New(f, Dirs{
			Cache:      t.TempDir(),
			DB:         t.TempDir(),
			Pkgfile:    t.TempDir(),
			PacmanSync: syncDir,
		})

		got, err := c.Precedence("bash")
		if err == nil {
			t.Fatalf("Precedence(bash) = (%q, nil), want error for FIFO db entry", got)
		}
		if !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("error = %q, want it to mention not a regular file", err.Error())
		}
	})

	t.Run("symlink to regular non-empty db file is accepted", func(t *testing.T) {
		targetDir := t.TempDir()
		realDB := filepath.Join(targetDir, "real-core.db")
		if err := os.WriteFile(realDB, []byte("db"), 0o600); err != nil {
			t.Fatalf("write real-core.db: %v", err)
		}
		syncDir := t.TempDir()
		if err := os.Symlink(realDB, filepath.Join(syncDir, "core.db")); err != nil {
			t.Fatalf("symlink core.db: %v", err)
		}
		f := exectest.NewFake()
		f.AddCommand("pacman", []string{"-Ssq", "^zzznope$"}, nil, fakeExitError(t, 1, ""))
		c := New(f, Dirs{
			Cache:      t.TempDir(),
			DB:         t.TempDir(),
			Pkgfile:    t.TempDir(),
			PacmanSync: syncDir,
		})

		got, err := c.Precedence("zzznope")
		if err != nil {
			t.Fatalf("Precedence(zzznope) error = %v, want nil", err)
		}
		if got != PrecedenceNone {
			t.Errorf("Precedence(zzznope) = %q, want %q", got, PrecedenceNone)
		}
	})

	t.Run("exit 2 with empty stderr aborts", func(t *testing.T) {
		f := exectest.NewFake()
		f.AddCommand("pacman", []string{"-Ssq", "^bash$"}, nil, fakeExitError(t, 2, ""))
		c := New(f, Dirs{
			Cache:      t.TempDir(),
			DB:         t.TempDir(),
			Pkgfile:    t.TempDir(),
			PacmanSync: populatedSyncDir(t),
		})

		if got, err := c.Precedence("bash"); err == nil {
			t.Fatalf("Precedence(bash) = (%q, nil), want error for exit status 2", got)
		}
	})

	t.Run("populated readable sync dir allows genuine no-match and checks AUR", func(t *testing.T) {
		f := exectest.NewFake()
		f.AddCommand("pacman", []string{"-Ssq", "^zzznope$"}, nil, fakeExitError(t, 1, ""))
		f.AddPath("paru", "/usr/bin/paru")
		f.AddCommand("paru", []string{"-Ssq", "zzznope"}, []byte("zzznope\n"), nil)
		c := New(f, Dirs{
			Cache:      t.TempDir(),
			DB:         t.TempDir(),
			Pkgfile:    t.TempDir(),
			PacmanSync: populatedSyncDir(t),
		})

		got, err := c.Precedence("zzznope")
		if err != nil {
			t.Fatalf("Precedence(zzznope) error = %v, want nil", err)
		}
		if got != PrecedenceAUR {
			t.Errorf("Precedence(zzznope) = %q, want %q", got, PrecedenceAUR)
		}
	})
}

// TestPrecedence_Exit1EmptyStderr_UsesPacmanConfDBPath proves that when
// Dirs.PacmanSync is unset, `pacman-conf DBPath` locates the sync directory.
func TestPrecedence_Exit1EmptyStderr_UsesPacmanConfDBPath(t *testing.T) {
	t.Run("aborts when configured DBPath sync dir is empty", func(t *testing.T) {
		dbRoot := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dbRoot, "sync"), 0o700); err != nil {
			t.Fatalf("mkdir syncDir: %v", err)
		}
		f := exectest.NewFake()
		f.AddCommand("pacman", []string{"-Ssq", "^zzznope$"}, nil, fakeExitError(t, 1, ""))
		f.AddCommand("pacman-conf", []string{"DBPath"}, []byte(dbRoot+"\n"), nil)
		c := New(f, Dirs{Cache: t.TempDir(), DB: t.TempDir(), Pkgfile: t.TempDir()})

		if _, err := c.Precedence("zzznope"); err == nil {
			t.Fatal("Precedence(zzznope) error = nil, want error for empty DBPath/sync")
		}
	})

	t.Run("passes once configured DBPath sync dir has a readable db", func(t *testing.T) {
		dbRoot := t.TempDir()
		syncDir := filepath.Join(dbRoot, "sync")
		if err := os.MkdirAll(syncDir, 0o700); err != nil {
			t.Fatalf("mkdir syncDir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(syncDir, "core.db"), []byte("db"), 0o600); err != nil {
			t.Fatalf("write core.db: %v", err)
		}
		f := exectest.NewFake()
		f.AddCommand("pacman", []string{"-Ssq", "^zzznope$"}, nil, fakeExitError(t, 1, ""))
		f.AddCommand("pacman-conf", []string{"DBPath"}, []byte(dbRoot+"\n"), nil)
		c := New(f, Dirs{Cache: t.TempDir(), DB: t.TempDir(), Pkgfile: t.TempDir()})

		got, err := c.Precedence("zzznope")
		if err != nil {
			t.Fatalf("Precedence(zzznope) error = %v, want nil", err)
		}
		if got != PrecedenceNone {
			t.Errorf("Precedence(zzznope) = %q, want %q", got, PrecedenceNone)
		}
	})
}

// TestPrecedence_PartialSyncDB_Exit0NonExactMatchAborts proves that even when
// pacman exits 0 with a non-exact match (e.g. a provides/group hit from core
// while extra.db is missing, where exec.Cmd.Output discards stderr), checking
// `pacman-conf --repo-list` catches the missing repo database and aborts.
func TestPrecedence_PartialSyncDB_Exit0NonExactMatchAborts(t *testing.T) {
	t.Run("aborts when configured repo db is missing", func(t *testing.T) {
		syncDir := populatedSyncDir(t) // only core.db present; extra.db missing
		f := exectest.NewFake()
		f.AddCommand("pacman", []string{"-Ssq", "^foo$"}, []byte("foo-provider\n"), nil)
		f.AddCommand("pacman-conf", []string{"--repo-list"}, []byte("core\nextra\n"), nil)
		c := New(f, Dirs{
			Cache:      t.TempDir(),
			DB:         t.TempDir(),
			Pkgfile:    t.TempDir(),
			PacmanSync: syncDir,
		})

		got, err := c.Precedence("foo")
		if err == nil {
			t.Fatalf("Precedence(foo) = (%q, nil), want error for missing extra.db", got)
		}
		if !strings.Contains(err.Error(), `"extra"`) {
			t.Errorf("error = %q, want it to name missing repo \"extra\"", err.Error())
		}
	})

	t.Run("passes when all configured repo dbs exist and are readable", func(t *testing.T) {
		syncDir := populatedSyncDir(t)
		if err := os.WriteFile(filepath.Join(syncDir, "extra.db"), []byte("db"), 0o600); err != nil {
			t.Fatalf("write extra.db: %v", err)
		}
		f := exectest.NewFake()
		f.AddCommand("pacman", []string{"-Ssq", "^foo$"}, []byte("foo-provider\n"), nil)
		f.AddCommand("pacman-conf", []string{"--repo-list"}, []byte("core\nextra\n"), nil)
		c := New(f, Dirs{
			Cache:      t.TempDir(),
			DB:         t.TempDir(),
			Pkgfile:    t.TempDir(),
			PacmanSync: syncDir,
		})

		got, err := c.Precedence("foo")
		if err != nil {
			t.Fatalf("Precedence(foo) error = %v, want nil", err)
		}
		if got != PrecedenceNone {
			t.Errorf("Precedence(foo) = %q, want %q", got, PrecedenceNone)
		}
	})
}

// TestCheckDeps_MissingSyncDBAborts proves CheckDeps also aborts rather than
// reporting every dependency as unresolvable when pacman's sync DB is missing.
func TestCheckDeps_MissingSyncDBAborts(t *testing.T) {
	f := exectest.NewFake()
	f.AddCommand("pacman", []string{"-T", "libxss"}, []byte("libxss\n"), fakeExitError(t, 127, ""))
	f.AddCommand("pacman", []string{"-Ssq", "^libxss$"}, nil,
		fakeExitError(t, 1, "warning: database file for 'core' does not exist\n"))
	c := New(f, Dirs{
		Cache:      t.TempDir(),
		DB:         t.TempDir(),
		Pkgfile:    t.TempDir(),
		PacmanSync: populatedSyncDir(t),
	})

	_, _, err := c.CheckDeps([]string{"libxss"})
	if err == nil {
		t.Fatal("CheckDeps() error = nil, want error for missing sync DB")
	}
	if !strings.Contains(err.Error(), "database file for 'core' does not exist") {
		t.Errorf("error = %q, want it to include pacman stderr", err.Error())
	}
}

// TestParsePkgInfo_CollectsEveryDepend proves .PKGINFO's repeated depend keys
// accumulate rather than overwrite.
func TestParsePkgInfo_CollectsEveryDepend(t *testing.T) {
	pi := parsePkgInfo(strings.Join([]string{
		"# Generated by makepkg",
		"pkgname = slack-desktop",
		"pkgver = 4.36.140-1",
		"size = 112894976",
		"depend = gtk3",
		"depend = libxss",
		"unknown-future-key = ignored",
	}, "\n"))

	if pi.Name != "slack-desktop" || pi.Version != "4.36.140-1" || pi.Size != "112894976" {
		t.Errorf("PkgInfo = %+v, want name/version/size populated", pi)
	}
	if len(pi.Depends) != 2 || pi.Depends[0] != "gtk3" || pi.Depends[1] != "libxss" {
		t.Errorf("Depends = %v, want [gtk3 libxss]", pi.Depends)
	}
}
