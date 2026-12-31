-- Additions to LazyVim's dap.core extra: UI layout and extra keymaps only.
-- Do not set `config` on nvim-dap here: it replaces dap.core's, which sets up
-- mason-nvim-dap, the signs and launch.json parsing. JavaScript/TypeScript
-- adapters and configurations come from the lang.typescript extra.

return {
  {
    "rcarriga/nvim-dap-ui",
    opts = {
      layouts = {
        {
          elements = {
            { id = "scopes", size = 0.35 },
            { id = "breakpoints", size = 0.15 },
            { id = "stacks", size = 0.25 },
            { id = "watches", size = 0.25 },
          },
          position = "left",
          size = 50,
        },
        {
          elements = {
            { id = "repl", size = 0.5 },
            { id = "console", size = 0.5 },
          },
          position = "bottom",
          size = 12,
        },
      },
      floating = {
        max_height = 0.8,
        max_width = 0.8,
        border = "rounded",
      },
      icons = {
        expanded = "▾",
        collapsed = "▸",
        current_frame = "→",
      },
    },
    -- stylua: ignore
    keys = {
      { "<leader>dE", function() require("dapui").eval(vim.fn.input("Expression: ")) end, desc = "Eval Input Expression" },
      { "<leader>df", function() require("dapui").float_element(nil, { enter = true }) end, desc = "Float Element" },
    },
  },

  {
    "theHamsta/nvim-dap-virtual-text",
    lazy = true, -- a top-level spec would otherwise load it, and nvim-dap, at startup
    opts = { virt_text_pos = "eol" },
  },

  {
    "mfussenegger/nvim-dap",
    -- stylua: ignore
    keys = {
      { "<leader>dL", function() require("dap").list_breakpoints() vim.cmd("copen") end, desc = "List Breakpoints" },
      { "<leader>dm", function() require("dap").set_breakpoint(nil, nil, vim.fn.input("Log point message: ")) end, desc = "Log Point" },
      { "<leader>dR", function() require("dap").restart() end, desc = "Restart" },
      { "<leader>dS", function() local w = require("dap.ui.widgets") w.centered_float(w.scopes) end, desc = "Scopes (Float)" },
      { "<leader>dx", function() require("dap").clear_breakpoints() end, desc = "Clear All Breakpoints" },

      -- IDE-style function keys
      { "<F5>", function() require("dap").continue() end, desc = "Debug: Continue" },
      { "<S-F5>", function() require("dap").terminate() end, desc = "Debug: Stop" },
      { "<F9>", function() require("dap").toggle_breakpoint() end, desc = "Debug: Toggle Breakpoint" },
      { "<F10>", function() require("dap").step_over() end, desc = "Debug: Step Over" },
      { "<F11>", function() require("dap").step_into() end, desc = "Debug: Step Into" },
      { "<S-F11>", function() require("dap").step_out() end, desc = "Debug: Step Out" },
    },
  },
}
