# `dotf omarchy` — replace Omarchy built-in tools

`dotf omarchy` swaps one of [Omarchy](https://omarchy.org)'s built-in desktop tools for another,
and sets the folders Omarchy's capture tools save into. It never edits a file Omarchy owns: it
writes a few user-local files, and the repo's [`omarchy/hypr/bindings.lua`](../../omarchy/hypr/bindings.lua)
loads one of them last. The first replacement is **Satty** for screenshots. Two more groups keep
what you install from git the same on every host: `plugins` for Omarchy shell plugins (see
[Plugins from git](#plugins-from-git)) and `themes` for Omarchy themes and the theme in use (see
[Themes](#themes)).

Each replaceable feature is a **group** with its own verbs, so features never collide:

```text
dotf omarchy <group> <verb> [tool|dir] [flags]
```

| Group | Alias | Verbs |
| --- | --- | --- |
| `screenshot` | `ss` | `use`, `restore`, `path`, `status` |
| `plugins` | | `export`, `apply`, `status` |
| `themes` | | `export`, `apply`, `status` |

`dotf omarchy ss use satty` is the same as `dotf omarchy screenshot use satty`. The old
pre-group spelling (`dotf omarchy use satty`) has been removed and now fails as an unknown group.

Everything below up to [Plugins from git](#plugins-from-git) is about the `screenshot` group.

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

## Plugins from git

Some shell plugins are installed from a git repository with `omarchy plugin add`. The list
[`omarchy/plugins.json`](../../omarchy/plugins.json) in this repo records them, so every host can
install the same set. For each plugin it stores:

- `id`: the plugin id, the same as its folder name in `~/.config/omarchy/plugins`;
- `url`: the https URL of the git repository;
- `commit`: the full commit the host should be at;
- `enabled`: whether the plugin is on;
- `section` and `after`: for an enabled bar widget, where it sits on the bar. `after` is the widget
  before it in the same section, and is empty when it comes first.

Per-widget settings are not synced. They stay in Omarchy's `shell.json` on each host.

The widgets this repo ships itself (`dotfiles.disk-activity`, `dotfiles.net-activity`) are linked by
`dotf link --hyprland` and are not in the list. See the Bar section of
[`omarchy/README.md`](../../omarchy/README.md#bar-quickshell).

### The everyday flow

Add a plugin, record it, commit and push:

```bash
omarchy plugin add https://github.com/someone/their-plugin.git
dotf omarchy plugins export
git add omarchy/plugins.json && git commit && git push
```

On another host, pull and apply:

```bash
git pull
dotf omarchy plugins apply
```

`bash omarchy/setup.sh` runs `apply` too, after it places this repo's own widgets, so setting up a
host stays one script. `setup.sh --dry-run` passes `--dry-run` on. If `dotf` is missing, you decline the
prompt or `apply` fails, the script prints a line starting `plugins:` and carries on. Ctrl+C at the prompt
stops the script with exit 130. With no `omarchy/plugins.json` in the repo it skips the step.

### Updating a plugin

Update it on one host, check it works, then export, commit and push. Other hosts fast-forward to the new
commit on their next `apply`.

```bash
omarchy plugin update their.plugin
dotf omarchy plugins export
git add omarchy/plugins.json && git commit && git push
```

### Stopping tracking a plugin

Remove it on this host, then export with `--prune`. That drops it from the list.

```bash
omarchy plugin remove their.plugin
dotf omarchy plugins export --prune
```

Other hosts keep the plugin until you run `omarchy plugin remove` on them. `apply` never deletes
anything. Without `--prune`, `export` refuses while the list holds a plugin that is not installed
here, so a new host cannot empty the list by mistake.

### Verbs

| Verb | Effect |
| --- | --- |
| `export [--prune] [--dry-run]` | Write the list from the git plugins installed on this host. The running shell says what is enabled; the bar position comes from `shell.json`. It refuses, and writes nothing, for a plugin with local changes, a commit that is not pushed, or an origin that is not an https URL. `--dry-run` prints the list it would write |
| `apply [--dry-run] [--yes] [--force]` | Show the plan (id, URL, commit, action), ask once (`apply these plugin changes?`), then clone, fast-forward and enable each listed plugin at its pinned commit. These plugins run unsandboxed in the shell, so the prompt says so. Without a terminal and without `--yes` it refuses. A plan that changes nothing does not ask. `--dry-run` prints the plan and changes nothing |
| `status` | Print, for each listed plugin, its state and whether the shell has it enabled; the git plugins installed but not listed; the drift count; and [how to fix each difference](#fixing-a-difference). Read-only and offline. Drift exits 0 |

`export` and `status` need no confirmation. `export` needs the Omarchy shell running, since the shell
knows which plugins are on. `apply` still installs without a running shell, but then enables nothing and
warns; run it again in the desktop session.

`status` never uses the network. The other two can:

- `export` may fetch from a plugin's remote to check that its commit is pushed. It does this under
  `--dry-run` too. Only git's own records change, never the plugin's files.
- `apply` may fetch a missing pinned commit before it asks, because it needs the commit to show you the
  right plan. `apply --dry-run` does not fetch.

### What `apply` does on the bar

- It enables a plugin only when the plugin is at its pin.
- It never moves a widget that is already on the bar, even if the list has it somewhere else.
- It does not turn off a plugin that the list has as disabled.

### Fixing a difference

The states `status` reports: `ok`, `missing`, `behind` (the pin is newer), `ahead` (the checkout is
newer), `diverged`, `differs` (the pin is not in the checkout yet, so which side is newer is unknown),
`modified` (local changes), `wrong-url` and `not-git`.

`status` and [`dotf doctor`](#doctor) say what to do about each one:

| Difference | What to do |
| --- | --- |
| `missing`, `behind`, `differs`, or listed as enabled but off | `dotf omarchy plugins apply` |
| `ahead`, or installed but not in the list | `dotf omarchy plugins export`. Push your own commits first: `export` refuses a commit that is not on a branch of `origin` |
| `diverged` | `dotf omarchy plugins apply --force`. This drops local commits (see [below](#going-back-to-the-pin-with---force)) |
| `modified`, `wrong-url`, `not-git` | Look at the plugin's folder yourself. `apply` will not touch it |

### What `apply` will not touch

- A plugin with local changes, an origin that is not the listed URL, or a folder that is not a git
  checkout is refused. The reason is printed.
- A plugin that is ahead of its pin is kept as it is, with a note to `export` it. A plugin that has
  diverged from its pin is refused.
- Plugins in the plugins folder that are not in the list.
- Files of yours that git does not track. If an update would overwrite one, the plugin is refused.

If the new code is not a valid plugin, `apply` goes back to the old commit, unless you changed
something in the folder in the meantime. An update can also stop halfway, for example when the disk is
full. In both cases `apply` leaves the folder as it is, because cleaning up could delete an edit you
just made. The message then gives you the commands to recover.

One plugin that fails or is refused does not stop the others, but makes the exit code 1.

### Going back to the pin with `--force`

`--force` resets every plugin that is ahead of its pin or has diverged from it. That drops the commits
the pin does not have. It still never touches a plugin with local changes.

The plan shows the commit the plugin is on now (`head=…`) and the `git reset --hard` command that brings
it back. Keep that line if you may want the commits again. Before you run the command, save any edits you
have made in the plugin's folder since, because it discards them. If you commit in the plugin's folder while the
prompt is open, `apply` leaves the plugin alone and asks you to run it again.

### `menu-calc`

Omarchy replaces its built-in menu with `ricardosuman.menu-calc` when that plugin is enabled. Every
host that applies a list holding it gets the same swap.

### Doctor

`dotf doctor` has an `omarchy.plugins` row on an Omarchy host with a list. It uses the same read-only
code as `status`, so it never fetches. It is `ok` (with the plugin count) when every listed plugin is at
its pin, none that the list has as enabled is off, and no git plugin is missing from the list. Otherwise
it warns, never fails, and gives the same advice as `status`
(see [Fixing a difference](#fixing-a-difference)). An unreadable list is a warning that carries the error.

Two things do not turn the row into a warning:

- A plugin that the list has as disabled but that is enabled here. Neither `doctor` nor `status` counts
  that as a difference, and `apply` does not turn it off.
- A plugin whose enabled state is unknown, for example because the Omarchy shell is not running. The row
  stays `ok` and says which plugins were not checked.

The row is absent off Omarchy, when the repo root is unknown, and when there is no list.

## Themes

Themes installed with `omarchy theme install` live in `~/.config/omarchy/themes` as git checkouts.
The list [`omarchy/themes.json`](../../omarchy/themes.json) in this repo records them, and the theme
in use, so every host can install the same set and switch to the same theme. It stores:

- `current`: the theme in use when the list was exported. It always names a listed theme, and is
  absent when the theme in use could not be recorded (see [below](#what-export-records)).
- For each theme installed from git: `name` (its folder name), `url` (the https URL of its git
  repository) and `commit` (the full commit the host should be at).
- For a built-in theme in use: `name` and `"builtin": true`. Built-in themes ship with Omarchy, so
  only their name is needed.

Themes carry no code Omarchy runs: `omarchy theme set` drops the Lua, terminal configs and
`vscode.json` of a theme installed from git. Commits are still pinned, so every host shows exactly the
colours and wallpapers you checked.

### The everyday flow

Install a theme, record it, commit and push:

```bash
omarchy theme install https://github.com/someone/omarchy-their-theme.git
dotf omarchy themes export
git add omarchy/themes.json && git commit && git push
```

On another host, pull and apply. `--set-current` also switches the desktop to the recorded theme:

```bash
git pull
dotf omarchy themes apply --set-current
```

`bash omarchy/setup.sh` runs `dotf omarchy themes apply` after the plugins, without
`--set-current`, so it installs the themes but does not switch the desktop. `setup.sh --dry-run`
passes `--dry-run` on. If `dotf` is missing, you decline the prompt or `apply` fails, the script prints
a line starting `themes:` and carries on. With no `omarchy/themes.json` in the repo it skips the step.

To stop tracking a theme, remove it with `omarchy theme remove`, then run `dotf omarchy themes export
--prune`. Other hosts keep it until you remove it there; `apply` never deletes a theme.

### What `export` records

- Every git checkout in `~/.config/omarchy/themes`, at its current commit. It refuses, writing nothing,
  for a checkout with local changes, a commit that is not on a branch of `origin`, an origin that is not
  an https URL, or a folder name Omarchy would not accept.
- The theme in use, from `~/.local/state/omarchy/current/theme.name`, when it is one of those git themes
  or a built-in theme.
- Folders that are not git checkouts, and symlinks, are your own themes. They have no source to install
  from, so `export` skips them and names them. If one of them is in use, the list gets no `current` and
  `export` says why.

`export` reads files only; it does not need the desktop session. Like the plugins group, it may fetch
from a theme's remote to check that its commit is pushed.

### Verbs

| Verb | Effect |
| --- | --- |
| `export [--prune] [--dry-run]` | Write the list from this host, as [above](#what-export-records). `--prune` drops listed themes that are not installed here; without it, `export` refuses rather than empty the list on a new host. `--dry-run` prints the list it would write |
| `apply [--dry-run] [--yes] [--force] [--set-current]` | Show the plan (name, source, URL, commit, action, and the current theme), ask once (`apply these theme changes?`), then clone missing themes and fast-forward ones that are behind, each at its pinned commit. Without a terminal and without `--yes` it refuses. A plan that changes nothing does not ask. `--dry-run` prints the plan and changes nothing |
| `status` | Print each listed theme's source and state, the current theme in the list and here, the git themes installed but not listed, the drift count, and how to fix each difference. Read-only and offline. Drift exits 0 |

The theme states are the [plugin states](#fixing-a-difference) for a theme installed from git, and
`ok`, `unavailable` or `shadowed` for a built-in theme (`unavailable`: this Omarchy does not ship it;
update Omarchy. `shadowed`: a folder of the same name in `~/.config/omarchy/themes` hides it, because
Omarchy prefers that folder; `apply` refuses it and never switches to it). A different theme in use is also a difference.

### The theme in use

- If `apply` updates or resets the theme in use, it runs `omarchy theme refresh` so the desktop shows the
  pinned files. A refresh that fails, for example over SSH, is a warning.
- If the list's current theme is not the one in use, `apply` leaves the desktop alone and says so. With
  `--set-current` it runs `omarchy theme set` once that theme is at its pin. It never switches to a theme
  that is ahead of its pin, diverged, or refused.

### What `apply` will not touch

The same rules as for plugins: a theme with local changes, a different origin, or a folder that is not a
git checkout is refused, even with `--force`; a theme ahead of its pin is kept with a note to export it;
a diverged one is refused unless you pass `--force`, which resets it and shows the commit it drops
(`head=…`) and the command that brings it back. Files git does not track are never overwritten. Themes
not in the list are left alone.

Installs are prepared in a hidden folder in `~/.config/omarchy`, next to `themes/` rather than inside
it, because `omarchy theme list` shows every folder in `themes/`. The theme moves into place only once
it is at its pin. A folder left by an interrupted run is removed on the next `apply`.

### Doctor for themes

`dotf doctor` has an `omarchy.themes` row on an Omarchy host with a theme list. It uses the same
read-only code as `status`, so it never fetches. It is `ok` (with the theme count and the current theme)
when every listed theme is as listed, the theme in use is the list's, and no git theme is missing from
the list. Otherwise it warns, never fails, and gives the same advice as `status`. The row is absent off
Omarchy, when the repo root is unknown, and when there is no list.
