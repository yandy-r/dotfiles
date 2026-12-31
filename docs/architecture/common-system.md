# Common Configuration System

This document provides a detailed breakdown of the `common/` directory, which contains the shared configuration system used by both bash and zsh across all supported platforms.

## Directory Structure

```
common/
  platform.sh         # Platform detection engine
  cached-eval.sh      # Cached tool init output
  exports.sh          # Environment variables
  paths.sh            # PATH management
  aliases.sh          # Shell aliases
  functions.sh        # Utility functions
  tools.sh            # Tool detection and setup
  completions.sh      # Shell completion system
  lazy-completions.sh # Lazy-loaded completions
  macos/
    aliases.sh        # macOS-specific aliases
    functions.sh      # macOS-specific functions
  linux/
    aliases.sh        # Linux-specific aliases
```

## Module Dependency Graph

```mermaid
graph TD
    PLATFORM["platform.sh"]
    EXPORTS["exports.sh"]
    PATHS["paths.sh"]
    ALIASES["aliases.sh"]
    FUNCTIONS["functions.sh"]
    TOOLS["tools.sh"]
    COMPLETIONS["completions.sh"]
    LAZY["lazy-completions.sh"]

    PLATFORM --> EXPORTS
    PLATFORM --> PATHS
    PLATFORM --> ALIASES
    PLATFORM --> FUNCTIONS
    PLATFORM --> TOOLS
    PLATFORM --> COMPLETIONS

    EXPORTS --> PATHS
    PATHS --> TOOLS
    TOOLS --> COMPLETIONS
    TOOLS --> LAZY
```

## Load Order

Modules are sourced in a specific order to ensure dependencies are available:

1. **platform.sh** - Must be first (provides detection functions)
2. **cached-eval.sh** - Defines `_cached_eval` for later modules
3. **exports.sh** - Sets environment variables used by other modules
4. **paths.sh** - Configures PATH (depends on platform detection)
5. **aliases.sh** - Defines aliases (uses `has_command` from platform.sh)
6. **functions.sh** - Defines functions (uses platform detection)
7. **tools.sh** - Sets up tools (orchestrates completions and lazy loading)

## Module Details

### platform.sh - Platform Detection Engine

**Purpose**: Detects the operating system, architecture, package manager, and provides utility functions for platform-conditional logic.

**Key Functions**:

| Function                   | Description                     | Returns                                             |
| -------------------------- | ------------------------------- | --------------------------------------------------- |
| `detect_os()`              | Detects operating system        | `macos`, `debian`, `redhat`, `arch`, `suse`, `linux`, `wsl`, `windows`, `unknown` |
| `detect_arch()`            | Detects CPU architecture        | `x86_64`, `arm64`, `arm` (or raw `uname -m`)                                      |
| `detect_container()`       | Detects container environment   | `docker`, `kubernetes`, `wsl`, `none`                                             |
| `detect_package_manager()` | Detects package manager         | `homebrew`, `apt`, `dnf`, `yum`, `pacman`, `zypper`, `unknown`                    |
| `get_homebrew_path()`      | Gets Homebrew installation path | Path string                                         |
| `has_command()`            | Checks if command exists        | 0 (true) or 1 (false)                               |
| `is_macos()`               | Checks if running on macOS      | 0 or 1                                              |
| `is_linux()`               | Checks if running on Linux      | 0 or 1                                              |
| `is_wsl()`                 | Checks if running in WSL        | 0 or 1                                              |
| `is_ssh()`                 | Checks if connected via SSH     | 0 or 1                                              |

**Exported Variables**:

```bash
DOTFILES_OS          # Operating system identifier
DOTFILES_ARCH        # CPU architecture
DOTFILES_CONTAINER   # Container environment type
DOTFILES_PKG_MGR     # Package manager
DOTFILES_HOMEBREW_PATH  # Homebrew installation path
DOTFILES_COPY_CMD    # Clipboard copy command
DOTFILES_PASTE_CMD   # Clipboard paste command
DOTFILES_OPEN_CMD    # File/URL open command
```

**Auto-Initialization**: Runs `setup_platform_env()` automatically when sourced unless `DOTFILES_NO_AUTO_SETUP` is set.

---

### exports.sh - Environment Variables

**Purpose**: Sets up environment variables for XDG directories, editors, pagers, development tools, cloud providers, and privacy settings.

**Key Sections**:

| Section                 | Purpose                           |
| ----------------------- | --------------------------------- |
| Core Environment        | XDG Base Directory Specification  |
| Editor Configuration    | EDITOR, VISUAL, GIT_EDITOR        |
| Pager Configuration     | PAGER, MANPAGER, LESS options     |
| Terminal Configuration  | TERM, colors, WezTerm theme       |
| History Configuration   | Shell-specific history settings   |
| Language and Locale     | UTF-8 locale settings             |
| Development Environment | Go, Rust, Python, Node.js paths   |
| Cloud Provider Config   | AWS, GCP, Azure settings          |
| Kubernetes Config       | KUBECONFIG, KREW_ROOT, Helm paths |
| Security and Privacy    | Telemetry opt-outs, GPG TTY       |
| Tool-Specific Config    | FZF, ripgrep, bat, eza options    |

**Platform-Specific Exports**:

The module includes a `case "$DOTFILES_OS"` statement for OS-family settings, followed by a separate `is_wsl` block that layers WSL exports on top of the distro's Linux-family exports:

- **macOS**: Homebrew variables, Java home, compiler flags
- **Debian/Ubuntu**: DEBIAN_FRONTEND, Java home
- **RedHat/Fedora**: Java home
- **Arch**: Java home
- **WSL** (`is_wsl`): Windows interop (`WSLENV`), timezone fix (`/etc/timezone`)

---

### paths.sh - PATH Management

**Purpose**: Builds and manages the PATH variable with platform-aware ordering and deduplication.

**Key Functions**:

| Function                    | Description                                       |
| --------------------------- | ------------------------------------------------- |
| `prepend_path()`            | Add directory to start of PATH                    |
| `append_path()`             | Add directory to end of PATH                      |
| `remove_from_path()`        | Remove directory from PATH                        |
| `force_path_front()`        | Force directory to front (remove first if exists) |
| `fix_homebrew_path_order()` | Fix PATH order after macOS path_helper            |
| `setup_homebrew_paths()`    | Configure Homebrew-related paths                  |
| `setup_system_paths()`      | Configure system paths                            |
| `setup_user_paths()`        | Configure user bin directories                    |
| `setup_dev_tools_paths()`   | Configure development tool paths                  |
| `cleanup_path()`            | Remove duplicate PATH entries                     |

**Platform-Aware PATH Ordering**:

```mermaid
graph LR
    subgraph "macOS PATH Order"
        M1["Homebrew"] --> M2["User Paths"] --> M3["System Paths"]
    end

    subgraph "Linux PATH Order"
        L1["User Paths"] --> L2["System Paths"] --> L3["Homebrew"]
    end
```

- **macOS**: Homebrew paths come first (primary package manager for dev tools)
- **Linux**: System paths first (native packages take priority), Homebrew supplementary

**Language Environment Setup**:

Language environment variables (GOPATH, CARGO_HOME, PYTHONUSERBASE, ...) are
owned by `exports.sh`; `paths.sh` only edits PATH.

| Function               | Purpose                                   |
| ---------------------- | ----------------------------------------- |
| `setup_rust_env()`     | Source cargo/env                          |
| `setup_python_paths()` | Add the macOS per-version Python user bin |
| `setup_node_env()`     | npm global prefix when mise is absent     |

---

### aliases.sh - Shell Aliases

**Purpose**: Defines cross-platform shell aliases with smart fallbacks for modern tools.

**Key Categories**:

| Category        | Examples                                        |
| --------------- | ----------------------------------------------- |
| Navigation      | `..`, `...`, `~`, `-`, `dev`, `proj`            |
| File Operations | `ls`/`la`/`ll` (eza fallback), `mv`, `cp`, `rm` |
| Git             | `g`, `gs`, `ga`, `gc`, `gp`, `gl`, `groot`      |
| Docker          | `d`, `dc`, `dps`, `dcu`, `dcd`                  |
| Kubernetes      | `k`, `kg`, `kd`, `pods`, `svc`, `ns`            |
| Terraform       | `tf`, `tfi`, `tfp`, `tfa`                       |
| Tmux            | `tl`, `tks`, `tmr`, `td`                        |
| Network         | `myip`, `localip`, `ports`                      |
| Development     | `v`/`vi`/`vim`, `py`, `npi`, `nps`              |

**Smart Tool Detection**:

```bash
# Example: eza fallback to ls
if has_command eza; then
    alias ls="eza -lg --group-directories-first --color always --icons always"
else
    if is_macos; then
        alias ls="ls -G"
    else
        alias ls="ls --color=auto"
    fi
fi
```

**Platform-Specific Loading**:

At the end, the module sources the platform-specific aliases from each directory
`os_module_dirs()` prints (see
[Platform Detection](platform-detection.md#per-os-module-search-path--os_module_dirs)).

---

### functions.sh - Utility Functions

**Purpose**: Provides cross-platform utility functions for common operations.

**Key Function Categories**:

| Category           | Functions                                                                      |
| ------------------ | ------------------------------------------------------------------------------ |
| Directory/File Ops | `mkd`, `mkf`, `f`, `fd_dir`, `cdf`, `filesize`                                 |
| Archive Operations | `extract`, `archive`                                                           |
| Text Processing    | `json`, `urlencode`, `urldecode`, `b64encode`, `b64decode`                     |
| Network            | `httpcompression`, `httpstatus`, `httpheaders`, `portscan`, `myips`, `dig_all` |
| Git                | `git_log_github`, `gitclone`, `gitexport`, `gitclean`                          |
| Process Management | `killall_name`, `killport`, `whoisport`                                        |
| Development        | `serve`, `genpass`, `qr`                                                       |
| System Info        | `sysinfo`, `needreboot`                                                        |
| Docker             | `docker-clean`, `op-dc-up`, `op-dc-down`, `dsh`                                |
| Clipboard          | `clip`, `unclip`, `copypath`                                                   |
| Tmux               | `fix_tmux_path`, `tmux_session`, `ta`, `ts`, `tk`                              |

**Example Function (extract)**:

```bash
extract() {
    case "$1" in
        *.tar.bz2|*.tbz2) tar xjf "$fullpath" ;;
        *.tar.gz|*.tgz)   tar xzf "$fullpath" ;;
        *.tar.xz|*.txz)   tar Jxf "$fullpath" ;;
        *.zip)            unzip -q "$fullpath" ;;
        *.rar)            unrar x "$fullpath" ;;
        *.7z)             7z x "$fullpath" ;;
        # ... more formats
    esac
}
```

---

### tools.sh - Tool Detection and Setup

**Purpose**: Detects installed tools, configures version managers, and sets up shell enhancements.

**Key Functions**:

| Function                      | Purpose                            |
| ----------------------------- | ---------------------------------- |
| `tool_exists()`               | Check if tool is installed         |
| `tool_version()`              | Get tool version                   |
| `tool_health()`               | Check tool health status           |
| `setup_fzf()`                 | Configure FZF key bindings         |
| `setup_zoxide()`              | Initialize smart directory jumping |
| `setup_mise()`                | Initialize mise version manager    |
| `setup_modern_alternatives()` | Configure bat/batcat `MANPAGER` and `GIT_PAGER=delta` |
| `setup_autosuggestions()`     | Load zsh-autosuggestions           |
| `setup_syntax_highlighting()` | Load zsh-syntax-highlighting       |
| `system_health()`             | Run full system health check       |

Installation is not handled here: use `dotf install` (`manifest/packages.toml`).

**Tool Categories (Associative Arrays)**:

```bash
MODERN_TOOLS   # eza, bat, rg, fd, fzf, zoxide, delta, tldr, htop, ncdu, direnv, atuin
DEV_TOOLS      # git, nvim, tmux, jq, yq, curl, wget, tree, branchlet, opencode, fabric, tea
LANG_TOOLS     # node, npm, yarn, python3, pip3, go, rust, cargo
```

**Version Manager Setup**:

`setup_mise()` activates `mise` (`eval "$(mise activate zsh)"` or `eval "$(mise activate bash)"`) when `mise` is on `PATH`.

---

### completions.sh - Shell Completion System

**Purpose**: Initializes the zsh completion system (single audited `compinit` and `bashcompinit`) and registers lightweight eager completions in both bash and zsh.

**Eager Registrations**:

- **Git & forges** (`setup_git_completions`): `git` (bash), `gh` (bash; zsh uses `_gh` on `fpath`), `glab`, `tea`, `hub`, `git-lfs`
- **Fabric** (`setup_fabric_completions`): static zsh/bash completion files
- **IaC & Cloud**: `vault`, `cdktf` (zsh), `az` (Homebrew bash completion)
- **Worktrees**: `branchlet`
- **Universal bridged completions** (`setup_carapace_completions`): `carapace` (eager in zsh and bash 4+, cached via `_cached_eval`)

**Shell-Specific Behavior**:

- **Both bash and zsh**: Heavy completion generators (`kubectl`, `docker`, `helm`, `aws`, `gcloud`, `terraform`) stay out of the eager path and are lazy-loaded via `lazy-completions.sh`. `load_completion()` also skips known slow or non-generating CLIs (`bw`, `ansible*`, and Rust tools that require explicit shell flags).

---

### lazy-completions.sh - Lazy Loading System

**Purpose**: Implements lazy loading for expensive completions (kubectl, docker, helm, terraform, aws, gcloud) to improve shell startup time.

**Design Pattern**:

```mermaid
sequenceDiagram
    participant User
    participant Wrapper as Lazy Wrapper Function
    participant Real as Real Tool
    participant Comp as Completion System

    User->>Wrapper: kubectl get pods
    Wrapper->>Wrapper: Unset itself
    Wrapper->>Comp: Load completions
    Wrapper->>Real: Execute command
    Note over Wrapper: Future calls go directly to Real
```

**Lazy-Loaded Tools**:

| Tool      | State Variable          |
| --------- | ----------------------- |
| kubectl   | `LAZY_LOADED_KUBECTL`   |
| docker    | `LAZY_LOADED_DOCKER`    |
| helm      | `LAZY_LOADED_HELM`      |
| aws       | `LAZY_LOADED_AWS`       |
| gcloud    | `LAZY_LOADED_GCLOUD`    |
| terraform | `LAZY_LOADED_TERRAFORM` |

`carapace` is registered eagerly by `common/completions.sh:setup_carapace_completions` (which sets `LAZY_LOADED_CARAPACE` as the shared loaded-state flag).

**Debugging Functions**:

```bash
force_load_all_completions  # Force-load all lazy completions
lazy_completion_status      # Show which completions are loaded
```

---

## Platform-Specific Extensions

### macos/aliases.sh

Provides macOS-specific aliases for:

- System management (flushdns, cpuinfo)
- Application launching (safari, chrome, xcode)
- Finder controls (showfiles, hidefiles, showdesktop)
- Dock management (dockrestart)
- Audio controls (mute, unmute, maxvol)
- Networking (wifi, interfaces)
- Homebrew shortcuts (brewup, brewinfo, brewdeps)
- Time Machine (tmstatus, tmstart, tmstop)
- Spotlight (spotoff, spoton, reindex)

### macos/functions.sh

Provides macOS-specific functions for:

- System information (`macos_info`, `checkupdates`, `installUpdates`)
- Application management (`killapp`, `launch`, `appinfo`)
- Finder operations (`showfinder`, `finderselection`)
- Dock management (`dock_add`, `dock_remove`, `dock_spacer`)
- Screenshots (`screenshot`, `screenshotclip`)
- Audio controls (`vol`, `mute_toggle`)
- WiFi management (`wifi_status`, `wifi_on`, `wifi_off`, `wifi_connect`)
- Battery information (`battery`, `battery_info`)
- Keychain access (`keychain_find`, `keychain_get`)

### linux/aliases.sh

Provides Linux-specific aliases for:

- Package management (apt, dnf, pacman, zypper, flatpak, snap)
- SystemD service management (start, stop, restart, sysenable, sysdisable)
- Process monitoring (psg, pstree, cpuinfo, meminfo)
- Network management (interfaces, ipaddr, wifi, wifilist)
- Firewall (ufw, firewalld, iptables)
- Container tools (podman)
- Build tools (gccw, gxxw, make)
- Kernel management (modules, loadmodule)

## Disabling Auto-Initialization

Each module can be disabled by setting environment variables:

| Variable                       | Effect                            |
| ------------------------------ | --------------------------------- |
| `DOTFILES_NO_AUTO_SETUP`       | Disable platform.sh auto-setup    |
| `DOTFILES_NO_AUTO_PATH_SETUP`  | Disable paths.sh auto-setup       |
| `DOTFILES_NO_AUTO_TOOL_SETUP`  | Disable tools.sh auto-setup       |
| `DOTFILES_NO_AUTO_COMPLETIONS` | Disable completions.sh auto-setup |
| `DOTFILES_NO_LAZY_COMPLETIONS` | Disable lazy-completions.sh       |
| `DOTFILES_NO_EVAL_CACHE`       | Bypass cached-eval.sh's cache     |

`common/cached-eval.sh` caches tool init output (zoxide, atuin, starship,
direnv, thefuck, carapace, fzf) in
`${XDG_CACHE_HOME:-~/.cache}/dotfiles/eval/<tool>.<shell>`, keyed on the
binary's (and any `--dep` config files' or `--key` inputs') signature. Run
`dotfiles_clear_eval_cache` to delete it. See
[Cached Tool Initialization](../features/shell-configuration.md#cached-tool-initialization).

## Debugging

Enable debug mode for verbose output:

```bash
export DOTFILES_DEBUG=1
```

## See Also

- [Architecture Overview](overview.md) - High-level system architecture
- [Platform Detection](platform-detection.md) - Platform detection details
