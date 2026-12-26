package exectest

import (
	"errors"
	osexec "os/exec"
	"strconv"
	"testing"
)

// ExitError returns the *osexec.ExitError of a real process that exited with
// code, for canning a command that ran and failed. Any other error registered
// on a Fake stands for a command that could not run.
func ExitError(t testing.TB, code int) error {
	t.Helper()
	return processError(t, "exit "+strconv.Itoa(code))
}

// KilledError returns the *osexec.ExitError of a real process that a signal
// killed before it could exit.
func KilledError(t testing.TB) error {
	t.Helper()
	return processError(t, "kill -KILL $$")
}

func processError(t testing.TB, script string) error {
	t.Helper()
	err := osexec.Command("sh", "-c", script).Run()
	var ee *osexec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("sh -c %q: error = %T (%v), want *exec.ExitError", script, err, err)
	}
	return ee
}
