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
