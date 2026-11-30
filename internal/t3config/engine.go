package t3config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/symlink"
)

const (
	// versionFile records the T3 version an export was taken from.
	versionFile = ".t3-version"
	dirPerm     = 0o755
	repoPerm    = 0o644
	// livePerm is T3's own mode for a settings file it creates.
	livePerm = 0o600
)

// Engine reads and writes one T3 home against one dotfiles repo.
type Engine struct {
	repoRoot string
	home     string
	base     string
	r        exec.Runner
}

// NewEngine returns an Engine for the T3 home at base (see ResolveBase).
func NewEngine(repoRoot, home, base string, r exec.Runner) *Engine {
	return &Engine{repoRoot: repoRoot, home: home, base: base, r: r}
}

// ResolveBase picks the T3 home: flag, then T3CODE_HOME, then ~/.t3.
func ResolveBase(flag string, getenv func(string) string, home string) (string, error) {
	base := flag
	if base == "" {
		base = strings.TrimSpace(getenv("T3CODE_HOME"))
	}
	if base == "" {
		return filepath.Join(home, ".t3"), nil
	}
	if base == "~" || strings.HasPrefix(base, "~/") {
		base = filepath.Join(home, strings.TrimPrefix(base, "~"))
	}
	abs, err := filepath.Abs(base)
	if err != nil {
		return "", fmt.Errorf("t3: resolve base dir %q: %w", base, err)
	}
	return abs, nil
}

// UserData is the directory T3 keeps its settings files in.
func (e *Engine) UserData() string { return filepath.Join(e.base, "userdata") }

// Installed reports whether T3 has run here: its userdata directory exists.
func (e *Engine) Installed() bool { return isDir(e.UserData()) }

// Exported reports whether the repo holds an export.
func (e *Engine) Exported() bool { return isDir(e.filesDir()) }

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func (e *Engine) filesDir() string { return filepath.Join(e.repoRoot, "t3", "files") }

func (e *Engine) livePath(s FileSpec) string { return filepath.Join(e.UserData(), s.Path) }
func (e *Engine) repoPath(s FileSpec) string { return filepath.Join(e.filesDir(), s.Path) }

// FileState compares one managed file's two sides.
type FileState struct {
	Spec        FileSpec
	LivePresent bool
	RepoPresent bool
	// Changes are the values apply would write.
	Changes []Change
	// LiveOnly are portable live values the repo lacks; apply keeps them.
	LiveOnly []string
	// Unmanaged are live keys no rule names.
	Unmanaged []string
	// Rejected are portable live keys whose value failed a content guard.
	Rejected []string

	live     map[string]any
	portable []Entry
	source   []Entry
}

// Applicable reports whether apply may write the file at all.
func (s *FileState) Applicable() bool {
	return s.RepoPresent && (s.LivePresent || s.Spec.CreateMissing)
}

// Drifted reports whether apply would change the file.
func (s *FileState) Drifted() bool { return s.Applicable() && len(s.Changes) > 0 }

// Inspect reads both sides of a managed file.
func (e *Engine) Inspect(spec FileSpec) (*FileState, error) {
	st := &FileState{Spec: spec, live: map[string]any{}}

	_, present, err := readDoc(e.livePath(spec), &st.live)
	if err != nil {
		return nil, err
	}
	st.LivePresent = present
	ext := Extract(spec, st.live)
	st.portable, st.Unmanaged, st.Rejected = ext.Portable, ext.Unmanaged, ext.Rejected

	repo := map[string]any{}
	if _, st.RepoPresent, err = readDoc(e.repoPath(spec), &repo); err != nil {
		return nil, err
	}
	st.source = Extract(spec, repo).Portable
	st.Changes = Compare(spec, st.source, st.live)
	for _, p := range st.portable {
		if _, ok := lookup(repo, p.Path); !ok {
			st.LiveOnly = append(st.LiveOnly, Name(p.Path))
		}
	}
	return st, nil
}

// InspectAll inspects every managed file.
func (e *Engine) InspectAll() ([]*FileState, error) {
	var out []*FileState
	for _, spec := range DefaultFiles() {
		st, err := e.Inspect(spec)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

// readDoc decodes path into doc. Only a missing file counts as absent: treating
// an unreadable or corrupt one that way would let apply replace it wholesale.
func readDoc(path string, doc *map[string]any) ([]byte, bool, error) {
	data, err := os.ReadFile(path) //nolint:gosec // table-derived path
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("t3: %w", err)
	}
	d, err := Decode(data)
	if err != nil {
		return nil, false, fmt.Errorf("t3: parse %s: %w", path, err)
	}
	*doc = d
	return data, true, nil
}

// Action is what a verb does, or would do, to one file.
type Action struct {
	// Path is userdata-relative on apply and t3/files-relative on export.
	Path string
	// Kind is "export", "merge", "create" or "skip".
	Kind   string
	Reason string
	// Changes are the values apply writes.
	Changes []Change
	// Removed are the repo keys export drops because this machine lacks them.
	Removed []string
}

// Export captures the live files into t3/files. With dryRun it writes nothing.
// An absent live file leaves its repo copy alone, so exporting from a
// server-only host does not delete the desktop app's settings.
func (e *Engine) Export(states []*FileState, dryRun bool) ([]Action, error) {
	var acts []Action
	captured := false
	// Checked for every file before the first write, so a refusal never leaves
	// half an export.
	if err := e.checkFilesDir(); err != nil {
		return nil, err
	}
	if !dryRun {
		if err := os.MkdirAll(e.filesDir(), dirPerm); err != nil {
			return nil, fmt.Errorf("t3: %w", err)
		}
	}
	for _, st := range states {
		if !st.LivePresent {
			continue
		}
		if _, err := e.writeTarget(e.livePath(st.Spec)); err != nil {
			return nil, err
		}
	}
	for _, st := range states {
		act := Action{Path: st.Spec.Path, Kind: "skip", Reason: "live file absent"}
		if st.LivePresent {
			captured = true
			doc, err := Build(st.portable)
			if err != nil {
				return acts, fmt.Errorf("t3: export %s: %w", st.Spec.Path, err)
			}
			content, err := Encode(doc)
			if err != nil {
				return acts, fmt.Errorf("t3: export %s: %w", st.Spec.Path, err)
			}
			if act, err = exportFile(st.Spec.Path, e.repoPath(st.Spec), content, dryRun); err != nil {
				return acts, err
			}
			for _, s := range st.source {
				if _, kept := lookup(doc, s.Path); !kept {
					act.Removed = append(act.Removed, Name(s.Path))
				}
			}
		}
		acts = append(acts, act)
	}
	if v := e.Version(); captured && v != "" {
		act, err := exportFile(versionFile, filepath.Join(e.filesDir(), versionFile), []byte(v+"\n"), dryRun)
		if err != nil {
			return acts, err
		}
		acts = append(acts, act)
	}
	return acts, nil
}

// checkFilesDir refuses an export directory that is not plainly inside the
// repo: one linked to the live userdata would have export replace the live
// files with their filtered subset.
func (e *Engine) checkFilesDir() error {
	root, err := filepath.EvalSymlinks(e.repoRoot)
	if err != nil {
		return fmt.Errorf("t3: %w", err)
	}
	dir, err := filepath.EvalSymlinks(e.filesDir())
	if errors.Is(err, fs.ErrNotExist) {
		if _, lerr := os.Lstat(e.filesDir()); errors.Is(lerr, fs.ErrNotExist) {
			dir, err = filepath.EvalSymlinks(filepath.Dir(e.filesDir()))
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			dir = filepath.Join(dir, "files")
		}
	}
	if err != nil {
		return fmt.Errorf("t3: %w", err)
	}
	if dir != filepath.Join(root, "t3", "files") {
		return fmt.Errorf("t3: %s must be a real directory, but resolves to %s", e.filesDir(), dir)
	}
	return nil
}

func exportFile(name, path string, content []byte, dryRun bool) (Action, error) {
	act := Action{Path: name, Kind: "skip", Reason: "already exported"}
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, content) { //nolint:gosec // table-derived path
		return act, nil
	}
	act.Kind, act.Reason = "export", ""
	if dryRun {
		return act, nil
	}
	return act, writeAtomic(path, content, repoPerm)
}

// PlanApply lists what Apply would do.
func PlanApply(states []*FileState) []Action {
	acts := make([]Action, 0, len(states))
	for _, st := range states {
		act := Action{Path: st.Spec.Path, Kind: "skip"}
		switch {
		case !st.RepoPresent:
			act.Reason = "not exported"
		case !st.Applicable():
			act.Reason = "live file absent; start the desktop app once"
		case !st.Drifted():
			act.Reason = "already converged"
		case !st.LivePresent:
			act.Kind, act.Changes = "create", st.Changes
		default:
			act.Kind, act.Changes = "merge", st.Changes
		}
		acts = append(acts, act)
	}
	return acts
}

// ApplyResult is what Apply did.
type ApplyResult struct {
	Actions []Action
	// Applied counts the files written.
	Applied int
	// BackupDir is the standard dotfiles backup dir, or "" when none was made.
	BackupDir string
}

// Apply merges the repo values into the live files. Every existing file it will
// write is first copied into a standard backup set, all of them before the
// first write; backup=false skips that. One file's failure does not stop the
// others.
func (e *Engine) Apply(states []*FileState, backup bool) (*ApplyResult, error) {
	res := &ApplyResult{Actions: PlanApply(states)}
	// With backups on, only the exact bytes backed up may be replaced.
	var saved map[string][]byte
	if backup {
		dir, pre, err := e.backup(states)
		saved = pre
		res.BackupDir = dir
		if err != nil {
			for i := range res.Actions {
				res.Actions[i] = Action{Path: res.Actions[i].Path, Kind: "skip", Reason: "backup failed"}
			}
			return res, fmt.Errorf("t3: backup failed, nothing written: %w", err)
		}
	}

	var errs []error
	for i, st := range states {
		if !st.Drifted() {
			continue
		}
		changes, err := e.mergeFile(st, saved)
		if err != nil {
			errs = append(errs, err)
			res.Actions[i].Kind, res.Actions[i].Reason = "skip", "failed: "+err.Error()
			res.Actions[i].Changes = nil
			continue
		}
		if len(changes) == 0 {
			res.Actions[i] = Action{Path: st.Spec.Path, Kind: "skip", Reason: "already converged"}
			continue
		}
		res.Actions[i].Changes = changes
		res.Applied++
	}
	return res, errors.Join(errs...)
}

// backup copies every existing file Apply will write into one backup set, and
// returns the copies' contents by managed path.
func (e *Engine) backup(states []*FileState) (string, map[string][]byte, error) {
	saved := map[string][]byte{}
	var dests, paths []string
	for _, st := range states {
		if !st.Drifted() || !st.LivePresent {
			continue
		}
		dest, err := e.backupDest(st.Spec)
		if err != nil {
			return "", nil, err
		}
		dests, paths = append(dests, dest), append(paths, st.Spec.Path)
	}
	if len(dests) == 0 {
		return "", saved, nil
	}
	root := symlink.BackupRoot(e.home)
	if in, err := e.inRepo(root); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", nil, err
	} else if in {
		return "", nil, fmt.Errorf("the backup root %s resolves into the dotfiles repo", root)
	}
	dir, err := symlink.BackupFiles(e.home, dests)
	if err != nil {
		return dir, nil, err
	}
	for i, dest := range dests {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(dest))) //nolint:gosec // the copy just written
		if err != nil {
			return dir, nil, err
		}
		saved[paths[i]] = data
	}
	return dir, saved, nil
}

// backupDest is the live path in the backup manifest's $HOME-relative form.
// The plain spelling wins, so a ~/.t3 linked outside the home still backs up;
// resolving is for two spellings of one home.
func (e *Engine) backupDest(spec FileSpec) (string, error) {
	if rel, err := filepath.Rel(e.home, e.livePath(spec)); err == nil && filepath.IsLocal(rel) {
		return filepath.ToSlash(rel), nil
	}
	home, err := filepath.EvalSymlinks(e.home)
	if err != nil {
		return "", err
	}
	dir, err := filepath.EvalSymlinks(e.UserData())
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(home, filepath.Join(dir, spec.Path))
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s is outside the home directory; pass --no-backup to apply anyway", e.livePath(spec))
	}
	return filepath.ToSlash(rel), nil
}

// inRepo reports whether path resolves into the dotfiles repo.
func (e *Engine) inRepo(path string) (bool, error) {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false, err
	}
	root, err := filepath.EvalSymlinks(e.repoRoot)
	if err != nil {
		return false, err
	}
	rel, err := filepath.Rel(root, target)
	return err == nil && filepath.IsLocal(rel), nil
}

// mergeFile re-reads the live file and merges into THAT, so a setting the
// server or the user saved while a prompt was open survives. It re-checks the
// bytes just before the rename and retries when they moved. A non-nil saved is
// the set of backed-up contents: a file that no longer matches its copy (or
// appeared without one) is left alone rather than replaced unrecoverably.
func (e *Engine) mergeFile(st *FileState, saved map[string][]byte) ([]Change, error) {
	path := e.livePath(st.Spec)
	target, err := e.writeTarget(path)
	if err != nil {
		return nil, err
	}
	for range 3 {
		doc := map[string]any{}
		raw, present, err := readDoc(path, &doc)
		if err != nil {
			return nil, err
		}
		if !present && !st.Spec.CreateMissing {
			return nil, fmt.Errorf("t3: %s disappeared while it was being applied", st.Spec.Path)
		}
		if saved != nil {
			if old, ok := saved[st.Spec.Path]; present != ok || !bytes.Equal(old, raw) {
				return nil, fmt.Errorf("t3: %s changed after it was backed up; try again", st.Spec.Path)
			}
		}
		changes, err := Merge(st.Spec, doc, st.source)
		if err != nil {
			return nil, fmt.Errorf("t3: merge %s: %w", st.Spec.Path, err)
		}
		if len(changes) == 0 {
			return nil, nil
		}
		content, err := Encode(doc)
		if err != nil {
			return nil, fmt.Errorf("t3: encode %s: %w", st.Spec.Path, err)
		}
		mode := os.FileMode(livePerm)
		if fi, serr := os.Stat(target); serr == nil {
			mode = fi.Mode().Perm()
		}
		now, rerr := os.ReadFile(path) //nolint:gosec // table-derived path
		if present != (rerr == nil) || !bytes.Equal(now, raw) {
			continue
		}
		return changes, writeAtomic(target, content, mode)
	}
	return nil, fmt.Errorf("t3: %s keeps changing while it is being merged; try again", st.Spec.Path)
}

// writeTarget resolves a symlinked live file so the link survives the rename,
// and refuses one that leads into the repo: the merged document holds
// machine-local values.
func (e *Engine) writeTarget(path string) (string, error) {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		// Nothing to resolve yet, but the directory decides where it lands.
		in, err := e.inRepo(filepath.Dir(path))
		if err != nil {
			return "", fmt.Errorf("t3: resolve %s: %w", filepath.Dir(path), err)
		}
		if in {
			return "", fmt.Errorf("t3: %s resolves into the dotfiles repo", filepath.Dir(path))
		}
		return path, nil
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("t3: resolve %s: %w", path, err)
	}
	in, err := e.inRepo(path)
	if err != nil {
		return "", fmt.Errorf("t3: resolve %s: %w", path, err)
	}
	if in {
		return "", fmt.Errorf("t3: %s resolves into the dotfiles repo; replace the link with a real file first", path)
	}
	return target, nil
}

// writeAtomic replaces path via a synced temp file in the same directory.
func writeAtomic(path string, content []byte, mode os.FileMode) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".dotf-t3-*")
	if err != nil {
		return fmt.Errorf("t3: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
			err = fmt.Errorf("t3: write %s: %w", path, err)
		}
	}()
	_, werr := tmp.Write(content)
	if err := errors.Join(werr, tmp.Chmod(mode), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Version is the installed T3 version, or "" when it cannot be determined.
func (e *Engine) Version() string {
	if _, err := e.r.LookPath("t3"); err == nil {
		if out, err := e.r.Output("t3", "--version"); err == nil {
			if v := cleanVersion(string(out)); v != "" {
				return v
			}
		}
	}
	data, err := os.ReadFile(filepath.Join(e.UserData(), "desktop-last-started-version"))
	if err != nil {
		return ""
	}
	return cleanVersion(string(data))
}

// RepoVersion is the T3 version the export was taken from, or "".
func (e *Engine) RepoVersion() string {
	data, err := os.ReadFile(filepath.Join(e.filesDir(), versionFile))
	if err != nil {
		return ""
	}
	return cleanVersion(string(data))
}

// cleanVersion reduces "t3 v0.1.14" (or a bare version) to "0.1.14".
func cleanVersion(s string) string {
	fields := strings.Fields(s)
	i := slices.IndexFunc(fields, func(f string) bool {
		f = strings.TrimPrefix(f, "v")
		return f != "" && f[0] >= '0' && f[0] <= '9' && strings.Contains(f, ".")
	})
	if i < 0 {
		return ""
	}
	return strings.TrimPrefix(fields[i], "v")
}

// VersionMismatch reports whether a and b differ in major or minor. An unknown
// side never mismatches.
func VersionMismatch(a, b string) bool {
	return a != "" && b != "" && majorMinor(a) != majorMinor(b)
}

func majorMinor(v string) string {
	parts := strings.SplitN(v, ".", 3)
	return strings.Join(parts[:min(2, len(parts))], ".")
}

// AppState says whether the T3 desktop app is running.
type AppState string

// App states.
const (
	AppStopped AppState = "stopped"
	AppRunning AppState = "running"
	// AppUnknown means the process list could not be read. Apply treats it as
	// running: the app would overwrite an applied client file.
	AppUnknown AppState = "unknown"
)

// App detects the desktop app from the process list. The server's process is
// "t3", which is deliberately not matched: it watches its file and reloads.
func (e *Engine) App() AppState {
	out, err := e.r.Output("ps", "-axo", "comm=")
	if err != nil {
		return AppUnknown
	}
	for line := range strings.Lines(string(out)) {
		// Linux prints a truncated name, macOS the executable's path.
		name := strings.ToLower(filepath.Base(strings.TrimSpace(line)))
		name = strings.NewReplacer(" ", "", "-", "", "_", "").Replace(name)
		if strings.HasPrefix(name, "t3code") {
			return AppRunning
		}
	}
	return AppStopped
}

// Shown is c's live value when it may be printed. Diff output ends up in logs
// and issues, so a value export would refuse is withheld (nil).
func (s *FileState) Shown(c Change) any {
	for _, e := range s.portable {
		if slices.Equal(e.Path, c.Path) {
			return c.Have
		}
	}
	return nil
}
