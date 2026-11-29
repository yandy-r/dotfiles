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


-- Prefer the AMD eGPU (Radeon) over the built-in NVIDIA GPU when it's attached.
-- NVIDIA is the boot GPU, so Omarchy's nvidia.lua forces NVIDIA's GLX and
-- VA-API drivers session-wide; override that here. Card numbers can change
-- between boots, so they're looked up from sysfs rather than hard-coded. When
-- the eGPU is unplugged nothing below applies and Omarchy's defaults stand.
local function find_gpus()
  local ok, pipe = pcall(io.popen, [[for d in /sys/class/drm/card*; do n=${d##*/}; case $n in *-*) continue;; esac; printf '%s %s %s\n' "$n" "$(cat "$d/device/vendor")" "$(cat "$d/device/device")"; done 2>/dev/null]])
  if not ok or not pipe then
    return {}
  end
  local gpus = {}
  for line in pipe:lines() do
    local card, vendor, device = line:match("^(card%d+) 0x(%x+) 0x(%x+)$")
    if card then
      gpus[vendor] = { card = card, id = vendor .. ":" .. device }
    end
  end
  pipe:close()
  return gpus
end

local gpus = find_gpus()
local amd, nvidia = gpus["1002"], gpus["10de"]
if amd then
  -- Compositor renders on AMD first; NVIDIA still drives its own monitor.
  local devices = "/dev/dri/" .. amd.card
  if nvidia then
    devices = devices .. ":/dev/dri/" .. nvidia.card
  end
  hl.env("AQ_DRM_DEVICES", devices)

  -- OpenGL and video decode on AMD (Mesa) instead of NVIDIA.
  hl.env("__GLX_VENDOR_LIBRARY_NAME", "mesa")
  hl.env("LIBVA_DRIVER_NAME", "radeonsi")

  -- Vulkan (native games, Proton/DXVK/VKD3D) picks the AMD GPU first.
  hl.env("MESA_VK_DEVICE_SELECT", amd.id)
end

return { dropbox_dir = dropbox_dir }
