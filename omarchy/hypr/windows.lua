-- Personal window rules on top of Omarchy's (dotfiles omarchy/hypr).
-- Omarchy already floats 1Password, Nautilus previews, portal dialogs,
-- omacalc and TUI.float terminals, so only the extra apps are listed here.
-- Rule syntax: https://wiki.hypr.land/Configuring/Basics/Window-Rules/

local function float_sized(class, width, height)
  o.window(class, {
    float = true,
    center = true,
    size = "(monitor_w*" .. width .. ") (monitor_h*" .. height .. ")",
  })
end

float_sized("org.gnome.Nautilus", 0.492, 0.492)
float_sized(".*dolphin.*", 0.492, 0.492)
float_sized("org.gnome.gedit", 0.4, 0.65)
float_sized("^qalculate-gtk$", 0.3, 0.5)
float_sized("com.gabm.satty", 0.75, 0.75)
float_sized("Simplenote", 0.4, 0.5)
float_sized("(?i)securecrt", 0.6, 0.7)
