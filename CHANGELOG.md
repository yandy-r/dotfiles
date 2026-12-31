# Changelog

All notable changes to the `dotf` CLI and this dotfiles repository are documented here.
This project adheres to [Conventional Commits](https://www.conventionalcommits.org) and
[Semantic Versioning](https://semver.org).

## [Unreleased]

### Breaking Changes

- The deprecated pre-group `dotf omarchy use|restore|path|status` spelling is removed;
  use `dotf omarchy screenshot use|restore|path|status` (alias `ss`).
- Three upgrade paths for hosts last provisioned by an older `dotf` are removed:
  - A `dotfiles_backup_*` dir without a readable manifest is no longer a backup set:
    `dotf backup` and `dotf doctor` ignore it. `dotf backup list` drops its `legacy` field.
  - On Omarchy, `dotf link --hyprland` no longer detects old standalone Hyprland links and
    names the `dotf unlink --restore` command. It still refuses to write through a link into
    the repo.
  - A dnf `.repo` file without dotf's marker line is always left untouched, even when it
    matches what an older `dotf` wrote.

### Features

- `dotf self-update --version vX.Y.Z` installs a specific release, including an older one.
- `dotf self-update` keeps the replaced binary as `dotf.prev`, and
  `dotf self-update --rollback` swaps it back without network access.
- `dotf doctor` has three new read-only checks. None of them runs `sudo`:
  - One `sysconfig.<field>` row per field the manifest's `[sysconfig]` table sets (timezone,
    locale, shell, firewall, ssh-server) warns when the host differs.
  - `lock.parse` fails when `dotf.lock` does not load. `lock.coverage` warns when a pinned
    package is stale in the lock or has no entry for this platform.
  - `snapper.config` warns on a btrfs root when snapper or its `root` config is missing, so
    `dotf apply --snapper` could not take a snapshot.
- `dotf apply`, `install`, `link`, `sysconfig`, `setup` and `platform` accept `--json` and share one
  report: `command`, `ok`, `phases` and `failures`. `dotf apply --dry-run --json` prints the full
  plan. See `docs/reference/json-output.md`.
- `dotf platform` also prints `codename`, `version_id`, `ubuntu_codename`, `base_distro`,
  `base_codename`, `desktop` and `omarchy`, after the existing fields on the same line.

### Fixes

- `dotf plasma apply --json` no longer lists skipped reloads in `reloads`. They are in the new
  `skippedReloads` array, each with its `component`, `reason` and `note`.
- The ssh-server step of `dotf sysconfig` and `dotf apply` now opens whichever supported
  firewall tool (`ufw` or `firewalld`) is actually installed on a Linux host (including
  `firewalld` on Debian), and prints a warning on stderr when neither tool is found instead
  of planning commands for an uninstalled firewall or skipping silently.
- Downloads by `dotf install`/`apply`, `self-update` and `deb` fail when the connection
  stalls: 15 seconds to connect, 30 seconds for a response, 60 seconds without data. The
  10-minute cap that also cut off slow but healthy `self-update` and `deb` downloads is gone.
- Ctrl+C during a `self-update` or `deb` download removes the temporary files and exits 130.
- Under `sudo dotf`, a SIGTERM or SIGHUP now stops an in-flight AUR build (`makepkg`/`yay`)
  instead of waiting for it to finish.
- Without `sudo`, a SIGTERM or SIGHUP to `dotf` now stops an in-flight `sudo` command such as
  `sudo pacman`. Before, the root-owned command kept running after `dotf` was canceled.
- `self-update` and `deb` refuse a redirect to a non-https URL, as `install` already did.
- `dotf orca export` and `dotf t3 export` now withhold the same credential shapes. Orca missed
  `ghu_`, `ghr_`, `npm_`, `hf_`, `xai-`, `gsk_` and `AIza` tokens; T3 missed `xoxs-` tokens and
  private key blocks.
- Hyprland: cancelling the region selection in `record-screen.sh` no longer starts a
  full-screen recording.
- `bin/install-claude.sh` no longer tries a third download that could only fail with a 404.
  When the official installer and npm both fail, it stops with an error that says so.

## [1.0.0] - 2026-12-05

First major release of `dotf`. Adds `dotf t3`, `dotf orca`, `dotf omarchy` and
`dotf rc`, version-aware installs with receipts, `go`/`uv`/`mise` toolchains,
optional intents with overlay promote/demote, and 1Password `op://` secret templates.
See [docs/releases/v1.0.0.md](docs/releases/v1.0.0.md) for full notes and upgrade steps.

PR numbers below refer to this repository's pull requests. Changes merged before the
repository was re-created on 2026-11-15 carry no PR number.

### Breaking Changes

- `dotf omarchy use|restore|path|status` is now
  `dotf omarchy screenshot use|restore|path|status` (alias `ss`), and `restore` no
  longer takes a role operand (#77). The old spelling still runs as a deprecated alias
  and prints the new command on stderr (#78).
- 1Password `op://` templates replace dotenvx for project secrets. dotenvx is no longer
  installed or pinned. `bin/with-secrets` runs a command with the `op/<env>.env`
  template, `bin/init-envrc` scaffolds `op/local.env`, and
  `scripts/secrets-policy-check.sh` (in `npm run lint` and the Secrets policy workflow)
  fails on dotenvx, `DOTENV_*` keys, `.env.keys`, tracked env files and literal values
  in templates (#61).

### Features

- `dotf omarchy` replaces Omarchy built-in tools, starting with Satty screenshots
  (grim/slurp capture and annotation), and manages the capture folders (#75). Omarchy
  hosts get a file-level Hyprland overlay and Quickshell bar widgets through
  `dotf link --hyprland` (#64), and share window rules and keybindings with the
  standalone Hyprland config (#104).
- `dotf t3` exports and merges the portable T3 Code settings over an allowlist, links
  keybindings and themes, and adds the opt-in `dotf apply --t3` phase (#81).
- `dotf orca` backs up and syncs Orca IDE settings from its SQLite profile through a
  governed key table, and copies `~/.orca/keybindings.json` (#82).
- `dotf rc` keeps one Claude Code Remote Control server per configured repo in a
  Herdr tab, with `dotf rc down`, a `dotf-rc.service` systemd user unit, and
  `[profile.<name>]` tables for multiple Claude subscriptions.
- Version-aware installs: `github-release`, `script-url`, `git-clone` and font
  installs write a receipt under `$XDG_STATE_HOME/dotf/receipts/`. `dotf status`
  reports `current|outdated|foreign`, `dotf diff` reports `declared-outdated`, and
  `dotf install --update` updates only outdated packages (#92).
- The toolchain backend installs `go`, `uv` and `mise` tools and adds the provider
  as an implicit prerequisite (#93). terraform, tflint, skaffold and hadolint install
  as exact-version mise packages, and the opt-in `k8s` intent adds kubectl, helm and
  k9s (#95). starship installs from a pinned, checksummed GitHub release (#173).
- Intents gain an `optional` list (#134), and an overlay can promote a package to
  automatic or demote it to optional; a demotion is reported as an intent collision
  (#141). `dotf apply` builds the headless default set from `default = true` (#128).
  delta, neovim and gh join the `base` intent (#130).
- New packages: Orca desktop client and server (#3), the Antigravity CLI (#10), Muse
  Code CLI, grok-bot from the Omarchy repo on Omarchy hosts (#108), the Herdr GUI
  (`herdr-app`), native T3 Code client and server, github-mcp-server, and
  graphify (`bin/install-graphify.sh`). The Cursor IDE and CLI follow their rename to
  Grok Build (`grok-build-app`, `grok-build`) (#106).
- Codex CLI installs through `bin/install-codex.sh` with the official standalone
  installer. OpenCode installs V2 through `bin/install-opencode.sh`, and the
  `opencode2` package is retired.
- `dotf link` and `dotf apply` back up a real file before replacing it, with a
  `.dotf-backup.json` manifest per run. `dotf backup list|restore|prune` manage the
  backups. `dotf link --prune` removes stale managed links, and `dotf unlink`
  removes named links, with `--restore` to put back the newest backup. `dotf link`
  never modifies files inside the repo.
- `dotf doctor` warns when the first `dotf` on `PATH` is not the running binary (#77).
- ble.sh installs with the `dev` intent through `bin/install-blesh.sh` (prebuilt
  nightly, sha256 checked), with a Catppuccin vi-mode prompt pill and per-mode cursor
  shapes. `DOTFILES_NO_BLESH=1` opts out.
- Bash and zsh load machine-local overrides and secrets last from `common/local.sh`.
  Shell setup steps have one owner shared by bash and zsh; eval'd tool init output is
  cached and zsh runs `compinit` once; `dotf platform --env` is the source of shell
  platform detection.
- `bin/sync-configs.sh` copies private env directories and agent and editor configs to
  other hosts (`-a` limits the agent group), replacing `sync-agent-configs.sh` and
  `sync-private-env.sh`.
- `dnf_repo` accepts `priority` and `exclude_from`; `grok-build-app` and
  `ghostty-fedora` use them to keep Terra from shadowing the vendor package.
- The Herdr app config adds a `ctrl+b` prefix and a `broadcast` mod that sends one
  command to every terminal in a tab, a space or all spaces, once per git repo.
- Arm64 desktop apps are provisioned and launch-tested on Fedora Asahi Remix.
- Gaming setup pins Vulkan drivers and flags a disabled multilib repo (#73).

### Fixes

- `dotf apply` stops after a signal and keeps child processes able to read the
  terminal (#98). Dropped-privilege commands run with the invoking user's own groups
  (#91).
- `dotf apply --homebrew=false` is honored on macOS (#189). Bootstrap passes the clone
  to `dotf` as `DOTFILES_ROOT` (#174) and strips a trailing `.git` from every `--repo`
  form (#179).
- Commands that take no arguments reject stray ones, so `dotf link <word> --dry-run`
  no longer applies for real (#177).
- `dotf install --dry-run` lists not-applicable packages separately (#182). GUI
  packages are gated on a desktop session (#122), missing prerequisites are declared
  (#120), and an empty apply intent set selects no packages (#116).
- apt: every backend call runs noninteractively (#153), the index is refreshed once
  per run (#147), only the pinned repo key enters the `signed-by` keyring, and
  docker/dropbox suites resolve per distro (#18). dnf repo files dotf does not own are
  left in place.
- `requires` expands only from host-applicable packages, and cycles are rejected at
  load time on every host. `--skip` applies before prerequisites are expanded.
- The `github-release` binary is fsynced before it is renamed into place (#155), and
  `dotf install --update` no longer fails `github-release` packages.
- `dotf lock` refuses an empty sha256 (#55); overlay `custom-script` steps resolve
  from the overlay root (#53); `pkg-url` format inference matches the validator (#51).
- `dotf sysconfig` generates the requested locale on Debian (#193) and installs ufw
  and openssh-server noninteractively on apt (#161).
- `dotf link` reports replaced real files in a `link.replace=` bucket (#168).
- Atuin installs CLI-only by default (#118), and Atuin Desktop resolves from its
  GitHub release and fails clearly when unsupported (#166).
- SSH sets a `ControlPath` so connection sharing works (#149). The GitHub credential
  helpers resolve `gh` from `PATH` (#114). Git mergetool and difftool fall back from
  `code-insiders` (#157).
- Shell: zsh `functions.zsh` no longer shadows `extract`, `f` and `unidecode` (#185);
  `extract` single-file archives land in the new folder (#49); `killport` kills each
  unique PID (#45); `fix_tmux_path` rebuilds `PATH` (#57); zsh special-parameter and
  tool-table substitution errors are fixed (#35, #38); the `k` kubectl shortcut keeps
  working (#33); `bash/profile` is safe under POSIX `sh` (#14). Non-interactive login
  bash sets `DOTFILES_OS`.
- `bin/style.sh format` propagates formatter failures (#192).
- Installers: tmux-sessionizer fails when cargo is missing (#159), Homebrew bootstrap
  fails when its download fails (#143), install-claude removes the native install on
  `--uninstall` and honors `--version` (#1), Fabric passes `--noconfirm` headless on
  Arch (#59), hadolint uses lowercase OS asset names (#40), opencode never deletes
  binaries owned by a system package (#88), and ble.sh no longer hangs after its
  sha256 check.
- Claude Desktop uses the libsecret keyring on all Linux (#68).

### Tests

- Shell regression scripts and the bats suite run on Linux and macOS CI; the
  `python_venv` hook (#187) and the `with-secrets` op-missing case (#183) are covered
  hermetically.
- Assert one applicable install route per OS family and architecture, pin the
  headless and wizard default sets (#112), and require platform variants of an app to
  share intent lists (#136).

## [0.3.0] - 2026-09-16

First stable release of `dotf`. Promotes the cross-platform provisioning pipeline after
adding Fedora parity, governed package lifecycle operations, diagnostics and
self-update, reproducible release locking, user overlays, KDE Plasma management, safer
symlink backups, and broader native backend coverage. See
[docs/releases/v0.3.0.md](docs/releases/v0.3.0.md) for full notes.

### Features

- Add first-class Fedora, Fedora Asahi, and RedHat-family provisioning.
- Add package lifecycle, diagnostics, drift, lock/verify, and self-update commands.
- Add KDE Plasma 6 capture, diff, and apply workflows.
- Add native repository, font, git-clone, and GitHub release backends.
- Add Vercel, Railway, Stripe, Neon, and OpenCode 2 npm-managed CLIs.
- Add Herdr provisioning and `dotf deb` Debian-to-pacman conversion.

### Fixes

- Back up populated directory destinations before symlink replacement.
- Repair Linux shell-module loading and reduce zsh startup latency.
- Harden Fedora aarch64 package provisioning and prerelease bootstrap downloads.
- Strip host-local Plasma values that caused persistent export drift.

## [0.2.0-beta] - 2026-07-03

Second beta of `dotf`. Turns the provisioning path from a scaffold into a working
end-to-end setup: the package manifest is populated, the legacy `bin/install-*.sh`
installers and system-setup steps are wired into `dotf apply`, and the interactive
workflow aborts gracefully. See [docs/releases/v0.2.0-beta.md](docs/releases/v0.2.0-beta.md)
for the full notes.

### Features

- `bootstrap.sh` gains a `--repo` flag and forge-aware release downloads.
- Bootstrap Homebrew in `apply` before the packages phase (#32).
- Wire the legacy `bin/install-*.sh` installers into the manifest via opt-in
  `runtimes`/`ai`/`cloud`/`git-tools`/`system` intents (#33).
- Provision system-setup steps — XDG/dev dirs, TPM, sessionizer, GNU utils (#35).
- Graceful Ctrl+C / Esc exit for the interactive `plan`/`apply` workflow, exiting with
  `dotf: aborted` and status 130 (#37).

### Fixes

- Populate the package manifest with the core modern-CLI toolset via the `pkg` backend
  and validate toolchain tools at load time (#26).
- Skip platform-inapplicable backends in `install`, `apply`, `status`, and `diff`
  (#10, #27).
- Make the apt-repo keyring step idempotent and the AUR `yay` bootstrap re-runnable with
  a `makepkg` pre-flight (#22, #24).
- Use exact-match installed probes for zypper and apt (#25).
- Size the Packages multiselect to the manifest and preserve deselections across intent
  changes (#23, #28).
- Pin github-release downloads by tag and add the docker-ce repo codename (#29).
- Reject unknown `--intent` values and route `plan` prompts to stderr so stdout stays
  machine-greppable (#30, #31).

## [0.1.0-beta] - 2026-07-02

First public beta of `dotf`, the native Go provisioning CLI. Marks the cutover from the
legacy bash/Ansible bootstrap to a single, checksum-verified binary distributed via
GitHub Releases. See [docs/releases/v0.1.0-beta.md](docs/releases/v0.1.0-beta.md) for the
full notes.

### Breaking Changes

- `bootstrap.sh` is now a download-and-exec shim for the `dotf` binary; the in-process
  bash provisioning path is retired as the entry point.

### Features

- Provisioning CLI foundation with platform detection and `version`/`platform`/`plan`
  subcommands (Phase 1).
- Manifest schema and intent-selection TUI (Phase 2).
- Multi-backend install engine across Homebrew, apt, dnf, pacman/AUR, and zypper
  (Phase 3).
- Native Go symlink engine and `dotf link` with `--dry-run`/`--backup`/`--linux-desktop`
  (Phase 4).
- Per-OS system config engine and `dotf sysconfig` (Phase 5).
- Headless `dotf apply` orchestration with flag/env parity, snapper snapshots, and a
  run-wide failure summary (Phase 6).
- GoReleaser distribution and tag-triggered release workflow (Phase 7).
- Global and per-command help (`--help`/`-h`).
- `dotf completion` for bash, zsh, and fish.

### Fixes

- Resolve AUR home lookup on CI without a passwd entry.
- Make status and AUR tests pass on Ubuntu CI.

[Unreleased]: https://github.com/yandy-r/dotfiles/compare/v1.0.0...HEAD
[1.0.0]: https://github.com/yandy-r/dotfiles/compare/v0.3.0...v1.0.0
[0.3.0]: https://github.com/yandy-r/dotfiles/releases/tag/v0.3.0
[0.2.0-beta]: https://github.com/yandy-r/dotfiles/blob/main/docs/releases/v0.2.0-beta.md
[0.1.0-beta]: https://github.com/yandy-r/dotfiles/blob/main/docs/releases/v0.1.0-beta.md
