package backend

import (
	"errors"
	"fmt"
	osexec "os/exec"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
)

// queryPackageDB runs a read-only package-database query. found is true when it
// succeeded, with its output in out, and false when it ran and exited non-zero:
// the package is not installed. A query that could not start, or was killed
// before it exited, gave no answer and is returned as an error.
func queryPackageDB(r exec.Runner, name string, args ...string) (out []byte, found bool, err error) {
	out, err = r.Output(name, args...)
	if err == nil {
		return out, true, nil
	}
	var ee *osexec.ExitError
	// ExitCode is -1 for a process that a signal ended.
	if errors.As(err, &ee) && ee.ExitCode() > 0 {
		return nil, false, nil
	}
	return nil, false, fmt.Errorf("query %q: %w", strings.Join(append([]string{name}, args...), " "), err)
}
