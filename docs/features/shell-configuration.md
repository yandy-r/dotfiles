# Shell Configuration Guide

This guide covers how to use the dotfiles shell configuration with both bash and zsh, including feature parity between shells, customization options, and prompt configuration.

## Overview

The dotfiles repository provides a unified cross-platform shell configuration system that works identically in both bash and zsh. Both shells load the same common configuration files, ensuring consistent behavior regardless of which shell you use.

## Shell Initialization Flow

When you start a new shell session, the following files are loaded in order:

```
bash/bashrc (bash) OR zsh/zshrc (zsh)
    |
    +-- ble.sh --attach=none  (bash only, when installed; see below)
    +-- common/platform.sh    (OS/architecture detection)
    +-- common/cached-eval.sh (_cached_eval: cached tool init output)
    +-- common/exports.sh     (environment variables)
    +-- common/paths.sh       (PATH construction)
    +-- common/aliases.sh     (command shortcuts)
    +-- common/functions.sh   (utility functions)
    +-- common/tools.sh       (tool setup and detection)
    +-- common/local.sh
    +-- ble-attach            (bash only, last line, when ble.sh was loaded)
```

### Cached Tool Initialization

zoxide, atuin, starship, direnv, thefuck, carapace and fzf are normally
initialized with `eval "$(tool init <shell>)"` (or equivalent), which forks the
tool on every shell start.
The rc files and common modules call `_cached_eval` (`common/cached-eval.sh`)
instead: the init output is written once to

```
${XDG_CACHE_HOME:-~/.cache}/dotfiles/eval/<tool>.<zsh|bash>
```

(directory mode 700) and sourced from there on later starts. The first line of
each file records the shell, the resolved binary, the full command line and the
inode, size and mtime of the binary — plus any `--dep` files (such as
`${ATUIN_CONFIG_DIR:-~/.config/atuin}/config.toml` for atuin,
`${XDG_CONFIG_HOME:-~/.config}/thefuck/settings.py` for thefuck, and carapace's
specs/choices) and `--key` inputs. Any change (an upgrade, a
reinstall, a config edit) regenerates that one file on the next start. A
failing or silent init command is never cached, and a cache file not owned by
you is never sourced. `mise activate` stays an uncached `eval`: its output
embeds the current `$PATH`.

| Control                       | Effect                                                    |
| ----------------------------- | --------------------------------------------------------- |
| `DOTFILES_NO_EVAL_CACHE=1`    | Bypass the cache: every start runs `eval "$(tool init)"`  |
| `dotfiles_clear_eval_cache`   | Delete every cached init file (regenerated on next start) |

Clear the cache after changing an environment variable that alters a tool's init
output (for example `_ZO_*` for zoxide), since only files are tracked.

### Single compinit (zsh)

zsh runs `compinit` exactly once, in `common/completions.sh`, after
`common/paths.sh:setup_fpath` has put every completion directory on `fpath`:
Homebrew, `$DOTFILES_ROOT/zsh/completions` (repo-owned `_op`, `_bws`, …),
`~/.zfunc`, `~/.docker/completions` and `~/.grok/completions/zsh`. When an
installer appends `fpath=(… $fpath)` and `compinit` to `~/.zshrc`, move the
directory into `setup_fpath` (guarded with `[[ -d ]]`) and drop the `compinit`:
each extra call costs ~150ms and rewrites `~/.zcompdump`.

Debian/Ubuntu's `/etc/zsh/zshrc` runs its own `compinit` (default `fpath`)
before `~/.zshrc`. When that has happened, the dotfiles re-run `compinit` once
with their full `fpath` into a separate dump,
`${ZDOTDIR:-$HOME}/.zcompdump-dotfiles`, so neither dump is rebuilt on an
unchanged startup. To skip the system call entirely, add
`skip_global_compinit=1` to your own `~/.zshenv` (the dotfiles do not manage
that file); the dotfiles then run the only `compinit`, into `~/.zcompdump`.

## Choosing Between Bash and Zsh

Both shells are fully supported with equivalent features. Choose based on your preference:

| Feature             | Bash          | Zsh                    |
| ------------------- | ------------- | ---------------------- |
| Vi Mode             | Yes           | Yes                    |
| Modern Keybindings  | Yes           | Yes                    |
| Starship Prompt     | Yes           | Yes                    |
| Tab Completion      | Yes           | Yes (enhanced styling) |
| Autosuggestions     | ble.sh; bash-it if present | zsh-autosuggestions     |
| Syntax Highlighting | ble.sh when loaded         | zsh-syntax-highlighting |
| Globstar (`**`)     | Yes (bash 4+) | Yes                    |
| Auto-cd             | Yes (bash 4+) | Yes                    |

### Setting Your Default Shell

```bash
# Check current shell
echo $SHELL

# Change to zsh (recommended for macOS)
chsh -s /bin/zsh

# Change to bash (use Homebrew's modern bash on macOS)
chsh -s /opt/homebrew/bin/bash  # Apple Silicon
chsh -s /usr/local/bin/bash      # Intel Mac
```

## Feature Parity Between Shells

### Vi Mode

Both shells are configured with vi mode for efficient command-line editing:

```bash
# Both shells support:
# - Press 'Escape' or 'jj' to enter normal mode
# - 'i' to enter insert mode
# - 'h', 'l', 'w', 'b' for navigation
# - 'dd', 'yy', 'p' for editing
# - '/' for reverse search in normal mode
```

**Configuration location:**

- Bash: `bash/bashrc` (`set -o vi` and the `jj` binding). When ble.sh is loaded, `blesh/init.sh` replaces the bottom-line mode indicator with a pill in the prompt.
- Zsh: `zsh/zshrc` (`bindkey -v` before shared tools bind keys)

### ble.sh (bash)

The `dev` intent installs ble.sh with `bin/install-blesh.sh`. A headless
`dotf apply` includes that intent. The installer copies the nightly tree to
`${XDG_DATA_HOME:-~/.local/share}/blesh` (sha256 checked when the release
digest can be read) and does not run `ble.sh --install`.

Interactive bash sources `ble.sh --attach=none` before the common modules when
that file exists, `DOTFILES_NO_BLESH` is unset, `TERM` is not `dumb`, and both
stdin and stdout are ttys. `ble-attach` is the last line of `bash/bashrc`,
after `common/local.sh`.

`dotf link` links `blesh/` to `~/.config/blesh`. ble.sh loads `init.sh` there.
The vi-mode pill is inserted into `PS1` before the last newline (or prepended
when `PS1` is one line). Enter is bound to `accept-line syntax` in ble's
`vi_imap` and `vi_nmap` keymaps, so a complete command runs and an incomplete
one (open quote, trailing `\`, `&&`, or `|`) inserts a newline. `C-j` in
`vi_imap` inserts a newline. If `~/.bash_it/bash_it.sh` exists,
`common/tools.sh` still sources it. This repo loads no separate bash
syntax-highlighting plugin; ble.sh supplies that when it is loaded. The zsh
autosuggestion and syntax-highlighting plugins are unchanged.

### Enhanced Keybindings

| Key          | Action                               | Shell        |
| ------------ | ------------------------------------ | ------------ |
| `jj`         | Exit insert mode (vi mode)           | Bash and Zsh |
| `Ctrl+A`     | Beginning of line (vi insert mode)   | Zsh          |
| `Ctrl+E`     | End of line (vi insert mode)         | Zsh          |
| `Up Arrow`   | Prefix history search backward       | Bash         |
| `Down Arrow` | Prefix history search forward        | Bash         |
| `Tab`        | Completion with menu                 | Bash and Zsh |

### History Settings

History is configured in `common/exports.sh`; sizes differ per shell (see
[History Configuration](../reference/environment-variables.md#history-configuration)).

Zsh-specific enhancements:

- Extended history with timestamps
- Share history between sessions
- Immediate history append

## Starship Prompt

Both shells use Starship as the primary prompt, configured in `starship.toml`:

### Prompt Segments

The prompt displays (left to right):

1. **OS icon** - macOS/Linux/Ubuntu indicator
2. **Username@hostname** - Current user and machine
3. **Directory** - Current path (truncated to 3 levels)
4. **Git status** - Branch, staged, modified, stashed
5. **Language versions** - Node.js, Python, Go, Rust (when relevant)
6. **Cloud context** - Kubernetes, Docker (when relevant)

### Color Theme

The prompt uses the Catppuccin Mocha color palette for a consistent, modern look.

### Customizing Starship

Edit `~/.config/dotfiles/starship.toml` to customize:

```toml
# Example: Disable Kubernetes context
[kubernetes]
disabled = true

# Example: Change directory truncation
[directory]
truncation_length = 5
```

Reload your shell to apply changes:

```bash
exec $SHELL -l
```

### Fallback Prompt (Bash Only)

If Starship is unavailable, bash falls back to a custom prompt defined in `bash/prompt.sh`:

- Shows user@host and current directory
- Git integration (branch name and status indicators)
- Exit code indicator for failed commands

Git branch, status, and virtualenv text are stored in variables the prompt
references, so characters such as backticks or `$(...)` in a branch name are
shown literally.

### Terminal title (bash)

On `xterm`, `rxvt`, and `screen` terminals, bash sets the title to
`$USER@$HOSTNAME: $PWD` on every prompt. The same function runs with Starship
and with the fallback prompt.

## Shell-Specific Settings

### Bash-Specific Options

Located in `bash/bashrc`:

```bash
shopt -s histappend    # Append to history
shopt -s checkwinsize  # Update terminal size
shopt -s cdspell       # Auto-correct cd typos
shopt -s dotglob       # Include dotfiles in globs
shopt -s extglob       # Extended pattern matching
shopt -s nocaseglob    # Case-insensitive globbing

# Bash 4+ features
shopt -s globstar      # Enable ** globbing
shopt -s dirspell      # Correct directory spelling
shopt -s autocd        # cd without typing cd
```

### Zsh-Specific Options

Located in `zsh/zshrc`:

```zsh
setopt AUTO_CD              # Change directory without cd
setopt EXTENDED_GLOB        # Extended globbing
setopt GLOB_DOTS            # Include dotfiles
setopt PROMPT_SUBST         # Parameter expansion in prompts
setopt EXTENDED_HISTORY     # Record timestamps
setopt SHARE_HISTORY        # Share between sessions
setopt HIST_VERIFY          # Verify before executing
```

## Adding Personal Customizations

**Important**: Do not modify the core dotfiles directly. Machine-local files
outside the repo are the place for per-host tweaks, secrets, and the snippets
installers like to append (`export PATH=...`, completion hooks) — put those
there instead of letting them land in the tracked rc files.

`common/local.sh` loads them. It is the last line of `zsh/zshrc`. `bash/bashrc`
sources it and then runs `ble-attach` when ble.sh was loaded, so local files
still win: a `paths.sh` entry ends up first on `PATH`, aliases and exports
override the shared defaults. In a bash login shell,
`bash/bash_profile` sources `~/.bashrc` first and then the legacy `~/.path` and
`~/.extra`, so those two still run after the hook and override it.

### Shared Overrides (Bash and Zsh)

Create any of these in `${XDG_CONFIG_HOME:-~/.config}/dotfiles.local/`:

| File | Use for |
|------|---------|
| `env.sh` | Environment variables (`export MY_VAR=...`) |
| `paths.sh` | PATH additions (`export PATH="$HOME/tools/bin:$PATH"`) |
| `aliases.sh` | Personal aliases and functions |
| `secrets.sh` | Secret exports you would rather keep out of `env.sh` |

They are plain shell sourced by both bash and zsh, so keep them POSIX-ish or
guard shell-specific lines with `[[ -n "$ZSH_VERSION" ]]` / `[[ -n "$BASH_VERSION" ]]`.

In zsh, `fpath` edits in any override file are picked up automatically: when
the hook sees `fpath` changed it re-runs `compinit -i` with its own dump file
(`${ZDOTDIR:-$HOME}/.zcompdump-local`), so a completion such as
`fpath=(~/my-completions $fpath)` works without calling `compinit` yourself.

### Secrets

`${XDG_CONFIG_HOME:-~/.config}/secrets/` holds credentials (keep it `chmod 700`):

- Raw token files, each containing only the token, are exported for both shells:

  | File | Variable |
  |------|----------|
  | `1password-service-account` | `OP_SERVICE_ACCOUNT_TOKEN` |
  | `gemini_api_key` | `GEMINI_API_KEY` |
  | `openai_api_key` | `OPENAI_API_KEY` |
  | `anthropic_api_key` | `ANTHROPIC_API_KEY` |

- Any `*.sh` file is sourced, in sorted order, for other secrets
  (`export GITHUB_TOKEN=...`).

### Load Order

Each step runs only when the file exists; missing files are silently skipped.

1. `dotfiles.local/env.sh`, `paths.sh`, `aliases.sh`, `secrets.sh`
2. Raw token files in `secrets/`
3. `secrets/*.sh` (sorted)
4. Legacy per-shell file: `~/.bashrc.local` (bash) or `~/.zshrc.local` (zsh)

**Permission guard**: a file is skipped with a one-line `dotfiles: skipping
<path> (...)` warning on stderr when it (following symlinks) is not owned by
you or is not a readable file, or when it or the directory holding it (or, for
a symlink, the directory holding its target) is world-writable, or
group-writable by a group other than your user-private group. A directory not
owned by you is also rejected. For example
`dotfiles: skipping /home/me/.config/secrets/x.sh (group/world-writable)`.

- On user-private-group systems (Ubuntu, Fedora: your primary group has your
  user name), files and directories created under the default `umask 002`
  (`664`/`775`) still load, since only you are in that group.
- Elsewhere (macOS `staff`, shared groups), any group write is rejected.
- The symlink-target directory is checked only where `realpath` exists (GNU
  coreutils, macOS 13+); otherwise only the directory holding the link is.

Recommended: `dotfiles.local/` and `secrets/` at `chmod 700`, files at `600`.
A normal `755` home directory is fine for the legacy `~/.*rc.local` files.

Files are sourced at top level, not inside a function, so `typeset`/`declare`
and zsh `setopt` in them behave exactly as if typed at the prompt.

### Per-Shell Customizations

The legacy files still work and load last, for settings that only make sense in
one shell:

```bash
# ~/.bashrc.local
shopt -s nocasematch
```

```zsh
# ~/.zshrc.local
setopt MENU_COMPLETE  # Auto-select first completion
```

Bash also still sources `~/.aliases` and `~/.bash_aliases` if present.

## Troubleshooting

### Slow Shell Startup

If your shell is slow to start:

1. **Profile startup time (zsh)**:

   ```zsh
   time zsh -i -c exit
   ```

2. **Profile startup time (bash)**:

   ```bash
   time bash -i -c exit
   ```

3. **Profile zsh in detail**: put `zmodload zsh/zprof` at the top of `~/.zshrc`,
   start a shell, run `zprof`.
   `compinit` should appear once; tool `init` commands should not appear at all
   on a warm start (see [Cached Tool Initialization](#cached-tool-initialization)).

4. **Check for heavy completions**:
   Completions for kubectl, docker, helm are lazy-loaded to improve startup time.

5. **Disable debug output**:

   ```bash
   unset DOTFILES_DEBUG
   ```

### Testing Configuration Changes

Test without committing changes:

```bash
# Test bash configuration
bash -l -c 'echo "Bash config loaded"'

# Test zsh configuration
zsh -l -c 'echo "Zsh config loaded"'

# Reload current shell
exec $SHELL -l
```

### Checking Platform Detection

```bash
# Show detected values
source ~/.config/dotfiles/common/platform.sh
echo "OS: $DOTFILES_OS"
echo "Arch: $DOTFILES_ARCH"
echo "Package Manager: $DOTFILES_PKG_MGR"
echo "Homebrew Path: $DOTFILES_HOMEBREW_PATH"
```

### Common Issues

**Problem**: Old bash version on macOS (bash 3.x)

**Solution**: Install modern bash via Homebrew:

```bash
brew install bash
# Add to allowed shells
sudo bash -c 'echo /opt/homebrew/bin/bash >> /etc/shells'
# Set as default
chsh -s /opt/homebrew/bin/bash
```

**Problem**: Aliases not working

**Solution**: Check if the underlying command exists:

```bash
# Check if eza is installed (required for ls aliases)
command -v eza

# Check if bat (or batcat on Debian/Ubuntu) is installed (required for bat/less aliases)
command -v bat || command -v batcat
```

**Problem**: Vi mode not working

**Solution**: Ensure proper shell options are set:

```bash
# Bash
set -o vi

# Zsh
bindkey -v
```

## See Also

- [Modern CLI Tools Guide](modern-tools.md) - Tool integrations and aliases
- [Completion System Guide](completions.md) - Tab completion configuration
- [Environment Management Guide](environment-management.md) - direnv and atuin setup
