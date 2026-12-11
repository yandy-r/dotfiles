# `dotf omarchy plugins`: track Omarchy shell plugins in the repo

## Intent

Shell plugins added from git on one Omarchy host should be available on every
Omarchy host. Today only the repo's own two widgets travel; plugins added with
`omarchy plugin add` are recorded nowhere.

"Available" means installed at a known commit, enabled, and in the same place on
the bar.

## Decided by Yandy

- Versions are pinned to a commit. Plugins run unsandboxed in the shell process,
  so every host runs the code already in use, not whatever upstream has that day.
- It is a Go command group, `dotf omarchy plugins`, not shell code in
  `omarchy/setup.sh`.

## Approaches considered

| Approach                                     | Trade-off                                                                                               |
| -------------------------------------------- | ------------------------------------------------------------------------------------------------------- |
| A. List file driven by `omarchy/setup.sh`    | Smallest, but untested shell that grows with each rule                                                  |
| **B. `dotf omarchy plugins` in Go (picked)** | More code, but tested, with the same shape as `dotf t3` and `dotf orca`, and usable from `dotf doctor`  |
| C. Copies or submodules, symlinked           | Works offline, but breaks `omarchy plugin update` and hot reload, and puts third-party code in the repo |

## Goals

- `export` on one host, commit, then `apply` on another gives the same plugins.
- Code that does not match the pin never reaches Omarchy's plugin folder during
  an install.
- Re-running `apply` changes nothing when nothing differs.

## Non-goals

- Plugins that are symlinks or not git checkouts: the repo's own widgets (linked
  by `dotf link --hyprland`, enabled by `setup.sh`) and `superwhisper.panel`
  (shipped with its app).
- Per-widget settings. `shell.json` stays Omarchy's.
- A `dotf apply` phase. It can be added later on the same engine.
- Updating plugins. `omarchy plugin update` does that; `export` records it.

## Anti-goals

- Deleting a plugin, or discarding local edits or newer commits in one.
- Moving a widget that is already on a host's bar.

## The list: `omarchy/plugins.json`

```json
{
  "version": 1,
  "plugins": [
    {
      "id": "jankeesvw.notification-center",
      "url": "https://github.com/jankeesvw/omarchy-notification-center.git",
      "commit": "<full 40-character hash>",
      "enabled": true,
      "section": "right",
      "after": "omarchy.tray"
    }
  ]
}
```

- `section` and `after` are present only for an enabled bar widget. `after` is the
  widget before it in the same section, and is omitted when it comes first.
- Order is bar order (sections left, centerBegin, center, centerEnd, tray, right),
  then everything else by id. `apply` works in this order, so a plugin placed
  after another tracked plugin finds it there.
- Reading is strict: unknown fields, duplicate or invalid ids (Omarchy's id rule,
  and never `omarchy.*`), short hashes, and URLs that are not `https://` are
  errors. Credentials in a URL are also an error.

The first version of the file is this host's export: `menu-calc`,
`notification-center` and `hardware-panel`. `menu-calc` replaces Omarchy's menu, so
every host gets that swap.

## Commands

All are Omarchy-only, refuse to run as root, and support `--json`, like the
`screenshot` group.

### `export [--dry-run] [--prune]`

Writes the list from the git checkouts in `~/.config/omarchy/plugins`. Enabled state
comes from `omarchy plugin list --json`, and position from `shell.json`.

- It writes nothing if any checkout has local changes, has a commit that is not on
  a remote-tracking branch, or has a URL the list would reject. The error names
  each one.
- `omarchy plugin update` fetches without moving the remote-tracking branch, so an
  updated checkout looks unpushed. When the local refs do not contain the commit,
  `export` fetches from the remote and checks again, and refuses if the fetch fails.
  This also happens under `--dry-run`; it changes only git's refs.
- It refuses to drop a listed plugin that is not installed here unless `--prune` is
  given. Otherwise an export on a new host would empty the list.
- It needs the running shell, and fails without it.

### `apply [--dry-run] [--yes] [--force]`

Shows the plan (id, URL, commit, action), then asks once. Without a terminal it
refuses unless `--yes` is given. Ctrl+C at the prompt exits 130. Nothing to do means
no prompt.

| On this host                                                                | Action                                                                                                                                                           |
| --------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Missing                                                                     | Clone into a hidden staging folder in the plugins folder, reset to the pin, run `omarchy plugin validate`, check the manifest id matches, then rename into place |
| At the pin                                                                  | Nothing                                                                                                                                                          |
| Behind the pin                                                              | Fetch, fast-forward to the pin, validate; go back to the old commit if validation fails                                                                          |
| Ahead of the pin                                                            | Leave it and say to run `export`; `--force` resets it to the pin                                                                                                 |
| Diverged                                                                    | Report a failure; `--force` resets it to the pin                                                                                                                 |
| Local changes, a different remote URL, or a path that is not a git checkout | Report a failure and never touch it, even with `--force`                                                                                                         |

Then, if any code changed, the shell rescans (installs) or reloads (updates) its
plugins. Every plugin that is now at its pin, listed as enabled and not enabled here
is enabled. One that is not at its pin, including one ahead of it, is never enabled;
`apply` says so. One already enabled is left on. Bar widgets are enabled
with `omarchy bar put <id> --section … --after …`, which leaves a placed widget
alone and falls back to the section when the neighbour is missing, and others with
`omarchy plugin enable`. A plugin listed as disabled is installed but its state is
left alone.

One plugin's failure does not stop the others; any failure exits 1. Without a running
shell (for example over SSH), plugins are installed, enabling is skipped with a
warning, and the exit code is 0. A later `apply` in the session finishes the job.

### `status`

Read-only and offline. Reports each listed plugin as ok, missing, behind, ahead,
diverged, modified, wrong URL or not enabled, plus git plugins that are installed but
not listed. When the pinned commit is not in the local checkout, it says "differs"
because it cannot tell which side is newer. Drift exits 0, like `screenshot status`.

## Around it

- `dotf doctor` gets an `omarchy.plugins` check from the same read-only code. It
  only ever warns, and is absent off Omarchy or without a list.
- `omarchy/setup.sh` runs `dotf omarchy plugins apply` after placing the repo's own
  widgets, so setting up a host stays one script. `--dry-run` passes through. A
  missing `dotf` or a failure prints a message and the script carries on.
- Help, completions, `omarchy/README.md` and `CLAUDE.md` are updated.

## Constraints

- Standard library only, the repo's `flag` conventions, `exec.Runner` for every
  subprocess, and `key=value` or `--json` output.
- `omarchyFlagVerbs` and the verb dispatch are keyed by verb alone, and both groups
  have `status`, so they must become per group. `screenshot` behaviour must not change.
- Git runs with prompts off (`GIT_TERMINAL_PROMPT=0`). Checkouts stay on their branch
  so `omarchy plugin update` keeps working.

## Testing

Engine tests use real local git repositories in temp folders, covering every row of
the `apply` table, export refusals, an export after the git steps `omarchy plugin
update` runs, no enabling off the pin, and a second `apply` doing nothing. Omarchy
commands are faked through the runner. The `https://`-only rule needs a test seam for
local repositories. CI hosts have no Omarchy.

On this host: `export`, then `status` clean and `apply` a no-op. A real install is
checked on a second Omarchy host, or here by removing one plugin, with Yandy's OK.

## Left to the builder

Package layout, type names, exact output keys, and how staging folders are cleaned up
after an interrupted run.
