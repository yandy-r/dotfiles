#!/usr/bin/env bash
# ================================================================
# Formatter Config Initializer
# ================================================================
# Initializes formatter and linter configuration files in a target project:
# - Docs: .markdownlint.json, .prettierrc, .prettierignore
# - Rust: rustfmt.toml, clippy.toml
# - TypeScript/Node: biome.json, tsconfig.json, package.json
# - Go: .golangci.yml via go-tools.sh --generate

set -euo pipefail

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m'

info() {
  echo -e "${GREEN}[INFO]${NC} $*"
}

warn() {
  echo -e "${YELLOW}[WARN]${NC} $*"
}

error() {
  echo -e "${RED}[ERROR]${NC} $*"
}

success() {
  echo -e "${BLUE}[SUCCESS]${NC} $*"
}

usage() {
  cat <<'EOF'
Usage:
  init-formatters.sh [options] [target-directory]

Options:
  --docs               Initialize markdownlint and Prettier config files
  --md                 Initialize markdownlint config files
  --prettier           Initialize Prettier config files
  --rust               Initialize rustfmt and clippy config files
  --ts                 Initialize Node/TypeScript linting config files
  --ts-node            Alias for --ts
  --go                 Initialize .golangci.yml via go-tools.sh --generate
  --all                Initialize docs, Rust, TS, and Go config files
  -t, --target <dir>   Target directory (default: current directory)
  --force              Overwrite existing files without prompt
  -y, --yes            Non-interactive mode (skip overwrite prompts, keep existing files)
  --dry-run            Show actions without writing files
  -h, --help           Show this help

Examples:
  init-formatters.sh --all ~/projects/my-app
  init-formatters.sh --rust --ts --target ~/projects/my-app
  init-formatters.sh --go --dry-run .
EOF
}

resolve_script_dir() {
  local source="${BASH_SOURCE[0]}"
  while [[ -L "${source}" ]]; do
    local dir
    dir="$(cd -P "$(dirname "${source}")" && pwd)"
    source="$(readlink "${source}")"
    [[ "${source}" != /* ]] && source="${dir}/${source}"
  done
  cd -P "$(dirname "${source}")" && pwd
}

SCRIPT_DIR="$(resolve_script_dir)"
readonly SCRIPT_DIR
readonly TEMPLATE_DIR="${SCRIPT_DIR}/templates"
readonly GO_TOOLS_SCRIPT="${SCRIPT_DIR}/go-tools.sh"

if [[ ! -d "${TEMPLATE_DIR}" ]]; then
  error "Template directory not found: ${TEMPLATE_DIR}"
  exit 1
fi

INIT_DOCS=false
INIT_MD=false
INIT_PRETTIER=false
INIT_RUST=false
INIT_TS=false
INIT_GO=false
FORCE=false
DRY_RUN=false
ASSUME_YES=false
TARGET_DIR="${PWD}"
TARGET_SET=false

while [[ $# -gt 0 ]]; do
  case "$1" in
    --docs)
      INIT_DOCS=true
      INIT_MD=true
      INIT_PRETTIER=true
      shift
      ;;
    --md)
      INIT_MD=true
      shift
      ;;
    --prettier)
      INIT_PRETTIER=true
      shift
      ;;
    --rust)
      INIT_RUST=true
      shift
      ;;
    --ts|--ts-node)
      INIT_TS=true
      shift
      ;;
    --go)
      INIT_GO=true
      shift
      ;;
    --all)
      INIT_DOCS=true
      INIT_MD=true
      INIT_PRETTIER=true
      INIT_RUST=true
      INIT_TS=true
      INIT_GO=true
      shift
      ;;
    -t|--target)
      if [[ $# -lt 2 ]]; then
        error "Missing value for $1"
        usage
        exit 1
      fi
      TARGET_DIR="$2"
      TARGET_SET=true
      shift 2
      ;;
    --force)
      FORCE=true
      shift
      ;;
    -y|--yes)
      ASSUME_YES=true
      shift
      ;;
    --dry-run)
      DRY_RUN=true
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    -*)
      error "Unknown option: $1"
      usage
      exit 1
      ;;
    *)
      if [[ "${TARGET_SET}" == true ]]; then
        error "Target directory already set. Unexpected argument: $1"
        usage
        exit 1
      fi
      TARGET_DIR="$1"
      TARGET_SET=true
      shift
      ;;
  esac
done

if [[ "${INIT_DOCS}" == true ]]; then
  INIT_MD=true
  INIT_PRETTIER=true
fi

if [[ "${INIT_MD}" == false && "${INIT_PRETTIER}" == false && "${INIT_RUST}" == false && "${INIT_TS}" == false && "${INIT_GO}" == false ]]; then
  info "No formatter selection provided. Defaulting to --all."
  INIT_DOCS=true
  INIT_MD=true
  INIT_PRETTIER=true
  INIT_RUST=true
  INIT_TS=true
  INIT_GO=true
fi

if [[ ! -d "${TARGET_DIR}" ]]; then
  error "Target directory does not exist: ${TARGET_DIR}"
  exit 1
fi

TARGET_DIR="$(cd "${TARGET_DIR}" && pwd)"

created=0
overwritten=0
skipped=0
failed=0

# Decide what happens to an existing file. Returns 0, and counts the file as
# skipped, when it stays as it is; returns 1 when it is to be overwritten.
keep_existing() {
  local dest="$1"

  if [[ "${FORCE}" == true ]]; then
    return 1
  fi

  if [[ "${ASSUME_YES}" == true ]]; then
    if [[ "${DRY_RUN}" == true ]]; then
      info "[dry-run] Would keep existing file: ${dest}"
    else
      warn "Exists, keeping current file: ${dest}"
    fi
    ((skipped++)) || true
    return 0
  fi

  if [[ "${DRY_RUN}" == true ]]; then
    return 1
  fi

  local response=""
  read -r -p "Overwrite existing file ${dest}? [y/N] " response || true
  if [[ "${response}" =~ ^[Yy]$ ]]; then
    return 1
  fi
  info "Keeping existing file: ${dest}"
  ((skipped++)) || true
  return 0
}

copy_template() {
  local src_rel="$1"
  local dest_rel="$2"
  local src="${TEMPLATE_DIR}/${src_rel}"
  local dest="${TARGET_DIR}/${dest_rel}"
  local action="create"

  if [[ ! -f "${src}" ]]; then
    error "Template not found: ${src}"
    ((failed++)) || true
    return
  fi

  mkdir -p "$(dirname "${dest}")"

  if [[ -e "${dest}" ]]; then
    action="overwrite"
    if keep_existing "${dest}"; then
      return
    fi
  fi

  if [[ "${DRY_RUN}" == true ]]; then
    info "[dry-run] Would ${action}: ${dest}"
    if [[ "${action}" == "overwrite" ]]; then
      ((overwritten++)) || true
    else
      ((created++)) || true
    fi
    return
  fi

  cp "${src}" "${dest}"
  if [[ "${action}" == "overwrite" ]]; then
    success "Overwrote: ${dest}"
    ((overwritten++)) || true
  else
    success "Created: ${dest}"
    ((created++)) || true
  fi
}

generate_go_config() {
  local dest="${TARGET_DIR}/.golangci.yml"
  local action="create"

  if [[ -e "${dest}" ]]; then
    action="overwrite"
    if keep_existing "${dest}"; then
      return
    fi
  fi

  if [[ "${DRY_RUN}" == true ]]; then
    info "[dry-run] Would ${action}: ${dest}"
    if [[ "${action}" == "overwrite" ]]; then
      ((overwritten++)) || true
    else
      ((created++)) || true
    fi
    return
  fi

  # The overwrite decision is already made, so go-tools.sh must not ask again.
  if GO_TOOLS_FORCE=true GO_TOOLS_DRY_RUN=false \
    "${GO_TOOLS_SCRIPT}" "${TARGET_DIR}" --generate; then
    if [[ "${action}" == "overwrite" ]]; then
      ((overwritten++)) || true
    else
      ((created++)) || true
    fi
  else
    ((failed++)) || true
  fi
}

init_ts_config() {
  copy_template "biome.json" "biome.json"
  copy_template "tsconfig.json" "tsconfig.json"

  if [[ -e "${TARGET_DIR}/package.json" ]]; then
    warn "Refusing to overwrite existing package.json: ${TARGET_DIR}/package.json"
    warn "Merge the TypeScript tooling scripts and devDependencies from bin/templates/package.json manually."
    ((skipped++)) || true
    return
  fi

  copy_template "package.json" "package.json"
}

info "Target directory: ${TARGET_DIR}"
info "Selected initializers:"
[[ "${INIT_MD}" == true ]] && info "  - markdownlint"
[[ "${INIT_PRETTIER}" == true ]] && info "  - prettier"
[[ "${INIT_RUST}" == true ]] && info "  - rust"
[[ "${INIT_TS}" == true ]] && info "  - ts"
[[ "${INIT_GO}" == true ]] && info "  - go"
[[ "${DRY_RUN}" == true ]] && warn "Dry run mode enabled; no files will be written"

if [[ "${INIT_MD}" == true ]]; then
  copy_template "markdownlint.json" ".markdownlint.json"
fi

if [[ "${INIT_PRETTIER}" == true ]]; then
  copy_template "prettierrc.json" ".prettierrc"
  copy_template "prettierignore" ".prettierignore"
fi

if [[ "${INIT_RUST}" == true ]]; then
  copy_template "rustfmt.toml" "rustfmt.toml"
  copy_template "clippy.toml" "clippy.toml"
fi

if [[ "${INIT_TS}" == true ]]; then
  init_ts_config
fi

if [[ "${INIT_GO}" == true ]]; then
  generate_go_config
fi

echo
info "Summary:"
echo "  Created: ${created}"
echo "  Overwritten: ${overwritten}"
echo "  Skipped: ${skipped}"
echo "  Failed: ${failed}"

if [[ "${failed}" -gt 0 ]]; then
  exit 1
fi

success "Formatter initialization complete."
