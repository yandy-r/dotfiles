# `--json` run report

`dotf apply`, `install`, `link`, `sysconfig`, `setup` and `platform` share one JSON document with
`--json`. It replaces the `key=value` lines on stdout; exit codes do not change, and diagnostics
still go to stderr. Without `--json` the output is the usual `key=value` text.

The other commands with `--json` (`plan`, `status`, `diff`, `doctor`, `lock`, `plasma`, `t3`, ...)
keep their own shapes.

```json
{
  "command": "apply",
  "ok": false,
  "phases": [
    {
      "name": "packages",
      "ok": false,
      "items": [
        { "name": "rg", "backend": "toolchain", "action": "install", "status": "failed", "error": "exit status 1" }
      ]
    }
  ],
  "failures": [{ "step": "packages:rg", "error": "exit status 1" }]
}
```

| Field      | Meaning                                                                        |
| ---------- | ------------------------------------------------------------------------------ |
| `command`  | The `dotf` command                                                             |
| `ok`       | `true` exactly when the exit code is 0                                         |
| `dry_run`  | `true` with `--dry-run`, else absent                                           |
| `intents`  | The resolved intents (`apply --dry-run` only)                                  |
| `phases`   | What ran, or would run, in order. A phase the run never reached is absent      |
| `failures` | Every failure as `{step, error}`; empty exactly when `ok` is `true`            |
| `platform` | Every detected platform field (`platform` only); see [below](#platform-fields) |

A failure's `step` is `<phase>` or `<phase>:<item>`. When the run stopped outside a phase (a usage
error, a refused prompt, a failed `sudo`, Ctrl+C while steps run) it is the command name, and `error`
is the diagnostic from stderr. A Homebrew bootstrap failure is the step `brew`, which has no phase.

## Phases

Each phase has `name`, `ok` and `items`. It may also have `backup_dir` (where replaced real files
were copied) and `skipped` (the phase was requested but had nothing to act on, such as `--plasma`
off Linux; stderr says why).

| Command     | Phases                                                                                |
| ----------- | ------------------------------------------------------------------------------------- |
| `apply`     | `directories` (not in a dry run), `sysconfig`, `packages`, `symlinks`, `plasma`, `t3` |
| `install`   | `packages`                                                                            |
| `link`      | `prune` (when something is stale), `symlinks`, `validate` (the broken links)          |
| `sysconfig` | `sysconfig`                                                                           |
| `setup`     | One phase named after the module; a failure's step is `<module>:<step number>`        |
| `platform`  | None                                                                                  |

`apply`'s `sysconfig` phase includes the firewall and SSH server steps, which run last.

Every item has a `name`, which can repeat: a sysconfig domain may take several steps, and a replaced
file is listed as `backup`, `remove` and `replace`. The other fields appear only when they apply:

- `action` is the operation, or `none` when there is nothing to do; `status` is the outcome, or the
  reason for `none` (such as `already-installed`, `not-applicable`, `system-provided` or `skipped`).
  Package dry runs do not check what is already installed, as in the text output.
- `error` explains a failed item, `reason` any other outcome.
- `backend` (packages), `kind` (setup steps), `src` (symlinks), `want`, `command` and `file`
  (sysconfig), `keys` (plasma) and `changes` (t3 key names).

## Platform fields

`desktop` and `omarchy` are booleans; the others are strings. Nothing is omitted.

| Fields                                                                      | When not detected  |
| --------------------------------------------------------------------------- | ------------------ |
| `os`, `pkg`, `distro`                                                       | `"unknown"`        |
| `arch`                                                                      | The raw `uname -m` |
| `container`                                                                 | `"none"`           |
| `codename`, `version_id`, `ubuntu_codename`, `base_distro`, `base_codename` | `""`               |
| `desktop`, `omarchy`                                                        | `false`            |

## Behavior to know about

- `--json` never prompts. `apply` needs `--headless` or `--dry-run`, and `sysconfig` and `setup` need
  `--yes` or `--dry-run`; otherwise the document reports the refusal. `sudo` may still ask for a
  password on the terminal.
- Output of the commands `dotf` runs (package managers, install scripts) goes to stderr.
- There is no document when flag parsing fails (exit 2), when `--json` comes after an argument the
  command does not take, or when a signal kills `dotf` before its
  steps start (for example Ctrl+C at the `sudo` password prompt), during a dry run, or during `link`.

```bash
dotf apply --dry-run --json | jq '.phases[] | select(.name == "packages").items[].name'
dotf apply --headless --json 2> apply.log | jq '.failures'
dotf platform --json | jq -r .platform.codename
```
