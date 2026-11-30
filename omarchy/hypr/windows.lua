-- Personal window rules on top of Omarchy's (dotfiles omarchy/hypr).
-- Omarchy already floats 1Password, Nautilus previews, portal dialogs,
-- omacalc and TUI.float terminals, so only the extra apps are added here.
-- Rule syntax: https://wiki.hypr.land/Configuring/Basics/Window-Rules/

-- Floats shared with the standalone config (dolphin, nautilus, gedit,
-- qalculate, satty, simplenote, securecrt) live in hypr/lib/common.lua.
require("hypr.lib.common").apply_floats()
