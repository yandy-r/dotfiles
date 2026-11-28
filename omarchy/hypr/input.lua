-- Personal input overrides on top of Omarchy's defaults (dotfiles omarchy/hypr).
-- Only values that differ from Omarchy are set; everything else (keyboard
-- layout from vconsole, per-terminal touchpad scroll speeds) stays Omarchy's.
-- See https://wiki.hypr.land/Configuring/Basics/Variables/#input
hl.config({
  input = {
    -- Caps Lock is Compose (Omarchy default: Shift+Caps).
    kb_options = "compose:caps",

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
