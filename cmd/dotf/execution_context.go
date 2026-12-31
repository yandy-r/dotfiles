package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/httpx"
)

// withExecutionSignals wires cancellation for the install/apply execution
// phases: a context canceled by SIGINT/SIGTERM/SIGHUP is installed as the
// httpx download context, and r is wrapped with exec.WithContext so a cancel
// kills the in-flight child (and its process group) instead of leaving it
// running. The returned stop restores signal delivery and download context, so
// a later interactive prompt (sysconfig/firewall confirmations, deb prompts)
// keeps its own Ctrl+C semantics — see the apply/install call sites.
//
// r may be nil for a context-only scope (no command execution).
func withExecutionSignals(r exec.Runner) (context.Context, exec.Runner, func()) {
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	// Capture only the first signal: once ctx is canceled, default delivery
	// returns, so a second Ctrl+C force-quits a step that cannot be canceled
	// (pure-Go file work, an uncancelable child) instead of being swallowed.
	go func() {
		<-ctx.Done()
		stop()
	}()
	restoreDownload := httpx.WithContext(ctx)
	if r != nil {
		// Orphans of a killed or interrupted command re-parent to dotf, so the
		// abort sweep below can still reach them (Linux only; best effort).
		_ = exec.EnableSubreaper()
		r = exec.WithContext(ctx, r)
	}
	return ctx, r, func() {
		// ctx is already canceled here only when a signal arrived: stop()
		// below is what cancels it on a normal return.
		signaled := ctx.Err() != nil
		stop()
		restoreDownload()
		if signaled && r != nil {
			// A terminal Ctrl+C can make a command's shell exit before the
			// cancel walks its tree, leaving a background job that ignores
			// SIGINT. Nothing dotf started may outlive an abort.
			exec.KillDescendants()
		}
	}
}

// mapAbortExit maps a canceled execution context (a user signal during the
// execution phase) onto exit 130 (preserving exit-2 usage errors) and prints
// the standard abort line to stderr. Defer after defer stop() so it runs while
// ctx still reflects only external cancellation.
func mapAbortExit(ctx context.Context, stderr io.Writer, code *int) {
	if ctx.Err() != nil && *code != 2 {
		*code = reportAbort(stderr)
	}
}

// applyInterruptGate returns a check for apply's phase boundaries: it reports
// whether ctx was canceled by a signal and, the first time it does, prints one
// stderr line saying the remaining phases are skipped.
func applyInterruptGate(ctx context.Context, stderr io.Writer) func() bool {
	noted := false
	return func() bool {
		if ctx.Err() == nil {
			return false
		}
		if !noted {
			noted = true
			_, _ = fmt.Fprintf(stderr, "%s: interrupted; skipping the remaining apply phases\n", progName)
		}
		return true
	}
}
