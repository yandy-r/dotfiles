#!/usr/bin/env bash
# dotf-capture-satty: Omarchy screenshots through grim/slurp + the Satty editor.
#
# Installed by `dotf omarchy screenshot use satty` (embedded in the dotf binary); do not
# edit the installed copy, re-run `dotf omarchy screenshot use satty` to refresh it.
#
# Usage: dotf-capture-satty region|region-copy|fullscreen|window
#   region       select an area with slurp, annotate it in Satty
#   region-copy  select an area, copy it straight to the clipboard (no editor)
#   fullscreen   capture the focused monitor, annotate it in Satty
#   window       capture the active window, annotate it in Satty
#
# The save directory is read from dotf's state file at every run, so
# `dotf omarchy screenshot path DIR` takes effect immediately. In Satty, Enter copies the
# image and saves it, then exits; Ctrl+C copies; Ctrl+S saves and exits.
set -euo pipefail

usage() {
  echo "usage: ${0##*/} region|region-copy|fullscreen|window" >&2
  exit 2
}

[[ $# -eq 1 ]] || usage
mode="$1"
case "$mode" in
  region | region-copy | fullscreen | window) ;;
  *) usage ;;
esac

notify() {
  if command -v notify-send >/dev/null 2>&1; then
    notify-send -a "Screenshot" "$@" || true
  fi
}

SCREENSHOT_DIR=""
state="${XDG_CONFIG_HOME:-$HOME/.config}/dotf/omarchy.env"
if [[ -r "$state" ]]; then
  # shellcheck source=/dev/null
  . "$state"
fi
dir="${SCREENSHOT_DIR:-${OMARCHY_SCREENSHOT_DIR:-$HOME/Pictures/Screenshots}}"
mkdir -p -- "$dir"

# Satty expands chrono (strftime) specifiers in --output-filename, so a literal
# % in the directory name must be doubled.
output="${dir//%/%%}/Screenshot_%Y%m%d_%H%M%S.png"

# Geometry for grim: an area from slurp, the active window, or the focused
# monitor. A cancelled slurp selection exits quietly.
grim_args=()
case "$mode" in
  region | region-copy)
    geometry="$(slurp -d 2>/dev/null)" || exit 0
    [[ -n "$geometry" ]] || exit 0
    grim_args=(-g "$geometry")
    ;;
  window)
    geometry="$(hyprctl activewindow -j |
      jq -r 'if (.at | type) == "array" then "\(.at[0]),\(.at[1]) \(.size[0])x\(.size[1])" else empty end')"
    if [[ -z "$geometry" ]]; then
      notify "No active window to capture"
      exit 1
    fi
    grim_args=(-g "$geometry")
    ;;
  fullscreen)
    monitor="$(hyprctl monitors -j | jq -r 'map(select(.focused)) | first | .name // empty')"
    if [[ -n "$monitor" ]]; then
      grim_args=(-o "$monitor")
    fi
    ;;
esac

if [[ "$mode" == region-copy ]]; then
  grim "${grim_args[@]}" - | wl-copy --type image/png
  notify "Screenshot copied to clipboard"
  exit 0
fi

# PPM is uncompressed, so the hand-off to Satty is faster than PNG.
grim -t ppm "${grim_args[@]}" - |
  satty --filename - \
    --output-filename "$output" \
    --copy-command wl-copy \
    --actions-on-enter save-to-clipboard,save-to-file \
    --early-exit=save
