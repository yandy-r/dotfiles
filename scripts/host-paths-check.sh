#!/usr/bin/env bash
# Host-path policy for the shell config: tracked files under bash/, zsh/ and
# common/ must not hold a literal home directory (/home/<user>/...,
# /Users/<user>/...). Tool installers append PATH lines with the installing
# user's home into ~/.bashrc, ~/.zshrc and ~/.profile, which are symlinks into
# this repo, so those lines land in commits and break every other host. Use
# "$HOME" instead, as common/paths.sh does (setup_user_paths), or put the line
# in the machine-local override (dotfiles.local/).
# /home/linuxbrew (Homebrew on Linux) and /Users/Shared are shared system
# paths, not a user's home, and are allowed.
# Exits 1 on a policy failure and 2 when the check cannot run.
# Usage: scripts/host-paths-check.sh [REPO_DIR]   (default: this repository)
set -euo pipefail
repo=${1:-$(cd "$(dirname "$0")/.." && pwd)}
cd "$repo" 2>/dev/null || {
    echo "error: cannot enter $repo" >&2
    exit 2
}

git rev-parse --is-inside-work-tree >/dev/null 2>&1 || {
    echo "error: $repo is not a git work tree" >&2
    exit 2
}

rc=0
hits=$(git grep -n -I -E '(^|[^A-Za-z0-9_.$}-])/(home|Users)/[A-Za-z0-9._-]+' -- bash zsh common) || rc=$?
((rc <= 1)) || {
    echo "error: git grep failed ($rc)" >&2
    exit 2
}

failures=0
while IFS= read -r line; do
    [[ -n $line ]] || continue
    # Strip the allowed shared paths (whole directory names only, so
    # /home/linuxbrew-alice is still caught), then re-test what is left.
    rest=$(printf '%s\n' "${line#*:*:}" |
        sed -E 's#/(home/linuxbrew|Users/Shared)([^A-Za-z0-9._-]|$)#\2#g')
    if [[ $rest =~ (^|[^A-Za-z0-9_.\$\}-])/(home|Users)/[A-Za-z0-9._-]+ ]]; then
        echo "FAIL hard-coded home path: $line"
        failures=$((failures + 1))
    fi
done <<<"$hits"

if ((failures > 0)); then
    echo "host-paths: $failures hard-coded home path(s) in bash/, zsh/ or common/." >&2
    echo 'Use "$HOME" (see setup_user_paths in common/paths.sh) or a dotfiles.local/ override.' >&2
    exit 1
fi
echo "host-paths: ok"
