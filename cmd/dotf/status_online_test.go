package main

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const sidecarManifest = `
[[package]]
name = "sidecar-tool"
backend = "github-release"
repo = "owner/tool"
tag = "v1.0.0"
asset = "tool.tar.gz"
checksums_asset = "checksums.txt"
`

// TestRunDiff_Online: the receipt's tag matches, but the release was
// re-published, so its sidecar lists another checksum. Only --online notices,
// and without it diff and status stay off the network. Not parallel: it swaps
// http.DefaultClient.
func TestRunDiff_Online(t *testing.T) {
	home, stateHome := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", stateHome)
	writeTestReceipt(t, stateHome, "sidecar-tool", manifest.BackendGitHubRelease, "v1.0.0") // sha256 aaa...
	fake := archPacmanFake(t)
	fake.AddPath("sidecar-tool", writeTestBinary(t, home, "sidecar-tool"))

	var requests []string
	status := http.StatusOK
	prev := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests = append(requests, r.URL.String())
		body := strings.Repeat("b", 64) + "  tool.tar.gz\n"
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	t.Cleanup(func() { http.DefaultClient = prev })

	path := writeManifestFile(t, sidecarManifest)
	run := func(args ...string) (string, string, int) {
		var stdout, stderr bytes.Buffer
		cmd := runDiff
		if args[0] == "status" {
			cmd = runStatus
		}
		code := cmd(append(args[1:], "--no-user-config", "--manifest", path), &stdout, &stderr, fake)
		return stdout.String(), stderr.String(), code
	}

	if out, stderr, code := run("diff"); code != 0 || out != "" || len(requests) != 0 {
		t.Fatalf("diff = %d %q (stderr %q, requests %v), want no drift and no request", code, out, stderr, requests)
	}
	out, stderr, code := run("diff", "--online")
	if want := "drift=declared-outdated package=sidecar-tool backend=github-release have=v1.0.0 want=v1.0.0\n"; code != 1 || out != want {
		t.Errorf("diff --online = %d %q (stderr %q), want 1 %q", code, out, stderr, want)
	}
	if len(requests) != 1 || !strings.HasSuffix(requests[0], "/owner/tool/releases/download/v1.0.0/checksums.txt") {
		t.Errorf("requests = %v, want one sidecar fetch", requests)
	}
	if out, _, code := run("status", "--online"); code != 0 || !strings.Contains(out, "state=outdated") {
		t.Errorf("status --online = %d %q, want state=outdated", code, out)
	}

	status = http.StatusNotFound
	out, stderr, code = run("diff", "--online")
	if code != 1 || !strings.Contains(out, "drift=probe-error package=sidecar-tool") || !strings.Contains(stderr, "checksums.txt") {
		t.Errorf("diff --online with no sidecar = %d %q (stderr %q), want a probe error naming it", code, out, stderr)
	}
}
