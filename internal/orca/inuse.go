package orca

import (
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Holder is a process that has the profile DB (or its WAL/SHM) open.
type Holder struct {
	PID  int
	Name string
}

// String renders "name (pid N)".
func (h Holder) String() string { return fmt.Sprintf("%s (pid %d)", h.Name, h.PID) }

// InUseFunc reports the processes holding a DB open. It is injected so tests
// can drive apply's refusal without a running Orca.
type InUseFunc func(db string) ([]Holder, error)

// dbFiles is the DB plus the SQLite sidecars a writer keeps open.
func dbFiles(db string) []string { return []string{db, db + "-wal", db + "-shm"} }

// ProcInUse scans /proc/<pid>/fd for an open handle on db or its sidecars.
// Orca's GUI and its headless server (orcad-server) both hold the DB open for
// their whole lifetime, so an open handle is the reliable "Orca is using this
// profile" signal; a process name check would miss the server. Processes whose
// fd table is unreadable (another user's) are skipped: they cannot have this
// user's 0600 DB open, root aside.
func ProcInUse(procRoot string) InUseFunc {
	return func(db string) ([]Holder, error) {
		targets := map[string]bool{}
		for _, f := range dbFiles(db) {
			targets[f] = true
			if resolved, err := filepath.EvalSymlinks(f); err == nil {
				targets[resolved] = true
			}
		}
		entries, err := os.ReadDir(procRoot)
		if err != nil {
			return nil, fmt.Errorf("orca: scan %s for open handles: %w", procRoot, err)
		}
		self := os.Getpid()
		var out []Holder
		for _, e := range entries {
			pid, err := strconv.Atoi(e.Name())
			if err != nil || pid == self {
				continue
			}
			fdDir := filepath.Join(procRoot, e.Name(), "fd")
			fds, err := os.ReadDir(fdDir)
			if err != nil {
				continue
			}
			for _, fd := range fds {
				link, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
				if err == nil && targets[strings.TrimSuffix(link, " (deleted)")] {
					out = append(out, Holder{PID: pid, Name: procName(procRoot, e.Name())})
					break
				}
			}
		}
		return out, nil
	}
}

func procName(procRoot, pid string) string {
	data, err := os.ReadFile(filepath.Join(procRoot, pid, "comm"))
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(data))
}

// Output runs a command and returns its stdout (exec.Runner's Output).
type Output func(name string, args ...string) ([]byte, error)

// LsofInUse asks lsof which processes hold the DB, for hosts without /proc
// (macOS). lsof exits 1 with no output when nothing matches; that is "not in
// use". A missing lsof is an error: apply must not guess that the DB is free.
func LsofInUse(lookPath func(string) (string, error), out Output) InUseFunc {
	return func(db string) ([]Holder, error) {
		if _, err := lookPath("lsof"); err != nil {
			return nil, errors.New("orca: lsof not found; cannot verify that Orca is not using the profile")
		}
		var existing []string
		for _, f := range dbFiles(db) {
			if _, err := os.Stat(f); err == nil {
				existing = append(existing, f)
			}
		}
		if len(existing) == 0 {
			return nil, nil
		}
		args := append([]string{"-F", "pc", "--"}, existing...)
		data, err := out("lsof", args...)
		if err != nil {
			// lsof exits 1 with no output when no process has the files open;
			// any other failure fails closed.
			var exitErr *osexec.ExitError
			if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && len(strings.TrimSpace(string(data))) == 0 {
				return nil, nil
			}
			return nil, fmt.Errorf("orca: lsof failed; cannot verify that Orca is not using the profile: %w", err)
		}
		return withoutPID(parseLsof(string(data)), os.Getpid()), nil
	}
}

// withoutPID drops dotf's own process: inside WriteRows' precommit re-check
// dotf itself holds the DB open, which must not read as "Orca is running".
func withoutPID(hs []Holder, self int) []Holder {
	out := hs[:0]
	for _, h := range hs {
		if h.PID != self {
			out = append(out, h)
		}
	}
	return out
}

// parseLsof reads lsof -F pc output: "p<pid>" then "c<command>" per process.
func parseLsof(s string) []Holder {
	var out []Holder
	for _, line := range strings.Split(s, "\n") {
		switch {
		case strings.HasPrefix(line, "p"):
			if pid, err := strconv.Atoi(line[1:]); err == nil {
				out = append(out, Holder{PID: pid, Name: "unknown"})
			}
		case strings.HasPrefix(line, "c") && len(out) > 0:
			out[len(out)-1].Name = line[1:]
		}
	}
	return slices.CompactFunc(out, func(a, b Holder) bool { return a.PID == b.PID })
}

// InUseError is apply's refusal while a process holds the profile DB.
type InUseError struct {
	DB      string
	Holders []Holder
}

func (e *InUseError) Error() string {
	names := make([]string, len(e.Holders))
	for i, h := range e.Holders {
		names[i] = h.String()
	}
	return fmt.Sprintf("orca: the profile DB is in use by %s; quit Orca (and stop the Orca server, e.g. "+
		"`systemctl --user stop orca-serve.service`) and retry — Orca keeps settings in memory and "+
		"would overwrite an external change (if Orca is really not running, a stale orcad.lock "+
		"next to the profiles dir may remain from a crash; remove it)", strings.Join(names, ", "))
}
