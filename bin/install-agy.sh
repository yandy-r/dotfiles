#!/usr/bin/env bash

# Install the Antigravity CLI (agy) with Google's official installer, the native
# install route on both macOS and Linux. There is deliberately no fallback to any
# other method (Homebrew cask, npm, ...): if the official installer fails, this
# script fails.
set -euo pipefail

SCRIPT_NAME="$(basename "$0")"
readonly SCRIPT_NAME
readonly LOG_PREFIX="[AGY-INSTALL]"
readonly DEFAULT_INSTALL_DIR="$HOME/.local/bin"
AGY_INSTALL_URL="${AGY_INSTALL_URL:-https://antigravity.google/cli/install.sh}"
ACTION="${ACTION:-install}"
FORCE_INSTALL="${FORCE_INSTALL:-false}"
DRY_RUN="${DRY_RUN:-false}"
AGY_INSTALL_DIR="${AGY_INSTALL_DIR:-$DEFAULT_INSTALL_DIR}"

# Shell startup files the upstream `agy install` step may edit (PATH line,
# legacy alias cleanup). They are usually symlinks into this dotfiles repo, which
# manages PATH itself, so they are snapshotted before the installer runs and put
# back afterwards.
readonly SHELL_FILES=(
	.bashrc
	.bash_profile
	.bash_login
	.profile
	.zshrc
	.zprofile
	.zshenv
	.zlogin
	.config/fish/config.fish
)

usage() {
	cat <<EOF
Usage: $SCRIPT_NAME [OPTIONS]

Install the Antigravity CLI (agy) on macOS or Linux, including WSL.

OPTIONS:
    --install           Install (default); skip when already present
    --update            Reinstall the latest release, even when present
    --uninstall         Remove the agy binary; keep configuration and data
    --force             Reinstall even when already present; approve prompts
    --dir PATH          Installation directory (default: ~/.local/bin)
    --check             Print the installed version
    --dry-run           Preview without downloads or changes
    -h, --help          Show this help

ENVIRONMENT:
    ACTION              install, update, uninstall, or check
    AGY_INSTALL_DIR     Binary directory (default: ~/.local/bin)
    FORCE_INSTALL       true to reinstall and approve prompts
    DRY_RUN             true to preview changes
    NON_INTERACTIVE     true to approve prompts (used by dotf)
    NONINTERACTIVE      1 to approve prompts

Uses the official installer only: $AGY_INSTALL_URL
(upstream verifies the release SHA512). Only the binary in AGY_INSTALL_DIR is
managed; an agy installed another way (e.g. a Homebrew cask) is refused, not
shadowed. agy also self-updates in the background while it runs.

Shell startup files (~/.bashrc, ~/.zshrc, ~/.profile, fish config, ...) are
restored if the installer edits them: these dotfiles manage PATH, and
~/.local/bin is already on it. ~/.gemini (settings, auth) is never touched.
EOF
}

log() { printf '%s %s\n' "$LOG_PREFIX" "$*" >&2; }
error_exit() {
	log "ERROR: $*"
	exit 1
}

confirm() {
	local response
	if [[ "$FORCE_INSTALL" == true || "${NON_INTERACTIVE:-false}" == true || "${NONINTERACTIVE:-0}" == 1 ]]; then
		return 0
	fi
	[[ -t 0 && -t 1 ]] || error_exit "Set NON_INTERACTIVE=true to approve this action, or use --dry-run"
	printf '%s %s [y/N]: ' "$LOG_PREFIX" "$1" >&2
	read -r response
	case "$response" in
	[yY] | [yY][eE][sS]) return 0 ;;
	*) error_exit "Cancelled" ;;
	esac
}

parse_args() {
	while (($# > 0)); do
		case "$1" in
		--install) ACTION=install ;;
		--update) ACTION=update ;;
		--uninstall) ACTION=uninstall ;;
		--check) ACTION=check ;;
		--force) FORCE_INSTALL=true ;;
		--dry-run) DRY_RUN=true ;;
		--dir)
			[[ $# -ge 2 && -n "$2" && "$2" != --* ]] || error_exit "$1 requires a value"
			AGY_INSTALL_DIR="$2"
			shift
			;;
		-h | --help)
			usage
			exit 0
			;;
		*) error_exit "Unknown option: $1" ;;
		esac
		shift
	done
	case "$ACTION" in
	install | update | uninstall | check) ;;
	*) error_exit "Invalid action: $ACTION" ;;
	esac
	[[ "$AGY_INSTALL_DIR" == /* && "$AGY_INSTALL_DIR" != / ]] || error_exit "Installation directory must be an absolute path other than /"
	AGY_INSTALL_DIR="${AGY_INSTALL_DIR%/}"
}

target_path() { printf '%s/agy\n' "$AGY_INSTALL_DIR"; }

# Prints an agy on PATH that is NOT the managed binary (e.g. a Homebrew cask).
# A system-wide mise config (e.g. Omarchy's /etc/mise/conf.d/omarchy-tools.toml,
# which keeps its agent CLIs auto-updated) already provides the tool through a
# mise shim: defer to it instead of failing on a "foreign" install.
system_mise_provides() {
	local found="$1" tool="$2" dir="${DOTF_SYSTEM_MISE_CONF_DIR:-/etc/mise/conf.d}"
	case "$found" in
	*/mise/shims/* | */mise/installs/* | */mise/command-wrappers/*) ;;
	*) return 1 ;;
	esac
	local -a files=("$dir"/*.toml)
	[[ -n "${DOTF_SYSTEM_MISE_CONF_DIR:-}" ]] || files+=(/etc/mise/config.toml)
	local file
	for file in "${files[@]}"; do
		[[ -f "$file" ]] || continue
		# A key of the [tools] table: bare, "quoted" or 'quoted', any indent.
		awk -v t="$tool" -v q="'" '
			function key(line, k, rest) {
				if (substr(line, 1, length(k)) != k) return 0
				rest = substr(line, length(k) + 1)
				sub(/^[ \t]+/, "", rest)
				return substr(rest, 1, 1) == "="
			}
			{ line = $0; sub(/^[ \t]+/, "", line) }
			line ~ /^\[/ { s = line; sub(/[ \t]*(#.*)?$/, "", s); gsub(/[ \t]/, "", s); tools = (s == "[tools]"); next }
			tools && (key(line, t) || key(line, "\"" t "\"") || key(line, q t q)) { hit = 1; exit }
			END { exit !hit }
		' "$file" && return 0
	done
	return 1
}

foreign_agy() {
	local found
	found="$(command -v agy 2>/dev/null)" || return 1
	[[ "$found" != "$(target_path)" ]] || return 1
	printf '%s\n' "$found"
}

TEMP_DIR=""
BACKUP_BINARY=""
SHELL_SNAPSHOT_PENDING=false
INSTALL_PENDING=false
cleanup() {
	# An interrupted installer (Ctrl+C, SIGTERM) never reaches the normal
	# restore, so put the shell startup files back before dropping the snapshot.
	if [[ "$SHELL_SNAPSHOT_PENDING" == true ]] && ! restore_shell_files; then
		# Never delete the only copy of a shell file we could not put back.
		log "ERROR: shell startup file snapshots are kept in $TEMP_DIR/shell; restore them by hand"
		TEMP_DIR=""
	fi
	# Any unsuccessful update (failed, interrupted, or a new binary that fails
	# validation) puts the previous binary back. A successful update deletes the
	# backup before getting here.
	if [[ "$INSTALL_PENDING" == true && -z "$BACKUP_BINARY" ]]; then
		# A fresh install that failed or did not validate must not leave a binary
		# that the next run (and dotf's path probe) would treat as installed.
		rm -f -- "$(target_path)" || true
	fi
	if [[ -n "$BACKUP_BINARY" && -f "$BACKUP_BINARY" ]]; then
		rm -f -- "$(target_path)" || true
		if ! mv -f -- "$BACKUP_BINARY" "$(target_path)"; then
			# Never delete the only working copy.
			log "ERROR: could not restore the previous agy; it is kept at $BACKUP_BINARY"
			TEMP_DIR=""
		fi
	fi
	if [[ -n "$TEMP_DIR" ]]; then rm -rf -- "$TEMP_DIR"; fi
	TEMP_DIR=""
	BACKUP_BINARY=""
}

# Record each shell startup file's content, or its absence, before the
# installer. Returns non-zero on any failure (e.g. a full disk), so the caller
# never runs the installer without a complete snapshot to restore from.
snapshot_shell_files() {
	local rel file saved
	rm -rf -- "$TEMP_DIR/shell" && mkdir -p "$TEMP_DIR/shell" || return 1
	for rel in "${SHELL_FILES[@]}"; do
		file="$HOME/$rel"
		saved="$TEMP_DIR/shell/${rel//\//__}"
		if [[ -f "$file" ]]; then
			cp -- "$file" "$saved" || return 1
		elif [[ ! -e "$file" && ! -L "$file" ]]; then
			: >"$saved.absent" || return 1
		fi
	done
	SHELL_SNAPSHOT_PENDING=true
}

# Undo any installer edit to a shell startup file. Content is written back
# through the existing path, so a symlink into the dotfiles repo stays a symlink
# and its target regains the exact bytes it had before.
restore_shell_files() {
	local rel file saved failed=false
	for rel in "${SHELL_FILES[@]}"; do
		file="$HOME/$rel"
		saved="$TEMP_DIR/shell/${rel//\//__}"
		if [[ -f "$saved" ]]; then
			if ! cmp -s -- "$saved" "$file"; then
				log "Restoring $file (the upstream installer edited it; these dotfiles manage PATH)"
				cat -- "$saved" >"$file" || {
					log "ERROR: could not restore $file"
					failed=true
				}
			fi
		elif [[ -f "$saved.absent" && -f "$file" && ! -L "$file" ]]; then
			log "Removing $file (created by the upstream installer)"
			rm -f -- "$file" || {
				log "ERROR: could not remove $file"
				failed=true
			}
		fi
	done
	# Keep the snapshot pending (and on disk) until every file is restored.
	[[ "$failed" == false ]] || return 1
	SHELL_SNAPSHOT_PENDING=false
}

run_official_installer() {
	local -a args=()
	if [[ "$AGY_INSTALL_DIR" != "$DEFAULT_INSTALL_DIR" ]]; then args=(--dir "$AGY_INSTALL_DIR"); fi
	local attempt rc=0
	for attempt in 1 2 3; do
		snapshot_shell_files || error_exit "Could not snapshot shell startup files; not running the installer"
		# The install dir goes first on PATH so the installer's setup step sees
		# agy as already reachable.
		PATH="$AGY_INSTALL_DIR:$PATH" bash "$TEMP_DIR/install.sh" ${args[@]+"${args[@]}"} && rc=0 || rc=$?
		restore_shell_files || error_exit "Could not restore shell startup files after the installer"
		((rc != 0)) || return 0
		log "WARNING: official installer failed (exit $rc, attempt $attempt/3)"
		# A failed attempt must not leave a half-installed binary that the next
		# attempt would mistake for a finished install.
		rm -f -- "$(target_path)"
		if ((attempt < 3)); then sleep $((attempt * 5)); fi
	done
	return "$rc"
}

install_binary() {
	local target foreign
	target="$(target_path)"
	if foreign="$(foreign_agy)"; then
		if system_mise_provides "$foreign" antigravity-cli; then
			log "agy is provided by the system mise config (/etc/mise/conf.d) at $foreign; nothing to install"
			return 0
		fi
		error_exit "agy is installed at $foreign; remove it with the tool that installed it, then rerun (only the official installer is supported)"
	fi
	if [[ -e "$target" || -L "$target" ]]; then
		[[ -f "$target" && ! -L "$target" ]] || error_exit "Refusing to replace a symlink/directory at $target"
		if [[ "$ACTION" == install && "$FORCE_INSTALL" != true ]]; then
			log "Already installed at $target; use --update or --force to reinstall"
			return
		fi
	fi
	case "$(uname -s)" in
	Darwin | Linux) ;;
	*) error_exit "Only macOS and Linux are supported" ;;
	esac
	log "Installing agy to $target using the official installer $AGY_INSTALL_URL"
	if [[ "$DRY_RUN" == true ]]; then return; fi
	command -v curl >/dev/null 2>&1 || error_exit "curl is required"
	confirm "Download and execute the official Antigravity CLI installer?"
	TEMP_DIR="$(mktemp -d)"
	trap cleanup EXIT
	# Turn signals into a normal exit so the EXIT trap restores everything.
	trap 'exit 130' INT
	trap 'exit 143' TERM
	# Download completely before execution; a failed/partial download must not run.
	curl -fsSL --connect-timeout 10 --max-time 120 "$AGY_INSTALL_URL" -o "$TEMP_DIR/install.sh" ||
		error_exit "Failed to download $AGY_INSTALL_URL"
	# Upstream no-ops when the binary exists, so an update moves it aside first
	# and puts it back if the new install fails.
	if [[ -f "$target" ]]; then
		BACKUP_BINARY="$TEMP_DIR/agy.previous"
		mv -f -- "$target" "$BACKUP_BINARY"
	fi
	INSTALL_PENDING=true
	if ! run_official_installer; then
		error_exit "Official installer failed after 3 attempts${BACKUP_BINARY:+; the previous agy was restored}"
	fi
	[[ -x "$target" ]] || error_exit "The official installer did not create $target${BACKUP_BINARY:+; the previous agy was restored}"
	"$target" --version >&2 || error_exit "Installed agy cannot start${BACKUP_BINARY:+; the previous agy was restored}"
	INSTALL_PENDING=false
	if [[ -n "$BACKUP_BINARY" ]]; then rm -f -- "$BACKUP_BINARY"; fi
	cleanup
	trap - EXIT INT TERM
	case ":$PATH:" in
	*:"$AGY_INSTALL_DIR":*) ;;
	*) log "WARNING: $AGY_INSTALL_DIR is not on PATH; open a new shell or add it to run agy" ;;
	esac
	log "Installed. Run agy to sign in and start a session."
}

uninstall_binary() {
	local target foreign
	target="$(target_path)"
	if [[ ! -e "$target" && ! -L "$target" ]]; then
		if foreign="$(foreign_agy)"; then
			error_exit "agy is installed at $foreign; remove it with the tool that installed it"
		fi
		log "agy is not installed at $target"
		return
	fi
	[[ -f "$target" && ! -L "$target" ]] || error_exit "Refusing to remove a symlink/directory at $target"
	log "Removing $target; configuration and data (~/.gemini) will be preserved"
	if [[ "$DRY_RUN" == true ]]; then return; fi
	confirm "Uninstall the Antigravity CLI binary?"
	rm -f -- "$target"
}

main() {
	parse_args "$@"
	case "$ACTION" in
	install | update) install_binary ;;
	uninstall) uninstall_binary ;;
	check)
		local target
		target="$(target_path)"
		[[ -x "$target" ]] || error_exit "agy is not installed at $target"
		"$target" --version
		;;
	esac
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then main "$@"; fi
