# Choosing a manifest backend: native before `custom-script`

`dotf` installs every package through one of the backends declared on a
`[[package]]` entry in `manifest/packages.toml`. All but one are **native**:
they describe _what_ to install in typed manifest fields, so the engine can probe
installed-state, pin checksums, and update/remove without shelling out to
bespoke logic. The exception — `custom-script` — is the **escape hatch**: it runs
a hardened `bin/install-*.sh`, which is powerful but opaque to the engine.

This document is the decision order. **Reach for `custom-script` last**, and only
after none of the native backends can express the install.

## The backend ladder

Try these in order; the first that fits is the right one:

1. **`pkg`** — the tool ships in a host package manager (apt/dnf/pacman/zypper/brew).
   Map the per-manager name in `names`.
2. **`aur`** — Arch-only, available in the AUR.
3. **`repo`** — the tool ships from a third-party OS repository. ONE entry per tool;
   add the sub-table(s) for the families you support and the backend dispatches on
   the host's package manager:
   - `apt_repo` — Debian/Ubuntu: GPG key + `sources.list` line, then a normal install.
     `repo_line` templates host values: `{{.Codename}}` (os-release `VERSION_CODENAME`),
     `{{.UbuntuCodename}}` (`UBUNTU_CODENAME`, so Mint/elementary resolve to their
     Ubuntu base), `{{.BaseDistro}}`/`{{.BaseCodename}}` (`ubuntu`+`noble` on Ubuntu
     and its derivatives, `debian`+`bookworm`/`trixie` on Debian and its derivatives)
     and `{{.Arch}}`. A Debian derivative resolves through `DEBIAN_CODENAME` (LMDE) or
     the small codename map in `internal/platform/osrelease.go` (Kali, Devuan, Parrot);
     add a derivative there when it names its own releases and sets no
     `DEBIAN_CODENAME`.
     Use `{{.UbuntuCodename}}` for a vendor that publishes Ubuntu dists only, and the
     `BaseDistro`/`BaseCodename` pair for one that publishes both trees; other
     placeholders fail validation. If `apt-get update` fails after the sources entry
     is written, dotf removes the sources file and keyring it created (or restores
     the ones it replaced, with their original mode and owner) before reporting the error. Required
     `key_fingerprint` (40 hex) must name a primary key in the fetched key file,
     checked with `gpg --show-keys` before any `sudo` step; only that key (with its
     subkeys) is exported into the `signed-by` keyring.
   - `dnf_repo` — Fedora/RHEL, in exactly one of three modes:
     - `repofile = "<https url>"` (+ `id`) — the vendor publishes a ready-made `.repo`;
       **prefer this.** It is installed verbatim at `/etc/yum.repos.d/<id>.repo`, below
       dotf's ownership marker line.
     - `baseurl = "…"` (+ `id`, optional `gpgkey`) — no vendor `.repo` exists; dotf renders
       the repo body. `baseurl`/`gpgkey` template `{{.ReleaseVer}}` (os-release `VERSION_ID`)
       and `{{.Arch}}`, which renders the RPM arch (`x86_64`/`aarch64`, matching dnf's
       `$basearch`), not the Debian `amd64`/`arm64` that `apt_repo` uses. Optional
       `repo_gpgcheck = true` (requires `gpgkey`) adds
       `repo_gpgcheck=1`, so dnf also verifies the signed repository metadata
       (`repodata/repomd.xml.asc`); set it only when the vendor publishes that signature,
       or dnf refuses the repo.
     - `copr = "owner/project"` — the tool exists only in COPR (see below).

     Both file modes write `/etc/yum.repos.d/<id>.repo` with a first line
     `# Managed by dotf (repo backend); …` marking it dotf-owned. On later runs dotf
     rewrites the file only when it is missing or starts with that marker. Any other
     existing file (e.g. one a vendor package installed) is left untouched — `repofile` is not even fetched — and the package is
     still installed from it. When that file has a section named exactly `[<id>]`, both
     install and update (`dnf install` / `dnf upgrade`) add `--enablerepo=<id>`, so a
     section shipped with `enabled=0` (as Fedora Workstation's `google-chrome.repo` is)
     still works. Other sections are never enabled. Delete the marker line to keep a
     hand-edited file. A failure to read the existing file aborts the install or update.

     Optional `priority = <1..98>` (either file mode) pins the package to this repo when
     another enabled repo also ships it: dnf only considers a package name from the repo
     with the lowest priority value (default 99). Without it, a rebuild in e.g. Terra can
     win on version, or its exact-version subpackages (Terra's `cursor-*-completion`) make
     `dnf upgrade` skip the package ("cannot install the best update candidate"). dotf's
     own `dnf install` / `dnf upgrade` add `--setopt=<id>.priority=<n>`; on dnf5, install
     and update also write the dotf-owned drop-in
     `/etc/dnf/repos.override.d/90-dotf-<id>.repo`, so a plain `dnf upgrade` honours the
     pin even when `/etc/yum.repos.d/<id>.repo` is a kept vendor file. A drop-in without
     the marker line is left untouched. Moving an already-installed package between repos
     is still manual: remove the other repo's version-pinned subpackages first.

     Optional `exclude_from = ["<repo id>", …]` (any mode, including `copr`) hides
     `<name>` and `<name>-*` (`name` = `names.dnf`) in those repos. Reach for it when
     another repo splits the package into differently-named subpackages that collide
     with files the package ships — e.g. Terra's `ghostty-terminfo`,
     `ghostty-shell-integration` and `ghostty-*-completion` against the copr `ghostty`
     1.4.0+, which fails with rpm file conflicts (`priority` cannot stop those, since
     the names differ). dotf's own commands add `--setopt=<repo>.excludepkgs=…` for the
     listed repos the host has configured (dnf5 rejects `--setopt` for an unknown repo
     id). On dnf5, install and update also write the dotf-owned drop-in
     `/etc/dnf/repos.override.d/90-dotf-exclude-<name>.repo` for every listed repo, so a
     repo added later is covered; dnf5 ignores sections for missing repos and appends
     `excludepkgs` across drop-ins, so your own excludes are kept.

   A host whose package manager matches no sub-table reports `applicable=false` — it is
   silent, not an error. The former `apt-repo` alias was removed: set `backend = "repo"`
   (a manifest entry still naming `apt-repo` fails validation).

   **`flatpak`** — Linux GUI apps whose upstream ships only (or best) on Flathub
   (e.g. Bottles). Set `flatpak_id` (the reverse-DNS application ID) and declare
   `requires = ["flatpak"]` so the runtime is installed first. Installs go to the
   user installation (`flatpak install --user`, no `sudo`); `flathub` is the
   default remote and is added with `--if-not-exists`, while any other
   `flatpak_remote` must already be configured. The installed probe is
   `flatpak info <id>`, so an app already installed system-wide is recognised and
   skipped; `--update`/`--remove` act on whichever installation holds it. `names`
   is rejected (the ID is the identifier), and the backend refuses to run as root.
   Applicable on Linux only.

4. **`toolchain`** — installable via a language toolchain. Set `tool`; `names.<tool>`
   overrides the install identifier (default: `name`). Prefer `uv` for PyPI CLIs and
   `go` for `go install`-able CLIs over `custom-script`; prefer `github-release` instead
   when a checksummed binary exists and supply-chain pinning matters (ruff and uv
   themselves are github-releases for that reason). Exception: `tool = "mise"` with an
   explicit `aqua:` id and an exact `tag` is acceptable for CLIs that mise's aqua
   registry covers (terraform, tflint, skaffold, hadolint, kubectl, helm, k9s). mise
   then verifies the checksums and attestations that aqua's registry declares for the
   package; dotf itself pins no `sha256` or lock entry for them.

   | `tool`  | provider (implicit `requires`) | install / update / remove                                                                                                  | version                                   | notes                                                                                                                             |
   | ------- | ------------------------------ | -------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
   | `cargo` | `rust`                         | `cargo install` / `cargo install --force` / `cargo uninstall`                                                              | n/a (`tag` rejected)                      |                                                                                                                                   |
   | `npm`   | `mise`                         | `npm install -g` / `npm update -g` / `npm uninstall -g`                                                                    | n/a (`tag` rejected)                      |                                                                                                                                   |
   | `go`    | `mise`                         | `go install <names.go>@<tag\|latest>` / the same again / delete the binary from `$GOBIN` or `$(go env GOPATH)/bin`         | `tag` (empty = latest)                    | `names.go` (import path) required; `binary` overrides the removed name; a copy found elsewhere on PATH is reported, never removed |
   | `uv`    | `uv`                           | `uv tool install <pkg>[==tag]` / `uv tool install --force <pkg>[==tag]` / `uv tool uninstall`; pipx equivalents if no `uv` | `tag` (empty = latest; `latest` rejected) | uv on PATH, else pipx, else a typed error; no hash pinning (PyPI only)                                                            |
   | `mise`  | `mise`                         | `mise use --path ~/.config/mise/conf.d/dotf-managed.toml <id>@<tag\|latest>` / the same again / `mise unuse --path …`      | `tag` (empty = latest)                    | never writes `config.toml`; repo pins win; run from `$HOME`                                                                       |

   Every toolchain package implicitly requires its tool's provider package, added at
   manifest load (so it is expanded, ordered first, and cycle-checked like an explicit
   `requires`). A manifest or overlay that defines a toolchain package but not its
   provider fails validation. Consequences: `--skip mise` (or `--skip rust`/`--skip uv`)
   fails closed with exit 2 while a selected package needs it — skip the dependents too,
   or use `--only`; and when the provider is not applicable on the host, its dependents
   are reported `not-applicable` with a reason on stderr instead of running. Commands are
   literal argv run as the user — never `sudo`. An update is a reinstall: a pinned
   `tag` reinstalls the pin, an empty one moves to latest (for uv via `--force`,
   for mise by rewriting the fragment entry as `@latest`). dotf's own `--force`
   overrides the already-installed, `up-to-date` and `foreign` skips, and is also
   passed on as `--force` to `uv tool install`, `pipx install` and `mise use`, so an
   already installed version is reinstalled. cargo, npm and go get no extra flag.
   When `go`/`npm` is missing but mise is present, dotf first runs
   `mise install --yes go|node`, which installs the version the mise config requests
   without writing config. On a first `dotf apply` the packages phase runs before
   `~/.config/mise` is linked, so instead dotf reads the `go`/`node` pin from the
   repo's `mise/config.toml`, runs `mise install --yes go@<pin>`, and runs the
   command as `mise exec go@<pin> -- go …` (for go with `MISE_GO_SET_GOBIN=false`, so
   the binary lands in `$GOBIN`/`$(go env GOPATH)/bin` where remove looks, not in the
   go version's own bin dir). `~/.config/mise` is a whole-directory link into this
   repo, so the mise fragment physically lands at `mise/conf.d/dotf-managed.toml`,
   which is gitignored by exact name. During `dotf apply`, whose symlink phase links
   `~/.config/mise` after packages, a missing (or dangling) `~/.config/mise` makes dotf
   write the fragment straight to that repo path (with a one-line stderr note), and the
   link makes it live. A standalone `dotf install` never links, so it writes
   `~/.config/mise/conf.d/dotf-managed.toml` (creating the directory), which mise loads
   as global config; a dangling `~/.config/mise` link is an error there. When
   `~/.config/mise` is a real directory, the fragment is written there, and the link
   phase later moves that directory, fragment included, into its backup — re-run the
   install after linking (or link first) to keep the selection. Removing a go/uv/mise
   package also deletes its install receipt.

5. **`github-release`** — a GitHub release ships a checksummed binary/asset. Supports
   asset auto-detection and a shared `checksums.txt` sidecar (`checksums_asset`).
   The downloaded asset's format is read from its magic bytes: `tar.gz`, `tar.bz2`,
   `zip`, single-file `.gz`/`.bz2`, or a bare ELF, Mach-O or `#!` script. `.tar.xz`,
   `.tar.zst` and `.7z` assets are not supported: auto-detection skips them, and a
   pinned `asset` in those formats fails with an unsupported-format error instead of
   being installed still compressed.
   `binary` names the installed executable (default: `name`). `extra_binaries` lists
   more executables to install from the same archive (`uv` also installs `uvx`): each
   must match a file in the archive by exact name, and the archive's one checksum
   covers them all. The package then counts as installed only when every binary is on
   PATH, so a host with `uv` but no `uvx` gets both on the next `dotf install` or
   `dotf apply`. Where that `uv` is dotf's own, `dotf diff` reports it `outdated` and
   `--update` adds `uvx` too. `--adopt` and `--update` verify every binary.
   `dotf install --update` re-installs that pinned or locked asset into
   `~/.local/bin` (replacing the file atomically, so a running binary can be
   updated). Changing the version means changing the manifest tag (and re-running
   `dotf lock` when the package is locked), then updating. See
   [Install receipts](#install-receipts-and-version-aware-updates).
6. **`font`** — the package IS a font family the configs pin by name. Set `font.family`
   (the fontconfig name, and the installed-state probe) plus either per-manager `names`
   (Arch `ttf-*-nerd`, a Homebrew cask) or `font.archive` + `repo`/`tag` to extract the
   checksum-verified upstream release archive into the XDG fonts directory. A downloadable
   archive REQUIRES a checksum source — either `sha256` or `checksums_asset`, and the
   backend fails closed without one. The per-target `checksums` map is **not** accepted
   here: it is keyed `<os>/<arch>`, which is meaningless for a single arch-independent
   Nerd Font zip, and `fontChecksum` never reads it. Validation rejects a font entry
   pinned only that way rather than letting it pass CI and hard-fail at install.
7. **`script-url`** — a vendor HTTPS install script that cannot be pinned to a single
   artifact (a rolling installer). Verified against `sha256` when the vendor offers one.
   `dotf install --update` re-fetches, re-verifies and re-runs the installer (a vendor
   installer installs the current release, so re-running it is the update); `--remove`
   is not supported.
8. **`git-clone`** — the install _is_ a clone into `$HOME` (e.g. tpm), with optional
   typed `post_install` activation steps. `dotf install --update` fetches the declared
   `ref` (the default branch when unset) from `url`, resets the clone to it and re-runs
   `post_install` when the checkout moved. It refuses a clone with uncommitted changes to
   tracked files, and a `dest` that is not the top of its own clone.
9. **`app-artifact`** — a Linux GUI app shipped only as an AppImage or tarball,
   installed per user with a dotf-owned menu entry. See
   [Native desktop artifacts](#native-desktop-artifacts).
10. **`pkg-url`** — an official vendor RPM/DEB downloaded and installed through
    dnf/apt (no repository to add). See
    [Native desktop artifacts](#native-desktop-artifacts).
11. **`custom-script`** — **last resort**: a hardened `bin/install-*.sh` for install logic
    none of the above expresses. Governed (see below).

Any backend accepts `requires_desktop = true` for GUI apps: the package is
`applicable=false` unless dotf sees a graphical session (macOS, or Linux with
`XDG_SESSION_TYPE=x11|wayland`, `WAYLAND_DISPLAY`, or a live `wayland-*` socket
in `$XDG_RUNTIME_DIR` — the last covers tmux/herdr/SSH shells on a machine whose
desktop is running). It applies to `--only` too. Override detection with
`DOTF_DESKTOP=1|0` (any command), or pass `--desktop` to `install`/`apply`, e.g.
for an X11 desktop reached from a shell without its session variables.

## Install receipts and version-aware updates

The `github-release`, `script-url`, `git-clone` and `font` (download route) backends,
and `toolchain` packages with `tool = "go"`, `"uv"` or `"mise"`, write an install
receipt after every successful install or update, at
`$XDG_STATE_HOME/dotf/receipts/<package>.json` (default
`~/.local/state/dotf/receipts/`). It records the backend, the version (release tag,
installer URL, git ref, or the toolchain `tag` — empty for an unpinned install), the
clone URL for `git-clone`, the verified sha256 where one exists, and the installed
release asset (`asset`) for `github-release` and `font`. A toolchain
package only gets a `state=` when its `tag` is one exact version: a full
`vX.Y.Z` for go, a three-part version for mise, any uv tag (it becomes `==tag`).
A moving selector — `latest`, a go query such as `v1` or a branch, a mise prefix
such as `20` or `1.2` — stays presence-only and `--update` always dispatches it,
since a matching receipt cannot say whether a newer match exists. dotf does not
probe where the tool put the binary, so a toolchain package is never `foreign` (a
distro copy reads as `unknown` and `--update` reinstalls it through the tool).
cargo/npm and untagged packages stay presence-only.

`dotf status` and `dotf diff` compare the receipt with what the manifest and lock pin now.
These packages get a `state=` field in `dotf status` (every other backend's line is
unchanged), and `--json` rows carry `state`, `version` and `want_version`:

| State      | Meaning                                                                                                                                                                |
| ---------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `current`  | The receipt matches the pin.                                                                                                                                           |
| `outdated` | The receipt differs from the pin. `dotf diff` reports it as `drift=declared-outdated ... have=<version> want=<version>` and exits 1.                                   |
| `unknown`  | No receipt yet: the package sits where dotf installs it (or a `script-url` installer put it somewhere dotf cannot know), installed before receipts existed. Not drift. |
| `foreign`  | The package is on the host, but not where dotf installs it — a package-manager copy, or a dotf install since replaced by another route.                                |

A package of any backend whose probe fails gets `state=error` in `dotf status`
(`drift=probe-error` in `dotf diff`) and an `error` field in `--json` rows. The other
packages are still reported, and both commands exit 1.

For the backends that ask a package database (`pacman -Q`, `rpm -q`, `dpkg-query`,
`brew list`, `flatpak info`), a query that runs and exits non-zero means "not installed".
A query that cannot start, or is killed before it exits, is a failed probe. The exception
is a host without `flatpak`: its flatpak packages read as not installed. `dotf install`
(also with `--update` or `--remove`) does not stop on a failed probe: it runs the package
manager anyway and reports that result.

The comparison covers the release asset and checksum as well as the version, so the
`have=` and `want=` versions of an `outdated` package can be equal:

- **Asset**: the locked asset, else the manifest's explicit `asset` template, or
  `font.archive`. Changing one at the same tag makes the package `outdated`. An
  auto-detected asset is not compared, and neither is a receipt written before dotf
  recorded asset names (the next install or update adds it). Updating a font to another
  archive extracts it into its own directory and leaves the old archive's directory in
  place.
- **Checksum**: the locked sha256, else the inline one. A `checksums_asset` sidecar needs
  a download, so it is only compared with `--online`.

`dotf status --online` and `dotf diff --online` fetch that sidecar for each package that
is otherwise `current` and has no local checksum, and report it `outdated` when the
release was re-published at the same tag. A sidecar that cannot be fetched is a probe
error, and one run spends at most 30 seconds on these downloads. `dotf install --update` stays offline when it decides what to skip, so it still
treats such a package as `up-to-date`: check why the release changed, then reinstall it
with `dotf install --update --force <package>`.

`dotf install --update` acts on the state: `outdated` packages are reinstalled (which
records a receipt), an `unknown` pinned install is verified against the pin first and
records its receipt without replacing the binary (`adopted`) when it already matches (or
replaces it in a single pass when it differs; `--force` always replaces), a pinned
package, downloaded font or tagged toolchain package that is `current` is skipped as
`up-to-date` (rolling installers and git clones are always re-fetched), and a `foreign`
one is skipped so a second copy never shadows the one another route owns. `--force`
overrides both skips. A backend that cannot update a package (a `custom-script` entry
that does not declare the `update` action) is skipped as `unsupported`, with its reason,
instead of failing. After a binary replacement, a receipt that cannot be written (a
read-only state directory) only warns because the install itself succeeded; when
`--update` matches an `unknown` install without replacing the binary, writing the
receipt is the only action performed, so a write failure fails the package (exit 1).

`dotf install --adopt` seeds receipts across a host with pre-receipt (`unknown`)
installs in one command, without sudo and without replacing binaries. Bare
`dotf install --adopt` checks every adoptable pinned package in the manifest (or scopes
to `--intent`, `--only`, or positional names):

- `github-release`: hashes `~/.local/bin/<binary>` (and any `extra_binaries`) against the locked or inline sha256
  directly for bare executables (no download), checks the extracted-binary hash cache under
  `$XDG_CACHE_HOME/dotf/extract-hashes/`, or verifies and extracts the pinned archive in
  a temp dir and compares the extracted binary's sha256. On a match, writes the receipt
  without replacing the binary (`adopted`); on a mismatch, leaves the binary untouched
  (`mismatch`).
- `font` (download route): verifies the extracted font directory matches the pinned zip
  and writes the receipt without replacing files or running `fc-cache`.
- `toolchain` (exact-version `mise`, `uv`/`pipx`, `go`): verifies the installed version
  offline (`mise ls --installed --current --json`, `uv tool list`/`pipx list --json`, or
  Go build info from `debug/buildinfo`) and writes the receipt without reinstalling.
- `git-clone` (pinned `ref`, without `post_install` steps): verifies a clean checkout at
  `refs/tags/<ref>` with a matching `origin` URL and writes the receipt without fetching
  or resetting.

Non-matching `unknown` packages stay `unknown` (`mismatch`) with a hint to run
`dotf install --update <pkg>`. Like a matched `--update` adoption, receipt write
failures in `--adopt` fail the package (exit 1) rather than warning.

A lock row for an older tag than the manifest's is stale. dotf never installs the old
locked release over the bump: a pinned package fails closed until `dotf lock` re-freezes
it, and an unpinned one follows the manifest.

## How to add a native entry

Each backend needs only its own fields. Worked examples:

```toml
# 1. pkg — native package manager, per-manager name map
[[package]]
name = "ripgrep"
backend = "pkg"
names = { apt = "ripgrep", dnf = "ripgrep", pacman = "ripgrep", homebrew = "ripgrep" }

# 1b. pkg with a distro-bug workaround — dnf_exclude is passed as --exclude=<glob> on
#     dnf install/upgrade (other managers ignore it; pkg backend only). Document the
#     upstream bug in a comment and drop the entry once it is fixed.
[[package]]
name = "vlc"
backend = "pkg"
names = { pacman = "vlc", apt = "vlc", dnf = "vlc" }
dnf_exclude = ["kf6-kmime*"]

# 1c. pkg with no Homebrew formula — native_fallback installs with the host's native
#     manager (first of apt/dnf/pacman/zypper on PATH with a name) on a Linux host
#     whose primary manager is Homebrew (x86_64 linuxbrew), when names has no
#     homebrew key. Opt-in per package; pkg backend only.
[[package]]
name = "onedrive"
backend = "pkg"
os = "linux"
native_fallback = true
names = { apt = "onedrive", dnf = "onedrive", zypper = "onedrive" }

# 3. repo — one tool, one entry; the sub-table matching the host's package manager wins
[[package]]
name = "docker-ce"
backend = "repo"
names = { apt = "docker-ce", dnf = "docker-ce" }
apt_repo = { key_url = "…/gpg", key_fingerprint = "9DC858229FC7DD38854AE2D88D81803C0EBFCD88", keyring = "/etc/apt/keyrings/docker.gpg", repo_line = "deb [arch={{.Arch}} signed-by=/etc/apt/keyrings/docker.gpg] …/{{.BaseDistro}} {{.BaseCodename}} stable", sources_path = "/etc/apt/sources.list.d/docker.list" }
dnf_repo = { id = "docker-ce", repofile = "https://download.docker.com/linux/fedora/docker-ce.repo" }

# 4. toolchain — a cargo/npm-installed tool (cargo implicitly requires `rust`)
[[package]]
name = "eza"
backend = "toolchain"
tool = "cargo"

# 4b. toolchain/go — go install of a pinned import path (implicitly requires `mise`)
[[package]]
name = "fabric"
backend = "toolchain"
tool = "go"
names = { go = "github.com/danielmiessler/fabric/cmd/fabric" }
tag = "v1.4.585"

# 4c. toolchain/uv — a PyPI CLI via uv tool (implicitly requires `uv`)
[[package]]
name = "black"
backend = "toolchain"
tool = "uv"
tag = "26.10.1"

# 5. github-release — checksummed release asset (auto-detected when `asset` is empty)
[[package]]
name = "hadolint"
backend = "github-release"
repo = "hadolint/hadolint"
binary = "hadolint"                 # installed PATH name when it differs from the asset
tag = "v2.12.0"                     # required whenever sha256/checksums are pinned
checksums_asset = "checksums.txt"   # read the asset's sha256 from a shared sidecar

# 6. font — a patched font family; package manager where one exists, archive otherwise
[[package]]
name = "jetbrains-mono-nerd-font"
backend = "font"
names = { pacman = "ttf-jetbrains-mono-nerd", homebrew = "font-jetbrains-mono-nerd-font" }
repo = "ryanoasis/nerd-fonts"
tag = "v3.4.0"                      # required whenever font.archive is set
checksums_asset = "SHA-256.txt"     # required whenever font.archive is set
font = { family = "JetBrainsMono Nerd Font", archive = "JetBrainsMono" }

# 7. script-url — a rolling vendor install script, run headlessly
[[package]]
name = "some-tool"
backend = "script-url"
url = "https://example.com/install.sh"
args = ["--yes"]                    # literal argv appended to the installer

# 8. git-clone — the install is a clone into $HOME
[[package]]
name = "tpm"
backend = "git-clone"
url = "https://github.com/tmux-plugins/tpm"
dest = ".tmux/plugins/tpm"          # doubles as the installed-state probe
```

A `script-url` installer runs under `sh`, not `bash` — these are POSIX vendor
scripts, and some refuse a non-POSIX shell outright. Anything the
installer needs in order to run **non-interactively** goes in `args`, which is
passed as literal argv and never through a shell. Without it a prompting
installer reads `/dev/tty`, which a headless `dotf apply` cannot answer, and the
package fails on every machine. `args` is rejected on any other backend.

A font family is a native `font` entry, **never** a `custom-script` one: the
escape-hatch budget is frozen by the ratchet below, and cosmetics do not spend it.

See `manifest/packages.toml` for live examples of every backend, and
`internal/manifest/validate.go` for the exact per-backend required-field rules.

### Example: `github-mcp-server`

`github-mcp-server` (in the opt-in `ai` intent) is a native pinned
`github-release`: repo `github/github-mcp-server`, tag `v2.0.2`, binary
`github-mcp-server`, checksums from `github-mcp-server_2.0.2_checksums.txt`. No
`asset` is set — the upstream `Linux`/`Darwin` × `x86_64`/`arm64` flat-binary
`tar.gz` archives are auto-detected for the host, and the sha256 is verified from
the sidecar. It needs no `custom-script` entry or backend change.

```sh
dotf install --intent ai --only github-mcp-server --dry-run
dotf install --intent ai --only github-mcp-server
```

This installs the binary to `~/.local/bin` only. GitHub credentials (e.g. a
personal access token) and MCP client configuration are separate and are not
managed by this entry.

### A COPR-only tool

Reach for `dnf_repo = { copr = "owner/project" }` **only** when the tool has no
upstream release asset. A `github-release` entry is lock-pinnable and independent of
a third party's build queue, so it wins whenever one is available: `lazygit` on
Fedora is the `lazygit-bin` `github-release` entry, **not** `copr:atim/lazygit`,
whose newest build had failed.

`copr` is the only `dnf_repo` mode that shells out to dnf — the file modes write
`/etc/yum.repos.d/<id>.repo` directly. It is also the only mode with a plugin
prerequisite, and dotf installs the right package for the host's dnf major
(`dnf5-plugins` vs `dnf-plugins-core`) automatically. Never run `dnf config-manager`
by hand from a manifest entry.

## The `custom-script` governance fence

`custom-script` is deliberately fenced so the escape hatch cannot quietly grow:

- **Every `custom-script` entry MUST declare a `class`** (`pinned` | `rolling` |
  `managed`) **and a `justification`.** This is enforced at parse time by
  `validateClass` (`internal/manifest/validate.go`) — an unclassified or
  unjustified entry fails `go test` (and CI). Use `rolling` for a vendor installer
  that tracks latest, `managed` when versioning is delegated to a package/toolchain
  manager or a governed setup step, `pinned` only when a single checksummed
  artifact is involved.

- **Adding or removing a `custom-script` entry moves a committed baseline.** The
  count of `custom-script` packages is pinned by `customScriptBaseline` in
  `internal/manifest/ratchet_test.go`. `TestCustomScriptRatchet` fails unless the
  live count equals the baseline exactly, so every change to the escape-hatch
  population is a visible, reviewed, deliberate act: an addition forces you to
  justify why no native backend fit, and a migration ratchets the baseline down.

This is the "freeze growth after the native/setup-step tiers exist" governance
from the Phase-4 research: the native path is the expected one, and the hatch
stays flat unless a reviewer signs off on a bump.

Growing the ladder is priced honestly against that fence. Generalising `apt-repo`
into the family-dispatching `repo` backend added one enum value plus one deprecated
alias, and it cost **nothing** against the ratchet — `customScriptBaseline` did not
move — because `repo` is native.

## Reading the backend/class histogram

`dotf status --counts` (and `dotf diff --counts`) append an aggregate governance
histogram over the manifest:

```console
$ dotf status --counts | grep '^count\.'
count.total=NN
count.backend.custom-script=NN
count.backend.github-release=NN
count.backend.pkg=NN
count.class.managed=NN
count.class.pinned=NN
count.class.rolling=NN
```

`count.backend.custom-script` is the live escape-hatch population — the number the
ratchet pins. With `--json`, the same aggregate is attached as a `Summary` object.

## Native desktop artifacts

`app-artifact` installs a Linux AppImage or tarball per user, with a dotf-owned
menu entry. Declare `url` (HTTPS) or `repo`/`tag`/`asset`, plus `app` metadata
(`icon`, `desktop_name`, optional `desktop`, `categories`, `exec_args`,
`startup_wm_class` and `mime_type`; the last three override the same keys from a
vendor `.desktop` file, and `Exec`/`Icon` always stay dotf-owned). `Exec` gets
a file/URL field code so launchers can pass files and URLs: one already in
`exec_args` wins, else the vendor `Exec`'s `%f`/`%F`/`%u`/`%U` is kept, else `%U`
when `MimeType` lists an `x-scheme-handler/*` and `%F` for any other MIME type.
A vendor `%f`/`%F` becomes `%u`/`%U` when `MimeType` declares a scheme handler.
`dotf install --update --only <name>` rewrites an existing entry. Archives need
`binary` relative to their root. A bare AppImage is stored as
`<name>.AppImage` (no upstream version in the filename), so apps that update
themselves in place (electron-updater) keep the dotf launcher valid. SHA256 pins immutable artifacts; rolling
vendor URLs rely on HTTPS. ELF architecture, archive paths and desktop values
are checked before activation. Install/update stages the full artifact before
replacing the old copy; remove touches only dotf-owned paths.

Both `app-artifact` and `pkg-url` also take a rolling GitHub route: `repo` +
`asset` with `class = "rolling"` and no `tag`. `asset` is then a glob (Go
`filepath.Match`, not a `{{.Arch}}` template) matched against the asset names of
the repo's latest stable release; validation rejects an empty, malformed or
`{{`-bearing `asset` on this route. `preview = true` selects the newest non-draft
prerelease among the 20 most recent releases instead, and is rejected anywhere
else. Assets whose name carries a foreign-arch token (`arm64`/`aarch64`/`arm-64`
on an x86_64 host; `x86_64`/`x86-64`/`amd64`/`x64` on an arm64 host; 32-bit `arm`
variants on both) and no host-arch token are skipped, so one glob resolves a
multi-arch release. An asset with no arch token is never skipped, so
a release that leaves one arch unlabelled needs per-arch sibling entries with
explicit globs. Exactly one asset must match, with an HTTPS download URL and a
GitHub-reported `sha256:` digest, which is the checksum the download is
verified against; anything else fails closed. No manifest checksum or
`dotf lock` entry is involved.

On the `url` route of both backends, `url_json_field` marks `url` as a JSON
release API: dotf fetches it and downloads the HTTPS URL held in that top-level
field. A `sha256` pin or a `dotf lock` checksum applies to that downloaded
artifact, and a lock hit reads the artifact URL from the API again (the lock
records the API URL). Validation rejects `url_json_field` on any other backend
or with `repo`.

`pkg-url` installs an official downloaded RPM/DEB through dnf/apt. Declare
`url` or GitHub coordinates (pinned `repo`/`tag`/`asset`, or the rolling route
above), `format` and `pkg_name`. RPM signatures use
`gpg_key_url` plus a full `gpg_fingerprint`; only that key is imported. Unsigned
upstream packages require `allow_unsigned = true`, a `justification` and
SHA256. Debian packages require a checksum: a manifest `sha256`, or a
`checksums`/`checksums_asset` source on a repo route. A DEB on the rolling GitHub
route needs no separate manifest checksum source, because that route always
requires and verifies GitHub's `sha256:` asset digest. Pinned, tagged and
non-GitHub DEB routes remain checksummed and fail closed. Package name, magic and
architecture are checked before privileged installation.

Choose these native backends before `custom-script` when the vendor supplies
an artifact but no usable package repository. See [desktop apps](desktop-apps.md)
for source routes and platform limits.

`arch = ["x86_64"]` restricts package applicability. `exclude_os = ["debian"]` is a
static host gate alongside `os`, `arch` and `requires_desktop`: the package is
not applicable (install, update, remove, status) on a host matching ANY listed
token. Tokens and semantics are those of `os` (`linux` matches every Linux-family
host; `wsl` is not accepted); unknown or empty values are rejected on load. The
match is on the OS family only, never the primary package manager, so it lets a
distro-native sibling (such as an official `.deb` on Debian, even with Linuxbrew
primary) take over a host that would otherwise also match a generic artifact
route. Packages also accept the `omarchy` token in `os` and `exclude_os`: it
matches an Omarchy host (the same detection as `dotf omarchy`, overridable with
`DOTF_OMARCHY=1|0`), so an Omarchy-repo sibling (`os = "omarchy"`) can replace an
AUR route (`exclude_os = ["omarchy"]`). Give such a sibling the `aur` backend:
`yay` installs sync-repo packages (the Omarchy repo) before AUR ones, and the
backend stays applicable when Homebrew is the primary package manager. A
pinned package cannot use `os = "omarchy"`: `dotf lock` records only os/arch
and locks an Omarchy host as plain `arch`, so the package could never be
locked, and load rejects it (`exclude_os = ["omarchy"]` is fine). Setup
modules do not accept it.

`system_mise = "<mise tool key>"` defers a package to a system-wide mise config.
Omarchy ships `/etc/mise/conf.d/omarchy-tools.toml`, which installs and
auto-updates its agent CLIs through mise. When a system config declares the key
in its `[tools]` table, `install`, `update` and `apply` skip the package as
`system-provided`. The skip is counted under `skipped`, never fails, and prints
the config file on stderr. Installing dotf's copy as well would only duplicate
or shadow the system one. `--remove` still runs, so
`dotf install --remove NAME` deletes a leftover dotf copy. The package's
installer must leave mise's copy (its shims, wrappers and installs) alone.
Remove dispatches only when dotf's own copy is left over: an existing
`installed_when` path, a binary in a `$HOME` PATH directory outside mise's shims,
installs and wrappers, or dotf's own mise fragment entry, which is dropped with
`--no-prune` so the shared installs stay. `dotf doctor` reports the same
leftovers as `packages.system-mise`. `status`/`diff`/`doctor` never count a
system-provided package as drift, and `install --dry-run` lists such packages as
`skip.system-provided=`. The scanned config is `/etc/mise/config.toml`
plus `/etc/mise/conf.d/*.toml`, or only `$DOTF_SYSTEM_MISE_CONF_DIR/*.toml` when
that is set. The installer scripts honor the same variable. The ai-intent agent
CLIs (`claude`, `codex`, `opencode`, `omp`, `agy`, `muse-code`, `grok-build`) use
this. To keep dotf's own copy on such a host, override the package in a user
overlay without `system_mise`.

`system_pkg = { pacman = "<name>" }` defers a package the same way to an
installed native package. Omarchy has since moved its agent CLIs out of the
system mise config into pacman packages from its own repo, so the agent CLIs
also name those packages (`claude-code`, `openai-codex`, `opencode`,
`oh-my-pi`, `antigravity-cli`, `muse-code`, `grok-cli`). Keys are `pacman`,
`apt`, `dnf` and `zypper`. The check is a read-only query of the package
database (`pacman -Q`, `dpkg-query -W`, `rpm -q`), and a manager whose query
tool is absent counts as not installed. Skip, remove, leftover, `status` and
`doctor` behavior is identical to `system_mise`, and `system_mise` wins when both
match. To keep dotf's own copy, override the package in a user overlay without
`system_pkg`.
`requires = ["package"]`
selects prerequisites alongside install (including `--only`); update/remove do
not implicitly operate on shared prerequisites. `--skip` cannot omit a prerequisite while retaining its dependent.
Prerequisites install first. Requires cycles are rejected when the manifest is
loaded or merged, on every host, even through an `os`/`arch`-gated package.
