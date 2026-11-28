-- Personal input overrides on top of Omarchy's defaults (dotfiles omarchy/hypr).
-- Only values that differ from Omarchy are set; everything else (keyboard
-- layout from vconsole, per-terminal touchpad scroll speeds) stays Omarchy's.
-- See https://wiki.hypr.land/Configuring/Basics/Variables/#input
-- Caps Lock is Compose (Omarchy default: Shift+Caps). Keep every other option
-- Omarchy computed, e.g. grp:alts_toggle for non-Latin vconsole layouts, and
-- swap only the compose option.
local function kb_options()
  local options = { "compose:caps" }
  local current = hl.get_config("input.kb_options")
  if type(current) == "string" then
    for option in current:gmatch("[^,]+") do
      if not option:find("compose", 1, true) then
        options[#options + 1] = option
      end
    end
  end
  return table.concat(options, ",")
end

hl.config({
  input = {
    kb_options = kb_options(),

    repeat_rate = 40,
    repeat_delay = 600,
    numlock_by_default = true,

    natural_scroll = true,

    touchpad = {
      natural_scroll = true,
      clickfinger_behavior = true,
      scroll_factor = 0.4,
    },
  },
})

-- Swipe 3 fingers horizontally to change workspace.
hl.gesture({ fingers = 3, direction = "horizontal", action = "workspace" })
