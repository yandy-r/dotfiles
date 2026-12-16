# Omarchy overlay

This is the repo's desktop config for hosts running [Omarchy](https://omarchy.org) 4.5 or
later. Omarchy owns its Hyprland session, so this overlay doesn't replace it. It layers
your keybindings, input, look and feel, window rules and env on top, using Omarchy's own
Lua hooks. Package updates keep improving Omarchy's defaults, and theme switching keeps
working.

The standalone stack in [`../hypr`](../hypr) (waybar, mako, swayosd, fuzzel, wlogout,
hyprlock, hypridle, hyprpaper, monitor-auto-switch) is for plain Arch, CachyOS and other
Hyprland hosts. It is never deployed on Omarchy, because Omarchy's Quickshell shell
already provides the bar, notifications, OSD, launcher, lock and idle handling.

## Deploy

```bash
dotf link --dry-run --hyprland   # preview
dotf link --hyprland             # link (existing files are backed up first)
bash omarchy/setup.sh            # bar widgets + clock, plugins and themes from git, default apps (ghostty, chrome, nvim)
bash omarchy/verify.sh           # template drift, links, hyprctl configerrors
```

`dotf apply --hyprland` runs the same link phase. When `dotf` detects Omarchy
(os-release `ID=omarchy`, or `$OMARCHY_PATH/default/hypr`), `--hyprland` links
the files below instead of the standalone set. You can force detection on or
off with `DOTF_OMARCHY=1|0`.

| Repo file | Linked to | Loaded by |
| --- | --- | --- |
| `hypr/hyprland.lua` | `~/.config/hypr/hyprland.lua` | Hyprland (root). It mirrors Omarchy's stock root and adds `hypr.envs` and `hypr.windows` |
| `hypr/bindings.lua` | `~/.config/hypr/bindings.lua` | the root, after Omarchy's default bindings. Its last line loads the generated `hypr.dotf-omarchy` module (see [Replacing Omarchy tools](#replacing-omarchy-tools)) |
| `hypr/input.lua` | `~/.config/hypr/input.lua` | the root |
| `hypr/looknfeel.lua` | `~/.config/hypr/looknfeel.lua` | the root (gaps, rounding, blur, animations; no colours) |
| `hypr/envs.lua` | `~/.config/hypr/envs.lua` | the root (Dropbox capture folders; see the note under [Replacing Omarchy tools](#replacing-omarchy-tools)) |
| `hypr/windows.lua` | `~/.config/hypr/windows.lua` | the root (extra float rules) |
| `hypr/autostart.lua` | `~/.config/hypr/autostart.lua` | the root (Dropbox) |
| `../hypr/lib/` | `~/.config/hypr/lib` | `hypr/bindings.lua` and `hypr/windows.lua`, as `hypr.lib.common` (see [Shared with the standalone config](#shared-with-the-standalone-config)) |

### Upgrading a host that used the standalone set

If you ran `dotf link --hyprland` before this overlay existed, `~/.config/hypr` (and
waybar, mako and the rest) may still be symlinks into the repo. In that case
`dotf link --hyprland` stops and lists them. Run:

```bash
dotf unlink --restore .config/hypr .config/waybar ...   # the dests it listed
omarchy refresh hyprland      # only if no backup restored Omarchy's hypr files
dotf link --hyprland
```

### After pulling the shared library

`hypr/lib` (see [Shared with the standalone config](#shared-with-the-standalone-config))
is a link of its own, so a host that pulls it needs `dotf link --hyprland` once. Until
then, Omarchy shows a notification on each config reload and the shared rules and keys
are skipped; the rest of the overlay still loads.

## Replacing Omarchy tools

`dotf omarchy` swaps an Omarchy built-in tool for another and manages the capture folders, without
editing anything Omarchy owns. Full reference: [`docs/features/dotf-omarchy.md`](../docs/features/dotf-omarchy.md).

```bash
dotf omarchy screenshot use satty --path ~/Dropbox/Screenshots   # Satty for screenshots (asks before pacman)
dotf omarchy screenshot path --video-path ~/Dropbox/Recordings   # recording folder (any tool)
dotf omarchy screenshot status                                   # state + drift
dotf omarchy screenshot restore                                  # back to omasnap
```

It writes `~/.config/hypr/dotf-omarchy.lua`, and the last line of `hypr/bindings.lua` loads it:

```lua
require("default.hypr.require_optional").module("hypr.dotf-omarchy")
```

Loaded last, the module overrides Omarchy's screenshot chords and this overlay's
`Ctrl+Shift+4/5/6`, `Shift+Print` and `Ctrl+Print` (recording chords are untouched). When the file
is missing the line is a no-op. The module always sets `OMARCHY_SCREENSHOT_DIR`,
`OMASNAP_SCREENSHOT_DIR` and `OMARCHY_SCREENRECORD_DIR`, so its folders also win over
`hypr/envs.lua`. `lib/bind-conflicts.py` sees the overrides as rebinds, not conflicts.

**Dropbox folders note.** `hypr/envs.lua` reads `~/.config/env/dropbox_dir`, but hosts keep the
Dropbox path in `~/.config/environment.d/dropbox_dir.conf`, so its Dropbox capture folders were
never applied. Set them with `dotf omarchy screenshot path ~/Dropbox/Screenshots --video-path
~/Dropbox/Recordings` instead; the generated module loads after `envs.lua`, so it takes precedence.

Known gaps: the `omarchy screenshot` CLI and imv's edit action still run `omasnap`, and the bar's
recording indicator is unaffected because recording isn't replaced.

## Bar (Quickshell)

The bar keeps Omarchy's widgets in their stock places. These are the menu,
workspaces, indicators, clock, world clock, weather, update notice, tray, Tailscale,
keyboard layout, agents, Bluetooth, network, audio, display and power widgets. The repo
adds the following:

| Repo path | Linked to | What it is |
| --- | --- | --- |
| `plugins/disk-activity` | `~/.config/omarchy/plugins/dotfiles.disk-activity` | Disk read/write bars. It is a Quickshell port of `bin/waybar-disk-activity.sh` that reads `/proc/diskstats` directly. The tooltip lists each disk, and a click opens btop |
| `plugins/net-activity` | `~/.config/omarchy/plugins/dotfiles.net-activity` | Download/upload bars for the default-route interface, read from `/proc/net/*`. The tooltip shows the interface, gateway and rates, and a click opens Omarchy's network panel |

`omarchy/setup.sh` enables both widgets right after the tray. It also sets the clock to
the old waybar format (`Sat Nov 28  14:05`; a click toggles to `HH:mm`). It does all of
this through `omarchy plugin enable` and `omarchy bar set`, so `shell.json` stays
Omarchy's. Omarchy's file watcher doesn't follow symlinked plugin folders, so after
editing a widget, run `omarchy restart shell`.

## Plugins from git

Some Omarchy shell plugins come from other people's git repositories, not from this
repo. You install them with `omarchy plugin add`. The list [`plugins.json`](plugins.json)
records which ones you use, so every host gets the same set. For each plugin it
stores the id, the URL, the exact commit, whether it is on, and where it sits on the
bar. `dotf omarchy plugins` keeps the list and the hosts in step. Full reference:
[`docs/features/dotf-omarchy.md`](../docs/features/dotf-omarchy.md#plugins-from-git).

The widgets this repo ships itself are not in the list. See [Bar](#bar-quickshell).

**Add a plugin.** On any host, install and place it, then record it, commit and push:

```bash
omarchy plugin add https://github.com/someone/their-plugin.git
dotf omarchy plugins export          # writes omarchy/plugins.json
git add omarchy/plugins.json && git commit && git push
```

**Get it on another host.** Pull, then apply. Apply shows what it will change and
asks first. These plugins run in the Omarchy shell with no sandbox.

```bash
git pull
dotf omarchy plugins apply           # or: bash omarchy/setup.sh
```

`bash omarchy/setup.sh` runs `apply` for you. If you decline, `dotf` is missing or it
fails, the script says so and carries on with the rest of the setup.

**Update a plugin.** Update it on one host, check it works, then export, commit and push.
Other hosts fast-forward to the new commit on their next `apply`.

```bash
omarchy plugin update their.plugin
dotf omarchy plugins export
git add omarchy/plugins.json && git commit && git push
```

**Stop tracking a plugin.** Remove it on this host, then export with `--prune`.
That drops it from the list. Other hosts keep the plugin until you run
`omarchy plugin remove` there, because `apply` never deletes anything.

```bash
omarchy plugin remove their.plugin
dotf omarchy plugins export --prune
```

**What `apply` will not touch.** It leaves alone any plugin with local changes, an
origin other than the listed URL, or a folder that is not a git checkout. It tells you
which and moves on to the next plugin. A plugin that is ahead of its pin is kept as it
is, because you probably want to `export` it. A plugin that has diverged from its pin
is refused. `--force` resets those two to the pin. That drops commits the pin does not
have; the plan shows
[how to get them back](../docs/features/dotf-omarchy.md#going-back-to-the-pin-with---force).
Plugins that are in the Omarchy plugins folder but not in the list are never changed.

`dotf omarchy plugins status` shows how this host differs from the list, and
`dotf doctor` warns about the same differences (`omarchy.plugins`). Both say
[what to run for each one](../docs/features/dotf-omarchy.md#fixing-a-difference).
Neither fetches anything.

**The menu.** Omarchy swaps its built-in menu for `ricardosuman.menu-calc` when that
plugin is enabled. So any host that applies a list holding it gets the swap too.

## Themes from git

Themes installed with `omarchy theme install` are git checkouts in
`~/.config/omarchy/themes`. The list [`themes.json`](themes.json) records each one at a
pinned commit, and the theme in use as `current` (a built-in theme in use is recorded by
name). `dotf omarchy themes` keeps the list and the hosts in step. Full reference:
[`docs/features/dotf-omarchy.md`](../docs/features/dotf-omarchy.md#themes).

```bash
dotf omarchy themes export                   # writes omarchy/themes.json
git add omarchy/themes.json && git commit && git push

dotf omarchy themes apply                    # on another host; or: bash omarchy/setup.sh
dotf omarchy themes apply --set-current      # also switch to the recorded theme
```

`apply` asks first, never removes a theme and never touches local edits. `setup.sh`
installs the themes but does not switch the desktop; `--set-current` does that. If the
theme in use is updated, `apply` runs `omarchy theme refresh`. `dotf omarchy themes
status` and `dotf doctor` (`omarchy.themes`) report differences. Neither fetches anything.

## Linking

Each file is linked on its own. Omarchy keeps the rest of `~/.config/hypr`, notably
`monitors.lua`: Omarchy's installer picks the scale for each machine, and its display
panel edits that file. `hyprsunset.conf`, `xdph.conf` and `~/.config/omarchy/shell.json`
also stay with Omarchy.

## Shared with the standalone config

[`hypr/lib/common.lua`](../hypr/lib/common.lua) holds the window rules and keybindings
that behave the same here and in the standalone [`hypr/`](../hypr/README.md) config, so
they're written once:

- `apply_floats()`: the sized float rules for Dolphin, Nautilus, gedit, Qalculate, Satty,
  Simplenote and SecureCRT.
- `apply_workspaces()`: the apps that always open on a fixed workspace (`M.workspaces`):
  Chrome on 1, Herdr on 2, T3 Code, Orca and Claude on 3, Slack, Discord and Grok Bot on 4.
  The apps on 3 and 4 prefer monitor `DP-3`: when it is plugged in they open on that
  monitor's own 3 and 4 (13 and 14 when it is the second monitor).
- `apply_bindings()`: force-kill, float and split toggles, vim-style focus, swap and
  group moves, group tabs and locking, espanso search and Cursor.

Its `bind` and `window` helpers use `o.rebind` and `o.window` on Omarchy, so a shared
key still replaces Omarchy's default and a shared float still counts for Omarchy's
floating-workspace mode. On the standalone config they call `hl.bind` and
`hl.window_rule`. Rules and keys that only make sense on one setup (Omarchy menus,
capture tools, per-monitor workspace helpers) stay in that setup's own files.

## Design rules

- **Match Omarchy's key spelling.** Omarchy binds some keys by keycode (`SUPER + code:21` is `Super+=`). `hl.unbind` only removes the exact spelling it's given, so `o.rebind("SUPER + equal", ...)` would leave Omarchy's binding live and both would fire. `bash omarchy/verify.sh` runs `lib/bind-conflicts.py`, which loads the whole config against a stub and reports any chord bound twice.
- **Override, don't duplicate.** `bindings.lua` holds only the keys that differ from
  Omarchy. Each override uses `o.rebind`, so it replaces Omarchy's chord instead of
  firing alongside it, and a comment notes what Omarchy had bound there.
- **Native actions.** Commands use Omarchy's own tools wherever one exists:
  - menus and panels: `{ menu = ... }` and `{ panel = ... }`
  - capture: `omarchy-capture-*`
  - lock: `omarchy-system-lock`
  - shell restart: `omarchy-restart-shell`
  - keybindings help: `omarchy-menu-keybindings`
  - apps: `omarchy-launch-*` and `uwsm-app` (via `{ launch = ... }`)
  - workspaces: the per-monitor `o.workspaces.*` helpers
- **Themes own colours.** No border, group or shadow colour is set in this overlay. The
  repo's Ghostty, Alacritty and Neovim configs also load Omarchy's current theme when it
  exists:
  - Ghostty: `config-file = ?...`
  - Alacritty: a second `import`
  - Neovim: `colorscheme.lua`

  `omarchy theme set <name>` therefore restyles them too. On other hosts these are
  no-ops.
- **Portable.** Optional apps (`wezterm`, `cursor`, `qalculate-gtk`, `dropbox`) are bound
  or started only when `o.cmd_present` finds them, so the same overlay works on a fresh
  Omarchy install.

## Keybinding changes from Omarchy defaults

| Keys | This overlay | Omarchy default it replaces |
| --- | --- | --- |
| `Super+Space`, `Super+R` | App launcher | Omarchy menu (`Super+Space`) |
| `Super+Alt+Space` | Omarchy menu | App launcher |
| `Super+H/J/K/L` | Focus left/down/up/right | — / Toggle split / Keybindings / Cycle layout |
| `Super+T` | Toggle split | Toggle floating |
| `Super+V` | Toggle floating | Universal paste (`Ctrl+Shift+V` still pastes in terminals) |
| `Super+M` | System menu (logout/lock/power) | Minimize to dock |
| `Super+Shift+Q` | Force-kill window | Calculator (now `Super+Ctrl+Alt+=` and XF86Calculator) |
| `Super+Ctrl+Alt+=` | Calculator (`Shift` adds qalculate-gtk if installed) | — (`Super+=`/`-` stay Omarchy's window resize) |
| `Super+Shift+Arrows`, `Super+Shift+H/J/K/L` | Swap window, or reorder group tabs | Swap window |
| `Super+Ctrl+Left/Right`, `Super+Ctrl+H/L` | Move workspace to monitor | Group focus / Hardware menu / Lock |
| `Super+Ctrl+Q` | Lock system | — (Omarchy: `Super+Ctrl+L`) |
| `Super+Alt+H/J/K/L` | Move into group | — / — / Tmux keybindings / Cycle layout back |
| `Super+Ctrl+G` | Lock group | — |
| `Super+Shift+S` | Move window to scratchpad | Google Maps web app |
| `Super+Shift+Return` | WezTerm (if installed) | Browser (also on `Super+Shift+B`) |
| `Super+Alt+Return` | Floating terminal | Tmux |
| `Super+Shift+O` | Network panel | Obsidian |
| `Super+Shift+C` | Cursor (if installed) | HEY Calendar web app |
| `Super+Shift+A` | Default coding agent (`claude`) | ChatGPT web app |
| `Super+Shift+R` | Restart Omarchy shell | — |
| `Super+Ctrl+Alt+Space` | Espanso search (`espanso cmd search`; espanso's own Alt+Space hotkey is off, as it fired on `Super+Alt+Space` and clashed with Omarchy dictation) | — |
| `Super+F1` | Keybindings | — (Omarchy: `Super+K`) |
| `Ctrl+Shift+4/5/6` | Screenshot region / region to clipboard / screen (Satty after `dotf omarchy screenshot use satty`) | — |
| `Ctrl+Shift+7/8` | Toggle screen / region recording | — |
| `Shift+Print`, `Ctrl+Print` | Screenshot screen / window | — |

Run `omarchy menu keybindings --print` for the full live list.

## After an `omarchy update`

Run `bash omarchy/verify.sh`. If Omarchy added a statement to its stock root
(`$OMARCHY_PATH/config/hypr/hyprland.lua`), the script prints it. Copy that statement into
`hypr/hyprland.lua`.
