#!/usr/bin/env bash

# Install Microsoft's Playwright CLI and its agent skill.
# The CLI is installed globally through npm. Skills default to user-global scope;
# pass --local to install them in the current project instead.

set -euo pipefail

SCRIPT_NAME="$(basename "$0")"
readonly SCRIPT_NAME
readonly LOG_PREFIX="[PLAYWRIGHT-CLI-INSTALL]"
# Shared logging and error_exit.
DOTFILES_NO_AUTO_SETUP=1
# shellcheck source=bin/lib/installer.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/installer.sh"
readonly PACKAGE_NAME="@playwright/cli"
readonly SKILL_NAME="playwright-cli"

ACTION="${ACTION:-install}"
PLAYWRIGHT_CLI_VERSION="${PLAYWRIGHT_CLI_VERSION:-latest}"
SKILL_SCOPE="${SKILL_SCOPE:-global}"
PROJECT_DIR="${PROJECT_DIR:-$PWD}"
SKILLS_ONLY="${SKILLS_ONLY:-false}"
DRY_RUN="${DRY_RUN:-false}"

usage() {
  cat <<EOF
Usage: $SCRIPT_NAME [OPTIONS]

Install, update, or uninstall Microsoft's Playwright CLI and agent skill.
The CLI package is installed globally. Skills are installed globally by default.

OPTIONS:
    --install           Install Playwright CLI and skills (default)
    --update            Update Playwright CLI and refresh skills
    --uninstall         Uninstall Playwright CLI and remove installed skills
    --global            Install skills for the current user (default)
    --local             Install skills in the current project
    --project DIR       Use DIR as the project for --local (default: current directory)
    --version VERSION   Install a specific package version (default: latest)
    --skills-only       Skip npm package installation and refresh skills only
    --dry-run           Print actions without changing files
    -h, --help          Show this help message

SKILL TARGETS:
    Global:
      Shared (.agents readers)  ~/.agents/skills/playwright-cli
      Claude                    ~/.claude/skills/playwright-cli
      Codex                     ~/.codex/skills/playwright-cli
      Cursor/Cursor Agent       ~/.cursor/skills/playwright-cli
      OpenCode                  ~/.config/opencode/skills/playwright-cli
      Antigravity               ~/.gemini/antigravity/skills/playwright-cli

    Local:
      Shared (.agents readers)  <project>/.agents/skills/playwright-cli
      Claude                    <project>/.claude/skills/playwright-cli
      Codex                     <project>/.codex/skills/playwright-cli
      Cursor/Cursor Agent       <project>/.cursor/skills/playwright-cli
      OpenCode                  <project>/.opencode/skills/playwright-cli

Every agent gets its own native skill directory. The shared .agents directory is
written too, but it is not sufficient on its own: installed Codex, Cursor, and
OpenCode builds do not all discover skills there, so relying on it alone leaves
agents without the skill. Antigravity reads <project>/.agents/skills for project
skills, so it needs no separate local directory.

ENVIRONMENT VARIABLES:
    ACTION                       install, update, or uninstall
    PLAYWRIGHT_CLI_VERSION       npm package version (default: latest)
    SKILL_SCOPE                  global or local (default: global)
    PROJECT_DIR                  target project for local skills
    SKILLS_ONLY                  true to skip npm package installation
    PLAYWRIGHT_CLI_SYSTEM_ROOT   system node_modules dir holding a distro-packaged
                                 @playwright/cli (default: auto-detect a
                                 package-manager-owned copy in
                                 /usr/lib/node_modules or /usr/share/nodejs;
                                 "none" disables). When found, npm is skipped
                                 and a duplicate npm global copy is removed.
    DRY_RUN                      true to print actions only
    PLAYWRIGHT_CLI_SKILL_SOURCE  override bundled skill source directory
    CODEX_HOME                   Codex config home (default: ~/.codex)
    XDG_CONFIG_HOME              config home for OpenCode (default: ~/.config)

EXAMPLES:
    $SCRIPT_NAME
    $SCRIPT_NAME --local
    $SCRIPT_NAME --local --project ~/src/my-app
    $SCRIPT_NAME --update
    $SCRIPT_NAME --skills-only --global
EOF
}

run() {
  if [[ "$DRY_RUN" == "true" ]]; then
    printf '%s DRY-RUN:' "$LOG_PREFIX" >&2
    printf ' %q' "$@" >&2
    printf '\n' >&2
    return 0
  fi
  "$@"
}

parse_args() {
  while [[ $# -gt 0 ]]; do
    case "$1" in
    --install)
      ACTION="install"
      ;;
    --update)
      ACTION="update"
      ;;
    --uninstall)
      ACTION="uninstall"
      ;;
    --global | -g)
      SKILL_SCOPE="global"
      ;;
    --local)
      SKILL_SCOPE="local"
      ;;
    --project)
      [[ $# -ge 2 ]] || error_exit "--project requires a directory"
      PROJECT_DIR="$2"
      shift
      ;;
    --version)
      [[ $# -ge 2 ]] || error_exit "--version requires a value"
      PLAYWRIGHT_CLI_VERSION="$2"
      shift
      ;;
    --skills-only)
      SKILLS_ONLY="true"
      ;;
    --dry-run)
      DRY_RUN="true"
      ;;
    -h | --help)
      usage
      exit 0
      ;;
    *)
      error_exit "Unknown option: $1. Use --help for usage information."
      ;;
    esac
    shift
  done

  case "$ACTION" in
  install | update | uninstall) ;;
  *) error_exit "Invalid action: $ACTION" ;;
  esac

  case "$SKILL_SCOPE" in
  global | local) ;;
  *) error_exit "Invalid skill scope: $SKILL_SCOPE (expected global or local)" ;;
  esac
}

# The repo's mise config (mise/config.toml), which `dotf link` links to
# ~/.config/mise. DOTFILES_MISE_CONFIG overrides it (tests).
repo_mise_config() {
  printf '%s\n' "${DOTFILES_MISE_CONFIG:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/mise/config.toml}"
}

# node_works reports whether a usable node is on PATH. A mise shim is on PATH
# even when no node version is configured, so probing the path is not enough.
node_works() {
  command -v node >/dev/null 2>&1 && node --version >/dev/null 2>&1
}

# ensure_mise_node provides Node through mise when none is usable. On a first
# `dotf apply` the packages phase runs before the symlink phase, so
# ~/.config/mise/config.toml does not exist yet and mise has no node version:
# `mise install` installs nothing and the node shim fails. In that case the
# repo's config is used as mise's global config for this run, and the pinned
# node's bin dir goes first on PATH. Nothing writes mise config. Returns 1 only
# for a dry run that would have installed node, so the caller skips the checks.
ensure_mise_node() {
  node_works && return 0
  command -v mise >/dev/null 2>&1 || return 0

  local user_config repo_config
  user_config="${MISE_GLOBAL_CONFIG_FILE:-${MISE_CONFIG_DIR:-${XDG_CONFIG_HOME:-$HOME/.config}/mise}/config.toml}"
  repo_config="$(repo_mise_config)"
  if [[ ! -f "$user_config" && -f "$repo_config" ]]; then
    log "No mise config linked yet; using $repo_config for node"
    export MISE_GLOBAL_CONFIG_FILE="$repo_config"
  fi

  if [[ "$DRY_RUN" == "true" ]]; then
    log "DRY-RUN: Would run: mise install --yes node"
    return 1
  fi

  log "Installing Node.js through mise"
  mise install --yes node || error_exit "mise could not install Node.js"
  local node_dir
  node_dir="$(mise where node 2>/dev/null)" || error_exit "mise has no Node.js version configured"
  PATH="$node_dir/bin:$PATH"
  export PATH
  hash -r
}

check_node() {
  ensure_mise_node || return 0
  command -v node >/dev/null 2>&1 || error_exit "Node.js 18 or newer is required"
  command -v npm >/dev/null 2>&1 || error_exit "npm is required"

  local node_major
  node_major="$(node -p 'process.versions.node.split(".")[0]')"
  [[ "$node_major" =~ ^[0-9]+$ ]] || error_exit "Could not determine Node.js version"
  ((node_major >= 18)) || error_exit "Node.js 18 or newer is required (found $(node --version))"
}

# A distro package (Omarchy/Arch: pacman playwright-cli; it lands in
# /usr/lib/node_modules) already provides the CLI. Installing the npm global
# copy as well would only duplicate and shadow it, so the system copy is used:
# no npm install, skills come from the system package, and a leftover npm
# global copy from an earlier run is removed. PLAYWRIGHT_CLI_SYSTEM_ROOT
# overrides the detected system node_modules dir ("none" disables detection).
# Succeeds when pacman, dpkg or rpm owns PATH.
package_manager_owns() {
  local path="$1"
  if command -v pacman >/dev/null 2>&1 && pacman -Qqo -- "$path" >/dev/null 2>&1; then
    return 0
  fi
  if command -v dpkg-query >/dev/null 2>&1 && dpkg-query -S -- "$path" >/dev/null 2>&1; then
    return 0
  fi
  if command -v rpm >/dev/null 2>&1 && rpm -qf -- "$path" >/dev/null 2>&1; then
    return 0
  fi
  return 1
}

system_package_root() {
  local override="${PLAYWRIGHT_CLI_SYSTEM_ROOT:-}"
  if [[ "$override" == "none" ]]; then
    return 1
  fi
  if [[ -n "$override" ]]; then
    # An explicit override is trusted as the system package location.
    [[ -f "$override/$PACKAGE_NAME/package.json" ]] || return 1
    (cd -P -- "$override" && pwd)
    return
  fi
  local root
  for root in /usr/lib/node_modules /usr/share/nodejs; do
    # A system npm with prefix /usr also installs here (`sudo npm i -g`), so
    # only a copy the package manager owns counts as the distro package.
    if [[ -f "$root/$PACKAGE_NAME/package.json" ]] &&
      package_manager_owns "$root/$PACKAGE_NAME/package.json"; then
      (cd -P -- "$root" && pwd)
      return 0
    fi
  done
  return 1
}

SYSTEM_ROOT=""
if SYSTEM_ROOT="$(system_package_root)"; then
  :
else
  SYSTEM_ROOT=""
fi

# remove_user_npm_copy drops an npm global @playwright/cli outside the system
# root (dotf's earlier install, e.g. under a mise Node) so it cannot shadow the
# system package. The system package itself is never touched.
remove_user_npm_copy() {
  command -v npm >/dev/null 2>&1 || return 0
  local npm_root
  npm_root="$(npm root --global 2>/dev/null)" || return 0
  [[ -n "$npm_root" && -d "$npm_root/$PACKAGE_NAME" ]] || return 0
  # Compare physical directories: /usr/lib/node_modules/ and a symlinked
  # spelling are the system root too, which must never be npm-uninstalled.
  npm_root="$(cd -P -- "$npm_root" 2>/dev/null && pwd)" || return 0
  [[ "$npm_root" != "$SYSTEM_ROOT" ]] || return 0
  log "Removing duplicate npm global $PACKAGE_NAME ($npm_root); the system package provides it"
  run npm uninstall --global "$PACKAGE_NAME"
  if command -v mise >/dev/null 2>&1; then
    run mise reshim
  fi
}

install_package() {
  if [[ -n "$SYSTEM_ROOT" ]]; then
    log "$PACKAGE_NAME is provided by the system package in $SYSTEM_ROOT; skipping npm install"
    remove_user_npm_copy
    return 0
  fi
  check_node
  log "Installing ${PACKAGE_NAME}@${PLAYWRIGHT_CLI_VERSION} globally"
  run npm install --global "${PACKAGE_NAME}@${PLAYWRIGHT_CLI_VERSION}"
  # mise-managed node: new global bins get no shim until a reshim.
  if command -v mise >/dev/null 2>&1; then
    run mise reshim
  fi
}

uninstall_package() {
  if [[ -n "$SYSTEM_ROOT" ]]; then
    log "$PACKAGE_NAME is provided by the system package in $SYSTEM_ROOT; remove it with the system package manager"
    remove_user_npm_copy
    return 0
  fi
  command -v npm >/dev/null 2>&1 || error_exit "npm is required to uninstall $PACKAGE_NAME"
  log "Uninstalling $PACKAGE_NAME"
  run npm uninstall --global "$PACKAGE_NAME"
}

resolve_skill_source() {
  if [[ -n "${PLAYWRIGHT_CLI_SKILL_SOURCE:-}" ]]; then
    [[ -f "${PLAYWRIGHT_CLI_SKILL_SOURCE}/SKILL.md" ]] ||
      error_exit "Skill source has no SKILL.md: $PLAYWRIGHT_CLI_SKILL_SOURCE"
    printf '%s\n' "$PLAYWRIGHT_CLI_SKILL_SOURCE"
    return
  fi

  local npm_root="$SYSTEM_ROOT"
  if [[ -z "$npm_root" ]]; then
    npm_root="$(npm root --global)"
  fi
  local candidate
  for candidate in \
    "$npm_root/@playwright/cli/skills/playwright-cli" \
    "$npm_root/@playwright/cli/node_modules/playwright-core/lib/tools/skills/playwright-cli"; do
    if [[ -f "$candidate/SKILL.md" ]]; then
      printf '%s\n' "$candidate"
      return
    fi
  done

  error_exit "Could not find bundled skill. Reinstall $PACKAGE_NAME or set PLAYWRIGHT_CLI_SKILL_SOURCE."
}

# Every agent gets its own native skill directory. The shared .agents directory
# is written as well, but it is NOT sufficient by itself: installed Codex,
# Cursor, and OpenCode builds do not all discover skills there, so an
# .agents-only install leaves those agents without the skill.
skill_roots() {
  if [[ "$SKILL_SCOPE" == "global" ]]; then
    printf '%s\n' \
      "$HOME/.agents/skills" \
      "$HOME/.claude/skills" \
      "${CODEX_HOME:-$HOME/.codex}/skills" \
      "$HOME/.cursor/skills" \
      "${XDG_CONFIG_HOME:-$HOME/.config}/opencode/skills" \
      "$HOME/.gemini/antigravity/skills"
  else
    printf '%s\n' \
      "$PROJECT_DIR/.agents/skills" \
      "$PROJECT_DIR/.claude/skills" \
      "$PROJECT_DIR/.codex/skills" \
      "$PROJECT_DIR/.cursor/skills" \
      "$PROJECT_DIR/.opencode/skills"
  fi
}

install_skill_at() {
  local source="$1"
  local root="$2"
  local destination="$root/$SKILL_NAME"

  if [[ "$DRY_RUN" == "true" ]]; then
    log "Would install skill at $destination"
    return
  fi

  log "Installing skill at $destination"
  mkdir -p "$root"
  local temporary
  temporary="$(mktemp -d "$root/.${SKILL_NAME}.XXXXXX")"
  cp -R "$source/." "$temporary/"
  rm -rf "$destination"
  mv "$temporary" "$destination"
}

install_skills() {
  local source="${PLAYWRIGHT_CLI_SKILL_SOURCE:-}"
  if [[ "$DRY_RUN" != "true" ]]; then
    source="$(resolve_skill_source)"
  fi

  local root
  while IFS= read -r root; do
    install_skill_at "$source" "$root"
  done < <(skill_roots)
}

remove_skills() {
  local root destination
  while IFS= read -r root; do
    destination="$root/$SKILL_NAME"
    if [[ -e "$destination" || -L "$destination" ]]; then
      log "Removing skill at $destination"
      run rm -rf "$destination"
    else
      log "Skill not present at $destination"
    fi
  done < <(skill_roots)
}

verify_installation() {
  if [[ "$SKILLS_ONLY" != "true" ]]; then
    command -v playwright-cli >/dev/null 2>&1 ||
      error_exit "playwright-cli is installed but is not available on PATH"
    log "CLI verified: $(playwright-cli --version)"
  fi

  local root skill_file
  while IFS= read -r root; do
    skill_file="$root/$SKILL_NAME/SKILL.md"
    [[ -f "$skill_file" ]] || error_exit "Skill verification failed: $skill_file is missing"
  done < <(skill_roots)
  log "Skills verified for $SKILL_SCOPE scope"
}

main() {
  parse_args "$@"

  case "$ACTION" in
  install | update)
    if [[ "$SKILLS_ONLY" != "true" ]]; then
      install_package
    elif [[ -z "$SYSTEM_ROOT" ]]; then
      command -v npm >/dev/null 2>&1 || error_exit "npm is required to locate the installed skill"
    fi
    install_skills
    if [[ "$DRY_RUN" != "true" ]]; then
      verify_installation
    fi
    ;;
  uninstall)
    remove_skills
    if [[ "$SKILLS_ONLY" != "true" ]]; then
      uninstall_package
    fi
    ;;
  esac
}

main "$@"
