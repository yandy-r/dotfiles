#!/usr/bin/env bash
# Check the omarchy/hypr overlay against the installed Omarchy release:
#   1. every statement in Omarchy's stock hypr/hyprland.lua template is still
#      in the repo root (catches a new require() after an `omarchy update`);
#   2. the deployed ~/.config/hypr overlay files are links into this repo;
#   3. (inside a Hyprland session) the live config reloads with no errors.
# Exit status is non-zero on any failure.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd -P)"
OVERLAY="$SCRIPT_DIR/hypr"
OMARCHY_PATH="${OMARCHY_PATH:-/usr/share/omarchy}"
STOCK="$OMARCHY_PATH/config/hypr/hyprland.lua"
HYPR_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/hypr"
status=0

if [[ ! -f "$STOCK" ]]; then
  echo "skip: no Omarchy template at $STOCK (not an Omarchy host)"
  exit 0
fi

# Non-comment, non-blank statements of a Lua file.
statements() { grep -v -E '^[[:space:]]*(--|$)' "$1" | sed -E 's/[[:space:]]+$//'; }

missing="$(comm -23 <(statements "$STOCK" | sort -u) <(statements "$OVERLAY/hyprland.lua" | sort -u))"
if [[ -n "$missing" ]]; then
  echo "drift: Omarchy's stock hyprland.lua has statements missing from omarchy/hypr/hyprland.lua:"
  printf '  %s\n' "$missing"
  status=1
else
  echo "ok: omarchy/hypr/hyprland.lua covers the stock template"
fi

for file in "$OVERLAY"/*.lua; do
  dest="$HYPR_DIR/$(basename "$file")"
  if [[ "$(readlink -f "$dest" 2>/dev/null)" != "$(readlink -f "$file")" ]]; then
    echo "not linked: $dest (run: dotf link --hyprland)"
    status=1
  fi
done
PLUGINS_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/omarchy/plugins"
for plugin in "$SCRIPT_DIR"/plugins/*/; do
  plugin="${plugin%/}"
  dest="$PLUGINS_DIR/dotfiles.$(basename "$plugin")"
  if [[ "$(readlink -f "$dest" 2>/dev/null)" != "$(readlink -f "$plugin")" ]]; then
    echo "not linked: $dest (run: dotf link --hyprland)"
    status=1
  elif command -v omarchy >/dev/null 2>&1 && ! omarchy plugin validate "$plugin" >/dev/null; then
    echo "invalid plugin manifest: $plugin"
    status=1
  fi
done
[[ $status -eq 0 ]] && echo "ok: overlay files and bar plugins are linked"

# Chords bound twice (e.g. "SUPER + equal" vs Omarchy's "SUPER + code:21").
if command -v lua >/dev/null 2>&1 && command -v xkbcli >/dev/null 2>&1; then
  if conflicts="$(python3 -I "$SCRIPT_DIR/lib/bind-conflicts.py" --layout "${DOTF_XKB_LAYOUT:-us}")"; then
    echo "ok: no keybinding conflicts"
  else
    printf '%s\n' "$conflicts"
    status=1
  fi
else
  echo "skip: keybinding conflict check needs lua and xkbcli"
fi

if [[ -n "${HYPRLAND_INSTANCE_SIGNATURE:-}" ]] && command -v hyprctl >/dev/null 2>&1; then
  hyprctl reload >/dev/null
  errors="$(hyprctl configerrors)"
  if [[ -n "${errors//[[:space:]]/}" ]]; then
    echo "hyprland config errors:"
    printf '%s\n' "$errors"
    status=1
  else
    echo "ok: hyprctl configerrors is clean"
  fi
fi

exit $status
