#!/usr/bin/env bash

if [[ -n "${MODIFIED_FILES_SH_LOADED:-}" ]]; then
  return 0
fi
readonly MODIFIED_FILES_SH_LOADED=1
readonly STYLE_EXCLUDED_DIRS=(
  ".git"
  ".hg"
  ".svn"
  "node_modules"
  "vendor"
  "dist"
  "build"
  "coverage"
  "target"
  "out"
  ".cache"
  ".direnv"
  ".venv"
  "venv"
  "tmp"
  "temp"
)

resolve_script_path() {
  local source_path="$1"

  while [[ -L "$source_path" ]]; do
    local source_dir
    source_dir="$(cd -P "$(dirname "$source_path")" >/dev/null 2>&1 && pwd)"
    source_path="$(readlink "$source_path")"

    if [[ "$source_path" != /* ]]; then
      source_path="${source_dir}/${source_path}"
    fi
  done

  local resolved_dir
  resolved_dir="$(cd -P "$(dirname "$source_path")" >/dev/null 2>&1 && pwd)"
  printf '%s/%s\n' "$resolved_dir" "$(basename "$source_path")"
}

canonicalize_dir() {
  local dir_path="$1"
  (cd "$dir_path" >/dev/null 2>&1 && pwd -P)
}

style_path_is_excluded() {
  local path_value="${1#./}"
  local -a path_segments=()
  local segment excluded

  IFS='/' read -r -a path_segments <<< "$path_value"
  for segment in "${path_segments[@]}"; do
    for excluded in "${STYLE_EXCLUDED_DIRS[@]}"; do
      if [[ "$segment" == "$excluded" ]]; then
        return 0
      fi
    done
  done

  return 1
}

build_style_find_prune_args() {
  local -n prune_args_ref="$1"
  prune_args_ref=('(' '-type' 'd' '(')

  local excluded
  local first=1
  for excluded in "${STYLE_EXCLUDED_DIRS[@]}"; do
    if (( !first )); then
      prune_args_ref+=('-o')
    fi
    prune_args_ref+=('-name' "$excluded")
    first=0
  done

  prune_args_ref+=(')' '-prune' ')' '-o')
}

is_git_repo() {
  local root_dir="$1"
  git -C "$root_dir" rev-parse --show-toplevel >/dev/null 2>&1
}

# shellcheck disable=SC2120 # optional start_dir argument
detect_project_root() {
  if [[ -n "${PROJECT_ROOT:-}" ]]; then
    canonicalize_dir "$PROJECT_ROOT"
    return
  fi

  local start_dir="${1:-$PWD}"
  if is_git_repo "$start_dir"; then
    git -C "$start_dir" rev-parse --show-toplevel
    return
  fi

  canonicalize_dir "$start_dir"
}

path_relative_to_root() {
  local root_dir="${1%/}"
  local path_value="${2%/}"

  if [[ "$path_value" == "$root_dir" ]]; then
    printf '\n'
    return 0
  fi

  if [[ "$path_value" == "$root_dir/"* ]]; then
    printf '%s\n' "${path_value#"$root_dir"/}"
    return 0
  fi

  return 1
}

# nul_paths_to_lines
# Reads NUL-separated paths (git -z output) on stdin and prints one per line,
# each once. Git C-quotes non-ASCII and other unusual names in its line output
# ("caf\303\251.sh"), which no suffix filter matches, so the git calls here ask
# for -z instead. A name holding a newline cannot be passed on one line, so it
# is left out.
nul_paths_to_lines() {
  local path_value
  while IFS= read -r -d '' path_value; do
    [[ -z "$path_value" || "$path_value" == *$'\n'* ]] && continue
    printf '%s\n' "$path_value"
  done | awk '!seen[$0]++'
}

# list_scoped_repo_files [root_dir] [scope] [diff_filter]
# Prints repo-relative paths changed in the given git scope. When
# STYLE_GIT_ROOT is set, git is asked there instead of in root_dir: lint
# --staged runs in an index snapshot that is not a repository itself, while
# the scope still comes from the real one. diff_filter is the
# git --diff-filter set for tracked changes (default ACMR: deleted files are
# left out, since there is nothing to format or lint in them). Untracked files
# are listed for the all and unstaged scopes whatever the filter. A filter
# with D also turns off rename detection, so a renamed file lists its old path
# as a deletion next to its new one.
list_scoped_repo_files() {
  local root_dir="${1:-$(detect_project_root)}"
  local scope="${2:-all}"
  local diff_filter="${3:-ACMR}"
  local git_root="${STYLE_GIT_ROOT:-$root_dir}"
  local -a diff_args=(-z --name-only "--diff-filter=${diff_filter}")
  [[ "$diff_filter" == *D* ]] && diff_args+=(--no-renames)

  if ! is_git_repo "$git_root"; then
    return 0
  fi

  case "$scope" in
    all|staged|unstaged) ;;
    *)
      echo "list_scoped_repo_files: unknown scope '${scope}' (expected: all|staged|unstaged)" >&2
      return 1
      ;;
  esac

  (
    cd "$git_root" || return
    case "$scope" in
      all)
        {
          git diff "${diff_args[@]}"
          git diff --cached "${diff_args[@]}"
          git ls-files -z --others --exclude-standard
        } | nul_paths_to_lines
        ;;
      staged)
        git diff --cached "${diff_args[@]}" | nul_paths_to_lines
        ;;
      unstaged)
        {
          git diff "${diff_args[@]}"
          git ls-files -z --others --exclude-standard
        } | nul_paths_to_lines
        ;;
    esac
  )
}

list_repo_files() {
  local root_dir="${1:-$(detect_project_root)}"

  if is_git_repo "$root_dir"; then
    (
      cd "$root_dir" || return
      git ls-files -z --cached --others --exclude-standard | nul_paths_to_lines
    )
    return
  fi

  local -a prune_args=()
  build_style_find_prune_args prune_args

  find "$root_dir" "${prune_args[@]}" -type f -print |
    awk -v root_prefix="${root_dir%/}/" 'index($0, root_prefix) == 1 { print substr($0, length(root_prefix) + 1) }'
}

filter_repo_paths() {
  local root_dir="$1"
  local prefix="$2"
  shift 2

  local path_value suffix
  while IFS= read -r path_value; do
    style_path_is_excluded "$path_value" && continue
    [[ -n "$prefix" && "$path_value" != "$prefix"* ]] && continue

    if (( $# == 0 )); then
      printf '%s/%s\n' "$root_dir" "$path_value"
      continue
    fi

    for suffix in "$@"; do
      if [[ "$path_value" == *"$suffix" ]]; then
        printf '%s/%s\n' "$root_dir" "$path_value"
        break
      fi
    done
  done
}

list_modified_repo_paths() {
  local scope="$1"
  local prefix="$2"
  shift 2

  case "$scope" in
    all|staged|unstaged) ;;
    *)
      echo "list_modified_repo_paths: unknown scope '${scope}' (expected: all|staged|unstaged)" >&2
      return 1
      ;;
  esac

  local root_dir="${PROJECT_ROOT:-$(detect_project_root)}"
  list_scoped_repo_files "$root_dir" "$scope" | filter_repo_paths "$root_dir" "$prefix" "$@"
}

# list_changed_repo_paths <scope> <prefix> [suffix...]
# Like list_modified_repo_paths, but deleted files count too (diff filter
# ACMRD). Use it to decide whether a package-wide check must run: deleting a
# file can break the code that still uses it (YAN-1386). Never hand its output
# to a per-file tool, since deleted paths no longer exist.
list_changed_repo_paths() {
  local scope="$1"
  local prefix="$2"
  shift 2

  case "$scope" in
    all|staged|unstaged) ;;
    *)
      echo "list_changed_repo_paths: unknown scope '${scope}' (expected: all|staged|unstaged)" >&2
      return 1
      ;;
  esac

  local root_dir="${PROJECT_ROOT:-$(detect_project_root)}"
  list_scoped_repo_files "$root_dir" "$scope" ACMRD | filter_repo_paths "$root_dir" "$prefix" "$@"
}

list_repo_paths() {
  local prefix="$1"
  shift

  local root_dir="${PROJECT_ROOT:-$(detect_project_root)}"
  list_repo_files "$root_dir" | filter_repo_paths "$root_dir" "$prefix" "$@"
}
