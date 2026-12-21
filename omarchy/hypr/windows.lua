-- Personal window rules on top of Omarchy's (dotfiles omarchy/hypr).
-- Omarchy already floats 1Password, Nautilus previews, portal dialogs,
-- omacalc and TUI.float terminals, so only the extra apps are added here.
-- Rule syntax: https://wiki.hypr.land/Configuring/Basics/Window-Rules/

-- Floats shared with the standalone config (dolphin, nautilus, gedit,
-- qalculate, satty, simplenote, securecrt, artcraft-launcher) live in hypr/lib/common.lua.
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
shared("apply_floats")

-- Apps that always open on a fixed workspace (M.workspaces in the same file).
shared("apply_workspaces")

-- Steam: Omarchy tiles the main window (default/hypr/apps/steam.lua sets
-- tile = true on title ^Steam$; it used to float it at a fixed 1100x700).
-- Same match, later rule wins: float it explicitly, size it by monitor % and
-- pin it to the top-left corner (20px gap; the bar reserves the top 26px).
o.window({ class = "steam", title = "^Steam$" }, {
  float = true,
  center = false,
  size = "(monitor_w*0.7) (monitor_h*0.75)",
  move = "20 46",
})

-- CrossHook (flatpak dev.crosshook.CrossHook, class crosshook-native): float it
-- at Steam's size in the bottom-right corner, 20px from the edges. The offset
-- is derived from the monitor, not window_w/window_h: those evaluate against
-- the app's pre-rule size and push the window off the bottom of the screen.
o.window({ class = "^(crosshook-native|CrossHook|dev\\.crosshook\\.CrossHook)$" }, {
  float = true,
  size = "(monitor_w*0.7) (monitor_h*0.75)",
  move = "(monitor_w*0.3-20) (monitor_h*0.25-20)",
})

-- Omarchy agents: every omarchy-agent launch (crash-diagnosis notifications,
-- Super+Shift+Ctrl+A, the agents bar panel, menu prompts) opens under the one
-- app-id org.omarchy.agent. Float them centered at a usable size.
local AGENT = "^org\\.omarchy\\.agent$"
o.window(AGENT, {
  float = true,
  center = true,
  size = "(monitor_w*0.6) (monitor_h*0.7)",
})

-- Except in the Quake console (Super+Grave): it seeds an agent too and sizes
-- its panel from a single tiled window. A workspace match can't exclude it (the
-- rule is matched before the spawn's workspace lands), so re-tile it on open.
hl.on("window.open", function(window)
  if
    window
    and window.class == "org.omarchy.agent"
    and window.floating
    and window.workspace
    and window.workspace.name == "special:qconsole"
  then
    hl.dispatch(hl.dsp.window.float({ action = "off", window = window }))
  end
end)

-- 1Password: Omarchy's generic floating-window tag sizes it at a fixed 875x600
-- (~23% x 28% of a 4K screen). Give it a roomier, resolution-independent size.
-- Match the tag too: Omarchy's 875x600 is a tag rule, re-applied once the
-- dynamic tag lands, so a class-only rule loses to it.
o.window({ class = "^(1[pP]assword|com\\.onepassword\\.OnePassword)$", tag = "floating-window" }, {
  center = true,
  size = "(monitor_w*0.4) (monitor_h*0.5)",
})

-- btop (bar click / Super+Shift+T, app-id org.omarchy.btop): Omarchy's
-- floating-window tag gives it a fixed 875x600. Size it by monitor % instead;
-- match the tag too so the tag's size rule doesn't win.
o.window({ class = "^org\\.omarchy\\.btop$", tag = "floating-window" }, {
  center = true,
  size = "(monitor_w*0.535) (monitor_h*0.65)",
})
