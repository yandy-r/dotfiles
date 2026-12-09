-- Repo-owned Hyprland configuration graph (Hyprland 0.55+ Lua root).
-- Hyprland 0.55+ loads this file as the compositor root config.

require("monitors")
require("input")
require("bindings")
require("envs")
require("looknfeel")
require("windows")
require("autostart")

-- The root Hypr config owns monitor-auto-switch startup hook inclusion.
-- A bare exec_cmd runs at startup and again on every config reload.
hl.exec_cmd("/etc/acpi/check-lid-on-startup.sh")
