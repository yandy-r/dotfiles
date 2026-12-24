package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/platform"
	"github.com/yandy-r/dotfiles/internal/selfupdate"
)

// selfUpdateRun is the injectable seam for the self-update engine so cmd tests
// exercise key=value/JSON rendering and exit codes without a network. Tests
// override it with a stub Result/error.
var selfUpdateRun = selfupdate.Run

// selfUpdateRollback is the matching seam for --rollback.
var selfUpdateRollback = selfupdate.Rollback

// selfUpdateOpts holds the parsed flag values for `dotf self-update`.
type selfUpdateOpts struct {
	check    bool
	dryRun   bool
	force    bool
	jsonOut  bool
	rollback bool
	version  string
}

// setSelfUpdateFlags registers self-update's flags on fs and returns the opts
// pointer they parse into. It is the single source of truth for the flag
// surface: runSelfUpdate calls it before fs.Parse, and the help/completion
// renderers call it on a throwaway flagset to derive the Flags section and
// completions (DRY).
func setSelfUpdateFlags(fs *flag.FlagSet) *selfUpdateOpts {
	o := &selfUpdateOpts{}
	fs.BoolVar(&o.check, "check", false, "report the latest version and whether an update exists; write nothing")
	fs.BoolVar(&o.dryRun, "dry-run", false, "resolve and report the target path/version without downloading or replacing")
	fs.BoolVar(&o.force, "force", false, "replace even when already current, newer, or an unparseable dev build")
	fs.BoolVar(&o.jsonOut, "json", false, jsonFlagUsage)
	fs.BoolVar(&o.rollback, "rollback", false, "swap back to the previous binary kept as dotf.prev by the last update (offline)")
	fs.StringVar(&o.version, "version", "", "install this release tag (vX.Y.Z) instead of the latest; an older one downgrades")
	return o
}

// selfUpdateUsageErr returns the usage error for a flag combination that has no
// meaning, or "".
func selfUpdateUsageErr(fs *flag.FlagSet, o *selfUpdateOpts) string {
	msg := ""
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "version":
			// An empty value (an unset shell variable) must not mean "latest".
			if o.version == "" {
				msg = "--version needs a release tag (vX.Y.Z)"
			} else if o.rollback {
				msg = "--rollback cannot be combined with --version"
			}
		case "check", "force":
			if o.rollback {
				msg = "--rollback cannot be combined with --" + f.Name
			}
		}
	})
	return msg
}

// runSelfUpdate discovers the latest (or --version) dotf release and — unless
// --check/--dry-run — verifies and atomically replaces the running binary, or
// with --rollback swaps the previous binary back in. It is scoped to the dotf
// binary only and takes no positional arguments.
func runSelfUpdate(args []string, stdout, stderr io.Writer, r exec.Runner) int {
	fs := flag.NewFlagSet("self-update", flag.ContinueOnError)
	fs.SetOutput(stderr)

	o := setSelfUpdateFlags(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "%s: self-update takes no arguments, got %q\n", progName, fs.Arg(0))
		return 2
	}

	if msg := selfUpdateUsageErr(fs, o); msg != "" {
		_, _ = fmt.Fprintf(stderr, "%s: self-update: %s\n", progName, msg)
		return 2
	}

	info := platform.Detect(r)
	// Binds the downloads to Ctrl+C: a cancel unwinds through the engine, which
	// removes its temp files and leaves the binary alone.
	ctx, _, stop := withExecutionSignals(nil)
	defer stop()

	var res selfupdate.Result
	var err error
	if o.rollback {
		res, err = selfUpdateRollback(o.dryRun, info)
	} else {
		res, err = selfUpdateRun(selfupdate.Options{
			Version: o.version,
			Force:   o.force,
			DryRun:  o.dryRun,
			Check:   o.check,
		}, info)
	}
	switch {
	// net/http returns the signal cause, which matches context.Canceled only from
	// Go 1.26.5 on. Matching the error, not just ctx, keeps a failed swap visible
	// when a late Ctrl+C raced it.
	case err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.Cause(ctx))):
		return reportAbort(stderr)
	case errors.Is(err, selfupdate.ErrInvalidVersion):
		reportErr(stderr, err)
		return 2
	case err != nil:
		return reportErr(stderr, err)
	}

	if o.jsonOut {
		if err := writeJSON(stdout, buildSelfUpdateReport(res, o)); err != nil {
			return reportErr(stderr, err)
		}
		return 0
	}

	if err := writeSelfUpdateText(stdout, res, o); err != nil {
		return reportErr(stderr, err)
	}
	switch {
	case o.rollback && !o.dryRun:
		_, _ = fmt.Fprintf(stderr, "%s: rolled back to the previous binary; the replaced one is now %s\n",
			progName, res.Previous)
	case res.Updated:
		to := res.Latest
		if res.Pinned != "" {
			to = res.Pinned
		}
		// Name the kept binary: it always has --rollback, the installed release may
		// be older than the flag or fail to start.
		_, _ = fmt.Fprintf(stderr, "%s: updated to %s; restart dotf to use the new build "+
			"(undo with `%s self-update --rollback`)\n", progName, to, res.Previous)
	}
	return 0
}

// buildSelfUpdateReport maps the engine Result plus the requested flags into the
// stable --json shape.
func buildSelfUpdateReport(res selfupdate.Result, o *selfUpdateOpts) selfUpdateReport {
	return selfUpdateReport{
		Command:    "self-update",
		Current:    res.Current,
		Latest:     res.Latest,
		Pinned:     res.Pinned,
		Available:  res.Available,
		Asset:      res.Asset,
		Target:     res.Target,
		Previous:   res.Previous,
		Updated:    res.Updated,
		RolledBack: o.rollback && !o.dryRun,
		DryRun:     o.dryRun,
		Checked:    o.check,
	}
}

// writeSelfUpdateText emits the greppable key=value report to stdout. --check
// and --dry-run are read-only and never print updated=true (they add checked=/
// dry-run= markers instead); the default run prints updated=BOOL. A pinned run
// prints pinned= in place of latest=, and a rollback, which looks up no release,
// prints only the paths.
func writeSelfUpdateText(w io.Writer, res selfupdate.Result, o *selfUpdateOpts) error {
	var b strings.Builder
	fmt.Fprintf(&b, "current=%s\n", res.Current)
	if !o.rollback {
		if res.Pinned != "" {
			fmt.Fprintf(&b, "pinned=%s\n", res.Pinned)
		} else {
			fmt.Fprintf(&b, "latest=%s\n", res.Latest)
		}
		fmt.Fprintf(&b, "update.available=%t\n", res.Available)
		fmt.Fprintf(&b, "asset=%s\n", res.Asset)
	}
	if res.Target != "" {
		fmt.Fprintf(&b, "target=%s\n", res.Target)
	}
	if res.Previous != "" {
		fmt.Fprintf(&b, "previous=%s\n", res.Previous)
	}
	switch {
	case o.check:
		b.WriteString("checked=true\n")
	case o.dryRun:
		b.WriteString("dry-run=true\n")
	case o.rollback:
		b.WriteString("rolled-back=true\n")
	default:
		fmt.Fprintf(&b, "updated=%t\n", res.Updated)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
