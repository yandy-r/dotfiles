package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
)

// confirmDecision is the outcome of an interactive [y/N] confirmation prompt.
type confirmDecision int

const (
	confirmNo      confirmDecision = iota // declined ("n", empty, EOF, or read error)
	confirmYes                            // explicit "y"/"yes"
	confirmAborted                        // Ctrl+C while the prompt was waiting
)

// confirmPrompt writes prompt to promptOut and reads one line from stdin.
// SIGINT handling is scoped to this read: signal.NotifyContext is installed
// before the prompt and stopped (restoring Go's default SIGINT behavior) the
// moment it returns, so a Ctrl+C during any later execution phase keeps its
// normal terminate semantics. Only os.Interrupt is registered.
func confirmPrompt(promptOut io.Writer, prompt string, stdin io.Reader) confirmDecision {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return confirmPromptCtx(ctx, promptOut, prompt, stdin)
}

// confirmPromptCtx is the pure, context-injected core of confirmPrompt: it
// writes prompt to stdout and reads one line from stdin. It returns
// confirmAborted as soon as ctx is done (Ctrl+C), confirmYes for an explicit
// yes, and confirmNo for any other answer, EOF, or read error — a decline,
// deliberately, so an unreadable stdin never mutates anything. On abort the
// read goroutine is left blocked on stdin; the process is exiting, so that is
// harmless.
func confirmPromptCtx(ctx context.Context, stdout io.Writer, prompt string, stdin io.Reader) confirmDecision {
	_, _ = fmt.Fprint(stdout, prompt)

	type readResult struct {
		line string
		err  error
	}
	resultCh := make(chan readResult, 1)
	go func() {
		line, err := bufio.NewReader(stdin).ReadString('\n')
		resultCh <- readResult{line: line, err: err}
	}()

	select {
	case <-ctx.Done():
		// Break the line so the caller's "dotf: aborted" starts fresh rather
		// than appended to the dangling prompt.
		_, _ = fmt.Fprintln(stdout)
		return confirmAborted
	case res := <-resultCh:
		if res.err != nil && res.line == "" {
			return confirmNo
		}
		switch strings.TrimSpace(strings.ToLower(res.line)) {
		case "y", "yes":
			return confirmYes
		default:
			return confirmNo
		}
	}
}

// confirmGate asks prompt on promptOut and maps the answer to an exit: ok=true
// for a yes; the Ctrl+C exit (130) for an abort; and, for a decline,
// "dotf: <declined>" on stderr with exit 1.
func confirmGate(promptOut, stderr io.Writer, stdin io.Reader, prompt, declined string) (int, bool) {
	switch confirmPrompt(promptOut, prompt, stdin) {
	case confirmYes:
		return 0, true
	case confirmAborted:
		return reportAbort(stderr), false
	default:
		_, _ = fmt.Fprintf(stderr, "%s: %s\n", progName, declined)
		return 1, false
	}
}

// confirmOrRefuse is the standard gate on a mutating step: --yes proceeds, a
// non-terminal stdout refuses with "refusing to <action> without --yes
// (non-interactive)" and exit 1, and otherwise confirmGate asks on stdout.
func confirmOrRefuse(stdout, stderr io.Writer, stdin io.Reader, yes bool, action, prompt, declined string) (int, bool) {
	if yes {
		return 0, true
	}
	if !stdoutIsTTY(stdout) {
		_, _ = fmt.Fprintf(stderr, "%s: refusing to %s without --yes (non-interactive)\n", progName, action)
		return 1, false
	}
	return confirmGate(stdout, stderr, stdin, prompt, declined)
}
