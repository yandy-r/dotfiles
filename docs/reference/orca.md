# Orca settings sync

`dotf orca` backs up Orca IDE preferences into the repo and applies them on other machines: editor, terminal, agents, notifications, source-control AI and the UI layout you chose. Secrets, account data and machine-local state stay on the machine.

```bash
dotf orca status              # profile, running or not, drift and unmanaged-key counts
dotf orca diff                # per-key drift, repo vs live (exit 1 on drift)
dotf orca export              # live -> orca/files/ and orca/keybindings.json
dotf orca apply --dry-run     # preview the per-key merge
dotf orca apply --yes         # repo -> live (quit Orca first)
```

`diff` and `status` never write and are safe while Orca runs. `export` and `apply` take `--dry-run`. `apply` asks for confirmation on a terminal; use `--yes` without one, and with `--json`. `--profile <id>` picks a profile other than the active one, and `--json` replaces the `key=value` output.

## Where Orca keeps settings

Orca stores preferences in SQLite, not in plain files, so they can't be symlinked:

| Item | Path |
| --- | --- |
| Data dir (Linux) | `${XDG_CONFIG_HOME:-~/.config}/orca` |
| Data dir (macOS) | `~/Library/Application Support/orca` |
| Override | `ORCA_USER_DATA_PATH` (the headless server's unit sets it) |
| Profile DB | `<data dir>/profiles/<id>/profile-state.db` (WAL mode) |
| Active profile | `activeProfileId` in `<data dir>/orca-profile-index.json` |
| Keybindings | `~/.orca/keybindings.json` (sparse overrides, every OS) |

The DB holds one JSON document per domain. `dotf orca` reads and writes only the `settings` and `ui` rows. Projects, repos, worktrees, sessions, SSH targets and automations are never touched.

## Repo layout

| File | Written by | Content |
| --- | --- | --- |
| `orca/files/settings.json` | `export` | Portable app preferences, keys sorted |
| `orca/files/ui.json` | `export` | Portable layout and view preferences |
| `orca/files/meta.json` | `export` | `domain_version` of each exported domain |
| `orca/keybindings.json` | `export` | Verbatim copy of `~/.orca/keybindings.json` |

Path-valued keys (`workspaceDir`, `floatingTerminalCwd`) are stored with `$HOME` rewritten to `~` and expanded again on apply. A live value that already matches (Orca may itself store a literal `~`) is left exactly as Orca wrote it. You can edit the repo files by hand. `apply` refuses any key that isn't a managed preference.

## What syncs

The governed table in `internal/orca/table.go` classifies every key path. Rules are globs and the first match wins:

| Class | Export | Apply | Examples |
| --- | --- | --- | --- |
| sync | yes | per key | `theme`, `terminal*`, `editor*`, `notifications.*`, `sidebarWidth`, `statusBarItems` |
| path | `~` form | expanded | `workspaceDir`, `floatingTerminalCwd` |
| local | no | never | `machineName`, `windowBounds`, `*ByWorktree`, `*Migrated`, `*Defaulted*`, `workspaceCleanupPolicy` |
| secret | no | refused | `opencodeSessionCookie`, `*ManagedAccounts`, `agentDefaultEnv`, `telemetry.*`, `trustedOrcaHooks` |
| unmanaged | no | refused | any key the table doesn't know yet |

Free-form commands, prompts and templates are local too: `openInApplications`, `terminalQuickCommands`, and the `customAgentCommand`, `customPrompt`, `instructionsByOperation`, `actions` and `launchActionDefaults` fields of `commitMessageAi` and `sourceControlAi`. They can run code or hold pasted credentials, so they never go into a repo, and a repo edit can never plant them on a machine.

Some synced keys relax a safety prompt or a trust boundary: `agentPermission*`, `agentWorkspaceTrustEnabled`, `skip*Confirm`, `alwaysForceDelete*`, `pluginSystemEnabled`, `terminalAllowOsc52Clipboard`, `nativeChatPermissionMode`, `automaticUpdates`, `agentBrowserUseEnabled` and `delete*WithWorkspace`. When `apply` changes one, it lists it (`orca.apply.review=<key>`, plus a stderr note) before the confirmation.

`workspaceCleanupPolicy` is local on purpose: a policy that deletes workspaces, synced to a machine with different repos, would remove work there. `agentDefaultEnv`, `agentDefaultArgs`, `agentCmdOverrides` and `nativeChatShellEnvironmentVariables` can carry tokens, so they never sync.

On Linux, Orca also keeps a "System Palette" entry (`external:live`) in `terminalCustomThemes`, which it rewrites from the desktop theme on every theme switch. Export and diff ignore that entry, and apply keeps the live one. `Domain.HostItems` in the table names such entries.

As a second line of defense, export checks every managed value. It withholds and reports any key whose value or map key embeds URL credentials, looks like a token (the shapes in `internal/credential`, shared with `dotf t3`, such as `ghp_`, `sk-…`, `npm_…`, `AKIA…`, JWTs and private keys, plus `KEY=value` assignments), or, for sync keys, contains a path under `$HOME`. Path keys whose value is outside `$HOME` are withheld too, because they aren't portable. Export also refuses to copy a keybindings file that fails the same check. Export plans every domain before it writes any, so a failure never leaves a half-updated export.

Right after Orca starts, it can rewrite its settings for a few seconds (defaults and migrations), so a `diff` in that window may show differences that disappear on the next run. Re-run `diff` once Orca has settled before acting on it.

`diff` and `status` read a private copy of the DB and its WAL in `$XDG_RUNTIME_DIR`. The copy is used only if neither file changed during the copy and `quick_check` passes. dotf never opens the live DB to read it, so a running Orca's WAL is never locked or checkpointed, and no sidecar files are created.

When a new Orca release adds keys, `dotf orca status`, `dotf orca diff` and `dotf doctor` (`orca.unmanaged`) list them. Classify them in the table, and add a golden case to `TestDefaultDomains_Golden`.

## How apply writes

Orca keeps settings in memory and never re-reads the DB. If you change the DB while Orca runs, Orca's next save fails with a revision conflict and the rest of that session's changes are lost. So `apply`:

1. **Refuses while Orca is using the profile.** It checks for a live `<data dir>/orcad.lock` (desktop app or headless server, with pid, boot id and start ticks verified), then for any process holding the DB, WAL or SHM open (`/proc` on Linux, `lsof` on macOS). Quit Orca, stop the server (`systemctl --user stop orca-serve.service`), then re-run apply.
2. **Merges per key.** Repo keys overwrite their live values. Live keys the repo doesn't name are kept, local and secret keys included.
3. **Backs up first.** It folds the WAL into the DB (`wal_checkpoint(TRUNCATE)`), then copies the one self-contained `profile-state.db` into a `~/.config/dotfiles_backup_<epoch>` set (manifest included), which `dotf backup list|restore` manage. `--no-backup` skips this. Before you restore, quit Orca and delete any leftover `profile-state.db-wal` and `-shm`: a WAL from a later session doesn't belong to the restored DB. The live DB is a real file, so `dotf backup restore <id> --force` is needed; `--force` backs up the current DB first. If `ORCA_USER_DATA_PATH` points outside `$HOME`, the DB can't go into a backup set and apply asks for `--no-backup`.
4. **Keeps Orca's invariants.** In one `BEGIN IMMEDIATE` transaction it checks `quick_check`, `user_version` (3) and `profile_id`, sets each changed row's `content_hash` to sha256(payload), and gives the row and `profile_state_meta.revision` the next revision. Just before `COMMIT` it repeats the in-use check, so if Orca started during the backup the write is rolled back. It then truncates the WAL and re-reads to verify the write. The keybindings file is written last, so a refused DB write leaves nothing half-applied.
5. **Refuses on a version mismatch.** If a row's `domain_version` differs from the table's or the export's (today `1`), apply stops, because the payload's shape may have changed.

### Fresh machines

When the profile has no DB yet (Orca was installed but never launched), `apply` writes `profiles/<id>/orca-data.json` instead. That is Orca's first-launch import file, and Orca imports it into a new DB on the next start. Apply refuses if any `profile-state.db*` or `orca-data.json*` file already exists. Orca would ignore or reject a seed in that state.

### Keybindings

`~/.orca/keybindings.json` holds sparse overrides: `commonOverrides` for every OS and `platformOverrides` per OS, so one file serves Linux and macOS. It is copied verbatim rather than symlinked, so dotf never has to guess its schema. `apply` checks that the repo copy is a JSON object and backs up the live file before replacing it. Orca reads the file when it starts.

## Doctor

`dotf doctor` reports `orca.drift` (apply would change something) and `orca.unmanaged` (live keys missing from the table). Both only warn. They don't appear on hosts with neither an Orca export nor an Orca profile.

## Not synced

Accounts and auth, plugin code (a follow-up could sync the plugin list), projects, repos, worktrees, sessions, SSH targets and Windows-only settings.
