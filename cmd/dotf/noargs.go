package main

import (
	"flag"
	"fmt"
	"io"
)

// rejectStrayArgs reports a usage error and returns true when a command that
// takes no positional arguments was given one. The stdlib flag parser stops at
// the first non-flag word, so without this check `dotf link extra --dry-run`
// would silently drop --dry-run and run for real. Callers check it right after
// fs.Parse, before reading or changing anything, and exit 2 when it is true.
func rejectStrayArgs(fs *flag.FlagSet, cmd string, stderr io.Writer) bool {
	if fs.NArg() == 0 {
		return false
	}
	_, _ = fmt.Fprintf(stderr, "%s: %s takes no arguments, got %q\n", progName, cmd, fs.Arg(0))
	return true
}
