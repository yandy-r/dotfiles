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
  sed 's/^/  /' <<<"$missing"
  status=1
else
  echo "ok: omarchy/hypr/hyprland.lua covers the stock template"
fi

links_ok=1
for file in "$OVERLAY"/*.lua; do
  dest="$HYPR_DIR/$(basename "$file")"
  if [[ "$(readlink -f "$dest" 2>/dev/null)" != "$(readlink -f "$file")" ]]; then
    echo "not linked: $dest (run: dotf link --hyprland)"
    links_ok=0
  fi
done
# Shared window rules and keybindings, loaded as hypr.lib.common.
shared_lib="$(cd "$SCRIPT_DIR/../hypr/lib" && pwd -P)"
if [[ "$(readlink -f "$HYPR_DIR/lib" 2>/dev/null)" != "$shared_lib" ]]; then
  echo "not linked: $HYPR_DIR/lib (run: dotf link --hyprland)"
  links_ok=0
fi
PLUGINS_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/omarchy/plugins"
for plugin in "$SCRIPT_DIR"/plugins/*/; do
  plugin="${plugin%/}"
  dest="$PLUGINS_DIR/dotfiles.$(basename "$plugin")"
  if [[ "$(readlink -f "$dest" 2>/dev/null)" != "$(readlink -f "$plugin")" ]]; then
    echo "not linked: $dest (run: dotf link --hyprland)"
    links_ok=0
  elif command -v omarchy >/dev/null 2>&1 && ! omarchy plugin validate "$plugin" >/dev/null; then
    echo "invalid plugin manifest: $plugin"
    links_ok=0
  fi
done
if [[ $links_ok -eq 1 ]]; then
  echo "ok: overlay files and bar plugins are linked"
else
  status=1
fi

# Chords bound twice (e.g. "SUPER + equal" vs Omarchy's "SUPER + code:21").
if command -v lua >/dev/null 2>&1 && command -v xkbcli >/dev/null 2>&1 && command -v python3 >/dev/null 2>&1; then
  # Exit 1 = conflicts found (listed on stdout); anything else is a checker
  # failure (e.g. the config failed to load in collect-binds.lua).
  rc=0
  conflicts="$(python3 -I "$SCRIPT_DIR/lib/bind-conflicts.py" --layout "${DOTF_XKB_LAYOUT:-us}" 2>&1)" || rc=$?
  if [[ $rc -eq 0 ]]; then
    echo "ok: no keybinding conflicts"
  elif [[ $rc -eq 1 ]]; then
    printf '%s\n' "$conflicts"
    status=1
  else
    echo "error: keybinding conflict check failed (exit $rc):"
    printf '%s\n' "$conflicts" | tail -5
    status=1
  fi
else
  echo "skip: keybinding conflict check needs lua, xkbcli and python3"
fi

if [[ -n "${HYPRLAND_INSTANCE_SIGNATURE:-}" ]] && command -v hyprctl >/dev/null 2>&1; then
  if ! hyprctl reload >/dev/null; then
    echo "error: hyprctl reload failed"
    exit 1
  fi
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
