#!/bin/bash
set -euo pipefail

umask 022
PATH=/usr/local/bin:/usr/bin:/bin

log() {
  logger -t lid-events "[$0] $*"
}

# ========== CONFIGURATION SECTION ==========
# Customize these values based on your hardware.
# Keep these defaults aligned with hypr/monitors.lua in the repo:
# monitor names and workspace ownership should match. Resolution, scale and
# positions come from hypr/monitors.lua; the lid scripts read them live from
# Hyprland.
LAPTOP_MONITOR="eDP-1"                       # Laptop display name
EXTERNAL_MONITOR="DP-2"                      # Primary docked display name
# Workspace distribution
EXTERNAL_WS="${EXTERNAL_WS:-1 2 3 4 5 6 7 8 9}"  # Workspaces that stay on the external display
LAPTOP_WS="${LAPTOP_WS:-}"                        # No dedicated laptop workspaces while docked
# ========== END CONFIGURATION SECTION ==========

# Debounce: single instance at a time
exec 9>/run/lid-switch.lock || true
if command -v flock >/dev/null 2>&1; then
  flock -n 9 || { log "Another lid handler instance running, exiting."; exit 0; }
fi

require_cmd() { command -v "$1" >/dev/null 2>&1 || { log "Missing command: $1"; exit 1; }; }
require_cmd hyprctl
require_cmd logger

get_hypr_user() {
  local u
  u=$(ps -o user= -C Hyprland | head -n1 || true)
  if [ -z "$u" ]; then
    u=$(ps aux | grep -E '[Hh]yprland' | awk '{print $1}' | head -n1 || true)
  fi
  echo "$u"
}

export_hypr_env() {
  HYPR_USER="${HYPR_USER:-$(get_hypr_user)}"
  if [ -z "$HYPR_USER" ]; then
    log "Hyprland user not found."
    return 1
  fi
  local pid
  pid=$(pgrep -u "$HYPR_USER" -x Hyprland | head -n1 || true)
  if [ -z "$pid" ]; then
    pid=$(pgrep -u "$HYPR_USER" -f '[Hh]yprland' | head -n1 || true)
  fi
  if [ -z "$pid" ]; then
    log "Hyprland PID not found for user $HYPR_USER."
    return 1
  fi

  # Get XDG_RUNTIME_DIR from the process environment
  XDG_RUNTIME_DIR=$(cat /proc/"$pid"/environ | tr '\0' '\n' | awk -F= '$1=="XDG_RUNTIME_DIR"{print $2}')
  if [ -z "$XDG_RUNTIME_DIR" ]; then
    XDG_RUNTIME_DIR="/run/user/$(id -u "$HYPR_USER")"
  fi

  # Try to get HYPRLAND_INSTANCE_SIGNATURE from the process environment
  HYPR_SIG=$(cat /proc/"$pid"/environ | tr '\0' '\n' | awk -F= '$1=="HYPRLAND_INSTANCE_SIGNATURE"{print $2}')

  # If not found (e.g., UWSM managed), try to find the most recent socket directory
  if [ -z "$HYPR_SIG" ]; then
    # Look for the most recent Hyprland socket directory
    local latest_socket=""
    local latest_time=0
    for socket_dir in "$XDG_RUNTIME_DIR"/hypr/*/; do
      if [ -d "$socket_dir" ] && [ -S "${socket_dir}/.socket.sock" ]; then
        local mtime
        mtime=$(stat -c %Y "$socket_dir" 2>/dev/null || echo 0)
        if [ "$mtime" -gt "$latest_time" ]; then
          latest_time="$mtime"
          latest_socket="$socket_dir"
        fi
      fi
    done
    if [ -n "$latest_socket" ]; then
      HYPR_SIG=$(basename "$latest_socket")
    fi
  fi

  if [ -z "$XDG_RUNTIME_DIR" ]; then
    log "Could not determine XDG_RUNTIME_DIR for user $HYPR_USER."
    return 1
  fi

  # We can proceed even without HYPR_SIG as hyprctl might work without it
  export HYPR_USER HYPR_SIG XDG_RUNTIME_DIR
  log "Hyprland env: user=$HYPR_USER, XDG_RUNTIME_DIR=$XDG_RUNTIME_DIR, sig=${HYPR_SIG:-'(auto-detect)'}"
}

run_as_hypr() {
  if [ -n "$HYPR_SIG" ]; then
    if command -v runuser >/dev/null 2>&1; then
      runuser -u "$HYPR_USER" -- env HYPRLAND_INSTANCE_SIGNATURE="$HYPR_SIG" XDG_RUNTIME_DIR="$XDG_RUNTIME_DIR" "$@"
    else
      sudo -u "$HYPR_USER" env HYPRLAND_INSTANCE_SIGNATURE="$HYPR_SIG" XDG_RUNTIME_DIR="$XDG_RUNTIME_DIR" "$@"
    fi
  else
    # Try without HYPR_SIG, let hyprctl auto-detect
    if command -v runuser >/dev/null 2>&1; then
      runuser -u "$HYPR_USER" -- env XDG_RUNTIME_DIR="$XDG_RUNTIME_DIR" "$@"
    else
      sudo -u "$HYPR_USER" env XDG_RUNTIME_DIR="$XDG_RUNTIME_DIR" "$@"
    fi
  fi
}

hypr() {
  run_as_hypr hyprctl "$@"
}

# Run `hyprctl dispatch|eval <lua>`. With a Lua config, dispatch evaluates its
# argument as hl.dispatch(<lua>). Depending on the release, a Lua error can
# still exit 0, so check the reply too. Failures are logged, never fatal.
hypr_lua() {
  local reply
  if ! reply=$(hypr "$1" "$2" 2>&1) || [ "$reply" != "ok" ]; then
    log "hyprctl $1 $2 failed: ${reply:-no reply}"
  fi
}

focus_workspace() {
  hypr_lua dispatch "hl.dsp.focus({ workspace = \"$1\" })"
}

focus_monitor() {
  hypr_lua dispatch "hl.dsp.focus({ monitor = \"$1\" })"
}

monitor_connected_sysfs() {
  local connector="$1" path
  for path in /sys/class/drm/card*-"$connector"/status; do
    [ -r "$path" ] && grep -q '^connected' "$path" && return 0
  done
  return 1
}

monitor_connected_hypr() {
  local connector="$1"
  hypr monitors 2>/dev/null | awk -v name="$connector" '$1=="Monitor" && $2==name {found=1} END {exit !found}'
}

monitor_connected() {
  local connector="$1"
  monitor_connected_sysfs "$connector" || monitor_connected_hypr "$connector"
}

detect_external_monitor() {
  # Keep configured monitor if already connected
  if [ -n "${EXTERNAL_MONITOR:-}" ] && monitor_connected "$EXTERNAL_MONITOR"; then
    log "Using configured external monitor: ${EXTERNAL_MONITOR}"
    return 0
  fi

  local path connector
  for path in /sys/class/drm/card*-DP-*/status; do
    [ -r "$path" ] || continue
    if grep -q '^connected' "$path"; then
      connector=$(basename "$(dirname "$path")")
      connector="${connector#*-}"
      EXTERNAL_MONITOR="$connector"
      export EXTERNAL_MONITOR
      log "Auto-detected external monitor via sysfs: ${EXTERNAL_MONITOR}"
      return 0
    fi
  done

  for path in /sys/class/drm/card*-HDMI-*/status; do
    [ -r "$path" ] || continue
    if grep -q '^connected' "$path"; then
      connector=$(basename "$(dirname "$path")")
      connector="${connector#*-}"
      EXTERNAL_MONITOR="$connector"
      export EXTERNAL_MONITOR
      log "Auto-detected external monitor via HDMI sysfs: ${EXTERNAL_MONITOR}"
      return 0
    fi
  done

  local hypr_candidate
  hypr_candidate=$(hypr monitors 2>/dev/null | awk -v skip="$LAPTOP_MONITOR" '$1=="Monitor" && $2!=skip {print $2; exit}')
  if [ -n "$hypr_candidate" ]; then
    EXTERNAL_MONITOR="$hypr_candidate"
    export EXTERNAL_MONITOR
    log "Auto-detected external monitor via hyprctl: ${EXTERNAL_MONITOR}"
    return 0
  fi

  log "Auto-detect failed: no connected external monitor found."
  return 1
}

external_connected() {
  [ -n "${EXTERNAL_MONITOR:-}" ] || detect_external_monitor
  monitor_connected "${EXTERNAL_MONITOR:-}"
}

# Retry wrapper: wait for external to enumerate (docks/cables can be slow)
external_connected_retry() {
  local attempts="${1:-30}"
  local delay="${2:-0.15}"
  local i=0
  detect_external_monitor || true
  while [ "$i" -lt "$attempts" ]; do
    if external_connected; then
      return 0
    fi
    detect_external_monitor || true
    sleep "$delay"
    i=$((i+1))
  done
  return 1
}

move_ws_to_monitor() {
  local dest="$1"
  shift
  local ws

  # Remember current workspace to restore after moving
  local current_ws
  current_ws=$(hypr activeworkspace -j | grep -o '"id":[0-9]*' | cut -d':' -f2 | head -1)

  log "Moving and binding workspaces $* to monitor $dest"
  # shellcheck disable=SC2068
  for ws in $@; do
    log "Processing workspace $ws for $dest"
    # Bind workspace to monitor; this updates any existing rule for $ws
    hypr_lua eval "hl.workspace_rule({ workspace = \"$ws\", monitor = \"$dest\", default = true })"
    sleep 0.05
    # Switch to workspace to ensure it exists
    focus_workspace "$ws"
    sleep 0.1
    # Move it to the monitor
    hypr_lua dispatch "hl.dsp.workspace.move({ workspace = \"$ws\", monitor = \"$dest\" })"
    sleep 0.1
  done

  # Return to original workspace
  if [ -n "$current_ws" ]; then
    focus_workspace "$current_ws"
  fi
}




reassert_primary_external() {
  sleep 0.60
  focus_monitor "${EXTERNAL_MONITOR}"
  focus_workspace 1
  sleep 0.10
}

notify() {
  if command -v notify-send >/dev/null 2>&1; then
    run_as_hypr notify-send "$@"
  fi
}
