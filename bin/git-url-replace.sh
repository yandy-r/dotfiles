#!/usr/bin/env bash
# ================================================================
# Git URL Replacer - Replace Git Remote URLs
# ================================================================
# Searches for .git/config files in given paths and points the git@, ssh://
# and https:// URLs of their remotes to a different host

set -euo pipefail

# Source platform detection for cross-platform compatibility
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DOTFILES_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

if [[ -f "$DOTFILES_ROOT/common/platform.sh" ]]; then
    # shellcheck source=../common/platform.sh
    source "$DOTFILES_ROOT/common/platform.sh"
fi

# ================================================================
# CONFIGURATION
# ================================================================

# Default configuration
DEFAULT_TARGET_HOST="gitea"
DEFAULT_USERNAME="yandy"

# Runtime configuration
TARGET_HOST="${DEFAULT_TARGET_HOST}"
TARGET_USERNAME="${DEFAULT_USERNAME}"
DRY_RUN=false
VERBOSE=false

# ================================================================
# HELPER FUNCTIONS
# ================================================================

print_usage() {
    cat <<EOF
Usage: $(basename "$0") [OPTIONS] [PATHS...]

Replace Git remote URLs in .git/config files to point to a different host.

OPTIONS:
    -d, --dry-run          Show what would be changed without making changes
    -v, --verbose          Show detailed output
    -h, --help             Show this help message
    -u, --user USERNAME    Target username (default: $DEFAULT_USERNAME)
    -H, --host HOST        Target host (default: $DEFAULT_TARGET_HOST)

ARGUMENTS:
    PATHS                  One or more paths to search (defaults to current directory)

EXAMPLES:
    # Replace in current directory (uses defaults: git@gitea:yandy)
    $(basename "$0")

    # Replace in specific directories (dry run)
    $(basename "$0") --dry-run ~/projects ~/work

    # Replace with custom host and user
    $(basename "$0") --host gitlab --user myuser ~/projects

    # Replace with verbose output
    $(basename "$0") -v ~/projects

DESCRIPTION:
    Searches recursively for .git/config files in the specified paths and
    replaces Git remote URLs to point to a different host.

    Only remote.<name>.url and remote.<name>.pushurl values change. Other
    URLs (lfs.url, submodule.*.url, url.*.insteadOf) are left alone.

    Converts both SSH and HTTPS URLs, with or without a port:
      git@github.com:user/repo.git          -> git@gitea:yandy/repo.git
      ssh://git@github.com:22/user/repo.git -> git@gitea:yandy/repo.git
      https://github.com/user/repo.git      -> git@gitea:yandy/repo.git

EOF
}

log_info() {
    echo "[INFO] $*"
}

log_success() {
    echo "[SUCCESS] $*"
}

log_error() {
    echo "[ERROR] $*" >&2
}

log_verbose() {
    if [[ "$VERBOSE" == true ]]; then
        echo "[VERBOSE] $*"
    fi
}

# ================================================================
# CORE FUNCTIONS
# ================================================================

# Find all .git/config files in given path
find_git_configs() {
    local search_path="$1"
    
    if [[ ! -d "$search_path" ]]; then
        log_error "Path does not exist: $search_path"
        return 1
    fi
    
    find "$search_path" -type f -path "*/.git/config" 2>/dev/null
}

# Print the target URL for a remote URL. Returns 1 for a form that is not
# rewritten (local paths, other SSH users, URLs without an owner and a repo).
convert_url() {
    local url="$1"
    # The host may be a bracketed IPv6 address. Only ssh:// and https:// URLs
    # can carry a port; in an scp-like URL the colon starts the path.
    local scp_re='^git@(\[[^]]+\]|[^]:/[]+):[^/]+/(.+)$'
    local ssh_re='^ssh://git@[^/]+/[^/]+/(.+)$'
    local http_re='^https?://[^/]+/[^/]+/(.+)$'
    local repo

    if [[ "$url" =~ $scp_re ]]; then
        repo="${BASH_REMATCH[2]}"
    elif [[ "$url" =~ $ssh_re ]] || [[ "$url" =~ $http_re ]]; then
        repo="${BASH_REMATCH[1]}"
    else
        return 1
    fi

    printf 'git@%s:%s/%s\n' "$TARGET_HOST" "$TARGET_USERNAME" "$repo"
}

# Replace the remote.<name>.url and pushurl values in a config file. Sets
# FILE_CHANGED to true when a value changed (or would change in a dry run).
FILE_CHANGED=false
replace_in_file() {
    local file="$1"
    local key_re='^remote\..*\.(url|pushurl)$'
    local nl=$'\n'
    local entry key old new status=0 i
    local -a keys=() olds=() news=()
    FILE_CHANGED=false

    # git config exits 1 when no key matches and higher when it cannot read
    # the file. The loop below cannot see its exit status, so check it here.
    git config --file "$file" --get-regexp "$key_re" >/dev/null || status=$?
    if [[ $status -eq 1 ]]; then
        log_verbose "Skipping (no remote URLs found): $file"
        return 0
    elif [[ $status -ne 0 ]]; then
        log_error "Failed to read: $file"
        return 1
    fi

    # With --null each entry is "<key>\n<value>"; a key without a value has no
    # newline.
    while IFS= read -r -d '' entry; do
        [[ "$entry" == *"$nl"* ]] || continue
        key="${entry%%"$nl"*}"
        old="${entry#*"$nl"}"
        new="$(convert_url "$old")" || continue
        [[ "$new" != "$old" ]] || continue
        keys+=("$key")
        olds+=("$old")
        news+=("$new")
    done < <(git config --file "$file" --null --get-regexp "$key_re")

    if [[ ${#keys[@]} -eq 0 ]]; then
        log_verbose "Skipping (no matching URLs found): $file"
        return 0
    fi

    if [[ "$DRY_RUN" == true ]]; then
        log_info "[DRY RUN] Would replace in: $file"
    else
        local backup_file
        if ! backup_file="$(mktemp "${file}.XXXXXX")" || ! cp -p "$file" "$backup_file"; then
            [[ -z "$backup_file" ]] || rm -f "$backup_file"
            log_error "Failed to back up: $file"
            return 1
        fi

        # A key can hold several values, so match the old value as well.
        for i in "${!keys[@]}"; do
            if ! git config --file "$file" --fixed-value --replace-all \
                "${keys[i]}" "${news[i]}" "${olds[i]}"; then
                if mv -f "$backup_file" "$file"; then
                    log_error "Failed to replace in: $file"
                else
                    log_error "Failed to replace in: $file (original saved as $backup_file)"
                fi
                return 1
            fi
        done
        rm -f "$backup_file"
        log_success "Replaced in: $file"
    fi

    FILE_CHANGED=true
    for i in "${!keys[@]}"; do
        log_verbose "  OLD: ${keys[i]} = ${olds[i]}"
        log_verbose "  NEW: ${keys[i]} = ${news[i]}"
    done
}

# Process a single path
process_path() {
    local search_path="$1"
    local config_count=0
    local modified_count=0
    local process_failed=false
    
    log_info "Processing path: $search_path"
    log_verbose "Searching for .git/config files..."
    
    # Find all .git/config files
    while IFS= read -r config_file; do
        config_count=$((config_count + 1))
        log_verbose "Found: $config_file"
        
        if replace_in_file "$config_file"; then
            if [[ "$FILE_CHANGED" == true ]]; then
                modified_count=$((modified_count + 1))
            fi
        else
            process_failed=true
        fi
    done < <(find_git_configs "$search_path")
    
    if [[ $config_count -eq 0 ]]; then
        log_info "No .git/config files found in: $search_path"
    else
        log_info "Found $config_count .git/config file(s) in: $search_path"
        if [[ "$DRY_RUN" == true ]]; then
            log_info "Would modify $modified_count file(s)"
        else
            log_success "Modified $modified_count file(s)"
        fi
    fi
    
    # Return success unless a file replacement failed
    if [[ "$process_failed" == true ]]; then
        return 1
    fi
    return 0
}

# ================================================================
# MAIN FUNCTION
# ================================================================

main() {
    local paths=()
    
    # Parse arguments
    while [[ $# -gt 0 ]]; do
        case "$1" in
            -d|--dry-run)
                DRY_RUN=true
                shift
                ;;
            -v|--verbose)
                VERBOSE=true
                shift
                ;;
            -u|--user)
                if [[ -z "${2:-}" ]] || [[ "$2" == -* ]]; then
                    log_error "Option --user requires a username argument"
                    exit 1
                fi
                TARGET_USERNAME="$2"
                shift 2
                ;;
            -H|--host)
                if [[ -z "${2:-}" ]] || [[ "$2" == -* ]]; then
                    log_error "Option --host requires a hostname argument"
                    exit 1
                fi
                TARGET_HOST="$2"
                shift 2
                ;;
            -h|--help)
                print_usage
                exit 0
                ;;
            -*)
                log_error "Unknown option: $1"
                print_usage
                exit 1
                ;;
            *)
                paths+=("$1")
                shift
                ;;
        esac
    done
    
    # Use current directory if no paths specified
    if [[ ${#paths[@]} -eq 0 ]]; then
        paths=(".")
    fi
    
    # Validate all paths first
    for path in "${paths[@]}"; do
        if [[ ! -d "$path" ]]; then
            log_error "Path does not exist: $path"
            exit 1
        fi
    done
    
    # Show configuration
    log_info "Git URL Replacer"
    log_info "Target Host: $TARGET_HOST"
    log_info "Target User: $TARGET_USERNAME"
    log_info "Target Format: git@${TARGET_HOST}:${TARGET_USERNAME}/<repo>.git"
    if [[ "$DRY_RUN" == true ]]; then
        log_info "Mode: DRY RUN (no changes will be made)"
    fi
    echo ""
    
    # Process each path
    local total_success=0
    local total_failed=0
    
    for path in "${paths[@]}"; do
        # Resolve to absolute path
        local abs_path
        abs_path="$(cd "$path" && pwd)"
        
        if process_path "$abs_path"; then
            total_success=$((total_success + 1))
        else
            total_failed=$((total_failed + 1))
        fi
        echo ""
    done
    
    # Summary
    log_info "Summary:"
    log_info "  Processed paths: ${#paths[@]}"
    log_success "  Successful: $total_success"
    if [[ $total_failed -gt 0 ]]; then
        log_error "  Failed: $total_failed"
        exit 1
    fi
    
    if [[ "$DRY_RUN" == true ]]; then
        echo ""
        log_info "This was a dry run. Re-run without --dry-run to apply changes."
    fi
}

# ================================================================
# ENTRY POINT
# ================================================================

main "$@"
