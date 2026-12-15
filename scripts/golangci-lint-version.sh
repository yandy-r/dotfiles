#!/usr/bin/env bash
# Print the golangci-lint version (X.Y.Z) pinned in mise/config.toml.
#
# That pin is the only one in the repo: mise installs it locally, and
# .github/workflows/go.yml, .github/workflows/shell.yml and .cursor/install.sh
# read it through this script. Exits 1 when the pin is missing or is not an
# exact version, so a caller never falls back to some other release.
#
# Usage: golangci-lint-version.sh [config.toml]
set -euo pipefail

config="${1:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/mise/config.toml}"

version="$(sed -n 's/^golangci-lint[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$config")"

if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "golangci-lint-version.sh: no exact golangci-lint pin (X.Y.Z) in ${config}: '${version}'" >&2
  exit 1
fi

printf '%s\n' "$version"
