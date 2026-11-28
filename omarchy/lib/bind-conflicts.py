#!/usr/bin/env python3
"""Report Hyprland chords that end up bound more than once.

Omarchy binds some keys by keycode ("SUPER + code:21") and others by keysym
("SUPER + equal"). hl.unbind() matches only the spelling it is given, so an
o.rebind() written the other way leaves both binds live and both fire.

collect-binds.lua loads the real config chain (Omarchy defaults + overlay)
against a stub that records hl.bind/hl.unbind. This script maps every keysym
to its keycode with the given xkb layout and prints chords bound twice.
Exit status 1 when any are found.

Usage: bind-conflicts.py [--layout us] [--config ~/.config/hypr/hyprland.lua]
"""

import os
import re
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))

# Chords Omarchy binds twice on purpose (window cycling + raise on ALT+TAB).
INTENTIONAL = {
    "Focus on next window",
    "Focus on previous window",
    "Reveal active window on top",
}


def arg(flag: str, default: str) -> str:
    return sys.argv[sys.argv.index(flag) + 1] if flag in sys.argv else default


def keysym_to_keycode(layout: str) -> dict[str, int]:
    keymap = subprocess.run(
        ["xkbcli", "compile-keymap", "--layout", layout],
        capture_output=True,
        text=True,
        check=True,
    ).stdout
    codes = {
        name: int(code) for name, code in re.findall(r"<(\w+)>\s*=\s*(\d+);", keymap)
    }
    mapping: dict[str, int] = {}
    for name, syms in re.findall(r"key\s+<(\w+)>\s*{[^}]*?\[\s*([^\]]*)\]", keymap):
        # Level 1 only: a shifted level (plus on the equal key) is a different chord.
        first = syms.split(",")[0].strip().lower()
        if name in codes and first:
            mapping.setdefault(first, codes[name])
    return mapping


def main() -> int:
    layout = arg("--layout", "us")
    config = os.path.expanduser(arg("--config", "~/.config/hypr/hyprland.lua"))
    out = subprocess.run(
        ["lua", os.path.join(HERE, "collect-binds.lua"), config],
        capture_output=True,
        text=True,
        check=True,
    ).stdout
    sym_codes = keysym_to_keycode(layout)
    chords: dict[tuple[str, str], list[str]] = {}
    for line in out.splitlines():
        mods, key, desc = (line.split("\t") + ["", ""])[:3]
        match = re.fullmatch(r"code:(\d+)", key)
        if match:
            norm = f"keycode {match.group(1)}"
        elif key.lower() in sym_codes:
            norm = f"keycode {sym_codes[key.lower()]}"
        else:
            norm = key.lower()  # switches, mouse_up/down, XF86 keys missing from layout
        chords.setdefault((mods, norm), []).append(desc or "(no description)")
    conflicts = {
        k: v for k, v in chords.items() if len(v) > 1 and not set(v) <= INTENTIONAL
    }
    for (mods, norm), names in sorted(conflicts.items()):
        print(f"conflict: {mods + ' + ' if mods else ''}{norm}: " + " | ".join(names))
    return 1 if conflicts else 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except subprocess.CalledProcessError as err:
        print(f"{err.cmd[0]} failed:\n{err.stderr}", file=sys.stderr)
        sys.exit(2)
