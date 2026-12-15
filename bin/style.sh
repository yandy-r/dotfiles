#!/usr/bin/env bash
set -euo pipefail

SCRIPT_PATH="${BASH_SOURCE[0]}"
while [[ -L "$SCRIPT_PATH" ]]; do
  SCRIPT_BASE_DIR="$(cd -P "$(dirname "$SCRIPT_PATH")" >/dev/null 2>&1 && pwd)"
  SCRIPT_PATH="$(readlink "$SCRIPT_PATH")"

  if [[ "$SCRIPT_PATH" != /* ]]; then
    SCRIPT_PATH="${SCRIPT_BASE_DIR}/${SCRIPT_PATH}"
  fi
done
SCRIPT_DIR="$(cd -P "$(dirname "$SCRIPT_PATH")" >/dev/null 2>&1 && pwd)"

# shellcheck source=bin/lib/modified-files.sh
source "$SCRIPT_DIR/lib/modified-files.sh"

PROJECT_ROOT="$(detect_project_root)"
readonly PROJECT_ROOT
readonly RUST_PROJECT_DIR="${RUST_PROJECT_DIR:-$PROJECT_ROOT}"
readonly TS_PROJECT_DIR="${TS_PROJECT_DIR:-$PROJECT_ROOT}"
readonly DOCS_PROJECT_DIR="${DOCS_PROJECT_DIR:-$PROJECT_ROOT}"
readonly GO_PROJECT_DIR="${GO_PROJECT_DIR:-$PROJECT_ROOT}"
readonly BUNDLE_DEST_DIR_NAME="scripts"
readonly BUNDLE_MANIFEST_FILE=".style-bundle-manifest"

BUNDLE_MANAGED_FILES=(
  "style.sh"
  "format.sh"
  "lint.sh"
  "init-formatters.sh"
  "go-tools.sh"
  "lib/modified-files.sh"
  "templates/markdownlint.json"
  "templates/prettierrc.json"
  "templates/prettierignore"
  "templates/rustfmt.toml"
  "templates/clippy.toml"
  "templates/biome.json"
  "templates/tsconfig.json"
  "templates/package.json"
)

print_skip() {
  local section_name="$1"
  local reason="$2"
  echo "=== ${section_name} ==="
  echo "Skipping: ${reason}"
}

print_info() {
  echo "[INFO] $*"
}

scope_noun() {
  case "${1:-all}" in
    staged) printf 'staged\n' ;;
    unstaged) printf 'unstaged\n' ;;
    *) printf 'modified\n' ;;
  esac
}

require_command() {
  local command_name="$1"

  if ! command -v "$command_name" >/dev/null 2>&1; then
    echo "Missing required command: ${command_name}" >&2
    return 1
  fi
}

array_contains() {
  local needle="$1"
  shift

  local value
  for value in "$@"; do
    if [[ "$value" == "$needle" ]]; then
      return 0
    fi
  done

  return 1
}

relativize_paths() {
  local base_dir="${1%/}"
  shift

  local path_value
  for path_value in "$@"; do
    if [[ "$path_value" == "$base_dir/"* ]]; then
      printf '%s\n' "${path_value#"$base_dir"/}"
    elif [[ "$path_value" == "$base_dir" ]]; then
      printf '.\n'
    fi
  done
}

path_prefix_for() {
  local target_dir="$1"
  local prefix

  prefix="$(path_relative_to_root "$PROJECT_ROOT" "$target_dir" || true)"
  if [[ -n "$prefix" ]]; then
    printf '%s/\n' "$prefix"
  else
    printf '\n'
  fi
}

directory_has_suffixes() {
  local target_dir="$1"
  shift

  local -a prune_args=()
  build_style_find_prune_args prune_args

  local suffix
  for suffix in "$@"; do
    if find "$target_dir" "${prune_args[@]}" -type f -name "*${suffix}" -print -quit | grep -q .; then
      return 0
    fi
  done

  return 1
}

detect_docs_project() {
  local target_dir="${1:-$DOCS_PROJECT_DIR}"

  [[ -f "$target_dir/package.json" ]] ||
    [[ -f "$target_dir/.prettierrc" ]] ||
    [[ -f "$target_dir/.prettierrc.json" ]] ||
    [[ -f "$target_dir/.prettierrc.yml" ]] ||
    [[ -f "$target_dir/.prettierrc.yaml" ]] ||
    directory_has_suffixes "$target_dir" ".md" ".mdx" ".json" ".jsonc" ".yaml" ".yml"
}

detect_rust_project() {
  local target_dir="${1:-$RUST_PROJECT_DIR}"

  [[ -f "$target_dir/Cargo.toml" ]] ||
    directory_has_suffixes "$target_dir" ".rs"
}

detect_ts_project() {
  local target_dir="${1:-$TS_PROJECT_DIR}"

  [[ -f "$target_dir/package.json" ]] ||
    compgen -G "$target_dir/tsconfig*.json" >/dev/null ||
    [[ -f "$target_dir/biome.json" ]] ||
    [[ -f "$target_dir/biome.jsonc" ]] ||
    directory_has_suffixes "$target_dir" ".ts" ".tsx" ".mts" ".cts" ".js" ".jsx" ".mjs" ".cjs"
}

detect_go_project() {
  local target_dir="${1:-$GO_PROJECT_DIR}"

  [[ -f "$target_dir/go.mod" ]] ||
    directory_has_suffixes "$target_dir" ".go"
}

run_rust_lint() {
  local fix="$1"
  local git_scope="$2"
  local exit_code=0

  if [[ ! -f "$RUST_PROJECT_DIR/Cargo.toml" ]]; then
    print_skip "Rust" "no Cargo.toml found in ${RUST_PROJECT_DIR}"
    return 0
  fi

  if ! require_command cargo; then
    return 1
  fi

  local rust_prefix
  rust_prefix="$(path_prefix_for "$RUST_PROJECT_DIR")"

  if [[ -n "$git_scope" ]]; then
    local -a rust_files=()
    mapfile -t rust_files < <(list_modified_repo_paths "$git_scope" "$rust_prefix" ".rs")

    if (( ${#rust_files[@]} == 0 )); then
      echo "=== Rust ==="
      echo "No $(scope_noun "$git_scope") Rust files."
      return 0
    fi

    echo "=== Rust: rustfmt ==="
    local -a rust_relative_files=()
    mapfile -t rust_relative_files < <(relativize_paths "$RUST_PROJECT_DIR" "${rust_files[@]}")

    if (( fix )); then
      (cd "$RUST_PROJECT_DIR" && cargo fmt --all -- "${rust_relative_files[@]}") || exit_code=1
    else
      (cd "$RUST_PROJECT_DIR" && cargo fmt --all -- --check "${rust_relative_files[@]}") || exit_code=1
    fi

    echo "=== Rust: clippy (workspace scope) ==="
    if (( fix )); then
      (cd "$RUST_PROJECT_DIR" && cargo clippy --all-targets --fix --allow-dirty -- -D warnings) || exit_code=1
    else
      (cd "$RUST_PROJECT_DIR" && cargo clippy --all-targets -- -D warnings) || exit_code=1
    fi

    return "$exit_code"
  fi

  echo "=== Rust: rustfmt ==="
  if (( fix )); then
    (cd "$RUST_PROJECT_DIR" && cargo fmt --all) || exit_code=1
  else
    (cd "$RUST_PROJECT_DIR" && cargo fmt --all -- --check) || exit_code=1
  fi

  echo "=== Rust: clippy ==="
  if (( fix )); then
    (cd "$RUST_PROJECT_DIR" && cargo clippy --all-targets --fix --allow-dirty -- -D warnings) || exit_code=1
  else
    (cd "$RUST_PROJECT_DIR" && cargo clippy --all-targets -- -D warnings) || exit_code=1
  fi

  return "$exit_code"
}

run_ts_lint() {
  local fix="$1"
  local git_scope="$2"
  local exit_code=0

  if [[ ! -f "$TS_PROJECT_DIR/package.json" ]]; then
    print_skip "TypeScript" "no package.json found in ${TS_PROJECT_DIR}"
    return 0
  fi

  if ! require_command npx; then
    return 1
  fi

  local ts_prefix
  ts_prefix="$(path_prefix_for "$TS_PROJECT_DIR")"

  if [[ -n "$git_scope" ]]; then
    local -a ts_biome_files=()
    local -a ts_typecheck_files=()
    mapfile -t ts_biome_files < <(list_modified_repo_paths "$git_scope" "$ts_prefix" \
      ".ts" ".tsx" ".js" ".jsx" ".mjs" ".cjs" ".mts" ".cts" ".css")
    mapfile -t ts_typecheck_files < <(list_modified_repo_paths "$git_scope" "$ts_prefix" \
      ".ts" ".tsx" ".mts" ".cts")

    if (( ${#ts_biome_files[@]} == 0 )); then
      echo "=== TypeScript ==="
      echo "No $(scope_noun "$git_scope") frontend source files."
    else
      echo "=== TypeScript: biome ==="
      local -a ts_relative_biome_files=()
      mapfile -t ts_relative_biome_files < <(relativize_paths "$TS_PROJECT_DIR" "${ts_biome_files[@]}")

      if (( fix )); then
        (cd "$TS_PROJECT_DIR" && npx @biomejs/biome check --fix "${ts_relative_biome_files[@]}") || exit_code=1
      else
        (cd "$TS_PROJECT_DIR" && npx @biomejs/biome ci "${ts_relative_biome_files[@]}") || exit_code=1
      fi
    fi

    if (( ${#ts_typecheck_files[@]} > 0 )); then
      if compgen -G "$TS_PROJECT_DIR/tsconfig*.json" >/dev/null; then
        echo "=== TypeScript: tsc (project scope) ==="
        (cd "$TS_PROJECT_DIR" && npx tsc --noEmit) || exit_code=1
      else
        print_skip "TypeScript: tsc" "no tsconfig*.json found in ${TS_PROJECT_DIR}"
      fi
    fi

    return "$exit_code"
  fi

  echo "=== TypeScript: biome ==="
  local -a ts_biome_files=()
  mapfile -t ts_biome_files < <(list_repo_paths "$ts_prefix" \
    ".ts" ".tsx" ".js" ".jsx" ".mjs" ".cjs" ".mts" ".cts" ".css")

  if (( ${#ts_biome_files[@]} == 0 )); then
    echo "=== TypeScript ==="
    echo "No frontend source files found."
  else
    local -a ts_relative_biome_files=()
    mapfile -t ts_relative_biome_files < <(relativize_paths "$TS_PROJECT_DIR" "${ts_biome_files[@]}")
    (cd "$TS_PROJECT_DIR" && npx @biomejs/biome ci "${ts_relative_biome_files[@]}") || exit_code=1
  fi

  if compgen -G "$TS_PROJECT_DIR/tsconfig*.json" >/dev/null; then
    echo "=== TypeScript: tsc ==="
    (cd "$TS_PROJECT_DIR" && npx tsc --noEmit) || exit_code=1
  else
    print_skip "TypeScript: tsc" "no tsconfig*.json found in ${TS_PROJECT_DIR}"
  fi

  return "$exit_code"
}

# shell_lint_kind prints how a file is checked: "sh" for shellcheck, "zsh" for
# `zsh -n` (shellcheck cannot parse zsh), nothing for a non-shell file. Files
# are matched by suffix, by the bash/zsh rc names (which carry no shebang), or,
# for an extensionless file, by its shebang.
shell_lint_kind() {
  local file="$1"
  # list_repo_paths yields absolute paths; match the rc names repo-relative.
  local path_value="${file#"${PROJECT_ROOT%/}"/}"
  local base="${path_value##*/}"

  case "$path_value" in
    *.sh) echo sh; return 0 ;;
    *.zsh) echo zsh; return 0 ;;
    bash/bashrc | bash/bash_profile | bash/profile) echo sh; return 0 ;;
    zsh/zshrc | zsh/zprofile | zsh/zshenv) echo zsh; return 0 ;;
  esac

  # Only extensionless files (ignoring a leading dot) are read for a shebang.
  base="${base#.}"
  [[ "$base" == *.* ]] && return 0

  local first_line=""
  [[ -f "$file" && ! -L "$file" ]] || return 0
  IFS= read -r first_line < "$file" || true
  if [[ "$first_line" =~ ^\#!.*[/[:space:]]zsh([[:space:]]|$) ]]; then
    echo zsh
  elif [[ "$first_line" =~ ^\#!.*[/[:space:]](ba|da|k)?sh([[:space:]]|$) ]]; then
    echo sh
  fi
}

run_shell_lint() {
  local git_scope="$1"

  if ! require_command shellcheck; then
    return 1
  fi

  local -a candidates=() sh_files=() zsh_files=()
  if [[ -n "$git_scope" ]]; then
    mapfile -t candidates < <(list_modified_repo_paths "$git_scope" "")
  else
    mapfile -t candidates < <(list_repo_paths "")
  fi

  local path_value
  for path_value in "${candidates[@]}"; do
    case "$(shell_lint_kind "$path_value")" in
      sh) sh_files+=("$path_value") ;;
      zsh) zsh_files+=("$path_value") ;;
    esac
  done

  if (( ${#sh_files[@]} == 0 && ${#zsh_files[@]} == 0 )); then
    echo "=== Shell ==="
    if [[ -n "$git_scope" ]]; then
      echo "No $(scope_noun "$git_scope") shell scripts."
    else
      echo "No shell scripts found."
    fi
    return 0
  fi

  local exit_code=0
  if (( ${#sh_files[@]} > 0 )); then
    echo "=== Shell: shellcheck ==="
    shellcheck --severity=warning "${sh_files[@]}" || exit_code=1
  fi

  if (( ${#zsh_files[@]} > 0 )); then
    echo "=== Shell: zsh -n ==="
    if command -v zsh >/dev/null 2>&1; then
      local zsh_file
      for zsh_file in "${zsh_files[@]}"; do
        zsh -n "$zsh_file" || exit_code=1
      done
    else
      print_skip "zsh -n" "zsh is not installed (${#zsh_files[@]} zsh file(s) unchecked)"
    fi
  fi

  return "$exit_code"
}

run_go_lint() {
  local fix="$1"
  local git_scope="$2"

  if ! detect_go_project; then
    print_skip "Go" "no Go files or module found in ${GO_PROJECT_DIR}"
    return 0
  fi

  if ! require_command golangci-lint; then
    echo "=== Go: golangci-lint ==="
    echo "FAILED: Go was not linted. Install golangci-lint (in the dotfiles repo: mise install golangci-lint)." >&2
    return 1
  fi

  if [[ -n "$git_scope" ]]; then
    local go_prefix
    go_prefix="$(path_prefix_for "$GO_PROJECT_DIR")"
    # golangci-lint runs package-wide (./...), so any Go change in scope is a
    # reason to run it, a deletion included: removing a file can break the
    # packages that still use its symbols (YAN-1386).
    local -a go_files=()
    mapfile -t go_files < <(list_changed_repo_paths "$git_scope" "$go_prefix" ".go")

    if (( ${#go_files[@]} == 0 )); then
      echo "=== Go ==="
      echo "No $(scope_noun "$git_scope") Go files."
      return 0
    fi
  fi

  echo "=== Go: golangci-lint ==="
  if (( fix )); then
    (cd "$GO_PROJECT_DIR" && golangci-lint run --fix ./...)
  else
    (cd "$GO_PROJECT_DIR" && golangci-lint run ./...)
  fi
}

run_docs_lint() {
  local fix="$1"
  local git_scope="$2"
  local exit_code=0

  if ! detect_docs_project; then
    print_skip "Markdown" "no package.json, prettier config, or docs files found in ${DOCS_PROJECT_DIR}"
    return 0
  fi

  if ! require_command npx; then
    return 1
  fi

  local docs_prefix
  docs_prefix="$(path_prefix_for "$DOCS_PROJECT_DIR")"

  local -a md_files=()
  if [[ -n "$git_scope" ]]; then
    mapfile -t md_files < <(list_modified_repo_paths "$git_scope" "$docs_prefix" ".md" ".mdx")
    if (( ${#md_files[@]} == 0 )); then
      echo "=== Markdown ==="
      echo "No $(scope_noun "$git_scope") Markdown files."
      return 0
    fi
  else
    mapfile -t md_files < <(list_repo_paths "$docs_prefix" ".md" ".mdx")
    if (( ${#md_files[@]} == 0 )); then
      echo "=== Markdown ==="
      echo "No Markdown files found."
      return 0
    fi
  fi

  local -a md_relative_files=()
  mapfile -t md_relative_files < <(relativize_paths "$DOCS_PROJECT_DIR" "${md_files[@]}")

  if (( fix )); then
    echo "=== Markdown: markdownlint-cli2 --fix ==="
    (cd "$DOCS_PROJECT_DIR" && npx --no -- markdownlint-cli2 --fix "${md_relative_files[@]}") || exit_code=1
  else
    echo "=== Markdown: markdownlint-cli2 ==="
    (cd "$DOCS_PROJECT_DIR" && npx --no -- markdownlint-cli2 "${md_relative_files[@]}") || exit_code=1
  fi

  return "$exit_code"
}

run_rust_format() {
  local git_scope="$1"

  if [[ ! -f "$RUST_PROJECT_DIR/Cargo.toml" ]]; then
    print_skip "Rust" "no Cargo.toml found in ${RUST_PROJECT_DIR}"
    return 0
  fi

  if ! require_command cargo; then
    return 1
  fi

  local rust_prefix
  rust_prefix="$(path_prefix_for "$RUST_PROJECT_DIR")"

  if [[ -n "$git_scope" ]]; then
    local -a rust_files=()
    mapfile -t rust_files < <(list_modified_repo_paths "$git_scope" "$rust_prefix" ".rs")

    if (( ${#rust_files[@]} == 0 )); then
      echo "=== Rust ==="
      echo "No $(scope_noun "$git_scope") Rust files."
      return 0
    fi

    echo "=== Rust: rustfmt ==="
    local -a rust_relative_files=()
    mapfile -t rust_relative_files < <(relativize_paths "$RUST_PROJECT_DIR" "${rust_files[@]}")
    (cd "$RUST_PROJECT_DIR" && cargo fmt --all -- "${rust_relative_files[@]}") || return 1
    return 0
  fi

  echo "=== Rust: rustfmt ==="
  (cd "$RUST_PROJECT_DIR" && cargo fmt --all) || return 1
}

run_ts_format() {
  local git_scope="$1"

  if [[ ! -f "$TS_PROJECT_DIR/package.json" ]]; then
    print_skip "TypeScript/JavaScript" "no package.json found in ${TS_PROJECT_DIR}"
    return 0
  fi

  if ! require_command npx; then
    return 1
  fi

  local ts_prefix
  ts_prefix="$(path_prefix_for "$TS_PROJECT_DIR")"

  if [[ -n "$git_scope" ]]; then
    local -a ts_files=()
    mapfile -t ts_files < <(list_modified_repo_paths "$git_scope" "$ts_prefix" \
      ".ts" ".tsx" ".js" ".jsx" ".mjs" ".cjs" ".mts" ".cts" ".css")

    if (( ${#ts_files[@]} == 0 )); then
      echo "=== TypeScript/JavaScript ==="
      echo "No $(scope_noun "$git_scope") frontend source files."
      return 0
    fi

    echo "=== TypeScript/JavaScript: biome ==="
    local -a ts_relative_files=()
    mapfile -t ts_relative_files < <(relativize_paths "$TS_PROJECT_DIR" "${ts_files[@]}")
    local ts_status=0
    (cd "$TS_PROJECT_DIR" && npx @biomejs/biome format --write "${ts_relative_files[@]}") || ts_status=1
    (cd "$TS_PROJECT_DIR" && npx @biomejs/biome check --fix "${ts_relative_files[@]}") || ts_status=1
    return "$ts_status"
  fi

  echo "=== TypeScript/JavaScript: biome ==="
  local -a ts_files=()
  mapfile -t ts_files < <(list_repo_paths "$ts_prefix" \
    ".ts" ".tsx" ".js" ".jsx" ".mjs" ".cjs" ".mts" ".cts" ".css")

  if (( ${#ts_files[@]} == 0 )); then
    echo "=== TypeScript/JavaScript ==="
    echo "No frontend source files found."
    return 0
  fi

  local -a ts_relative_files=()
  mapfile -t ts_relative_files < <(relativize_paths "$TS_PROJECT_DIR" "${ts_files[@]}")
  local ts_status=0
  (cd "$TS_PROJECT_DIR" && npx @biomejs/biome format --write "${ts_relative_files[@]}") || ts_status=1
  (cd "$TS_PROJECT_DIR" && npx @biomejs/biome check --fix "${ts_relative_files[@]}") || ts_status=1
  return "$ts_status"
}

run_docs_format() {
  local git_scope="$1"

  if ! detect_docs_project; then
    print_skip "Markdown/JSON/YAML" "no package.json, prettier config, or docs files found in ${DOCS_PROJECT_DIR}"
    return 0
  fi

  if ! require_command npx; then
    return 1
  fi

  local docs_prefix
  docs_prefix="$(path_prefix_for "$DOCS_PROJECT_DIR")"

  local -a prettier_args=()
  if [[ -f "$DOCS_PROJECT_DIR/.prettierignore" ]]; then
    prettier_args+=(--ignore-path "$DOCS_PROJECT_DIR/.prettierignore")
  fi
  if [[ -f "$DOCS_PROJECT_DIR/.prettierrc" ]]; then
    prettier_args+=(--config "$DOCS_PROJECT_DIR/.prettierrc")
  fi

  local -a docs_files=()
  if [[ -n "$git_scope" ]]; then
    mapfile -t docs_files < <(list_modified_repo_paths "$git_scope" "$docs_prefix" ".md" ".mdx" ".json" ".jsonc" ".yaml" ".yml")
    if (( ${#docs_files[@]} == 0 )); then
      echo "=== Markdown/JSON/YAML ==="
      echo "No $(scope_noun "$git_scope") Markdown, JSON, or YAML files."
      return 0
    fi
  else
    mapfile -t docs_files < <(list_repo_paths "$docs_prefix" ".md" ".mdx" ".json" ".jsonc" ".yaml" ".yml")
    if (( ${#docs_files[@]} == 0 )); then
      echo "=== Markdown/JSON/YAML ==="
      echo "No Markdown, JSON, or YAML files found."
      return 0
    fi
  fi

  local -a docs_relative_files=()
  mapfile -t docs_relative_files < <(relativize_paths "$DOCS_PROJECT_DIR" "${docs_files[@]}")

  # markdownlint auto-fixes lint rules (prettier does not enforce them); run it
  # first, then let prettier normalize formatting as the formatter of record.
  local -a md_relative_files=()
  local docs_file
  for docs_file in "${docs_relative_files[@]}"; do
    case "$docs_file" in
      *.md | *.mdx) md_relative_files+=("$docs_file") ;;
    esac
  done

  local exit_code=0
  if (( ${#md_relative_files[@]} > 0 )); then
    echo "=== Markdown: markdownlint-cli2 --fix ==="
    (cd "$DOCS_PROJECT_DIR" && npx --no -- markdownlint-cli2 --fix "${md_relative_files[@]}") || exit_code=1
  fi

  echo "=== Markdown/JSON/YAML: prettier ==="
  (cd "$DOCS_PROJECT_DIR" && npx --no -- prettier --write "${docs_relative_files[@]}" "${prettier_args[@]}") || exit_code=1

  return "$exit_code"
}

run_go_format() {
  local git_scope="$1"

  if ! detect_go_project; then
    print_skip "Go" "no Go files or module found in ${GO_PROJECT_DIR}"
    return 0
  fi

  if ! require_command gofmt; then
    return 1
  fi
  if ! require_command goimports; then
    return 1
  fi

  local go_prefix
  go_prefix="$(path_prefix_for "$GO_PROJECT_DIR")"

  local -a go_files=()
  if [[ -n "$git_scope" ]]; then
    mapfile -t go_files < <(list_modified_repo_paths "$git_scope" "$go_prefix" ".go")
    if (( ${#go_files[@]} == 0 )); then
      echo "=== Go ==="
      echo "No $(scope_noun "$git_scope") Go files."
      return 0
    fi
  else
    mapfile -t go_files < <(list_repo_paths "$go_prefix" ".go")
    if (( ${#go_files[@]} == 0 )); then
      echo "=== Go ==="
      echo "No Go files found."
      return 0
    fi
  fi

  echo "=== Go: gofmt ==="
  local -a go_relative_files=()
  mapfile -t go_relative_files < <(relativize_paths "$GO_PROJECT_DIR" "${go_files[@]}")
  local go_status=0
  (cd "$GO_PROJECT_DIR" && gofmt -w "${go_relative_files[@]}") || go_status=1

  echo "=== Go: goimports ==="
  (cd "$GO_PROJECT_DIR" && goimports -w "${go_relative_files[@]}") || go_status=1
  return "$go_status"
}

style_usage() {
  cat <<'EOF'
Usage: style.sh <command> [options]

Commands:
  lint     Run linters for the current project root
  format   Format files for the current project root
  init     Initialize formatter/linter config files and optional local script bundles

Init targets:
  docs, rust, ts, ts-node, go

Init bundle modes:
  --copy   Install or update the managed bundle in DIR/scripts/
  --sync   Install or update the managed bundle and remove stale previously-managed files

Git scope flags (mutually exclusive; accepted by lint and format):
  --modified   All modified files: staged + unstaged + untracked
  --staged     Only files staged in the git index (lint checks their staged content)
  --unstaged   Only unstaged working-tree changes + untracked files

Run `style.sh init --help` for full init options and target details.

Examples:
  style.sh lint --fix --go
  style.sh format --modified --go
  style.sh lint --staged --shell --go
  style.sh format --unstaged --docs
  style.sh init --go --target ~/projects/my-app
  style.sh init --copy --rust --ts-node ~/projects/my-app
EOF
}

lint_usage() {
  cat <<'EOF'
Usage: style.sh lint [--fix] [--modified|--staged|--unstaged] [--rust] [--ts] [--go] [--shell] [--docs] [--all]

Environment overrides:
  PROJECT_ROOT       Explicit project root. Defaults to the git root for $PWD.
  RUST_PROJECT_DIR   Directory containing Cargo.toml. Defaults to PROJECT_ROOT.
  TS_PROJECT_DIR     Directory for package.json / tsconfig.json / biome runs.
                     Defaults to PROJECT_ROOT.
  GO_PROJECT_DIR     Directory for go.mod and Go source files. Defaults to PROJECT_ROOT.

Options:
  --fix       Apply auto-fixes where supported
  --modified  Limit file-based linting to all modified files (staged + unstaged + untracked)
  --staged    Limit file-based linting to files staged in the git index, and
              check their staged content (what `git commit` records): when the
              working tree differs, the index is checked out to a temp dir and
              linted there. With --fix the working-tree copies are fixed.
  --unstaged  Limit file-based linting to unstaged working-tree changes + untracked files
  --rust      Rust only (clippy + rustfmt check)
  --ts        TypeScript only (biome + tsc when tsconfig exists)
  --go        Go only (golangci-lint)
  --shell     Shell scripts only (shellcheck; zsh -n for zsh files)
  --docs      Markdown only (markdownlint-cli2); opt-in, excluded from --all
  --all       All supported lint checks except --docs (default)

--modified, --staged, and --unstaged are mutually exclusive.
--docs is opt-in (not part of the default/--all set) because the repo has a
known markdown backlog; scope it with --modified/--staged/--unstaged.
EOF
}

format_usage() {
  cat <<'EOF'
Usage: style.sh format [--modified|--staged|--unstaged] [--rust] [--ts] [--docs] [--go] [--all]

Environment overrides:
  PROJECT_ROOT       Explicit project root. Defaults to the git root for $PWD.
  RUST_PROJECT_DIR   Directory containing Cargo.toml. Defaults to PROJECT_ROOT.
  TS_PROJECT_DIR     Directory for package.json / biome runs. Defaults to PROJECT_ROOT.
  DOCS_PROJECT_DIR   Directory for prettier runs. Defaults to PROJECT_ROOT.
  GO_PROJECT_DIR     Directory for go.mod and Go source files. Defaults to PROJECT_ROOT.

Options:
  --modified  Limit file-based formatting to all modified files (staged + unstaged + untracked)
  --staged    Limit file-based formatting to files staged in the git index
  --unstaged  Limit file-based formatting to unstaged working-tree changes + untracked files
  --rust      Rust only (rustfmt)
  --ts        TypeScript / JavaScript only (biome)
  --docs      Markdown / JSON / YAML only (markdownlint-cli2 --fix + prettier)
  --go        Go only (gofmt + goimports)
  --all       All supported formatters (default)

--modified, --staged, and --unstaged are mutually exclusive.
EOF
}

init_usage() {
  cat <<'EOF'
Usage: style.sh init [--copy|--sync] [--docs] [--rust] [--ts|--ts-node] [--go] [--all] [--target DIR] [--force] [--yes] [--dry-run] [DIR]

Initialize formatter/linter config files for the current project root or a target directory.

Options:
  --docs             Initialize markdownlint and prettier config files
  --rust             Initialize rustfmt and clippy config files
  --ts               Initialize Node/TypeScript linting config files
  --ts-node          Alias for --ts
  --go               Initialize .golangci.yml config
  --all              Initialize docs, Rust, TS, and Go config files
  --copy             Copy the managed style bundle into DIR/scripts/ before initializing configs
  --sync             Copy the managed style bundle and prune stale previously-managed files
  -t, --target <dir> Target directory
  --force            Overwrite existing files without prompt
  -y, --yes          Non-interactive mode; keep existing files
  --dry-run          Show actions without writing files

Defaults:
  Without --copy/--sync, the target defaults to PROJECT_ROOT.
  With --copy/--sync, the target defaults to the current directory.
EOF
}

copy_file_with_policy() {
  local src="$1"
  local dest="$2"
  local force="$3"
  local assume_yes="$4"
  local dry_run="$5"
  local action="create"

  if [[ -e "$dest" ]]; then
    action="overwrite"
    if (( dry_run )); then
      if (( !force && assume_yes )); then
        print_info "[dry-run] Would keep existing file: $dest"
        return 20
      fi
      print_info "[dry-run] Would ${action}: $dest"
      return 20
    fi

    if (( !force )); then
      if (( assume_yes )); then
        print_info "Keeping existing file: $dest"
        return 10
      fi

      local response
      read -r -p "Overwrite existing file ${dest}? [y/N] " response
      if [[ ! "$response" =~ ^[Yy]$ ]]; then
        print_info "Keeping existing file: $dest"
        return 10
      fi
    fi
  fi

  if (( dry_run )); then
    print_info "[dry-run] Would ${action}: $dest"
    return 20
  fi

  mkdir -p "$(dirname "$dest")"
  cp "$src" "$dest"
  if [[ "$action" == "overwrite" ]]; then
    print_info "Overwrote: $dest"
  else
    print_info "Created: $dest"
  fi
  return 0
}

write_bundle_manifest() {
  local bundle_dir="$1"
  local dry_run="$2"
  local manifest_path="${bundle_dir}/${BUNDLE_MANIFEST_FILE}"

  if (( dry_run )); then
    print_info "[dry-run] Would write manifest: $manifest_path"
    return 0
  fi

  mkdir -p "$bundle_dir"
  {
    printf '# Managed by style.sh init\n'
    local rel_path
    for rel_path in "${BUNDLE_MANAGED_FILES[@]}"; do
      printf '%s\n' "$rel_path"
    done
  } > "$manifest_path"
}

sync_bundle_removals() {
  local bundle_dir="$1"
  local dry_run="$2"
  local manifest_path="${bundle_dir}/${BUNDLE_MANIFEST_FILE}"

  if [[ ! -f "$manifest_path" ]]; then
    return 0
  fi

  local rel_path dest_path
  while IFS= read -r rel_path; do
    [[ -z "$rel_path" ]] && continue
    [[ "$rel_path" == \#* ]] && continue
    if array_contains "$rel_path" "${BUNDLE_MANAGED_FILES[@]}"; then
      continue
    fi

    dest_path="${bundle_dir}/${rel_path}"
    if [[ ! -e "$dest_path" ]]; then
      continue
    fi

    if (( dry_run )); then
      print_info "[dry-run] Would remove stale managed file: $dest_path"
      continue
    fi

    rm -f "$dest_path"
    print_info "Removed stale managed file: $dest_path"
  done < "$manifest_path"
}

install_managed_bundle() {
  local target_dir="$1"
  local sync_mode="$2"
  local force="$3"
  local assume_yes="$4"
  local dry_run="$5"
  local bundle_dir="${target_dir}/${BUNDLE_DEST_DIR_NAME}"
  local exit_code=0

  if (( sync_mode )); then
    sync_bundle_removals "$bundle_dir" "$dry_run"
  fi

  local rel_path src_path dest_path
  local copy_status
  for rel_path in "${BUNDLE_MANAGED_FILES[@]}"; do
    src_path="${SCRIPT_DIR}/${rel_path}"
    dest_path="${bundle_dir}/${rel_path}"

    if [[ ! -f "$src_path" ]]; then
      echo "Managed bundle source missing: $src_path" >&2
      exit 1
    fi

    if copy_file_with_policy "$src_path" "$dest_path" "$force" "$assume_yes" "$dry_run"; then
      copy_status=0
    else
      copy_status=$?
    fi
    case "$copy_status" in
      0|10|20) ;;
      *) exit_code=1 ;;
    esac
  done

  write_bundle_manifest "$bundle_dir" "$dry_run"
  return "$exit_code"
}

_set_git_scope_or_die() {
  local -n _scope_ref="$1"
  local new_scope="$2"
  local usage_fn="$3"

  if [[ -n "$_scope_ref" ]]; then
    echo "Cannot combine --modified, --staged, and --unstaged (already set to '${_scope_ref}')." >&2
    "$usage_fn" >&2
    exit 1
  fi
  _scope_ref="$new_scope"
}

# worktree_matches_index <git_root>
# Succeeds when the working tree holds exactly what the index holds: no tracked
# file differs from its staged copy and no untracked, non-ignored file exists.
# git diff ignores edits to assume-unchanged and skip-worktree files (a
# lowercase or S tag in ls-files -v), so any such file counts as a difference.
worktree_matches_index() {
  local git_root="$1"

  [[ -z "$(git -C "$git_root" ls-files -v | LC_ALL=C grep '^[a-zS] ')" ]] || return 1
  git -C "$git_root" diff --quiet --no-ext-diff || return 1
  [[ -z "$(git -C "$git_root" ls-files --others --exclude-standard --directory --no-empty-directory)" ]]
}

# map_into_snapshot <dir> <git_root> <snapshot_root>
# Prints where dir lands in the index snapshot; a dir outside the repository
# is printed unchanged.
map_into_snapshot() {
  local dir_path="$1"
  local git_root="$2"
  local snapshot_root="$3"
  local relative

  if relative="$(path_relative_to_root "$git_root" "$dir_path")"; then
    printf '%s\n' "${snapshot_root}${relative:+/$relative}"
  else
    printf '%s\n' "$dir_path"
  fi
}

STYLE_SNAPSHOT_TMP=""

# run_lint_in_index_snapshot <lint args...>
# lint --staged must check what `git commit` records, which is the index, not
# the working tree. This exports the whole index into a temporary directory
# (git checkout-index) and runs the same lint there, so per-file linters read
# the staged copies and package-wide ones (golangci-lint) see the staged tree
# without unstaged edits or untracked files. The real repository still says
# which files are staged (STYLE_GIT_ROOT). Returns the lint's exit status.
run_lint_in_index_snapshot() {
  local git_root
  git_root="$(git -C "$PROJECT_ROOT" rev-parse --show-toplevel)"

  # Checked by hand: the caller's || turns set -e off in here, and an empty
  # path would export the index to the filesystem root.
  if ! STYLE_SNAPSHOT_TMP="$(mktemp -d "${TMPDIR:-/tmp}/style-staged.XXXXXX")"; then
    echo "Could not create a temporary directory for lint --staged." >&2
    return 1
  fi
  trap 'rm -rf -- "${STYLE_SNAPSHOT_TMP}"' EXIT
  # Named after the repository, so reported paths still read <repo>/<path>.
  local snapshot_root="${STYLE_SNAPSHOT_TMP}/${git_root##*/}"

  # mkdir: checkout-index creates nothing when the index is empty. git 2.36+
  # leaves skip-worktree files out unless told otherwise; older versions
  # export them and reject the option, hence the second try.
  if ! mkdir "$snapshot_root" ||
    ! { git -C "$git_root" checkout-index --all --force --ignore-skip-worktree-bits --prefix="${snapshot_root}/" 2>/dev/null ||
      git -C "$git_root" checkout-index --all --force --prefix="${snapshot_root}/"; }; then
    echo "Could not check out the index to ${snapshot_root} for lint --staged." >&2
    return 1
  fi

  # Tool installs are not in the index; reuse the repository's own.
  local dir_path snapshot_dir
  for dir_path in "$PROJECT_ROOT" "$TS_PROJECT_DIR" "$DOCS_PROJECT_DIR"; do
    snapshot_dir="$(map_into_snapshot "$dir_path" "$git_root" "$snapshot_root")"
    if [[ -d "${dir_path}/node_modules" && -d "$snapshot_dir" && ! -e "${snapshot_dir}/node_modules" ]]; then
      ln -s "${dir_path}/node_modules" "${snapshot_dir}/node_modules"
    fi
  done

  local run_dir
  run_dir="$(map_into_snapshot "$(pwd -P)" "$git_root" "$snapshot_root")"
  [[ -d "$run_dir" ]] || run_dir="$snapshot_root"

  print_info "The working tree differs from the index; linting the staged content (checked out to ${snapshot_root})."
  (
    cd "$run_dir" &&
      env STYLE_INDEX_SNAPSHOT=1 \
        STYLE_GIT_ROOT="$PROJECT_ROOT" \
        PROJECT_ROOT="$(map_into_snapshot "$PROJECT_ROOT" "$git_root" "$snapshot_root")" \
        RUST_PROJECT_DIR="$(map_into_snapshot "$RUST_PROJECT_DIR" "$git_root" "$snapshot_root")" \
        TS_PROJECT_DIR="$(map_into_snapshot "$TS_PROJECT_DIR" "$git_root" "$snapshot_root")" \
        DOCS_PROJECT_DIR="$(map_into_snapshot "$DOCS_PROJECT_DIR" "$git_root" "$snapshot_root")" \
        GO_PROJECT_DIR="$(map_into_snapshot "$GO_PROJECT_DIR" "$git_root" "$snapshot_root")" \
        "$BASH" "${SCRIPT_DIR}/${SCRIPT_PATH##*/}" lint "$@"
  )
}

run_lint_command() {
  local -a lint_args=("$@")
  local fix=0
  local git_scope=""
  local run_rust=0
  local run_ts=0
  local run_go=0
  local run_shell=0
  local run_docs=0
  local exit_code=0

  while [[ $# -gt 0 ]]; do
    case "$1" in
      --fix) fix=1; shift ;;
      --modified) _set_git_scope_or_die git_scope all lint_usage; shift ;;
      --staged) _set_git_scope_or_die git_scope staged lint_usage; shift ;;
      --unstaged) _set_git_scope_or_die git_scope unstaged lint_usage; shift ;;
      --rust) run_rust=1; shift ;;
      --ts) run_ts=1; shift ;;
      --go) run_go=1; shift ;;
      --shell) run_shell=1; shift ;;
      --docs) run_docs=1; shift ;;
      --all) run_rust=1; run_ts=1; run_go=1; run_shell=1; shift ;;
      --help|-h) lint_usage; exit 0 ;;
      *) echo "Unknown arg for lint: $1" >&2; lint_usage >&2; exit 1 ;;
    esac
  done

  # --docs is opt-in only (the repo has a known markdown backlog); it is excluded
  # from the no-flag default and from --all so bare/full lint stays green.
  if (( !run_rust && !run_ts && !run_go && !run_shell && !run_docs )); then
    run_rust=1
    run_ts=1
    run_go=1
    run_shell=1
  fi

  # --staged checks the index. --fix stays on the working tree, which is where
  # fixes belong; the snapshot run itself never snapshots again.
  if [[ "$git_scope" == staged ]] && (( !fix )) && [[ -z "${STYLE_INDEX_SNAPSHOT:-}" ]] &&
    is_git_repo "$PROJECT_ROOT" && ! worktree_matches_index "$PROJECT_ROOT"; then
    run_lint_in_index_snapshot "${lint_args[@]}" || exit_code=$?
    exit "$exit_code"
  fi

  if (( run_rust )); then
    run_rust_lint "$fix" "$git_scope" || exit_code=1
  fi
  if (( run_ts )); then
    run_ts_lint "$fix" "$git_scope" || exit_code=1
  fi
  if (( run_go )); then
    run_go_lint "$fix" "$git_scope" || exit_code=1
  fi
  if (( run_shell )); then
    run_shell_lint "$git_scope" || exit_code=1
  fi
  if (( run_docs )); then
    run_docs_lint "$fix" "$git_scope" || exit_code=1
  fi

  exit "$exit_code"
}

run_format_command() {
  local git_scope=""
  local run_rust=0
  local run_ts=0
  local run_docs=0
  local run_go=0
  local exit_code=0

  while [[ $# -gt 0 ]]; do
    case "$1" in
      --modified) _set_git_scope_or_die git_scope all format_usage; shift ;;
      --staged) _set_git_scope_or_die git_scope staged format_usage; shift ;;
      --unstaged) _set_git_scope_or_die git_scope unstaged format_usage; shift ;;
      --rust) run_rust=1; shift ;;
      --ts) run_ts=1; shift ;;
      --docs) run_docs=1; shift ;;
      --go) run_go=1; shift ;;
      --all) run_rust=1; run_ts=1; run_docs=1; run_go=1; shift ;;
      --help|-h) format_usage; exit 0 ;;
      *) echo "Unknown arg for format: $1" >&2; format_usage >&2; exit 1 ;;
    esac
  done

  if (( !run_rust && !run_ts && !run_docs && !run_go )); then
    run_rust=1
    run_ts=1
    run_docs=1
    run_go=1
  fi

  if (( run_rust )); then
    run_rust_format "$git_scope" || exit_code=1
  fi
  if (( run_ts )); then
    run_ts_format "$git_scope" || exit_code=1
  fi
  if (( run_docs )); then
    run_docs_format "$git_scope" || exit_code=1
  fi
  if (( run_go )); then
    run_go_format "$git_scope" || exit_code=1
  fi

  if (( exit_code == 0 )); then
    echo "All formatting complete."
  fi
  exit "$exit_code"
}

run_init_command() {
  local init_docs=0
  local init_rust=0
  local init_ts=0
  local init_go=0
  local copy_bundle=0
  local sync_bundle=0
  local force=0
  local dry_run=0
  local assume_yes=0
  local target_dir=''
  local target_set=0

  while [[ $# -gt 0 ]]; do
    case "$1" in
      --docs) init_docs=1; shift ;;
      --rust) init_rust=1; shift ;;
      --ts|--ts-node) init_ts=1; shift ;;
      --go) init_go=1; shift ;;
      --copy) copy_bundle=1; shift ;;
      --sync) sync_bundle=1; shift ;;
      --all) init_docs=1; init_rust=1; init_ts=1; init_go=1; shift ;;
      -t|--target)
        if [[ $# -lt 2 ]]; then
          echo "Missing value for $1" >&2
          init_usage >&2
          exit 1
        fi
        target_dir="$2"
        target_set=1
        shift 2
        ;;
      --force) force=1; shift ;;
      --dry-run) dry_run=1; shift ;;
      -y|--yes) assume_yes=1; shift ;;
      --help|-h)
        init_usage
        exit 0
        ;;
      *)
        if (( target_set )); then
          echo "Unknown arg for init: $1" >&2
          init_usage >&2
          exit 1
        fi
        target_dir="$1"
        target_set=1
        shift
        ;;
    esac
  done

  if (( copy_bundle && sync_bundle )); then
    echo "Use only one of --copy or --sync." >&2
    init_usage >&2
    exit 1
  fi

  if [[ -z "$target_dir" ]]; then
    if (( copy_bundle || sync_bundle )); then
      target_dir="$PWD"
    else
      target_dir="$PROJECT_ROOT"
    fi
  fi

  local resolved_target
  resolved_target="$(cd "$target_dir" >/dev/null 2>&1 && pwd)" || {
    echo "Target directory does not exist: $target_dir" >&2
    exit 1
  }

  if (( !init_docs && !init_rust && !init_ts && !init_go )); then
    if detect_docs_project "$resolved_target"; then
      init_docs=1
    fi
    if detect_rust_project "$resolved_target"; then
      init_rust=1
    fi
    if detect_ts_project "$resolved_target"; then
      init_ts=1
    fi
    if detect_go_project "$resolved_target"; then
      init_go=1
    fi
  fi

  if (( !init_docs && !init_rust && !init_ts && !init_go )); then
    print_info "No supported config families detected. Defaulting to docs initialization."
    init_docs=1
  fi

  if (( copy_bundle || sync_bundle )); then
    install_managed_bundle "$resolved_target" "$sync_bundle" "$force" "$assume_yes" "$dry_run"
  fi

  local -a init_args=()
  if (( init_docs )); then
    init_args+=(--docs)
  fi
  if (( init_rust )); then
    init_args+=(--rust)
  fi
  if (( init_ts )); then
    init_args+=(--ts)
  fi
  if (( init_go )); then
    init_args+=(--go)
  fi
  if (( force )); then
    init_args+=(--force)
  fi
  if (( assume_yes )); then
    init_args+=(--yes)
  fi
  if (( dry_run )); then
    init_args+=(--dry-run)
  fi
  init_args+=(--target "$resolved_target")

  "$SCRIPT_DIR/init-formatters.sh" "${init_args[@]}"
}

main() {
  if (( $# == 0 )); then
    style_usage
    exit 1
  fi

  local command="$1"
  shift

  case "$command" in
    lint)
      run_lint_command "$@"
      ;;
    format)
      run_format_command "$@"
      ;;
    init)
      run_init_command "$@"
      ;;
    --help|-h|help)
      style_usage
      ;;
    *)
      echo "Unknown command: $command" >&2
      style_usage >&2
      exit 1
      ;;
  esac
}

main "$@"
