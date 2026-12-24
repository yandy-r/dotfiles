//go:build !unix

package exec

import (
	"context"
	osexec "os/exec"
)

// CommandContext is the portable fallback: a cancel kills only the
// direct child (no process-group support off unix).
func CommandContext(ctx context.Context, name string, args ...string) *osexec.Cmd {
	return osexec.CommandContext(ctx, name, args...)
}

// KillDescendants is a no-op off unix: there is no portable process tree.
func KillDescendants() {}
