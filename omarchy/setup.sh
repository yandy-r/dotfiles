#!/usr/bin/env bash
# Set Omarchy's default apps to this repo's preferences through Omarchy's own
# commands, so Super+Return, Super+SHIFT+B, Super+SHIFT+N and Super+SHIFT+A
# (omarchy/hypr/bindings.lua) open them. Idempotent; safe to re-run.
#
#   bash omarchy/setup.sh            # apply
#   bash omarchy/setup.sh --dry-run  # print what would run
#
# Run it after `dotf link --hyprland` so `omarchy install terminal` finds the
# repo's ~/.config/ghostty link and does not copy Omarchy's default over it.
# Override any choice with DOTF_OMARCHY_TERMINAL / _BROWSER / _EDITOR / _AGENT.
# Also makes SecureCRT the telnet:// / ssh:// handler (EVE-NG node links) when
# `dotf link` has placed securecrt-url.desktop; DOTF_OMARCHY_PORTAL_APPS lists
# the portal app ids (default: the Chrome browser) that skip "Open With...".
# Also installs the shell plugins pinned in omarchy/plugins.json and the themes
# pinned in omarchy/themes.json, through `dotf omarchy plugins apply` and
# `dotf omarchy themes apply` (each asks before it installs; --dry-run is
# passed on; the theme in use is not switched).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
REPO_ROOT="$(dirname "$SCRIPT_DIR")"

TERMINAL_CHOICE="${DOTF_OMARCHY_TERMINAL:-ghostty}"
BROWSER_CHOICE="${DOTF_OMARCHY_BROWSER:-chrome}"
EDITOR_CHOICE="${DOTF_OMARCHY_EDITOR:-nvim}"
AGENT_CHOICE="${DOTF_OMARCHY_AGENT:-claude}"

DRY_RUN=false
if [[ "${1:-}" == "--dry-run" ]]; then
  DRY_RUN=true
elif [[ $# -gt 0 ]]; then
  echo "usage: $0 [--dry-run]" >&2
  exit 2
fi

if ! command -v omarchy >/dev/null 2>&1; then
  echo "omarchy/setup.sh: not an Omarchy host (no omarchy command); nothing to do" >&2
  exit 0
fi

run() {
  if [[ "$DRY_RUN" == "true" ]]; then
    printf 'would run: %s\n' "$*"
  else
    printf 'running: %s\n' "$*"
    "$@"
  fi
}

# Terminal: skip when xdg-terminal-exec already prefers it.
declare -A terminal_desktop_ids=(
  [alacritty]=Alacritty.desktop
  [foot]=foot.desktop
  [ghostty]=com.mitchellh.ghostty.desktop
  [kitty]=kitty.desktop
)
desktop_id="${terminal_desktop_ids[$TERMINAL_CHOICE]:-}"
if [[ -z "$desktop_id" ]]; then
  echo "omarchy/setup.sh: unsupported terminal '$TERMINAL_CHOICE'" >&2
  exit 2
fi
terminals_list="${XDG_CONFIG_HOME:-$HOME/.config}/xdg-terminals.list"
if command -v "$TERMINAL_CHOICE" >/dev/null 2>&1 &&
  [[ -f "$terminals_list" ]] &&
  grep -v '^#' "$terminals_list" | grep -m1 -v '^[[:space:]]*$' | grep -qx "$desktop_id"; then
  echo "terminal: $TERMINAL_CHOICE already default"
else
  run omarchy install terminal "$TERMINAL_CHOICE"
fi

# Bar: Omarchy's own widgets stay as Omarchy lays them out; add the repo's
# Quickshell activity widgets (linked by `dotf link --hyprland`) right after the
# tray, and use the repo clock format. shell.json stays Omarchy-owned; this only
# goes through `omarchy plugin` / `omarchy bar`.
shell_json="${XDG_CONFIG_HOME:-$HOME/.config}/omarchy/shell.json"
on_bar() { [[ -f "$shell_json" ]] && grep -q "\"id\": *\"$1\"" "$shell_json"; }
plugins_dir="${XDG_CONFIG_HOME:-$HOME/.config}/omarchy/plugins"
previous=omarchy.tray
for widget in dotfiles.disk-activity dotfiles.net-activity; do
  if [[ ! -e "$plugins_dir/$widget" ]]; then
    echo "bar: $widget not linked (run: dotf link --hyprland); skipping"
  elif on_bar "$widget"; then
    echo "bar: $widget already placed"
    previous="$widget"
  else
    run omarchy-shell shell rescanPlugins
    run omarchy plugin enable "$widget" --after "$previous"
    previous="$widget"
  fi
done
# Plugins and themes from git: install the ones pinned in omarchy/plugins.json
# and omarchy/themes.json (plugins are also enabled). dotf asks before it
# installs anything, so no --yes here. A missing dotf, a declined prompt or a
# failure only prints a message: the rest of the setup does not depend on
# them. Ctrl+C at a prompt (130) stops the script. apply --dry-run changes
# nothing, so it runs for real under --dry-run. themes apply is not given
# --set-current: switching the desktop's theme stays a deliberate step.
apply_pinned() {
  local group="$1" list="$REPO_ROOT/omarchy/$1.json"
  if [[ ! -f "$list" ]]; then
    echo "$group: no omarchy/$group.json in the repo; skipping (record $group with: dotf omarchy $group export)"
    return 0
  fi
  if ! command -v dotf >/dev/null 2>&1; then
    echo "$group: dotf not found; install the $group later with: dotf omarchy $group apply"
    return 0
  fi
  local cmd=(dotf omarchy "$group" apply) status=0
  if [[ "$DRY_RUN" == "true" ]]; then
    cmd+=(--dry-run)
  fi
  printf 'running: %s\n' "${cmd[*]}"
  DOTFILES_ROOT="$REPO_ROOT" "${cmd[@]}" || status=$?
  if [[ "$status" -eq 130 ]]; then
    echo "$group: aborted" >&2
    exit 130
  elif [[ "$status" -ne 0 ]]; then
    echo "$group: dotf omarchy $group apply exited $status; carrying on (run it again to install the $group)" >&2
  fi
}
apply_pinned plugins
apply_pinned themes

run omarchy bar set omarchy.clock format "ddd MMM d  HH:mm"
run omarchy bar set omarchy.clock formatAlt "HH:mm"

run omarchy default browser "$BROWSER_CHOICE"
run omarchy default editor "$EDITOR_CHOICE"
# `omarchy default agent` also launches the agent; skip it when already set.
agent_file="${XDG_CONFIG_HOME:-$HOME/.config}/omarchy/defaults/agent"
if [[ -f "$agent_file" ]] && [[ "$(tr -d '[:space:]' <"$agent_file")" == "$AGENT_CHOICE" ]]; then
  echo "agent: $AGENT_CHOICE already default"
else
  echo "agent: run 'omarchy default agent $AGENT_CHOICE' once (it opens the agent in a terminal)"
fi

# SecureCRT as the telnet:// / ssh:// handler, so EVE-NG node links open as
# SecureCRT tabs. Needs the launcher `dotf link` places and SecureCRT itself.
SCRT_DESKTOP=securecrt-url.desktop
PORTAL_APPS="${DOTF_OMARCHY_PORTAL_APPS:-com.google.Chrome}"
if [[ ! -e "${XDG_DATA_HOME:-$HOME/.local/share}/applications/$SCRT_DESKTOP" ]]; then
  echo "securecrt: $SCRT_DESKTOP not linked (run: dotf link); skipping"
elif ! command -v SecureCRT >/dev/null 2>&1; then
  echo "securecrt: SecureCRT not installed; skipping"
else
  for scheme in telnet ssh; do
    if [[ "$(xdg-mime query default "x-scheme-handler/$scheme" 2>/dev/null)" == "$SCRT_DESKTOP" ]]; then
      echo "securecrt: already default for $scheme://"
    else
      run xdg-mime default "$SCRT_DESKTOP" "x-scheme-handler/$scheme"
    fi
  done
  # Browsers open links through xdg-desktop-portal, which shows "Open With..."
  # whenever several apps can open a link until one app has been picked
  # 3 times. Record SecureCRT as already picked 3 times for each listed app.
  if command -v gdbus >/dev/null 2>&1; then
    for app in $PORTAL_APPS; do
      for scheme in telnet ssh; do
        run gdbus call --session \
          --dest org.freedesktop.impl.portal.PermissionStore \
          --object-path /org/freedesktop/impl/portal/PermissionStore \
          --method org.freedesktop.impl.portal.PermissionStore.SetPermission \
          desktop-used-apps true "x-scheme-handler/$scheme" "$app" \
          "['${SCRT_DESKTOP%.desktop}', '3', '3']"
      done
    done
  else
    echo "securecrt: gdbus missing; the portal will ask until SecureCRT is picked 3 times"
  fi
fi
