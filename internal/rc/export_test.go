package rc

import (
	"testing"
	"time"
)

// FastPolls shrinks rc's poll intervals and timeouts for the duration of t,
// restoring them on cleanup. Exported for the rc_test package.
func FastPolls(t *testing.T) {
	t.Helper()
	p, rp, rt, vt, vs := pollInterval, ReadyPoll, ReadyTimeout, VerifyTimeout, VerifySettle
	t.Cleanup(func() { pollInterval, ReadyPoll, ReadyTimeout, VerifyTimeout, VerifySettle = p, rp, rt, vt, vs })
	VerifySettle = time.Millisecond
	pollInterval, ReadyPoll, ReadyTimeout, VerifyTimeout = time.Millisecond, time.Millisecond, 50*time.Millisecond, 5*time.Millisecond
}

// StubIsServer replaces the server liveness probe with fn for the duration of
// t. Exported for the rc_test package.
func StubIsServer(t *testing.T, fn func(Server) bool) {
	t.Helper()
	orig := isServer
	t.Cleanup(func() { isServer = orig })
	isServer = fn
}
