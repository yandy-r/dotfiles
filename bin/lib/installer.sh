#!/usr/bin/env bash
# shellcheck shell=bash
# ================================================================
# Shared helpers for bin/ installers
# ================================================================
#
# Source this from an installer instead of re-implementing OS/arch detection
# and logging:
#
#   SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
#   readonly LOG_PREFIX="[TOOL]"
#   # shellcheck source=lib/installer.sh
#   source "$SCRIPT_DIR/lib/installer.sh"
#
# Platform detection comes from common/platform.sh (which loads the cache
# `dotf platform --write` keeps, falling back to its shell detect_* helpers),
# so every installer answers the same way on the same host. The wrappers below
# return its canonical tokens:
#
#   installer_os    macos, debian, redhat, arch, suse, linux, wsl, windows, unknown
#   installer_arch  x86_64, arm64, arm, or the raw `uname -m` value
#
# plus the is_macos / is_linux / is_wsl / is_arm64 / is_x86_64 predicates
# common/platform.sh defines. An installer that needs a tool-specific name (a
# release asset's "amd64", say) maps these tokens locally; it never re-detects.
#
# Logging writes to stderr as "<LOG_PREFIX> <glyph> message":
#   log, log_success (✓), log_warning (⚠), log_error (✗), error_exit MSG [CODE]
# Colors are used only when stderr is a terminal and NO_COLOR is unset; the
# RED/GREEN/YELLOW/BLUE/CYAN/NC variables are set to match (empty otherwise)
# for installers that color their own prompts. Set INSTALLER_LOG_TIMESTAMPS=true
# before logging to stamp each line with the date and time.
# ================================================================

if [[ -n "${_DOTFILES_INSTALLER_LIB_LOADED:-}" ]]; then
    return 0
fi
_DOTFILES_INSTALLER_LIB_LOADED=1

_installer_lib_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# common/platform.sh is a shell-startup library, not written for `set -e`: a
# probe that fails there (a broken `brew --prefix`, say) must leave a value
# empty, not kill the installer that sourced it. Suspend errexit around it.
_installer_errexit=false
if [[ $- == *e* ]]; then
    _installer_errexit=true
    set +e
fi
# shellcheck source=common/platform.sh
source "${_installer_lib_dir}/../../common/platform.sh"
if [[ "$_installer_errexit" == "true" ]]; then
    set -e
fi
unset _installer_lib_dir _installer_errexit

# ---------------------------------------------------------------- platform

# Print the canonical OS token (see the header for the values).
installer_os() {
    printf '%s\n' "${DOTFILES_OS:-$(detect_os)}"
}

# Print the canonical CPU architecture token (see the header for the values).
installer_arch() {
    printf '%s\n' "${DOTFILES_ARCH:-$(detect_arch)}"
}

# ---------------------------------------------------------------- logging

if [[ -t 2 && -z "${NO_COLOR:-}" ]]; then
    RED='\033[0;31m'
    GREEN='\033[0;32m'
    YELLOW='\033[1;33m'
    BLUE='\033[0;34m'
    CYAN='\033[0;36m'
    NC='\033[0m'
else
    RED='' GREEN='' YELLOW='' BLUE='' CYAN='' NC=''
fi

# _installer_log COLOR GLYPH MESSAGE...
_installer_log() {
    local color="$1" glyph="$2"
    shift 2
    local stamp=""
    if [[ "${INSTALLER_LOG_TIMESTAMPS:-false}" == "true" ]]; then
        stamp="[$(date '+%Y-%m-%d %H:%M:%S')] "
    fi
    printf '%b%s%b %s%s%s\n' "$color" "${LOG_PREFIX:-[${SCRIPT_NAME:-installer}]}" "$NC" \
        "$stamp" "${glyph:+$glyph }" "$*" >&2
}

log() { _installer_log "$CYAN" "" "$@"; }
log_success() { _installer_log "$GREEN" "✓" "$@"; }
log_warning() { _installer_log "$YELLOW" "⚠" "$@"; }
log_error() { _installer_log "$RED" "✗" "$@"; }

# error_exit MESSAGE [CODE]: log MESSAGE as an error and exit with CODE (default 1).
error_exit() {
    log_error "$1"
    exit "${2:-1}"
}

# ---------------------------------------------------------------- shell rc

# cleanup_shell_config_modifications TOOL removes the lines a vendor installer
# appended to the user's shell rc files for TOOL: any line containing
# "# TOOL", ".TOOL/bin" or "TOOL_INSTALL" (fixed strings). Each changed file is
# backed up first to FILE.backup.<timestamp>, and only a file that has such a
# line is touched, so a run with nothing to remove leaves no backups behind.
#
# Symlinked rc files are skipped: `dotf link` points them into the dotfiles
# repo, whose own TOOL lines are intended and must never be edited through the
# link. The file is rewritten in place (cat > FILE), keeping its inode, mode
# and owner.
cleanup_shell_config_modifications() {
    local tool_name="$1"
    local -a patterns=(-e "# ${tool_name}" -e ".${tool_name}/bin" -e "${tool_name}_INSTALL")
    local config backup tmp status

    for config in "$HOME/.zshrc" "$HOME/.bashrc" "$HOME/.bash_profile" "$HOME/.profile"; do
        [[ -f "$config" && ! -L "$config" ]] || continue
        # 'command grep' bypasses grep aliases (rg and the like).
        command grep -qF "${patterns[@]}" "$config" 2>/dev/null || continue

        log "Cleaning up shell config modifications in $config"
        backup="${config}.backup.$(date +%Y%m%d_%H%M%S)"
        if ! cp -p "$config" "$backup"; then
            log_warning "Could not back up $config; leaving it unchanged"
            continue
        fi
        if ! tmp="$(mktemp "${config}.XXXXXX")"; then
            log_warning "Could not create a temp file next to $config; leaving it unchanged"
            continue
        fi
        # grep -v exits 1 when every line matched (empty output): still a success.
        status=0
        command grep -vF "${patterns[@]}" "$config" >"$tmp" || status=$?
        if ((status > 1)) || ! cat "$tmp" >"$config"; then
            log_warning "Could not rewrite $config; restore it from $backup if needed"
        else
            log "Backup created at: $backup"
        fi
        rm -f "$tmp"
    done
}
