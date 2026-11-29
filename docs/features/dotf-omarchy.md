# `dotf omarchy` — replace Omarchy built-in tools

`dotf omarchy` swaps one of [Omarchy](https://omarchy.org)'s built-in desktop tools for another,
and sets the folders Omarchy's capture tools save into. It never edits a file Omarchy owns: it
writes a few user-local files, and the repo's [`omarchy/hypr/bindings.lua`](../../omarchy/hypr/bindings.lua)
loads one of them last. The first replacement is **Satty** for screenshots.

Each replaceable feature is a **group** with its own verbs, so features never collide:

```text
dotf omarchy <group> <verb> [tool|dir] [flags]
```

| Group | Alias | Verbs |
| --- | --- | --- |
| `screenshot` | `ss` | `use`, `restore`, `path`, `status` |

`dotf omarchy ss use satty` is the same as `dotf omarchy screenshot use satty`. The deprecated
pre-group spelling (`dotf omarchy use satty`) still runs as the screenshot group and warns on
stderr with the new command.

## Why Satty

Omarchy's screenshot tool is `omasnap`. Satty is an annotation editor (arrows, boxes, text, blur,
crop) that takes an image on stdin, so it pairs with `grim` (capture) and `slurp` (region select),
which Omarchy already ships. KDE's Spectacle was ruled out: it captures only through KWin or a real
X11 session and has no portal fallback, so it can't take screenshots on Hyprland.

Screen recording is not replaced. It stays Omarchy's `gpu-screen-recorder` wrapper; only its save
folder is managed.

## Quick start

```bash
dotf omarchy screenshot use satty --dry-run                         # preview: packages, files, reload
dotf omarchy screenshot use satty --path ~/Dropbox/Screenshots      # install, write, reload
dotf omarchy screenshot path ~/Dropbox/Screenshots --video-path ~/Dropbox/Recordings
dotf omarchy screenshot status                                      # state + drift
dotf omarchy screenshot restore                                     # back to omasnap (folders kept)
dotf omarchy screenshot restore --uninstall                         # ...and remove the satty package
```

`use satty` installs the missing packages (`satty grim slurp wl-clipboard jq`) with
`sudo pacman -S --needed` after one confirmation. `--yes` skips it and passes `--noconfirm`.
Without a terminal and without `--yes`, it refuses (exit 1) and changes nothing. Ctrl+C at the
prompt aborts with exit 130. `restore --uninstall` removes only `satty`, never the shared utilities.

`use` warns (and prints `omarchy.hook=missing`) when `~/.config/hypr/bindings.lua` does not load
the generated module, since the keys and folders then never apply; run `dotf link --hyprland`. It
also warns when your menu file defines the Screenshot row outside dotf's block, because that row
wins. `restore` and `path --reset` still work when the state file is unreadable: they warn and
fall back to the defaults.

## Screenshot verbs

| Verb | Effect |
| --- | --- |
| `use <tool> [--path DIR] [--video-path DIR]` | Select a replacement tool (only `satty` so far). The folders keep their stored values unless given |
| `restore` | Put Omarchy's own screenshot tool back, keeping the folders. `--uninstall` removes the tool's package |
| `path [DIR] [--video-path DIR] [--reset]` | Change the screenshot and/or recording folder for whichever tool is active. `--reset` returns both to `~/Pictures/Screenshots` and `~/Videos`. With no change it prints the current folders |
| `status` | Print the stored state and any drift |

Common flags: `--dry-run` (prints `dry-run=true` first and changes nothing), `--no-reload`,
`--json` (every document carries `"group": "screenshot"`). Unknown groups, verbs or tools are
usage errors (exit 2). On a host that isn't running Omarchy
every verb exits 1. `dotf omarchy` refuses to run as root; only the pacman step elevates.

## What gets written

All writes are atomic (temp file + rename), and a re-run with the same state is byte-identical, so
it reports nothing changed.

| File | Content |
| --- | --- |
| `${XDG_CONFIG_HOME:-~/.config}/dotf/omarchy.env` | The single source of truth: `SCREENSHOT_TOOL`, `SCREENSHOT_DIR`, `RECORDING_DIR`, single-quoted and shell-sourceable. A missing file means Omarchy's defaults |
| `~/.config/hypr/dotf-omarchy.lua` | Generated Hyprland module. It always sets `OMARCHY_SCREENSHOT_DIR`, `OMASNAP_SCREENSHOT_DIR` and `OMARCHY_SCREENRECORD_DIR` with `hl.env`. With Satty selected it also `o.rebind`s the screenshot chords to the capture script |
| `${XDG_DATA_HOME:-~/.local/share}/dotf/omarchy/bin/dotf-capture-satty` | The capture script (embedded in `dotf`), mode 0755. Removed on restore |
| `~/.config/omarchy/extensions/omarchy-menu.jsonc` | A marker-delimited block right after the first `{` that points the menu's **Capture → Screenshot** row at the capture script. Omarchy replaces a user row's missing fields with blanks, so the block also repeats the row's icon and label, read from `$OMARCHY_PATH/default/omarchy/omarchy-menu.jsonc` (a translated label shows in English while Satty is selected). Every other byte is kept; restore removes the block, including the newline it adds when the object continues on the `{` line |

The Hyprland module is loaded by the last line of `omarchy/hypr/bindings.lua`:

```lua
require("default.hypr.require_optional").module("hypr.dotf-omarchy")
```

Because it loads after every other bind, it wins over Omarchy's defaults and the repo's own
overrides. When the file is missing the line does nothing. The module name sits under Omarchy's
`hypr.` prefix, which Omarchy's bootstrap reloads on every `hyprctl reload`.

The environment lines are written even after `restore`. Hyprland can't unset an `hl.env` value on
reload, so leaving them out would keep the old folder until the next login.

### Rebound chords (Satty selected)

| Chord | Mode |
| --- | --- |
| `Print`, `Super+Ctrl+Alt+C` | region (Omarchy's defaults) |
| `Ctrl+Shift+4` | region |
| `Ctrl+Shift+5` | region, straight to the clipboard (no editor) |
| `Ctrl+Shift+6`, `Shift+Print` | focused monitor |
| `Ctrl+Print` | active window |

Recording chords (`Alt+Print`, `Ctrl+Shift+7/8`) are untouched.

## The capture script

`dotf-capture-satty region|region-copy|fullscreen|window` reads `omarchy.env` at every run, so a
`dotf omarchy screenshot path` change applies to the next screenshot without a reload. If no folder is stored
it falls back to `$OMARCHY_SCREENSHOT_DIR`, then `~/Pictures/Screenshots`, and creates the folder.

- `region`: select with `slurp`. Cancelling the selection exits quietly.
- `fullscreen`: the focused monitor (`hyprctl monitors -j`).
- `window`: the active window's geometry (`hyprctl activewindow -j`).
- `region-copy`: `grim | wl-copy`, plus a `notify-send` if it is installed.

The editor modes pipe a PPM into
`satty --filename - --output-filename <dir>/Screenshot_%Y%m%d_%H%M%S.png --copy-command wl-copy
--actions-on-enter save-to-clipboard,save-to-file --early-exit=save`. In Satty, **Enter** copies and
saves, then exits; **Ctrl+C** copies; **Ctrl+S** saves and exits. These flags were checked against
Satty v0.22.0's `cli/src/command_line.rs`.

## Live apply

Unless `--no-reload` or `--dry-run`, the configured state is applied to the running session. This
runs whenever a state file exists, not only when a file changed, so re-running a command without
`--no-reload` after a `--no-reload` run applies it live. Each step runs only when its command
exists, and only inside a Hyprland session (`HYPRLAND_INSTANCE_SIGNATURE`). A failing step prints a
warning and never fails the command.

1. `hyprctl reload`: the new binds and environment.
2. `env VAR=… dbus-update-activation-environment --systemd …`: the folders for D-Bus and systemd
   activated apps.
3. `omarchy-menu refresh`.
4. `omarchy-restart-shell`, when the folders in the session environment
   (`systemctl --user show-environment`, read before step 2) differ from the stored ones, or, if
   that cannot be read, when this run changed a folder. The running shell launches the menu's and
   bar's capture actions with the environment it started with.

`omarchy.reload=ok|skipped|failed` reports the outcome.

## Output

stdout carries `omarchy.*` key=value lines:

```text
omarchy.screenshot.tool=satty
omarchy.screenshot.dir=/home/me/Dropbox/Screenshots
omarchy.recording.dir=/home/me/Videos
omarchy.install=satty
omarchy.changed=/home/me/.config/hypr/dotf-omarchy.lua
omarchy.removed=...
omarchy.mkdir=/home/me/Dropbox/Screenshots
omarchy.reload=ok
```

`status` adds `omarchy.state=<path> configured=<bool>`, one `omarchy.drift=<item> path=… detail=…`
line per finding, and `omarchy.drift.count=N`. `--json` prints the same as one document.

## Drift and `dotf doctor`

`status`, and the `omarchy.capture` check in `dotf doctor` (Omarchy hosts only), report:

- the generated module, capture script or menu block missing or outdated;
- the hook absent from `~/.config/hypr/bindings.lua` (run `dotf link --hyprland`);
- a package the selected tool needs not installed.

Drift is a warning, never a failure. Re-run `dotf omarchy screenshot use <tool>`, or `restore`, to fix it. A
host that never ran `dotf omarchy` has no state file and never drifts.

## Known gaps

- `omarchy screenshot` (the CLI) and imv's edit action still run `omasnap`: they call it by
  absolute path, and Omarchy gives them no override hook.
- The bar's recording indicator is unaffected, because recording isn't replaced.
- The menu's other capture rows (recording, OCR, color picker) stay Omarchy's.
