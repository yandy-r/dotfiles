// Package httpx is the one HTTP client every dotf download goes through
// (backend installs, self-update, deb). It adds what net/http leaves out:
// connect, response-header and idle-read timeouts, a fail-closed redirect
// policy, and a process-wide context the CLI's signal handling cancels.
//
// There is deliberately no total timeout: a large artifact on a slow link is
// fine as long as bytes keep arriving, and a stalled one fails at idleTimeout.
package httpx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	connectTimeout = 15 * time.Second
	headerTimeout  = 30 * time.Second
	maxRedirects   = 5
)

// idleTimeout is the longest a single body read may wait for data. It is a var
// so tests can shorten it.
var idleTimeout = 60 * time.Second

// ErrStalled reports a response body that stopped sending data.
var ErrStalled = errors.New("download stalled")

// transport is shared by every request, so connections are reused.
var transport = newTransport(connectTimeout, headerTimeout)

// newTransport is http.DefaultTransport (proxy support, HTTP/2, pooling) with
// bounded connect, TLS and response-header phases.
func newTransport(connect, header time.Duration) *http.Transport {
	t := &http.Transport{Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true}
	if d, ok := http.DefaultTransport.(*http.Transport); ok {
		t = d.Clone()
	}
	t.DialContext = (&net.Dialer{Timeout: connect, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = connect
	t.ResponseHeaderTimeout = header
	return t
}

var (
	baseMu  sync.Mutex
	baseCtx context.Context
)

// Context returns the context Get binds requests to (Background when unset).
func Context() context.Context {
	baseMu.Lock()
	defer baseMu.Unlock()
	if baseCtx == nil {
		return context.Background()
	}
	return baseCtx
}

// WithContext binds all later requests to ctx, so canceling it aborts the
// in-flight one. The returned func restores the previous binding.
func WithContext(ctx context.Context) func() {
	baseMu.Lock()
	defer baseMu.Unlock()
	prev := baseCtx
	baseCtx = ctx
	return func() {
		baseMu.Lock()
		defer baseMu.Unlock()
		baseCtx = prev
	}
}

// Get fetches url, bound to Context.
func Get(url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(Context(), http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return Do(req)
}

// Do sends req, bound to the request's own context, with the package's timeouts
// and redirect policy. http.DefaultClient is copied at call time so a
// test-installed client or transport is honored.
func Do(req *http.Request) (*http.Response, error) {
	c := *http.DefaultClient
	if c.Transport == nil {
		c.Transport = transport
	}
	c.Transport = idleTransport{c.Transport}
	c.CheckRedirect = checkRedirect
	return c.Do(req)
}

// idleTransport puts the idle timeout on every response body. It wraps the
// transport, not the client, because the client drains redirect bodies itself.
// Each hop has its own cancel, so closing one body never affects the next hop.
type idleTransport struct{ base http.RoundTripper }

func (t idleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	resp, err := t.base.RoundTrip(req.WithContext(ctx))
	if err != nil {
		cancel(nil)
		return nil, err
	}
	resp.Body = newIdleBody(ctx, cancel, resp.Body, idleTimeout)
	return resp, nil
}

// checkRedirect caps the redirect chain and rejects any hop to a non-https URL,
// so a misbehaving mirror cannot loop or strip TLS.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if req.URL.Scheme != "https" && len(via) > 0 {
		return fmt.Errorf("reject redirect to non-https URL %q", req.URL)
	}
	return nil
}

// idleBody cancels the request when one Read waits longer than idle. The timer
// runs only during a Read, so a slow consumer never trips it.
type idleBody struct {
	io.ReadCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
	timer  *time.Timer
	idle   time.Duration
}

func newIdleBody(ctx context.Context, cancel context.CancelCauseFunc, rc io.ReadCloser, idle time.Duration) *idleBody {
	timer := time.AfterFunc(idle, func() {
		cancel(fmt.Errorf("%w: no data received for %s", ErrStalled, idle))
	})
	timer.Stop()
	return &idleBody{ReadCloser: rc, ctx: ctx, cancel: cancel, timer: timer, idle: idle}
}

func (b *idleBody) Read(p []byte) (int, error) {
	b.timer.Reset(b.idle)
	n, err := b.ReadCloser.Read(p)
	b.timer.Stop()
	if err != nil && !errors.Is(err, io.EOF) {
		// The transport reports a bare "context canceled"; name the stall.
		if cause := context.Cause(b.ctx); errors.Is(cause, ErrStalled) {
			err = cause
		}
	}
	return n, err
}

func (b *idleBody) Close() error {
	b.timer.Stop()
	err := b.ReadCloser.Close()
	b.cancel(nil)
	return err
}
