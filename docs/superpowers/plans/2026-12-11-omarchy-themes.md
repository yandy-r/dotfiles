# `dotf omarchy themes` Implementation Plan

**Goal:** Record git-installed Omarchy themes and the current theme in the repo, and
install them at pinned commits on any Omarchy host.

**Architecture:** Move the plugins group's git checkout logic into
`internal/gitpin`; add `internal/omarchythemes` (list, inspect, export, apply) on
it; add a `themes` group to `dotf omarchy`, a doctor row and a call from
`omarchy/setup.sh`.

**Spec:** `docs/superpowers/specs/2026-12-11-omarchy-themes-design.md` (issue #258)

## Global constraints

- Standard library, `flag`, `exec.Runner` for every subprocess, git with prompts off.
- Themes folder `$HOME/.config/omarchy/themes`, built-ins `$OMARCHY_PATH/themes`
  (default `/usr/share/omarchy`), current name
  `$HOME/.local/state/omarchy/current/theme.name`.
- Never delete a theme or touch local edits; switch the live theme only with
  `--set-current`.
- `dotf omarchy plugins` and `screenshot` output does not change.
- Work in `~/.claude-worktrees/dotfiles-feat-omarchy-themes`; never `dotf link` there.

## Tasks

1. **`internal/gitpin`.** Move `git`/`gitRaw`, `CheckURL`, `normalizeURL`,
   `commandError`, `exitCode`, the checkout states and `inspect`, `isAncestor`,
   `localChanges`, `checkOverwrites`, `hasCommit`, `fetchPin`, `checkPushed`,
   `resetCommand`, `recoverySteps`. Plugins delegate to it (type and constant
   aliases keep their API). Tests: URL check, inspect states, overwrite guard.
   Gate: plugins tests pass unchanged.
2. **List.** `internal/omarchythemes/list.go`: `Theme{Name, URL, Commit, Builtin}`,
   `List{Version, Current, Themes}`, strict `ParseList`, `LoadList`, `Encode`.
   Table tests for every rule.
3. **Status.** Inspect each entry (git via gitpin; built-in `ok`/`unavailable`),
   read the current name, find unlisted git themes; `Remedies`.
4. **Export.** Git checkouts plus current; refusals collected; local themes and an
   unrecordable current become notes; `--prune`; atomic write.
5. **Apply.** Plan (steps plus a current step), staged install outside the themes
   folder, fast-forward or forced reset with the overwrite guard and plan-time HEAD
   check, then refresh or set the current theme.
6. **CLI.** `cmd/dotf/omarchythemes.go`, group table, `--set-current`, shared
   no-operand check and JSON head, doctor row, help text, completion.
7. **Setup and docs.** `omarchy/setup.sh` hook and bats test, feature doc, README,
   `CLAUDE.md`.
8. **Live.** `export` on g7, `status` clean, `apply --dry-run` no-op; commit
   `omarchy/themes.json`.

## Review focus

1. The staging folder never appears in `omarchy theme list` (it lives outside
   `themes/`) and is cleared after an interrupted run.
2. A theme ahead of or diverged from its pin is never switched to.
3. Updating the theme in use refreshes it; nothing else changes the desktop without
   `--set-current`.
4. A fresh host with no themes folder or no `theme.name` works.
