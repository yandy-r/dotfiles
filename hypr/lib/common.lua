-- Shared Hyprland window rules and keybindings (dotfiles hypr/lib).
--
-- Loaded by both desktop configs so the rules and keys they share live once:
--   standalone (hypr/):         require("lib.common")       via the ~/.config/hypr dir link
--   Omarchy (omarchy/hypr/):    require("hypr.lib.common")  via the ~/.config/hypr/lib link
--
-- Only rules and keys that behave the same on both belong here. Anything tied
-- to one stack (CachyOS apps, fuzzel/waybar/wlogout, Omarchy menus, capture
-- tools, per-monitor workspace helpers) stays in that tree's own file.
--
-- On Omarchy the adapters go through Omarchy's helpers: o.rebind drops
-- Omarchy's default on the same chord before binding (plain hl.bind would fire
-- both), and o.window records floated apps for Omarchy's floating-workspace
-- mode. On standalone Hyprland they call hl.bind / hl.window_rule directly.
--
-- Rule syntax: https://wiki.hypr.land/Configuring/Basics/Window-Rules/

local M = {}

-- True under Omarchy's Lua config, where its `o` helper table is a global.
M.omarchy = type(o) == "table" and type(o.rebind) == "function" and type(o.window) == "function"

-- Adapters --------------------------------------------------------------------

-- Bind keys to a dispatcher (an hl.dsp value, a function, or a command string
-- from M.exec / M.launch).
function M.bind(keys, description, dispatcher)
	if M.omarchy then
		o.rebind(keys, description, dispatcher)
	else
		hl.bind(keys, dispatcher, { description = description })
	end
end

-- Run a shell command.
function M.exec(command)
	if M.omarchy then
		return command
	end
	return hl.dsp.exec_cmd(command)
end

-- Launch a GUI app (Omarchy launches it as its own app unit).
function M.launch(command)
	if M.omarchy then
		return { launch = command }
	end
	return hl.dsp.exec_cmd(command)
end

-- Whether a command is installed. Omarchy checks PATH; standalone keeps its
-- historical behavior of binding unconditionally.
function M.has(command)
	if M.omarchy and type(o.cmd_present) == "function" then
		return o.cmd_present(command)
	end
	return true
end

-- Apply a window rule to windows whose class matches the regex `class`.
-- `rules` is a fresh table of rule fields; `name` is used on standalone only.
function M.window(class, rules)
	if M.omarchy then
		rules.name = nil
		o.window(class, rules)
	else
		rules.match = { class = class }
		hl.window_rule(rules)
	end
end

-- Float a window, centered, sized as a fraction of the monitor.
function M.float_sized(name, class, width, height)
	M.window(class, {
		name = "float-" .. name,
		float = true,
		center = true,
		size = "(monitor_w*" .. width .. ") (monitor_h*" .. height .. ")",
	})
end

-- Swap tiled windows, or reorder group tabs when the active window is grouped.
function M.swap_or_reorder(direction, forward)
	return function()
		local window = hl.get_active_window()
		if window and window.group then
			hl.dispatch(hl.dsp.group.move_window({ forward = forward }))
			return
		end

		hl.dispatch(hl.dsp.window.swap({ direction = direction }))
	end
end

-- Window rules ----------------------------------------------------------------

-- { name, class regex, width fraction, height fraction }
M.floats = {
	{ "dolphin", ".*dolphin.*", 0.492, 0.492 },
	{ "nautilus", "org.gnome.Nautilus", 0.492, 0.492 },
	{ "folio", "^folio$", 0.492, 0.492 },
	{ "gedit", "org.gnome.gedit", 0.4, 0.65 },
	{ "qalculate", "^qalculate-gtk$", 0.3, 0.5 },
	{ "satty", "com.gabm.satty", 0.75, 0.75 },
	{ "simplenote", "Simplenote", 0.4, 0.5 },
	{ "securecrt", "(?i)securecrt", 0.6, 0.7 },
	{ "artcraft-launcher", "^ai\\.storyteller\\.artcraft-launcher$", 0.5, 0.5 },
	{ "ghostty", "^com\\.mitchellh\\.ghostty$", 0.41, 0.77 },
	{ "obsidian", "^md\\.obsidian\\.Obsidian$", 0.43, 0.87 },
}

function M.apply_floats()
	for _, f in ipairs(M.floats) do
		M.float_sized(f[1], f[2], f[3], f[4])
	end
end

-- The monitor the coding and chat apps belong on when it is plugged in.
local MAIN_MONITOR = "DP-3"

-- { name, class regex, workspace 1-10, preferred monitor }
-- Applied once, when a window opens, and the view follows it there.
--
-- Omarchy numbers workspaces per monitor (1-10 on the first, 11-20 on the
-- next). With a preferred monitor plugged in, the workspace is that monitor's
-- own (3 is 13 on the second one); without it, or on standalone Hyprland, it
-- is the plain number.
M.workspaces = {
	-- 1: web
	{ "chrome", "^google-chrome$", 1 },
	-- 2: terminal
	{ "herdr", "^herdr-app$", 2 },
	-- 3: coding agents
	{ "t3code", "^com\\.t3tools\\.T3Code$", 3, MAIN_MONITOR },
	{ "orca", "^orca-ide$", 3, MAIN_MONITOR },
	{ "claude", "^com\\.anthropic\\.Claude$", 3, MAIN_MONITOR },
	-- 4: chat
	{ "slack", "^slack$", 4, MAIN_MONITOR },
	{ "discord", "^(discord|chrome-discord\\.com__.*)$", 4, MAIN_MONITOR }, -- native app, or Chrome web app
	{ "grok-bot", "^grok-bot$", 4, MAIN_MONITOR },
}

-- The global workspace number for a slot, and the monitor that owns it: the
-- preferred one when plugged in, else whichever owns the plain number. Without
-- the monitor, Hyprland creates a missing workspace on the focused one. Just
-- the plain number on standalone Hyprland, or while its monitor is unplugged.
local function workspace_target(slot, preferred)
	if not (M.omarchy and o.workspaces) then
		return slot
	end

	local owner = nil
	for _, monitor in ipairs(hl.get_monitors()) do
		if not monitor.is_mirror then
			local number = o.workspaces.workspace_id(monitor, slot)
			if monitor.name == preferred then
				return number, monitor.name
			elseif number == slot then
				owner = monitor.name
			end
		end
	end
	return slot, owner
end

function M.apply_workspaces()
	-- Setting a named rule again replaces it, so this can rerun on every
	-- monitor change. o.window isn't needed: it only records floats.
	local function sync()
		for _, w in ipairs(M.workspaces) do
			local number, monitor = workspace_target(w[3], w[4])
			hl.window_rule({
				name = "workspace-" .. w[1],
				match = { class = w[2] },
				workspace = tostring(number),
				monitor = monitor,
			})
		end
	end

	sync()

	if M.omarchy then
		hl.on("hyprland.start", sync)
		hl.on("monitor.added", sync)
		-- Hyprland still lists the monitor while it reports the removal.
		hl.on("monitor.removed", function()
			hl.timer(sync, { type = "oneshot", timeout = 50 })
		end)
	end
end

-- Keybindings -----------------------------------------------------------------

function M.apply_bindings()
	-- Core window actions.
	M.bind("SUPER + SHIFT + Q", "Force-kill window (SIGKILL)", hl.dsp.window.kill())
	M.bind("SUPER + V", "Toggle floating", hl.dsp.window.float({ action = "toggle" }))
	M.bind("SUPER + T", "Toggle split", hl.dsp.layout("togglesplit"))

	-- Vim-style focus.
	M.bind("SUPER + H", "Focus left", hl.dsp.focus({ direction = "l" }))
	M.bind("SUPER + L", "Focus right", hl.dsp.focus({ direction = "r" }))
	M.bind("SUPER + K", "Focus up", hl.dsp.focus({ direction = "u" }))
	M.bind("SUPER + J", "Focus down", hl.dsp.focus({ direction = "d" }))

	-- Swap windows; reorder tabs when the active window is grouped.
	for _, d in ipairs({
		{ "LEFT", "H", "l", false, "left" },
		{ "RIGHT", "L", "r", true, "right" },
		{ "UP", "K", "u", false, "up" },
		{ "DOWN", "J", "d", true, "down" },
	}) do
		local arrow, vim, dir, forward, label = d[1], d[2], d[3], d[4], d[5]
		M.bind("SUPER + SHIFT + " .. arrow, "Swap/group-tab " .. label, M.swap_or_reorder(dir, forward))
		M.bind("SUPER + SHIFT + " .. vim, "Swap/group-tab " .. label, M.swap_or_reorder(dir, forward))
	end

	-- Groups.
	M.bind("SUPER + ALT + H", "Move into group left", hl.dsp.window.move({ into_group = "l" }))
	M.bind("SUPER + ALT + L", "Move into group right", hl.dsp.window.move({ into_group = "r" }))
	M.bind("SUPER + ALT + K", "Move into group up", hl.dsp.window.move({ into_group = "u" }))
	M.bind("SUPER + ALT + J", "Move into group down", hl.dsp.window.move({ into_group = "d" }))
	M.bind("SUPER + CTRL + G", "Lock group", hl.dsp.group.lock({ action = "toggle" }))
	M.bind("SUPER + SHIFT + bracketleft", "Cycle group tab left", hl.dsp.group.prev())
	M.bind("SUPER + SHIFT + bracketright", "Cycle group tab right", hl.dsp.group.next())
	-- Group tab N by physical key (code:10 is the 1 key), as Omarchy binds it.
	for index = 1, 9 do
		M.bind(
			"SUPER + ALT + code:" .. tostring(index + 9),
			"Switch to group window " .. index,
			hl.dsp.group.active({ index = index })
		)
	end

	-- Apps.
	if M.has("espanso") then
		-- espanso's own search_shortcut is off; see espanso/config/default.yml.
		M.bind("SUPER + CTRL + ALT + SPACE", "Espanso search", M.exec("espanso cmd search"))
	end
	if M.has("cursor") then
		M.bind("SUPER + SHIFT + C", "Grok Build editor", M.launch("cursor"))
	end
end

return M
