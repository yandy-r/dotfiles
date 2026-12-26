#!/usr/bin/env bash
# Ticket-id policy: code and config outside tests must not name a YAN-NNNN
# ticket. A comment should state why the code is the way it is; git history
# already links a change to its ticket.
# Not checked: docs and Markdown, tests (tests/, scripts/test-*, *_test.go,
# *.bats), and espanso/, where issue ids are prompt input.
# Exits 1 on a policy failure and 2 when the check cannot run.
# Usage: scripts/ticket-ids-check.sh [REPO_DIR]   (default: this repository)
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
hits=$(git grep -n -I -E 'YAN-[0-9]+' -- . \
    ':!docs' ':!*.md' ':!tests' ':!scripts/test-*' ':!*_test.go' ':!*.bats' ':!espanso') || rc=$?
((rc <= 1)) || {
    echo "error: git grep failed ($rc)" >&2
    exit 2
}

if [[ -n $hits ]]; then
    while IFS= read -r line; do
        echo "FAIL ticket id: $line"
    done <<<"$hits"
    echo "ticket-ids: delete the id and keep the reason." >&2
    exit 1
fi
echo "ticket-ids: ok"
