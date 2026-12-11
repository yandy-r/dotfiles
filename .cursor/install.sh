#!/usr/bin/env bash
# Cloud Agent install script for the dotfiles Go + shell mono-repo.
#
# Idempotent: safe to run repeatedly and against a warm/snapshotted filesystem.
# Installs the toolchain the repository's own verification suite expects
# (CLAUDE.md -> Testing & Verification): Go (version read from go.mod), the Go
# dev tools (golangci-lint at the CI version, built with the matching Go, goimports), shellcheck +
# zsh for the shell verification, and
# the Node dev dependencies. Finishes by building the `dotf` CLI as a smoke test.

set -euo pipefail

GOARCH_TARBALL="linux-amd64"
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

log() { printf '\n=== %s ===\n' "$*"; }
die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }

# Versions come from the files CI reads, so there is no second pin to drift:
#  - Go: go.mod, as actions/setup-go's go-version-file does (a `toolchain`
#    directive wins over the `go` directive).
#  - golangci-lint: the `version:` input of golangci-lint-action in go.yml.
go_version_from_mod() {
  local mod="$1" v
  v="$(awk '$1 == "toolchain" { sub(/^go/, "", $2); print $2; exit }' "$mod")"
  [ -n "$v" ] || v="$(awk '$1 == "go" { print $2; exit }' "$mod")"
  printf '%s' "$v"
}

golangci_version_from_workflow() {
  awk '
    /uses:[[:space:]]*golangci\/golangci-lint-action@/ { in_step = 1; next }
    in_step && /^[[:space:]]*-[[:space:]]/ { in_step = 0 }
    in_step && $1 == "version:" { gsub(/["\047]/, "", $2); print $2; exit }
  ' "$1"
}

GO_VERSION="$(go_version_from_mod "${REPO_ROOT}/go.mod")"
GOLANGCI_VERSION="$(golangci_version_from_workflow "${REPO_ROOT}/.github/workflows/go.yml")"
# dl.google.com tarballs need a full release version (go1.26.0, not go1.26).
[[ "$GO_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] ||
  die "cannot read a full Go version (X.Y.Z) from go.mod: '${GO_VERSION}'"
[[ "$GOLANGCI_VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] ||
  die "cannot read the golangci-lint version from .github/workflows/go.yml: '${GOLANGCI_VERSION}'"

# Elevate only when not already root; the default Cloud Agent user has
# passwordless sudo. Fall back to running the command directly if sudo is absent.
as_root() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  elif command -v sudo >/dev/null 2>&1; then
    sudo "$@"
  else
    "$@"
  fi
}

# --- System packages ------------------------------------------------------
log "System packages (shellcheck, zsh)"
if command -v apt-get >/dev/null 2>&1; then
  as_root apt-get update -qq
  as_root apt-get install -y -qq --no-install-recommends shellcheck zsh ca-certificates curl git
fi

# --- Go toolchain (version from go.mod) -----------------------------------
log "Go ${GO_VERSION}"
need_go=1
if [ -x /usr/local/go/bin/go ] && /usr/local/go/bin/go version 2>/dev/null | grep -q "go${GO_VERSION} "; then
  need_go=0
fi
if [ "$need_go" -eq 1 ]; then
  tmp="$(mktemp -d)"
  curl -fsSL --retry 4 --retry-delay 4 \
    -o "$tmp/go.tgz" \
    "https://dl.google.com/go/go${GO_VERSION}.${GOARCH_TARBALL}.tar.gz"
  as_root rm -rf /usr/local/go
  as_root tar -C /usr/local -xzf "$tmp/go.tgz"
  rm -rf "$tmp"
fi
# Expose go on the default PATH regardless of shell type.
as_root ln -sf /usr/local/go/bin/go /usr/local/bin/go
as_root ln -sf /usr/local/go/bin/gofmt /usr/local/bin/gofmt

export PATH="/usr/local/go/bin:${HOME}/go/bin:${HOME}/.local/bin:${PATH}"
# Pin to the just-installed toolchain; never try to download another via GOTOOLCHAIN.
export GOTOOLCHAIN=local

# --- Go dev tools ---------------------------------------------------------
# golangci-lint refuses to run when built with an older Go than the module
# target, so build it from source with the Go toolchain above.
log "Go dev tools (golangci-lint ${GOLANGCI_VERSION}, goimports)"
go install "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@${GOLANGCI_VERSION}"
go install golang.org/x/tools/cmd/goimports@latest
as_root ln -sf "${HOME}/go/bin/golangci-lint" /usr/local/bin/golangci-lint
as_root ln -sf "${HOME}/go/bin/goimports" /usr/local/bin/goimports

# --- Node dev dependencies ------------------------------------------------
log "Node dev dependencies"
if [ -f package-lock.json ]; then
  npm ci
elif [ -f package.json ]; then
  npm install
fi

# --- Persist PATH + GOTOOLCHAIN for interactive/login shells --------------
log "Persist PATH for login shells"
marker="# --- cloud-agent dev env PATH (managed by .cursor/install.sh) ---"
if ! grep -qF "$marker" "${HOME}/.bashrc" 2>/dev/null; then
  {
    printf '\n%s\n' "$marker"
    printf 'export GOTOOLCHAIN=local\n'
    printf 'export PATH="/usr/local/go/bin:$HOME/go/bin:$HOME/.local/bin:$PATH"\n'
  } >>"${HOME}/.bashrc"
fi

# --- Smoke test: build the CLI -------------------------------------------
log "Build dotf (smoke test)"
go build -o dotf ./cmd/dotf
./dotf version

log "install complete"
