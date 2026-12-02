-- Personal keybinding overrides on top of Omarchy's defaults (dotfiles
-- omarchy/hypr). This file holds only the keys that differ from Omarchy.
-- Bindings Omarchy already provides the same way (Super+Q close, Super+G group,
-- Super+ALT+arrows into group, Super+1..0 workspaces, Super+S scratchpad,
-- media/volume/brightness with the Omarchy OSD, etc.) are left to Omarchy.
--
-- o.rebind removes the existing chord before binding, so every override below
-- replaces Omarchy's default instead of firing alongside it. The comment on
-- each override says what Omarchy had there.
--
-- See current bindings and descriptions:
--   omarchy menu keybindings --print

-- Bind only when the command exists, so this file stays portable to Omarchy
-- installs that lack an optional app.
local function rebind_if(command, keys, description, dispatcher)
  if o.cmd_present(command) then
    o.rebind(keys, description, dispatcher)
  end
end

-- Floating TUI through Omarchy's terminal launcher (TUI.float floats by rule).
local function float_tui(command)
  return "omarchy-launch-tui --app-id=TUI.float " .. command
end

-- Shared with the standalone config (hypr/lib/common.lua, linked to
-- ~/.config/hypr/lib): force-kill, float/split toggles, vim-style focus/swap/
-- group moves, group tabs and locking, espanso search and Grok Build. They go
-- through o.rebind there, so each replaces Omarchy's default on its chord:
--   Super+SHIFT+Q (was: Calculator), Super+V (was: Universal paste),
--   Super+T (was: Toggle floating), Super+L (was: Cycle workspace layout),
--   Super+K (was: Keybindings, now Super+F1), Super+J (was: Toggle split),
--   Super+ALT+L (was: Cycle layout back), Super+ALT+K (was: Tmux keybindings),
--   Super+SHIFT+C (was: HEY Calendar).
-- Load the shared library without taking the rest of the config down with it:
-- a pull that adds it lands before `dotf link --hyprland` creates the link.
local function shared(apply)
  local ok, common = pcall(require, "hypr.lib.common")
  if ok then
    common[apply]()
  else
    hl.exec_cmd(o.notify("dotfiles: shared Hyprland rules not loaded; run: dotf link --hyprland"))
  end
end
shared("apply_bindings")

-- Core ------------------------------------------------------------------------

o.rebind("SUPER + M", "System menu (logout/lock/power)", { menu = "system" }) -- was: Minimize to dock
o.rebind("SUPER + E", "File manager", { omarchy = "nautilus" })

-- App launcher on Super+Space / Super+R; the Omarchy menu moves to Super+ALT+Space.
o.rebind("SUPER + SPACE", "Apps", "omarchy-shell omarchy.dock apps") -- was: Omarchy menu
o.rebind("SUPER + R", "Apps", "omarchy-shell omarchy.dock apps")
o.rebind("SUPER + ALT + SPACE", "Omarchy menu", { menu = "root" }) -- was: Apps

-- Calculator. Omarchy keeps Super+-/= (code:20/21, with Shift/Alt/Ctrl
-- variants) for window resizing, so the calculator moves to Super+Ctrl+Alt+=.
-- Bind by keycode like Omarchy does: o.rebind("SUPER + equal") would not
-- remove a "SUPER + code:21" bind, and both would fire.
o.rebind("SUPER + CTRL + ALT + code:21", "Calculator", "omacalc")
rebind_if("qalculate-gtk", "SUPER + CTRL + ALT + SHIFT + code:21", "Calculator app", "qalculate-gtk")

-- Monitors: Omarchy's per-monitor workspace helpers, on this repo's keys.
-- (Super+CTRL+SHIFT+arrows already move a window to a monitor in Omarchy.)
o.rebind("SUPER + CTRL + SHIFT + H", "Move window to monitor left", o.workspaces.move_window_to_monitor("l"))
o.rebind("SUPER + CTRL + SHIFT + L", "Move window to monitor right", o.workspaces.move_window_to_monitor("r"))
o.rebind("SUPER + CTRL + LEFT", "Move workspace to monitor left", o.workspaces.move_to_monitor("l")) -- was: Group focus left
o.rebind("SUPER + CTRL + RIGHT", "Move workspace to monitor right", o.workspaces.move_to_monitor("r")) -- was: Group focus right
o.rebind("SUPER + CTRL + H", "Move workspace to monitor left", o.workspaces.move_to_monitor("l")) -- was: Hardware menu
o.rebind("SUPER + CTRL + L", "Move workspace to monitor right", o.workspaces.move_to_monitor("r")) -- was: Lock (now Super+CTRL+Q)

-- Scratchpad: Omarchy's "scratchpad" special workspace, on Super+SHIFT+S too.
o.rebind("SUPER + SHIFT + S", "Move window to scratchpad", hl.dsp.window.move({ workspace = "special:scratchpad" })) -- was: Google Maps

-- Applications -----------------------------------------------------------------
-- Super+Return uses Omarchy's default terminal (cwd-aware). Make it Ghostty
-- with `omarchy install terminal ghostty` (omarchy/setup.sh does this).

rebind_if("wezterm", "SUPER + SHIFT + RETURN", "Secondary terminal (WezTerm)", { launch = "wezterm start --always-new-process" }) -- was: Browser
o.rebind("SUPER + ALT + RETURN", "Floating terminal", float_tui("bash -l")) -- was: Tmux
o.rebind("SUPER + SHIFT + O", "Network", { panel = "omarchy.network" }) -- was: Obsidian
o.rebind("SUPER + SHIFT + A", "Coding agent (default: claude)", "omarchy-agent") -- was: ChatGPT

-- Shell, help, lock -----------------------------------------------------------

o.rebind("SUPER + SHIFT + R", "Restart Omarchy shell (bar)", "omarchy-restart-shell")
o.rebind("SUPER + F1", "Keybindings", "omarchy-menu-keybindings")
-- Super+K (Omarchy's default) is vim focus-up here, and F-keys need Fn on this
-- keyboard, so also give the menu a key that needs neither.
o.rebind("SUPER + BACKSLASH", "Keybindings", "omarchy-menu-keybindings")
o.rebind("SUPER + CTRL + Q", "Lock system", "omarchy-system-lock")

-- Screenshots and recording ---------------------------------------------------
-- Omarchy's capture tools (save dir: OMARCHY_SCREENSHOT_DIR / OMARCHY_SCREENRECORD_DIR).
-- `dotf omarchy screenshot path` sets those dirs, and `dotf omarchy screenshot use satty` rebinds the
-- screenshot chords below to Satty, through the generated module loaded at the
-- end of this file.

o.rebind("CTRL + SHIFT + 4", "Screenshot region", "omarchy-capture-screenshot region")
o.rebind("CTRL + SHIFT + 5", "Screenshot region (copy)", "omarchy-capture-screenshot region copy")
o.rebind("CTRL + SHIFT + 6", "Screenshot screen", "omarchy-capture-screenshot fullscreen")
o.rebind("CTRL + SHIFT + 7", "Toggle screen recording", "omarchy-capture-screenrecording --stop-recording || omarchy-capture-screenrecording --fullscreen")
o.rebind("CTRL + SHIFT + 8", "Toggle region recording", "omarchy-capture-screenrecording --stop-recording || omarchy-menu toggle trigger.capture.screenrecord")
o.rebind("SHIFT + PRINT", "Screenshot screen", "omarchy-capture-screenshot fullscreen")
o.rebind("CTRL + PRINT", "Screenshot window", "omarchy-capture-screenshot windows")

-- dotf omarchy ----------------------------------------------------------------
-- Generated by `dotf omarchy` (~/.config/hypr/dotf-omarchy.lua): capture dirs
-- and, when a replacement tool is selected, its screenshot rebinds. Loaded last
-- so it wins over every bind above; a missing file is a no-op.
require("default.hypr.require_optional").module("hypr.dotf-omarchy")
