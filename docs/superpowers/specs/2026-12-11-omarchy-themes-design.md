# `dotf omarchy themes`: track Omarchy themes in the repo

## Intent

Themes installed from git on one Omarchy host, and the theme in use there,
should be reproducible on every Omarchy host. Today `omarchy theme install`
records nothing: a theme exists only where it was installed. Issue #258;
`dotf omarchy plugins` (#256, #257) solved the same problem for shell plugins,
and this group follows its shape.

"Reproducible" means installed at a known commit, and, on request, in use.

## How Omarchy handles themes (read on g7)

- Built-in themes ship in `$OMARCHY_PATH/themes/<name>` (24 on g7). They cannot
  be installed or removed.
- `omarchy theme install <url>` clones into `~/.config/omarchy/themes/<name>`, the
  name taken from the URL (`omarchy-` and `-theme` dropped, lowercased), then
  switches to it. It always takes the remote's tip.
- `omarchy theme update` runs `git pull` in every git theme (`theme extras`:
  folders with `.git`, not symlinks). `theme remove` deletes the folder.
- `omarchy theme set <name>` stages the theme into
  `~/.local/state/omarchy/current/theme` and writes its folder name to
  `~/.local/state/omarchy/current/theme.name`; `theme current` reads that file.
  A user folder wins over a built-in of the same name.
- A theme that is a git checkout is never trusted with code: `theme set` drops its
  Lua, terminal configs and `vscode.json`. Themes are colours and wallpapers.
- `theme list` scans every folder in `~/.config/omarchy/themes`, hidden ones
  included, so nothing may be staged there.

## Differences from plugins

| Plugins                                   | Themes                                                                                                 |
| ----------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| Run unsandboxed code in the shell         | Carry no code Omarchy runs; the prompt does not warn about code                                        |
| Enabled state and bar position            | One theme is in use; recorded as `current`                                                             |
| `omarchy plugin validate` checks an install | Nothing to validate; an install is checked only for being at its pin                                   |
| Export needs the running shell            | Export reads files only                                                                                |
| Staging in the plugins folder (hidden)    | Staging in `~/.config/omarchy`, next to `themes/`: `theme list` shows hidden folders                    |
| All plugins come from git                 | A built-in theme can be current; it is recorded by name                                                |

## The list: `omarchy/themes.json`

```json
{
  "version": 1,
  "current": "eva-01",
  "themes": [
    { "name": "eva-01", "url": "https://github.com/ql1max/omarchy-eva-01", "commit": "<40 hex>" },
    { "name": "tokyo-night", "builtin": true }
  ]
}
```

- A git theme has `url` and `commit`; a built-in has `builtin: true` and neither.
- `name` is the folder name and follows `omarchy theme install`'s rule:
  `^[a-z0-9_][a-z0-9._+-]*$`.
- `current`, when present, names a listed theme.
- Export writes git themes sorted by name, and a built-in entry only for the
  current theme. Reading is strict, as for plugins: unknown fields, duplicates,
  short hashes, non-`https://` URLs and credentials in a URL are errors.

## The shared git layer

The checkout logic of `internal/omarchyplugins` moves to `internal/gitpin`:
running git without prompts, URL checks, the checkout states (ok, missing, behind,
ahead, diverged, differs, modified, wrong-url, not-git), fetching a pin, the
pushed check and the overwrite guard. Plugins keep their behaviour and output;
their tests pass unchanged.

## Commands

Omarchy-only, never as root, `--json` everywhere, like the other groups.

### `export [--dry-run] [--prune]`

Writes the list from the git checkouts in `~/.config/omarchy/themes` and the
current theme.

- Refuses, writing nothing, for a checkout with local changes, an unpushed commit
  (fetching once to check again, as plugins do), a rejected URL, or a name the list
  would reject.
- Folders that are not git checkouts, and symlinks, are someone's own themes: they
  are skipped and named on stderr.
- The current theme is recorded when it is a listed git theme or a built-in. When
  it is a local theme, or unknown, `current` is left out with a note.
- Drops a listed git theme not installed here only with `--prune`.

### `apply [--dry-run] [--yes] [--force] [--set-current]`

Shows the plan, asks once (`--yes` skips it; no terminal and no `--yes` refuses;
Ctrl+C exits 130). Nothing to do means no prompt.

Git themes follow the plugins table: missing ones are cloned into a staging folder,
reset to the pin and renamed into place; behind ones fast-forward; ahead ones are
kept (`--force` resets them); diverged ones fail (`--force` resets them, the plan
shows the HEAD dropped and how to get it back); modified, wrong-URL and non-git
folders are never touched. A built-in that this Omarchy lacks fails by name.

The current theme:

- Already in use and its code changed in this run: `omarchy theme refresh`, so the
  desktop shows the pinned files.
- Different here: with `--set-current`, `omarchy theme set <name>` once the theme
  is at its pin; without it, the plan says how to switch. A theme that did not end
  at its pin is never switched to.

One failure does not stop the others; any failure exits 1.

### `status`

Read-only and offline. Each listed theme's state (built-ins: `ok` or
`unavailable`), the current theme listed and here, unlisted git themes, the drift
count, and how to fix each difference. A different current theme is drift. Drift
exits 0.

## Around it

- `dotf doctor`: a warn-only `omarchy.themes` row from the same read-only code,
  absent off Omarchy or without a list.
- `omarchy/setup.sh` runs `dotf omarchy themes apply` after the plugins, with
  `--dry-run` passed through. It does not pass `--set-current`: switching the
  desktop stays a deliberate step.
- Help, completion, `omarchy/README.md`, `docs/features/dotf-omarchy.md` and
  `CLAUDE.md`.

## Non-goals and anti-goals

- No removing a theme, no touching local edits, no `dotf apply` phase.
- Backgrounds added by hand (`~/.config/omarchy/backgrounds`) and per-theme
  background choice stay Omarchy's.

## Testing

Table-driven engine tests with real local git repositories and a stand-in host
that answers `omarchy theme set|refresh`, covering every apply row, export
refusals and notes, the current-theme rules, and a second apply doing nothing.
On g7: `export`, then `status` clean and `apply --dry-run` a no-op.
