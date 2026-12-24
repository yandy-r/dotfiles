package httpx

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// These tests reassign package globals (idleTimeout, transport, the base
// context, http.DefaultClient), so none of them call t.Parallel.

func setIdle(t *testing.T, d time.Duration) {
	t.Helper()
	orig := idleTimeout
	idleTimeout = d
	t.Cleanup(func() { idleTimeout = orig })
}

// stallServer sends "partial" and then nothing until the client goes away.
func stallServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "partial")
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestGet_StalledBodyFails(t *testing.T) {
	setIdle(t, 100*time.Millisecond)
	resp, err := Get(stallServer(t).URL)
	if err != nil {
		t.Fatalf("Get err = %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	got, err := io.ReadAll(resp.Body)
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("read err = %v, want ErrStalled", err)
	}
	if string(got) != "partial" {
		t.Errorf("body = %q, want the bytes sent before the stall", got)
	}
}

// A download that takes longer than the idle timeout in total, but keeps
// sending, must succeed.
func TestGet_SlowButSteadyBodySucceeds(t *testing.T) {
	setIdle(t, 500*time.Millisecond)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for range 12 {
			_, _ = io.WriteString(w, "x")
			_ = http.NewResponseController(w).Flush()
			time.Sleep(60 * time.Millisecond)
		}
	}))
	defer srv.Close()

	resp, err := Get(srv.URL)
	if err != nil {
		t.Fatalf("Get err = %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, err := io.ReadAll(resp.Body)
	if err != nil || len(got) != 12 {
		t.Fatalf("body = %q, err = %v; want 12 bytes and no error", got, err)
	}
}

// Time the caller spends between reads is not idle time.
func TestGet_SlowConsumerDoesNotStall(t *testing.T) {
	setIdle(t, 200*time.Millisecond)
	const size = 20 << 20 // more than the socket buffers hold, so later reads hit the network
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, size))
	}))
	defer srv.Close()

	resp, err := Get(srv.URL)
	if err != nil {
		t.Fatalf("Get err = %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := io.ReadFull(resp.Body, make([]byte, 16)); err != nil {
		t.Fatalf("first read err = %v", err)
	}
	time.Sleep(500 * time.Millisecond) // a timer left running would fire here
	if n, err := io.Copy(io.Discard, resp.Body); err != nil || n != size-16 {
		t.Fatalf("read %d more bytes, err = %v; want %d and no error", n, err, size-16)
	}
}

func TestGet_HeaderTimeout(t *testing.T) {
	orig := transport
	transport = newTransport(time.Second, 100*time.Millisecond)
	t.Cleanup(func() { transport = orig })
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	resp, err := Get(srv.URL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("Get err = nil, want a response-header timeout")
	}
	var ue *url.Error
	if !errors.As(err, &ue) || !ue.Timeout() {
		t.Errorf("err = %v, want a timeout", err)
	}
}

func TestWithContext_CancelAbortsBodyAndRestores(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	restore := WithContext(ctx)

	resp, err := Get(stallServer(t).URL)
	if err != nil {
		t.Fatalf("Get err = %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	cancel()
	if _, err := io.ReadAll(resp.Body); !errors.Is(err, context.Canceled) {
		t.Errorf("read err = %v, want context.Canceled", err)
	}

	restore()
	if Context().Err() != nil {
		t.Error("restore left the canceled context bound")
	}
}

func TestGet_RejectsPlaintextRedirect(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "downgraded")
	}))
	defer plain.Close()
	srv := httptest.NewTLSServer(http.RedirectHandler(plain.URL, http.StatusFound))
	defer srv.Close()
	orig := http.DefaultClient
	http.DefaultClient = srv.Client()
	t.Cleanup(func() { http.DefaultClient = orig })

	resp, err := Get(srv.URL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("Get err = nil, want the https -> http redirect refused")
	}
	if !strings.Contains(err.Error(), "non-https") {
		t.Errorf("err = %v, want a non-https redirect refusal", err)
	}
}

func TestGet_CapsRedirects(t *testing.T) {
	hits := 0 // requests are sequential
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	defer srv.Close()
	orig := http.DefaultClient
	http.DefaultClient = srv.Client()
	t.Cleanup(func() { http.DefaultClient = orig })

	resp, err := Get(srv.URL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("Get err = nil, want the redirect loop stopped")
	}
	if !strings.Contains(err.Error(), "stopped after 5 redirects") || hits != maxRedirects {
		t.Errorf("err = %v after %d requests, want a stop after %d", err, hits, maxRedirects)
	}
}

// The client drains a redirect's body before following it, so a stall there
// must be bounded too.
func TestGet_StalledRedirectBodyDoesNotHang(t *testing.T) {
	setIdle(t, 100*time.Millisecond)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/final" {
			_, _ = io.WriteString(w, "body")
			return
		}
		w.Header().Set("Location", "/final")
		w.Header().Set("Content-Length", "1")
		w.WriteHeader(http.StatusFound)
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	orig := http.DefaultClient
	http.DefaultClient = srv.Client()
	t.Cleanup(func() { http.DefaultClient = orig })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t.Cleanup(WithContext(ctx))

	resp, err := Get(srv.URL)
	if err != nil {
		t.Fatalf("Get err = %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if got, err := io.ReadAll(resp.Body); err != nil || string(got) != "body" {
		t.Errorf("body = %q, err = %v", got, err)
	}
}
