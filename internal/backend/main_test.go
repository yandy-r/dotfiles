package backend

import (
	"fmt"
	"os"
	"testing"
)

// TestMain points XDG_STATE_HOME at a throwaway directory, so a test that runs
// a real Install never writes an install receipt into the developer's state
// directory. Tests that assert on receipts give their backend its own
// receiptStore instead of sharing this one.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "dotf-backend-state-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	_ = os.Setenv("XDG_STATE_HOME", dir)
	_ = os.Setenv("XDG_CACHE_HOME", dir+"/cache")
	// Never read the host's real system mise config (Omarchy's /etc/mise/conf.d).
	_ = os.Setenv(SystemMiseConfDirEnv, dir+"/system-mise")
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
