#!/usr/bin/env bash
# ================================================================
# tmux-sessionizer (tms) installer
# ================================================================
# Installs the `tms` tmux-sessionizer binary via cargo.
# Requires the Rust toolchain (provisioned by the `runtimes` intent /
# bin/install-rust.sh). Idempotent: a present `tms` is left untouched.
# https://github.com/jrmoulton/tmux-sessionizer
# ================================================================

set -euo pipefail

readonly LOG_PREFIX="[TMS]"
readonly TMS_REPO="https://github.com/jrmoulton/tmux-sessionizer"
# Avoid external commands while sourcing so minimal-PATH environments still work.
_tms_script_path="${BASH_SOURCE[0]}"
[[ "$_tms_script_path" == */* ]] || _tms_script_path="./$_tms_script_path"
DOTFILES_NO_AUTO_SETUP=1
# shellcheck source=bin/lib/installer.sh
source "$(cd "${_tms_script_path%/*}" && pwd)/lib/installer.sh"
unset _tms_script_path

# ensure_cargo makes a rustup-installed cargo visible when it is not yet on PATH.
ensure_cargo() {
    if command -v cargo >/dev/null 2>&1; then
        return 0
    fi
    if [[ -f "$HOME/.cargo/env" ]]; then
        # shellcheck disable=SC1091
        source "$HOME/.cargo/env"
    fi
    command -v cargo >/dev/null 2>&1
}

main() {
    if command -v tms >/dev/null 2>&1; then
        log "tmux-sessionizer (tms) already installed; skipping"
        return 0
    fi

    # Fail, not skip: a 0 exit makes the custom-script backend report the
    # package ok although tms was never installed.
    if ! ensure_cargo; then
        log "cargo not found; install the Rust toolchain first (--intent runtimes)."
        return 1
    fi

    log "Installing tmux-sessionizer via cargo (from git)..."
    cargo install --git "$TMS_REPO" tmux-sessionizer
    log "tmux-sessionizer installed as 'tms'."
}

[[ "${BASH_SOURCE[0]}" == "${0}" ]] && main "$@"
