# `dotf omarchy plugins` Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Record git-installed Omarchy shell plugins in the repo at pinned commits and install, enable and place them on any Omarchy host.

**Architecture:** A new package, `internal/omarchyplugins`, owns the list file, checkout inspection, export and apply. `cmd/dotf` adds a `plugins` group to `dotf omarchy`, a doctor check, and a call from `omarchy/setup.sh`.

**Tech Stack:** Go 1.26 standard library, `internal/exec` runner, git, Omarchy's `omarchy` and `omarchy-shell` commands, bats.

**Spec:** `docs/superpowers/specs/2026-12-11-omarchy-plugins-design.md`

## Global Constraints

- Standard library only; flags through `flag`, as in `cmd/dotf/omarchy.go`.
- Every subprocess goes through `exec.Runner`.
- Git always runs as `env GIT_TERMINAL_PROMPT=0 "GIT_SSH_COMMAND=ssh -oBatchMode=yes" git …`.
- List file: `omarchy/plugins.json`. Plugins folder: `$HOME/.config/omarchy/plugins`, and bar layout: `$HOME/.config/omarchy/shell.json` (Omarchy ignores `XDG_CONFIG_HOME` for plugins).
- Never delete an installed plugin, touch one with local changes, or move a placed widget.
- Exit codes: 0 success, 1 failure or refusal, 2 usage, 130 on Ctrl+C at the prompt.
- `dotf omarchy screenshot` behaviour and output do not change.
- Work in `~/.claude-worktrees/dotfiles-feat-omarchy-plugins`; never run `dotf link` there.

## Review Focus

1. A git `url.<x>.insteadOf` rule rewrites `https://` to ssh: the list must record the configured `https://` URL, not the rewritten one. (Task 2)
2. The pinned commit no longer exists upstream: that plugin fails by name, nothing is left in the plugins folder, and the others still install. (Task 4)
3. `apply` was interrupted during a clone: the next run clears the leftover staging folder and installs. (Task 4)
4. A fresh host with no plugins folder or no `shell.json`: `apply` works and `status` reports missing plugins, without an error. (Tasks 2 and 4)
5. The shell scans plugins asynchronously, so a just-installed plugin is unknown for a moment: `apply` waits for it before enabling. (Task 4)

---

### Task 1: The list file

**Files:**

- Create: `internal/omarchyplugins/list.go`
- Test: `internal/omarchyplugins/list_test.go`

**Interfaces:**

- Produces:

```go
type Plugin struct {
    ID      string `json:"id"`
    URL     string `json:"url"`
    Commit  string `json:"commit"`
    Enabled bool   `json:"enabled"`
    Section string `json:"section,omitempty"`
    After   string `json:"after,omitempty"`
}
type List struct {
    Version int      `json:"version"`
    Plugins []Plugin `json:"plugins"`
}
type URLCheck func(string) error

var Sections = []string{"left", "centerBegin", "center", "centerEnd", "tray", "right"}

func CheckURL(raw string) error                          // the production URLCheck
func ParseList(data []byte, check URLCheck) (List, error)
func LoadList(path string, check URLCheck) (l List, exists bool, err error) // a missing file is exists=false, nil error
func (l List) Encode() ([]byte, error)                   // 2-space indent, trailing newline, never "plugins": null
```

- [ ] **Step 1: Write the failing tests**

`TestParseList_RoundTrip`: the spec's example, with a 40-character hash, satisfies `Encode(ParseList(x)) == x`.

`TestParseList_Rejects`: start from a valid document, change one thing, and expect an error containing the given text.

| Change                                           | Error contains |
| ------------------------------------------------ | -------------- |
| `"version": 2`                                   | `version`      |
| unknown field `"branch"`                         | `branch`       |
| data after the document                          | `trailing`     |
| two plugins with the same id                     | `duplicate`    |
| id `omarchy.clock`                               | `reserved`     |
| id `../x`, `a..b`, or empty                      | `id`           |
| commit `717221b`, or 40 uppercase hex characters | `commit`       |
| section `middle`                                 | `section`      |
| `after` without `section`                        | `section`      |
| `after` of `--index`                             | `after`        |
| section on a plugin with `enabled: false`        | `enabled`      |

`TestCheckURL`: accepts `https://github.com/a/b.git`. Rejects `http://…`, `git@github.com:a/b.git`, `ext::sh -c x`, `--upload-pack=x`, `https://user:tok@github.com/a/b`, and `https://`. The credentials error must not contain `tok`.

- [ ] **Step 2: Run** `go test ./internal/omarchyplugins/` — expect a build failure.
- [ ] **Step 3: Implement.** Decode with `DisallowUnknownFields`. Ids and `after` match `^[A-Za-z0-9][A-Za-z0-9._-]*$` without `..`; `after` may be an `omarchy.*` id. Commits match `^[0-9a-f]{40}$`.
- [ ] **Step 4: Run** the same command — expect PASS.
- [ ] **Step 5: Commit** `feat(omarchy): add the pinned plugin list format`

### Task 2: Inspect a host and report status

**Files:**

- Create: `internal/omarchyplugins/engine.go` (Engine, git and shell helpers), `internal/omarchyplugins/inspect.go`
- Test: `internal/omarchyplugins/host_test.go` (shared helpers), `internal/omarchyplugins/inspect_test.go`

**Interfaces:**

- Consumes: Task 1.
- Produces:

```go
type Engine struct {
    R          exec.Runner
    ListPath   string        // <repo>/omarchy/plugins.json
    PluginsDir string
    ShellJSON  string
    CheckURL   URLCheck      // the test seam for local repositories
    Sleep      func(time.Duration)
}
func New(r exec.Runner, repoRoot, home string) *Engine

type State string
const (
    StateOK = "ok"; StateMissing = "missing"; StateBehind = "behind"; StateAhead = "ahead"
    StateDiverged = "diverged"; StateDiffers = "differs"; StateModified = "modified"
    StateWrongURL = "wrong-url"; StateNotGit = "not-git"
) // each typed State

type Item struct {
    Plugin  Plugin `json:"plugin"`
    State   State  `json:"state"`
    Head    string `json:"head,omitempty"`
    Enabled *bool  `json:"enabled"` // nil when the shell is not running or does not know the plugin
}
func (i Item) Drifted() bool // State != ok, or listed enabled and Enabled is false

type Report struct {
    Exists       bool     // the list file exists
    ShellRunning bool
    Items        []Item   // list order
    Unlisted     []string // sorted ids: git checkouts that are not in the list
}
func (e *Engine) Status() (Report, error)

// used by Tasks 3 and 4
func (e *Engine) git(dir string, args ...string) (string, error) // trimmed stdout; stderr text in the error
func (e *Engine) inspect(p Plugin) (State, string, error)        // state, HEAD
func (e *Engine) live() (map[string]livePlugin, bool)            // `omarchy plugin list --json`; false when it fails
type livePlugin struct{ ID string; Kinds []string; Enabled bool }
func (e *Engine) layout() (map[string][]string, error)           // section -> ids in order; empty for a missing file
```

- [ ] **Step 1: Write the shared test helpers** in `host_test.go`:

```go
// hostRunner runs env/git for real and answers omarchy and omarchy-shell from
// an in-memory shell, recording each such call as one space-joined string.
type hostRunner struct {
    exec.Runner
    calls     []string
    shellUp   bool
    live      map[string]livePlugin
    invalid   map[string]bool // plugin ids `omarchy plugin validate` rejects
    scanDelay int             // `plugin list` calls before a scanned plugin shows up
}
func newHost(t *testing.T) (*Engine, *hostRunner)      // temp home; CheckURL accepts local paths; Sleep is a no-op
func upstream(t *testing.T, id string, kinds ...string) (url string, commits []string) // 3 commits, each with a valid manifest.json
func install(t *testing.T, e *Engine, id, url, commit string) // clone, then reset --hard to commit
```

Set `GIT_CONFIG_GLOBAL` to a temp file and `GIT_CONFIG_NOSYSTEM=1` so a developer's git config never matters.

- [ ] **Step 2: Write the failing tests**

`TestStatus_States`, one subtest per state: `ok`, `missing`, `behind`, `ahead`, `diverged` (a local commit on an older commit), `differs` (the pin was pushed upstream after the clone), `modified` (an edited tracked file, and separately an untracked file, both with HEAD at the pin), `wrong-url`, and `not-git` (a plain folder, and separately a symlink to a git checkout).

`TestStatus_URLSuffixMatches`: an origin with and without the trailing `.git` is not `wrong-url`.
`TestStatus_InsteadOfKeepsConfiguredURL`: with an `insteadOf` rule for the URL in the global config, the state is `ok`.
`TestStatus_Enabled`: a listed-enabled plugin that the shell reports as off is `Drifted()`. With `shellUp=false`, `Enabled` is nil and an otherwise ok item is not drifted.
`TestStatus_Unlisted`: an unlisted checkout is reported; a symlinked plugin and a hidden folder are not.
`TestStatus_FreshHost`: no plugins folder and no `shell.json` gives every item `missing` and a nil error.
`TestLayout_StringAndObjectEntries`: `["a.b", {"id": "c.d"}]` reads as `a.b`, `c.d`.

- [ ] **Step 3: Run** `go test ./internal/omarchyplugins/` — expect a build failure.
- [ ] **Step 4: Implement.** Check in this order: missing, not-git (`Lstat` says symlink, or there is no `.git`), wrong-url, modified (`status --porcelain`), then commits. Read the URL with `git config --get remote.origin.url`, because `remote get-url` applies `insteadOf`. Use `cat-file -e <pin>^{commit}` to detect `differs`, and `merge-base --is-ancestor` for the rest. Never fetch here.
- [ ] **Step 5: Run** the same command — expect PASS.
- [ ] **Step 6: Commit** `feat(omarchy): report how installed plugins differ from the list`

### Task 3: Export

**Files:**

- Create: `internal/omarchyplugins/export.go`
- Test: `internal/omarchyplugins/export_test.go`

**Interfaces:**

- Consumes: Tasks 1 and 2; `omarchy.WriteFileAtomic(path, data, perm) (bool, error)` from `internal/omarchy`.
- Produces:

```go
type ExportResult struct {
    List    List
    Dropped []string // listed before, not installed here
    Changed bool     // the file's bytes differ; true in a dry run too
}
func (e *Engine) Export(prune, dryRun bool) (ExportResult, error)
```

- [ ] **Step 1: Write the failing tests**

`TestExport_WritesBarOrder`: widgets in `centerEnd` and `right`, plus a service that is not on the bar. The order is centerEnd, right, service. `After` is the id just before the widget in its section, including `omarchy.*` ids, and is empty for the first. The service has no section.
`TestExport_Idempotent`: a second export has `Changed == false`.
`TestExport_DisabledPlugin`: `enabled: false`, with no section or after.
`TestExport_RefusesAndNamesAll`: one modified checkout, one with an unpushed commit, and one with a rejected URL. The error names all three ids and the file is not written.
`TestExport_AfterPluginUpdate`: run `git fetch --quiet origin HEAD` and `git merge --ff-only FETCH_HEAD` in the checkout, then export. It succeeds and records the new commit.
`TestExport_UnpushedCheckOffline`: the same setup with the upstream removed is refused, and the error contains the id and `fetch`.
`TestExport_DropNeedsPrune`: a listed plugin that is not installed is refused, naming it and `--prune`. With prune it is in `Dropped`.
`TestExport_NeedsShell`: `shellUp=false` is an error containing `shell`.
`TestExport_DryRunWritesNothing`: `Changed == true` and the file is absent.

- [ ] **Step 2: Run** `go test ./internal/omarchyplugins/ -run Export` — expect a build failure.
- [ ] **Step 3: Implement.** The pushed check is `git branch -r --contains HEAD`. When that is empty, run `git fetch --quiet origin` and check again. Collect every problem before returning one joined error.
- [ ] **Step 4: Run** the same command — expect PASS.
- [ ] **Step 5: Commit** `feat(omarchy): export installed plugins to the repo list`

### Task 4: Apply

**Files:**

- Create: `internal/omarchyplugins/apply.go`
- Test: `internal/omarchyplugins/apply_test.go`

**Interfaces:**

- Consumes: Tasks 1 and 2.
- Produces:

```go
type Action string
const (
    ActionNone = "none"; ActionInstall = "install"; ActionUpdate = "update"; ActionReset = "reset"
    ActionFetch = "fetch"  // dry run only: the pin is not local, so the direction is unknown
    ActionKeep = "keep"    // ahead of the pin
    ActionRefuse = "refuse"
) // each typed Action

type Step struct {
    Plugin Plugin `json:"plugin"`
    State  State  `json:"state"`
    Action Action `json:"action"`
    Enable bool   `json:"enable"` // will be enabled if it ends at its pin
    Detail string `json:"detail,omitempty"`
}
type Plan struct {
    Steps        []Step
    ShellRunning bool
}
func (p Plan) NeedsConfirm() bool // any install, update, reset or enable

type Outcome struct {
    ID      string `json:"id"`
    Action  Action `json:"action"` // what was done
    Enabled bool   `json:"enabled_now"`
    Warning string `json:"warning,omitempty"`
    Error   string `json:"error,omitempty"`
}
func (e *Engine) Plan(force, dryRun bool) (Plan, error) // error when the list is missing or invalid
func (e *Engine) Apply(p Plan) []Outcome                // one per step, in order
```

- [ ] **Step 1: Write the failing plan tests**

`TestPlan_Actions`:

| State                        | Action                          | Action with force |
| ---------------------------- | ------------------------------- | ----------------- |
| missing                      | install                         | install           |
| ok                           | none                            | none              |
| behind                       | update                          | update            |
| ahead                        | keep (detail contains `export`) | reset             |
| diverged                     | refuse                          | reset             |
| modified, wrong-url, not-git | refuse                          | refuse            |

`TestPlan_FetchesUnknownPin`: a `differs` checkout is fetched and becomes `update`. With `dryRun` it is `fetch` and the checkout's refs are unchanged.
`TestPlan_EnableOnlyAtPin`: `Enable` is false for keep and refuse, when the plugin is already enabled, when it is listed disabled, and when the shell is not running.

- [ ] **Step 2: Write the failing apply tests**

`TestApply_InstallsAtPin`: HEAD is the middle commit, not the newest. The checkout is on a branch, and the validated path was inside the staging folder, so it was checked before the rename.
`TestApply_CreatesPluginsDir`: works with no plugins folder.
`TestApply_InstallFailures`: a manifest id that differs from the list, a rejected validation, an unreachable URL, and a pin that is not upstream. Each sets `Error`, leaves neither the plugin nor a `.dotf-stage-*` folder, and the next plugin still installs.
`TestApply_ClearsStaleStaging`: an existing `.dotf-stage-x` folder is gone afterwards.
`TestApply_UpdateRollsBack`: when validation fails after the fast-forward, HEAD is the old commit, `Error` is set, and the plugin is not enabled.
`TestApply_ForceResetsAhead`: HEAD becomes the pin.
`TestApply_PlacesWidgets`: two tracked widgets, the second after the first. The recorded calls include `omarchy bar put a.one --section right --after omarchy.tray`, then `omarchy bar put b.two --section right --after a.one`. A non-widget uses `omarchy plugin enable c.three`.
`TestApply_WaitsForScan`: with `scanDelay=3` the plugin is still enabled. If it never appears, `Error` contains `not found by the shell`.
`TestApply_ReloadCalls`: an install calls `omarchy-shell shell rescanPlugins` once, an update calls `omarchy-shell shell reloadPlugins` once, and no code change calls neither.
`TestApply_NoShell`: the plugin installs, `Warning` contains `not enabled`, and `Error` is empty.
`TestApply_SecondRunIsNoop`: every action is `none`, and `NeedsConfirm()` is false.

- [ ] **Step 3: Run** `go test ./internal/omarchyplugins/ -run 'Plan|Apply'` — expect a build failure.
- [ ] **Step 4: Implement.** Order of work: clear staging folders, do every code change, one rescan or reload, then enable in list order.
  - Install: `clone -- <url> <PluginsDir>/.dotf-stage-<id>`, fetch the pin by hash if the clone lacks it, `reset --hard <pin>`, `omarchy plugin validate <stage>`, compare the manifest id, `os.Rename`.
  - Fetch an unknown pin with `fetch --quiet origin <commit>`, then plain `fetch --quiet origin` if the server refuses a hash.
  - Update with `merge --ff-only <pin>` and reset with `reset --hard <pin>`. Both validate, and `reset --hard <old HEAD>` on failure.
  - Re-run `inspect` just before changing an existing checkout, and refuse if its state is no longer the planned one.
  - Wait for the scan by polling `live()` up to 40 times, 50 ms apart.
- [ ] **Step 5: Run** `go test -race ./internal/omarchyplugins/` — expect PASS.
- [ ] **Step 6: Commit** `feat(omarchy): install and enable listed plugins at their pinned commit`

### Task 5: The `dotf omarchy plugins` command

**Files:**

- Create: `cmd/dotf/omarchyplugins.go`, `cmd/dotf/omarchyplugins_test.go`
- Modify: `cmd/dotf/omarchy.go` (groups, flags, flag and operand checks, dispatch), `cmd/dotf/helptext.go` (the omarchy entry), `cmd/dotf/omarchy_test.go` (only where the group list text changes)

**Interfaces:**

- Consumes: `omarchyplugins.New`, `Status`, `Export`, `Plan`, `Apply`.
- Produces: group `plugins` with verbs `export`, `apply`, `status`; new flags `--prune` and `--force`; and `runOmarchyPlugins(env omarchyEnv) int`.
- `omarchyGroup` gains `flagVerbs map[string][]string`. `screenshot` keeps today's table. `plugins` uses:

```go
map[string][]string{
    "dry-run": {"export", "apply"},
    "prune":   {"export"},
    "yes":     {"apply"},
    "force":   {"apply"},
}
```

Any flag other than `--json` that is absent from the group's table is a usage error.

- [ ] **Step 1: Write the failing tests**, with `omarchyTestEnv`, a fake runner, and `DOTFILES_ROOT` set to a temp folder

`TestOmarchyPlugins_Usage`, each exiting 2: no verb, an unknown verb, an extra operand, `status --dry-run`, `apply --prune`, `export --yes`, `apply --path x`, and `screenshot use satty --force`.
`TestOmarchyPlugins_NotOmarchy`: exit 1, and `--json` prints an object with `error`.
`TestOmarchyPlugins_StatusOutput`: prints `omarchy.plugin=<id> state=missing enabled=unknown`, `omarchy.plugin.unlisted=<id>` and `omarchy.plugins.drift.count=1`, and exits 0.
`TestOmarchyPlugins_StatusNoList`: exit 0, `omarchy.plugins.configured=false`.
`TestOmarchyPlugins_ApplyNoList`: exit 1, and the error contains `dotf omarchy plugins export`.
`TestOmarchyPlugins_ApplyRefusesWithoutYes`: non-interactive with a missing plugin exits 1, stderr contains `--yes`, and there is no clone call.
`TestOmarchyPlugins_ApplyDryRun`: the first line is `dry-run=true`, each plan line shows the id, URL, commit and action, and nothing is written.
`TestOmarchyPlugins_ApplyNothingToDo`: exit 0 without `--yes`.
`TestOmarchyPlugins_ApplyFailureExits1`: one refused plugin exits 1 and stderr names it.
`TestOmarchyPlugins_JSON`: stdout of every verb is one JSON document, with `[]` rather than `null`.

- [ ] **Step 2: Run** `go test ./cmd/dotf/ -run Omarchy` — expect FAIL.
- [ ] **Step 3: Implement.** Keep the host and root checks shared, then dispatch on group before verb. Confirm through `confirmPromptCtx` as `omarchyConfirm` does, with the prompt `install or update these plugins? They run unsandboxed in the Omarchy shell. [y/N]`. Print the plan to stderr before it. A missing repo root uses the `runT3` message. Add the group to the help text with examples for all three verbs. Completions come from `omarchyGroups`.
- [ ] **Step 4: Run** `go test ./cmd/dotf/` — expect PASS, with the existing screenshot tests unchanged apart from the group list.
- [ ] **Step 5: Commit** `feat(omarchy): add dotf omarchy plugins export, apply and status`

### Task 6: Doctor, setup script and docs

**Files:**

- Modify: `cmd/dotf/doctoromarchy.go`, `cmd/dotf/doctor.go`, `cmd/dotf/helptext.go` (the doctor entry), `omarchy/setup.sh`, `omarchy/README.md`, `CLAUDE.md`
- Test: `cmd/dotf/omarchyplugins_test.go`, create `tests/shell/omarchy-setup.bats`

**Interfaces:**

- Consumes: `Engine.Status() (Report, error)`, `Item.Drifted() bool`.
- Produces: `checkOmarchyPlugins(info platform.Info, e *omarchyplugins.Engine) []doctorCheck`

- [ ] **Step 1: Write the failing doctor test** `TestCheckOmarchyPlugins`: nil off Omarchy and nil without a list. Otherwise `omarchy.plugins` is ok with `3 plugins` in the detail, or a warning on drift, on an unlisted plugin, and on an unreadable list. It is never a failure. The remedy names `dotf omarchy plugins apply`, or `export` when the only differences are ahead or unlisted plugins.
- [ ] **Step 2: Write the failing bats tests**, with stub `omarchy`, `omarchy-shell`, `xdg-mime` and `dotf` commands on `PATH` and a temp `HOME`:
  - `setup.sh` calls `dotf omarchy plugins apply` after the last `omarchy plugin enable`, with `DOTFILES_ROOT` set to the repo.
  - `--dry-run` calls `dotf omarchy plugins apply --dry-run`.
  - A missing `dotf`, and a `dotf` that exits 1, each print a line starting `plugins:`, and the script still reaches `omarchy default browser`.
- [ ] **Step 3: Run** `go test ./cmd/dotf/ -run CheckOmarchyPlugins` and `bats tests/shell/omarchy-setup.bats` — expect FAIL.
- [ ] **Step 4: Implement** both. In `setup.sh`, put the call right after the `dotfiles.*` widget loop and do not pass `--yes`, so the script asks before installing.
- [ ] **Step 5: Update the docs.** `omarchy/README.md` gets a "Plugins from git" section: how to record, install, update and stop tracking one, and that `menu-calc` replaces Omarchy's menu. `CLAUDE.md` gets the `plugins` group where `dotf omarchy` is described and `omarchy/plugins.json` under Key Files.
- [ ] **Step 6: Run** the Step 3 commands, `shellcheck omarchy/setup.sh` and `npx markdownlint-cli2 omarchy/README.md CLAUDE.md` — expect PASS, with no new markdown findings.
- [ ] **Step 7: Commit** `feat(omarchy): check tracked plugins in doctor and install them from setup.sh`

### Task 7: Record this host's plugins and verify

**Files:**

- Create: `omarchy/plugins.json` (written by `export`)
- Modify: `internal/omarchyplugins/list_test.go`

- [ ] **Step 1: Build and export** from the worktree: `go build -o "$TMPDIR/dotf" ./cmd/dotf`, then `DOTFILES_ROOT=$PWD "$TMPDIR/dotf" omarchy plugins export`. Expect exactly `ricardosuman.menu-calc` (centerEnd, after `omarchy.weather`), `jankeesvw.notification-center` (right, after `omarchy.tray`) and `io.github.heyimhere.hardware-panel` (right, after `jankeesvw.notification-center`).
- [ ] **Step 2: Check it is clean.** `status` shows a drift count of 0 and `apply` exits 0 without a prompt. `~/.config/omarchy/shell.json` has the same checksum before and after.
- [ ] **Step 3: Add** `TestRepoList_Valid`, which loads the real `omarchy/plugins.json` with `CheckURL`.
- [ ] **Step 4: Run the full checks:** `go build ./...`, `go vet ./...`, `go test -race ./...`, `npm run lint`, `npm run lint:md`, `bats tests/shell`, `bash scripts/test-shell-startup-smoke.sh`.
- [ ] **Step 5: Commit** `feat(omarchy): track the installed shell plugins`, then run `graphify update .`
- [ ] **Step 6: Real install, only with Yandy's OK.** Use a second Omarchy host. Or, on this one, run `omarchy plugin remove ricardosuman.menu-calc --yes`, then `apply`, and confirm that the commit, the bar position and the menu are back.
