-- Load ~/.config/hypr/hyprland.lua (Omarchy defaults + this overlay) against a
-- stub `hl` that records hl.bind / hl.unbind, then print the surviving binds as
-- "<mods>\t<key>\t<description>" lines. Used by bind-conflicts.py.
--
-- Usage: lua collect-binds.lua [path/to/hyprland.lua]

local root = arg[1] or ((os.getenv("HOME") or "") .. "/.config/hypr/hyprland.lua")

-- Any field of a stub is another callable stub, so dispatcher builders such as
-- hl.dsp.window.move({...}) and handles returned by hl.bind() all work.
local function stub()
  return setmetatable({}, {
    __index = function(t, k)
      local child = stub()
      rawset(t, k, child)
      return child
    end,
    -- Dispatchers are opaque values: no auto-fields, or o.bind would read
    -- them as { omarchy = ... } option tables.
    __call = function() return {} end,
  })
end

local binds = {}

-- Parse "SUPER + SHIFT + code:21" into a canonical, order-independent chord.
local function chord(keys)
  local parts = {}
  for part in tostring(keys):gmatch("[^+]+") do
    parts[#parts + 1] = part:match("^%s*(.-)%s*$")
  end
  local key = table.remove(parts)
  local mods = {}
  for _, m in ipairs(parts) do mods[#mods + 1] = m:upper() end
  table.sort(mods)
  return table.concat(mods, " "), key
end

hl = stub()
hl.bind = function(keys, _, opts)
  local mods, key = chord(keys)
  opts = type(opts) == "table" and opts or {}
  binds[#binds + 1] = {
    mods = mods, key = key, desc = opts.description or "",
    release = opts.release and true or false, mouse = opts.mouse and true or false,
  }
  return stub()
end
hl.unbind = function(keys)
  local mods, key = chord(keys)
  for i = #binds, 1, -1 do
    if binds[i].mods == mods and binds[i].key:lower() == key:lower() then table.remove(binds, i) end
  end
end
hl.get_active_window = function() return nil end
hl.get_config = function() return nil end

dofile(root)

for _, b in ipairs(binds) do
  if not b.mouse and not b.release then
    io.write(b.mods, "\t", b.key, "\t", b.desc, "\n")
  end
end
