# dotfiles — Agent Rules

The canonical agent rules for this repository live in [`CLAUDE.md`](CLAUDE.md). Read that file. This file only carries notes for agent runtimes that default to `AGENTS.md` (Cursor, Windsurf, OpenAI Codex, etc.). Do not duplicate `CLAUDE.md` content here.

## Agent-runtime notes

- Dirty `graphify-out/` files are expected after hooks or incremental updates. Dirty graph files are not a reason to skip graphify; only skip it when the task is about stale or incorrect graph output, or the user says not to use it.
