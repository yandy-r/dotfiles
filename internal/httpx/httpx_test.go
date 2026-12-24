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
	setIdle(t, 50*time.Millisecond)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "body")
	}))
	defer srv.Close()

	resp, err := Get(srv.URL)
	if err != nil {
		t.Fatalf("Get err = %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	time.Sleep(150 * time.Millisecond)
	if got, err := io.ReadAll(resp.Body); err != nil || string(got) != "body" {
		t.Fatalf("body = %q, err = %v", got, err)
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
