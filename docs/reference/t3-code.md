# T3 Code settings (`dotf t3`)

`dotf t3` syncs the portable part of [T3 Code](https://t3.codes)'s settings between machines through
this repo. T3 Code has no settings sync of its own, and its managed policy file locks settings in
the UI.

## What is synced

| File in `~/.t3/userdata`                     | How                                                  |
| -------------------------------------------- | ---------------------------------------------------- |
| `settings.json` (server)                     | `dotf t3 export` / `apply`, per key, via `t3/files/` |
| `client-settings.json` (desktop app)         | `dotf t3 export` / `apply`, per key, via `t3/files/` |
| `keybindings.json`, `keybindings-migrations` | symlinked to `t3/` by `dotf link`                    |
| `themes/`                                    | symlinked to `t3/themes/` by `dotf link`             |

Everything else in `~/.t3` (threads, secrets, caches, window state) is never touched. The links are
made only when `~/.t3/userdata` exists, always at `~/.t3`, whatever `T3CODE_HOME` says.

The first `dotf link` on a machine replaces its keybindings and themes with the repo's. The old files
are in the backup dir it prints. From then on, themes and bindings saved in T3 Code land in the repo's
working tree.

## Commands

```bash
dotf t3 status            # files present, drift, app running, T3 version, unmanaged keys
dotf t3 diff              # every value apply would change; exits 1 on drift
dotf t3 export            # live -> t3/files/
dotf t3 apply --dry-run   # preview
dotf t3 apply             # t3/files/ -> live, with a backup and a confirmation

dotf apply --t3           # the same merge as one opt-in provisioning phase (T3=true)
```

- **T3 home**: `--base-dir`, then `T3CODE_HOME`, then `~/.t3`. A T3 home outside `$HOME` cannot be
  backed up, so `apply` there needs `--no-backup`.
- **Running app**: `apply` refuses to write while the desktop app runs (or the process list
  cannot be read), because the app writes its own copy of
  the client settings back. `--force` overrides. A running server is fine: it watches
  `settings.json` and reloads.
- **Backups**: `apply` copies every file it changes into a standard backup set first. Recover with
  `dotf backup restore <id> --force` (the live file is a real file;
  a linked one is restored as a real file).
- **Absent files**: `apply` creates a missing `settings.json` but never a missing
  `client-settings.json`, and `export` keeps the repo copy of a file this machine does not have.
- **Exit codes**: 0 success, 1 failure (or drift, for `diff`), 2 usage error, 130 on Ctrl+C.

## What travels and what stays

The table in `internal/t3config/table.go` is an allowlist. A key it does not name is not exported;
`diff` and `status` list it as `t3.unmanaged`. These stay on each machine on purpose:

- **Secrets**: API keys, provider environment variables and launch arguments, MCP servers, secret
  providers, source-control hosts, usage sources, and the custom search URL. Re-enter them once per
  machine.
- **Machine state**: device hosts, paths, per-project overrides, microphones, browser profiles,
  load-balancing weights, and one-time flags. A provider's `homePath` travels only when written
  with `~`.
- **Access switches**: guest sharing, linked environments, agent device and browser access, the
  preview tunnel, Connect approval, and the default runtime mode. Each machine opts in by itself.

A portable value that looks like a credential, a UUID, or a home directory path is also refused, as is
a text generator whose base URL is private. `export`, `diff` and `status` name these as `t3.rejected`.
`export` also lists the repo keys it drops because this machine no longer sets them (`t3.removed`).

A refused value on the live side is never replaced either: an absolute `homePath` or a custom search
engine stays as that machine set it.

`apply` only adds and replaces values. Resetting a setting to its default removes it from T3's sparse
`settings.json`, so the reset does not reach other machines; change it there too.

## After a T3 update

`t3/files/.t3-version` records the version the export came from. `dotf t3` and the `t3.version` doctor
check warn when the installed major or minor version differs. Look at `t3.unmanaged` in
`dotf t3 status`, classify new keys in the table (`t3 policy settings` lists the server's), and export
again.
