package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yandy-r/dotfiles/internal/httpx"
)

// Like selfupdate_test.go, these reassign package globals: no t.Parallel.

func wantFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Errorf("%s = %q, want %q", filepath.Base(path), got, want)
	}
}

// wantOnly asserts dir holds exactly names, so no staging file was left behind.
func wantOnly(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(entries))
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, " ") != strings.Join(names, " ") {
		t.Errorf("dir holds %v, want %v", got, names)
	}
}

func serveRelease(t *testing.T, content string) *releaseServer {
	t.Helper()
	asset := AssetName(linuxAMD64)
	tarball := buildTarGz(t, map[string][]byte{"dotf": []byte(content)})
	return newReleaseServer(t, asset, tarball, fmt.Sprintf("%s  %s\n", sha256Hex(tarball), asset))
}

// serveTags answers GET /releases/tags/<tag> for the given tags and 404s
// everything else, including /releases/latest.
func serveTags(t *testing.T, tags ...string) {
	t.Helper()
	withGitHubAPI(t, func(w http.ResponseWriter, r *http.Request) {
		for _, tag := range tags {
			if strings.HasSuffix(r.URL.Path, "/releases/tags/"+tag) {
				_, _ = fmt.Fprintf(w, `{"tag_name":%q}`, tag)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	})
}

func TestUpdateThenRollbackTwice(t *testing.T) {
	serveRelease(t, "NEW")
	withLatest(t, "v0.2.0")
	withVersion(t, "0.1.0")
	exe := installBinary(t, "OLD", 0o700)
	prev := exe + ".prev"

	res, err := Run(Options{}, linuxAMD64)
	if err != nil {
		t.Fatalf("Run err = %v", err)
	}
	if res.Previous != prev {
		t.Errorf("Previous = %q, want %q", res.Previous, prev)
	}
	wantFile(t, exe, "NEW")
	wantFile(t, prev, "OLD")

	if res, err := Rollback(true, linuxAMD64); err != nil || res.Target != exe || res.Previous != prev {
		t.Fatalf("Rollback(dry-run) = %+v, %v", res, err)
	}
	wantFile(t, exe, "NEW")

	if _, err := Rollback(false, linuxAMD64); err != nil {
		t.Fatalf("Rollback err = %v", err)
	}
	wantFile(t, exe, "OLD")
	wantFile(t, prev, "NEW")
	if fi, err := os.Stat(exe); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("mode after rollback = %v, %v; want 0700", fi, err)
	}

	if _, err := Rollback(false, linuxAMD64); err != nil {
		t.Fatalf("second Rollback err = %v", err)
	}
	wantFile(t, exe, "NEW")
	wantFile(t, prev, "OLD")
	wantOnly(t, filepath.Dir(exe), "dotf", "dotf.prev")
}

func TestRollback_NoPrevious(t *testing.T) {
	exe := installBinary(t, "OLD", 0o755)
	if _, err := Rollback(false, linuxAMD64); !errors.Is(err, ErrNoPrevious) {
		t.Errorf("err = %v, want ErrNoPrevious", err)
	}
	if err := os.WriteFile(exe+".prev", nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Rollback(false, linuxAMD64); !errors.Is(err, ErrNoPrevious) {
		t.Errorf("empty .prev: err = %v, want ErrNoPrevious", err)
	}
	wantFile(t, exe, "OLD")
}

// A release too broken to start is rolled back by running dotf.prev itself;
// updating from it is refused, since that would overwrite the good copy.
func TestRunningAsPrevious(t *testing.T) {
	rs := serveRelease(t, "NEWER")
	withLatest(t, "v0.3.0")
	withVersion(t, "0.1.0")
	exe := installBinary(t, "BROKEN", 0o755)
	prev := exe + ".prev"
	if err := os.WriteFile(prev, []byte("GOOD"), 0o755); err != nil {
		t.Fatal(err)
	}
	executablePath = func() (string, error) { return prev, nil } // restored by installBinary

	if _, err := Run(Options{}, linuxAMD64); err == nil || !strings.Contains(err.Error(), "--rollback") {
		t.Errorf("Run from dotf.prev err = %v, want a --rollback hint", err)
	}
	if _, err := Run(Options{DryRun: true}, linuxAMD64); err == nil {
		t.Error("--dry-run from dotf.prev promised an update the real run refuses")
	}
	if rs.assetHits.Load() != 0 {
		t.Error("Run from dotf.prev downloaded the release")
	}
	if _, err := Rollback(false, linuxAMD64); err != nil {
		t.Fatalf("Rollback err = %v", err)
	}
	wantFile(t, exe, "GOOD")
	wantFile(t, prev, "BROKEN")
}

// When the old binary cannot be kept, the update must be undone, not left in
// place without a way back.
func TestRun_UndoesSwapWhenPreviousCannotBeKept(t *testing.T) {
	serveRelease(t, "NEW")
	withLatest(t, "v0.2.0")
	withVersion(t, "0.1.0")
	exe := installBinary(t, "OLD", 0o755)
	if err := os.Mkdir(exe+".prev", 0o755); err != nil { // a file cannot replace a directory
		t.Fatal(err)
	}
	res, err := Run(Options{}, linuxAMD64)
	if err == nil || res.Updated {
		t.Fatalf("Run = %+v, %v; want an error and no update", res, err)
	}
	wantFile(t, exe, "OLD")
	wantOnly(t, filepath.Dir(exe), "dotf", "dotf.prev")
}

func TestRun_PinnedVersion(t *testing.T) {
	serveTags(t, "v0.1.0", "v0.2.0", "v0.3.0", "v0.2.0+build.2")
	withVersion(t, "0.2.0")
	orig := latestRelease
	latestRelease = func(string) (string, error) {
		t.Error("a pinned run looked up the latest release")
		return "", errors.New("unexpected")
	}
	t.Cleanup(func() { latestRelease = orig })

	for _, tc := range []struct {
		pin, pinned string
		updated     bool
	}{
		{"v0.1.0", "0.1.0", true}, // downgrade, no --force needed
		{"0.3.0", "0.3.0", true},  // the leading v is optional
		{"v0.2.0+build.2", "0.2.0+build.2", true},
		{"v0.2.0", "0.2.0", false},
	} {
		t.Run(tc.pin, func(t *testing.T) {
			rs := serveRelease(t, "PINNED")
			exe := installBinary(t, "OLD", 0o755)
			res, err := Run(Options{Version: tc.pin}, linuxAMD64)
			if err != nil {
				t.Fatalf("Run err = %v", err)
			}
			if res.Pinned != tc.pinned || res.Latest != "" || res.Updated != tc.updated || res.Available != tc.updated {
				t.Errorf("Result = %+v", res)
			}
			want, hits := "OLD", int64(0)
			if tc.updated {
				want, hits = "PINNED", 1
			}
			wantFile(t, exe, want)
			if got := rs.assetHits.Load(); got != hits {
				t.Errorf("asset downloads = %d, want %d", got, hits)
			}
		})
	}
}

func TestRun_PinnedVersionErrors(t *testing.T) {
	serveTags(t, "v0.1.0")
	withVersion(t, "0.2.0")
	exe := installBinary(t, "OLD", 0o755)

	for _, bad := range []string{"latest", "v1.2", "../v1.0.0"} {
		if _, err := Run(Options{Version: bad}, linuxAMD64); !errors.Is(err, ErrInvalidVersion) {
			t.Errorf("Run(%q) err = %v, want ErrInvalidVersion", bad, err)
		}
	}
	_, err := Run(Options{Version: "v9.9.9"}, linuxAMD64)
	if err == nil || !strings.Contains(err.Error(), "no published release v9.9.9") {
		t.Errorf("unknown tag err = %v", err)
	}
	wantFile(t, exe, "OLD")
}

// A cancel in the middle of the download must unwind with the binary untouched
// and nothing left in the temp or install directory.
func TestRun_CancelMidDownload(t *testing.T) {
	asset := AssetName(linuxAMD64)
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/"+ChecksumsAsset) {
			_, _ = fmt.Fprintf(w, "%s  %s\n", strings.Repeat("0", 64), asset)
			return
		}
		_, _ = io.WriteString(w, "partial")
		_ = http.NewResponseController(w).Flush()
		close(started)
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	orig := httpGet
	httpGet = func(raw string) (*http.Response, error) {
		u, err := url.Parse(raw)
		if err != nil {
			return nil, err
		}
		return httpx.Get(srv.URL + u.Path)
	}
	t.Cleanup(func() { httpGet = orig })
	withLatest(t, "v0.2.0")
	withVersion(t, "0.1.0")
	exe := installBinary(t, "OLD", 0o755)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(httpx.WithContext(ctx))
	go func() {
		<-started
		cancel()
	}()
	done := make(chan error, 1)
	go func() {
		_, err := Run(Options{}, linuxAMD64)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Run err = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after the cancel")
	}
	wantFile(t, exe, "OLD")
	wantOnly(t, filepath.Dir(exe), "dotf")
	wantOnly(t, tmp)
}

// A cancel after the download finished must still stop the swap.
func TestRun_CancelBeforeSwap(t *testing.T) {
	serveRelease(t, "NEW") // this stub ignores the httpx context
	withLatest(t, "v0.2.0")
	withVersion(t, "0.1.0")
	exe := installBinary(t, "OLD", 0o755)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	t.Cleanup(httpx.WithContext(ctx))

	if _, err := Run(Options{}, linuxAMD64); !errors.Is(err, context.Canceled) {
		t.Errorf("Run err = %v, want context.Canceled", err)
	}
	wantFile(t, exe, "OLD")
}
