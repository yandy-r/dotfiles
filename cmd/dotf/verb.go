package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
)

// resolveVerb extracts the single verb positional of a verb-dispatched command
// (`dotf <cmd> <verb>`), reporting the arity or membership error to stderr. It
// returns ok=false for every usage error so the caller maps them all to one
// exit code.
func resolveVerb(cmd string, verbs, positionals []string, stderr io.Writer) (string, bool) {
	available := strings.Join(verbs, ", ")
	switch len(positionals) {
	case 0:
		_, _ = fmt.Fprintf(stderr, "%s: %s requires a verb; available: %s\n", progName, cmd, available)
		return "", false
	case 1:
	default:
		_, _ = fmt.Fprintf(stderr, "%s: %s takes exactly one verb, got %d\n", progName, cmd, len(positionals))
		return "", false
	}
	if !slices.Contains(verbs, positionals[0]) {
		_, _ = fmt.Fprintf(stderr, "%s: unknown verb %q; available: %s\n", progName, positionals[0], available)
		return "", false
	}
	return positionals[0], true
}
