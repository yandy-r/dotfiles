-- Extra autostart processes on top of Omarchy's (dotfiles omarchy/hypr).
-- Omarchy's shell already owns the bar, notifications, OSD, wallpaper, polkit
-- agent, portals and idle/lock, so nothing from the old waybar/mako/swayosd
-- stack starts here.

-- Re-export the Dropbox capture paths (hypr/envs.lua) to D-Bus-activated apps.
if require("hypr.envs").dropbox_dir then
  o.exec_on_start("dbus-update-activation-environment --systemd DROPBOX_DIR OMARCHY_SCREENSHOT_DIR OMARCHY_SCREENRECORD_DIR")
end

if o.cmd_present("dropbox") then
  o.launch_on_start("dropbox")
end
