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

-- Swap tiled windows, or reorder group tabs when the active window is grouped.
local function swap_or_reorder(direction, forward)
  return function()
    local window = hl.get_active_window()
    if window and window.group then
      hl.dispatch(hl.dsp.group.move_window({ forward = forward }))
      return
    end

    hl.dispatch(hl.dsp.window.swap({ direction = direction }))
  end
end

-- Floating TUI through Omarchy's terminal launcher (TUI.float floats by rule).
local function float_tui(command)
  return "omarchy-launch-tui --app-id=TUI.float " .. command
end

-- Core ------------------------------------------------------------------------

o.rebind("SUPER + SHIFT + Q", "Force-kill window (SIGKILL)", hl.dsp.window.kill()) -- was: Calculator
o.rebind("SUPER + M", "System menu (logout/lock/power)", { menu = "system" }) -- was: Minimize to dock
o.rebind("SUPER + E", "File manager", { omarchy = "nautilus" })
o.rebind("SUPER + V", "Toggle floating", hl.dsp.window.float({ action = "toggle" })) -- was: Universal paste
o.rebind("SUPER + T", "Toggle split", hl.dsp.layout("togglesplit")) -- was: Toggle floating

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

-- Vim-style focus (Omarchy keeps the arrow keys).
o.rebind("SUPER + H", "Focus left", hl.dsp.focus({ direction = "l" }))
o.rebind("SUPER + L", "Focus right", hl.dsp.focus({ direction = "r" })) -- was: Cycle workspace layout
o.rebind("SUPER + K", "Focus up", hl.dsp.focus({ direction = "u" })) -- was: Keybindings (now Super+F1)
o.rebind("SUPER + J", "Focus down", hl.dsp.focus({ direction = "d" })) -- was: Toggle split (now Super+T)

-- Swap windows; reorder tabs when the active window is grouped.
o.rebind("SUPER + SHIFT + LEFT", "Swap/group-tab left", swap_or_reorder("l", false))
o.rebind("SUPER + SHIFT + RIGHT", "Swap/group-tab right", swap_or_reorder("r", true))
o.rebind("SUPER + SHIFT + UP", "Swap/group-tab up", swap_or_reorder("u", false))
o.rebind("SUPER + SHIFT + DOWN", "Swap/group-tab down", swap_or_reorder("d", true))
o.rebind("SUPER + SHIFT + H", "Swap/group-tab left", swap_or_reorder("l", false))
o.rebind("SUPER + SHIFT + L", "Swap/group-tab right", swap_or_reorder("r", true))
o.rebind("SUPER + SHIFT + K", "Swap/group-tab up", swap_or_reorder("u", false))
o.rebind("SUPER + SHIFT + J", "Swap/group-tab down", swap_or_reorder("d", true))

-- Monitors: Omarchy's per-monitor workspace helpers, on this repo's keys.
-- (Super+CTRL+SHIFT+arrows already move a window to a monitor in Omarchy.)
o.rebind("SUPER + CTRL + SHIFT + H", "Move window to monitor left", o.workspaces.move_window_to_monitor("l"))
o.rebind("SUPER + CTRL + SHIFT + L", "Move window to monitor right", o.workspaces.move_window_to_monitor("r"))
o.rebind("SUPER + CTRL + LEFT", "Move workspace to monitor left", o.workspaces.move_to_monitor("l")) -- was: Group focus left
o.rebind("SUPER + CTRL + RIGHT", "Move workspace to monitor right", o.workspaces.move_to_monitor("r")) -- was: Group focus right
o.rebind("SUPER + CTRL + H", "Move workspace to monitor left", o.workspaces.move_to_monitor("l")) -- was: Hardware menu
o.rebind("SUPER + CTRL + L", "Move workspace to monitor right", o.workspaces.move_to_monitor("r")) -- was: Lock (now Super+CTRL+Q)

-- Groups (Omarchy covers toggle, out-of-group, ALT+arrows, ALT+Tab, ALT+1..5).
o.rebind("SUPER + ALT + H", "Move into group left", hl.dsp.window.move({ into_group = "l" }))
o.rebind("SUPER + ALT + L", "Move into group right", hl.dsp.window.move({ into_group = "r" })) -- was: Cycle layout back
o.rebind("SUPER + ALT + K", "Move into group up", hl.dsp.window.move({ into_group = "u" })) -- was: Tmux keybindings
o.rebind("SUPER + ALT + J", "Move into group down", hl.dsp.window.move({ into_group = "d" }))
o.rebind("SUPER + CTRL + G", "Lock group", hl.dsp.group.lock_active({ action = "toggle" }))
o.rebind("SUPER + SHIFT + bracketleft", "Cycle group tab left", hl.dsp.group.prev())
o.rebind("SUPER + SHIFT + bracketright", "Cycle group tab right", hl.dsp.group.next())
for index = 6, 9 do
  o.rebind("SUPER + ALT + code:" .. tostring(index + 9), "Switch to group window " .. index, hl.dsp.group.active({ index = index }))
end

-- Scratchpad: Omarchy's "scratchpad" special workspace, on Super+SHIFT+S too.
o.rebind("SUPER + SHIFT + S", "Move window to scratchpad", hl.dsp.window.move({ workspace = "special:scratchpad" })) -- was: Google Maps

-- Applications -----------------------------------------------------------------
-- Super+Return uses Omarchy's default terminal (cwd-aware). Make it Ghostty
-- with `omarchy install terminal ghostty` (omarchy/setup.sh does this).

rebind_if("wezterm", "SUPER + SHIFT + RETURN", "Secondary terminal (WezTerm)", { launch = "wezterm start --always-new-process" }) -- was: Browser
o.rebind("SUPER + ALT + RETURN", "Floating terminal", float_tui("bash -l")) -- was: Tmux
o.rebind("SUPER + SHIFT + O", "Network", { panel = "omarchy.network" }) -- was: Obsidian
rebind_if("cursor", "SUPER + SHIFT + C", "Cursor editor", { launch = "cursor" }) -- was: HEY Calendar
o.rebind("SUPER + SHIFT + A", "Coding agent (default: claude)", "omarchy-agent") -- was: ChatGPT

-- espanso search (espanso's own search_shortcut is off; see espanso/config/default.yml).
rebind_if("espanso", "SUPER + CTRL + ALT + SPACE", "Espanso search", "espanso cmd search")

-- Shell, help, lock -----------------------------------------------------------

o.rebind("SUPER + SHIFT + R", "Restart Omarchy shell (bar)", "omarchy-restart-shell")
o.rebind("SUPER + F1", "Keybindings", "omarchy-menu-keybindings")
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
