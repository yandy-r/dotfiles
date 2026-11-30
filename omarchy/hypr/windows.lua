-- Personal window rules on top of Omarchy's (dotfiles omarchy/hypr).
-- Omarchy already floats 1Password, Nautilus previews, portal dialogs,
-- omacalc and TUI.float terminals, so only the extra apps are added here.
-- Rule syntax: https://wiki.hypr.land/Configuring/Basics/Window-Rules/

-- Floats shared with the standalone config (dolphin, nautilus, gedit,
-- qalculate, satty, simplenote, securecrt) live in hypr/lib/common.lua.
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

-- Steam: Omarchy floats the main window at a fixed 1100x700, which is tiny on
-- large/high-res monitors. Same match, later rule wins: size it by monitor %.
o.window({ class = "steam", title = "Steam" }, {
  center = true,
  size = "(monitor_w*0.7) (monitor_h*0.75)",
})

-- 1Password: Omarchy's generic floating-window tag sizes it at a fixed 875x600
-- (~23% x 28% of a 4K screen). Give it a roomier, resolution-independent size.
-- Match the tag too: Omarchy's 875x600 is a tag rule, re-applied once the
-- dynamic tag lands, so a class-only rule loses to it.
o.window({ class = "^(1[pP]assword|com\\.onepassword\\.OnePassword)$", tag = "floating-window" }, {
  center = true,
  size = "(monitor_w*0.4) (monitor_h*0.5)",
})
