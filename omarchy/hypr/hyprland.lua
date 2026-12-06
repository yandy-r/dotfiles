-- Learn how to configure Hyprland: https://wiki.hypr.land/Configuring/Start/
--
-- Repo-owned Omarchy root (dotfiles omarchy/hypr). It mirrors Omarchy's stock
-- $OMARCHY_PATH/config/hypr/hyprland.lua, then loads two extra repo
-- modules (hypr.envs, hypr.windows). Keep it in step with the stock template
-- when Omarchy changes it: `bash omarchy/verify.sh` reports any drift.

-- Omarchy's bootstrap keeps path setup out of this user config.
dofile((os.getenv("OMARCHY_PATH") or "/usr/share/omarchy") .. "/default/hypr/bootstrap.lua")

-- Disable all Omarchy default bindings. Add your own in hypr/bindings.lua.
-- omarchy_default_bindings = false
--
-- Or disable only bindings for Omarchy's preinstalled apps/web apps while
-- keeping core window-manager bindings:
-- omarchy_preinstalled_bindings = false

-- Load Omarchy defaults.
-- Your own gestures replace Omarchy's defaults.
omarchy_default_gestures = false

require("default.hypr.omarchy")

-- Put your personal overrides in these files. They're loaded after Omarchy's
-- defaults so package updates can improve the defaults without rewriting your
-- ~/.config/hypr files.
require("hypr.monitors")
require("hypr.input")
require("hypr.envs")
require("hypr.bindings")
require("hypr.looknfeel")
require("hypr.windows")
require("hypr.autostart")

-- Toggle config flags dynamically.
require("default.hypr.toggles")
