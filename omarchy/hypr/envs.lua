-- Personal session environment on top of Omarchy's defaults (dotfiles
-- omarchy/hypr). Omarchy already sets cursor size, Wayland toolkit hints,
-- NVIDIA variables (default/hypr/nvidia.lua) and the input method, so none of
-- those are repeated here.

-- Dropbox-backed capture folders: when ~/.config/env/dropbox_dir names a
-- folder, Omarchy's screenshot and screen-recording tools save into
-- <dropbox>/Screenshots and <dropbox>/Recordings. Without the file, Omarchy's
-- defaults (XDG Pictures/Videos) apply.
local function read_dropbox_dir()
  local base = os.getenv("XDG_CONFIG_HOME")
  if not base or base == "" then
    base = (os.getenv("HOME") or "") .. "/.config"
  end

  local file = io.open(base .. "/env/dropbox_dir", "r")
  if not file then
    return nil
  end

  local line = file:read("l")
  file:close()
  if not line then
    return nil
  end

  line = line:gsub("\r$", "")
  return line ~= "" and line or nil
end

local dropbox_dir = read_dropbox_dir()
if dropbox_dir then
  hl.env("DROPBOX_DIR", dropbox_dir)
  hl.env("OMARCHY_SCREENSHOT_DIR", dropbox_dir .. "/Screenshots")
  hl.env("OMARCHY_SCREENRECORD_DIR", dropbox_dir .. "/Recordings")
end

return { dropbox_dir = dropbox_dir }
