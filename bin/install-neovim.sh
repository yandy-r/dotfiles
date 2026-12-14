#!/usr/bin/env bash

set -euo pipefail

SCRIPT_NAME="$(basename "${0}")"
readonly SCRIPT_NAME
readonly LOG_PREFIX="[NVIM-INSTALL]"

# Configuration
NVIM_VERSION="${NVIM_VERSION:-stable}"
INSTALL_DIR="${INSTALL_DIR:-/opt}"
DRY_RUN="${DRY_RUN:-false}"

usage() {
	cat <<EOF
Usage: $SCRIPT_NAME [OPTIONS]

Install Neovim from official GitHub releases with pre-release support.

OPTIONS:
    --version VERSION   Neovim version to install (default: stable)
                        Use 'nightly' for latest pre-release
                        Use 'stable' for latest stable release
                        Use specific version like 'v0.10.4'
    --update            Update an existing installation (uses stable by default)
    --install-dir DIR   Installation directory (default: /opt)
    --dry-run           Show what would be installed without actually installing
    -h, --help          Show this help message

ENVIRONMENT VARIABLES:
    NVIM_VERSION       Neovim version to install
    INSTALL_DIR        Installation directory
    DRY_RUN            Enable dry-run mode (true/false)

EXAMPLES:
    $SCRIPT_NAME --version nightly
    $SCRIPT_NAME --version stable
    $SCRIPT_NAME --version v0.10.4
    DRY_RUN=true $SCRIPT_NAME
EOF
	exit "${1:-0}"
}

# Logging functions
log() {
	echo "${LOG_PREFIX} [$(date '+%Y-%m-%d %H:%M:%S')] $*" >&2
}

error_exit() {
	log "ERROR: $1" >&2
	exit "${2:-1}"
}

check_command() {
	if ! command -v "$1" &>/dev/null; then
		return 1
	fi
	return 0
}

# Check if running in interactive mode
is_interactive() {
	[[ -t 0 ]] && [[ -t 1 ]]
}

# Prompt user for confirmation
prompt_confirmation() {
	local prompt_message="$1"
	local response

	# Auto-approve in non-interactive mode
	if [[ "${NON_INTERACTIVE:-false}" == "true" ]] || [[ "${FORCE_INSTALL:-false}" == "true" ]] || [[ "${NONINTERACTIVE:-0}" == "1" ]]; then
		log "Non-interactive mode: auto-approving prompt"
		return 0
	fi

	if ! is_interactive; then
		log "ERROR: Non-interactive shell detected - cannot prompt for confirmation"
		return 1
	fi

	echo -n "${LOG_PREFIX} ${prompt_message} [y/N]: " >&2
	read -r response

	# Default to "no" on empty input
	response="${response:-n}"

	case "$response" in
	[yY] | [yY][eE][sS])
		return 0
		;;
	*)
		return 1
		;;
	esac
}

detect_platform() {
	local os_type arch_type

	os_type="$(uname -s)"
	arch_type="$(uname -m)"

	# Normalize architecture naming
	case "$arch_type" in
	"aarch64") arch_type="arm64" ;;
	"amd64") arch_type="x86_64" ;;
	esac

	case "$os_type" in
	"Darwin")
		# macOS (supports x86_64 and arm64)
		case "$arch_type" in
		"x86_64") echo "macos-x86_64" ;;
		"arm64") echo "macos-arm64" ;;
		*) error_exit "Unsupported macOS architecture: $arch_type" ;;
		esac
		;;
	"Linux")
		# Linux distributions (Ubuntu, Debian, Fedora, RHEL, CentOS, Arch, openSUSE, WSL)
		# All supported Linux distros use the same Neovim binaries
		case "$arch_type" in
		"x86_64") echo "linux-x86_64" ;;
		"arm64") echo "linux-arm64" ;;
		"armv7l" | "armv6l") error_exit "ARM 32-bit not officially supported. Consider building from source." ;;
		*) error_exit "Unsupported Linux architecture: $arch_type" ;;
		esac
		;;
	"CYGWIN"* | "MINGW"* | "MSYS"*)
		# Windows (Git Bash, MSYS2, Cygwin)
		case "$arch_type" in
		"x86_64") echo "win64" ;;
		*) error_exit "Unsupported Windows architecture: $arch_type" ;;
		esac
		;;
	*)
		error_exit "Unsupported operating system: $os_type"
		;;
	esac
}

# Print a file's SHA-256, or fail when neither sha256sum nor shasum exists.
sha256_of() {
	if check_command sha256sum; then
		sha256sum "$1" | awk '{print $1}'
	elif check_command shasum; then
		shasum -a 256 "$1" | awk '{print $1}'
	else
		return 1
	fi
}

# Print the published SHA-256 of an asset: from its .sha256sum sidecar, else
# from the release's shasum.txt. Prints nothing when neither lists it. The
# hash is compared directly; `sha256sum -c` would look for the asset's own
# filename, which the downloaded temp file does not have (YAN-1400).
expected_sha256() {
	local download_url="$1"
	local asset="$2"
	local sums=""

	sums="$(curl -L -f -s "${download_url}.sha256sum" 2>/dev/null)" ||
		sums="$(curl -L -f -s "${download_url%/*}/shasum.txt" 2>/dev/null)" ||
		return 0

	awk -v asset="$asset" '
		NF == 0 { next }
		{ name = $2; sub(/^\*/, "", name) }
		name == asset { print $1; found = 1; exit }
		first == "" && (NF == 1 || name == "") { first = $1 }
		END { if (!found && first != "") print first }
	' <<<"$sums"
}

get_download_url() {
	local version="$1"
	local platform="$2"

	case "$version" in
	"nightly")
		echo "https://github.com/neovim/neovim/releases/download/nightly/nvim-${platform}.tar.gz"
		;;
	"stable")
		echo "https://github.com/neovim/neovim/releases/latest/download/nvim-${platform}.tar.gz"
		;;
	v*)
		echo "https://github.com/neovim/neovim/releases/download/${version}/nvim-${platform}.tar.gz"
		;;
	*)
		error_exit "Invalid version format: $version. Use 'nightly', 'stable', or 'v0.10.4' format"
		;;
	esac
}

validate_environment() {
	log "Validating environment..."

	# Check required commands
	for cmd in curl tar; do
		if ! check_command "$cmd"; then
			error_exit "Required command not found: $cmd"
		fi
	done

	# Check network connectivity
	if ! curl -s --connect-timeout 5 https://github.com >/dev/null; then
		error_exit "No internet connectivity or GitHub unreachable"
	fi

	# Check write permissions for install directory
	if [[ ! -w "$INSTALL_DIR" ]] && [[ "$EUID" -ne 0 ]]; then
		log "Warning: $INSTALL_DIR is not writable. You may need sudo privileges."
	fi

	log "Environment validation passed"
}

# Run a command that writes to INSTALL_DIR, through sudo when the directory is
# not writable. Asks once per run before the first sudo.
INSTALL_DIR_SUDO_OK=false
install_dir_cmd() {
	if [[ -w "$INSTALL_DIR" ]]; then
		"$@"
		return
	fi
	if [[ "$INSTALL_DIR_SUDO_OK" != "true" ]]; then
		log "Elevated privileges required to write to $INSTALL_DIR"
		if ! prompt_confirmation "Do you want to proceed with sudo?"; then
			return 1
		fi
		INSTALL_DIR_SUDO_OK=true
	fi
	log "    sudo $*"
	sudo "$@"
}

# Move a staged release into place. The current install is renamed aside
# first and restored if the move fails, so there is always a working copy;
# it is deleted only once the new one is in place (YAN-1399).
swap_in_neovim() {
	local staged="$1"
	local dest="$2"
	local old=""

	if [[ -e "$dest" ]]; then
		old="${dest}.old-$$"
		install_dir_cmd mv "$dest" "$old" || return 1
	fi
	if ! install_dir_cmd mv "$staged" "$dest"; then
		if [[ -n "$old" ]]; then
			install_dir_cmd mv "$old" "$dest" || log "ERROR: could not restore $dest from $old"
		fi
		return 1
	fi
	if [[ -n "$old" ]]; then
		install_dir_cmd rm -rf "$old" || log "Warning: could not remove the previous install at $old"
	fi
	return 0
}

install_neovim() {
	local version="$1"
	local platform="$2"
	local download_url
	local temp_file
	local nvim_dir="${INSTALL_DIR}/nvim-${platform}"

	download_url="$(get_download_url "$version" "$platform")"
	temp_file="/tmp/nvim-${platform}-$$.tar.gz"

	log "Installing Neovim $version for $platform"
	log "Download URL: $download_url"

	if [[ "$DRY_RUN" == "true" ]]; then
		log "DRY-RUN: Would download from $download_url"
		log "DRY-RUN: Would extract to a staging directory in $INSTALL_DIR"
		log "DRY-RUN: Would replace $nvim_dir only after the new release is in place"
		log "DRY-RUN: Would create symlink at /usr/local/bin/nvim"
		return 0
	fi

	# Download
	log "Downloading Neovim..."
	if ! curl -L --progress-bar -o "$temp_file" "$download_url"; then
		rm -f "$temp_file"
		error_exit "Failed to download Neovim from $download_url"
	fi

	# Verify the download against the published checksum
	log "Looking up the published checksum..."
	local expected_sum actual_sum
	expected_sum="$(expected_sha256 "$download_url" "nvim-${platform}.tar.gz")"
	if [[ ! "$expected_sum" =~ ^[0-9a-fA-F]{64}$ ]]; then
		log "Warning: No published checksum found for nvim-${platform}.tar.gz"
		log "Warning: Cannot verify download integrity - proceeding without checksum verification"
	elif ! actual_sum="$(sha256_of "$temp_file")"; then
		log "Warning: Neither sha256sum nor shasum available, cannot verify checksum"
	elif [[ "$(tr 'A-F' 'a-f' <<<"$actual_sum")" == "$(tr 'A-F' 'a-f' <<<"$expected_sum")" ]]; then
		log "Checksum verification passed"
	else
		rm -f "$temp_file"
		error_exit "Checksum mismatch for nvim-${platform}.tar.gz (expected $expected_sum, got $actual_sum) - file may be corrupted or tampered with"
	fi

	# Validate downloaded file is a valid gzip archive
	# Use gzip -t if file command is not available
	local is_valid_gzip=false
	if check_command file; then
		if file "$temp_file" | grep -q "gzip compressed data"; then
			is_valid_gzip=true
		fi
	elif check_command gzip; then
		if gzip -t "$temp_file" 2>/dev/null; then
			is_valid_gzip=true
		fi
	else
		# If neither file nor gzip is available, check file size and magic bytes
		if [[ -s "$temp_file" ]]; then
			# Check for gzip magic bytes (1f 8b)
			if [[ "$(od -An -t x1 -N 2 "$temp_file" 2>/dev/null | tr -d ' ')" == "1f8b" ]]; then
				is_valid_gzip=true
			fi
		fi
	fi

	if [[ "$is_valid_gzip" == "false" ]]; then
		log "Downloaded file is not a valid gzip archive. Contents:"
		head -n 5 "$temp_file" >&2
		rm -f "$temp_file"
		error_exit "Downloaded file is not a valid tar.gz archive. URL may be incorrect: $download_url"
	fi

	# Extract into a staging directory beside the live install (same
	# filesystem, so the swap is a rename) and keep the current install until
	# the new one is in place (YAN-1399).
	local staging="${INSTALL_DIR}/.nvim-staging-$$"
	if ! install_dir_cmd rm -rf "$staging" || ! install_dir_cmd mkdir -p "$staging"; then
		rm -f "$temp_file"
		error_exit "Cannot create a staging directory in $INSTALL_DIR"
	fi

	log "Extracting Neovim to $staging..."
	if ! install_dir_cmd tar -C "$staging" -xzf "$temp_file"; then
		rm -f "$temp_file"
		install_dir_cmd rm -rf "$staging" || true
		error_exit "Failed to extract $temp_file; the existing installation was left in place"
	fi
	rm -f "$temp_file"

	if [[ ! -x "${staging}/nvim-${platform}/bin/nvim" ]]; then
		install_dir_cmd rm -rf "$staging" || true
		error_exit "Archive has no nvim-${platform}/bin/nvim; the existing installation was left in place"
	fi

	if ! swap_in_neovim "${staging}/nvim-${platform}" "$nvim_dir"; then
		install_dir_cmd rm -rf "$staging" || true
		error_exit "Could not move the new release into $nvim_dir; the existing installation was kept"
	fi
	install_dir_cmd rm -rf "$staging" || log "Warning: could not remove $staging"

	# Create symlink
	log "Creating symlink at /usr/local/bin/nvim..."
	if [[ -w "/usr/local/bin" ]]; then
		ln -sf "${nvim_dir}/bin/nvim" /usr/local/bin/nvim
	else
		log "Elevated privileges required to create symlink in /usr/local/bin"
		log "The following command will be executed:"
		log "    sudo ln -sf ${nvim_dir}/bin/nvim /usr/local/bin/nvim"
		echo

		if ! prompt_confirmation "Do you want to proceed with sudo?"; then
			log "Skipping symlink creation - you may need to add Neovim to your PATH manually"
			log "Add this to your shell configuration: export PATH=\"${nvim_dir}/bin:\$PATH\""
		else
			sudo ln -sf "${nvim_dir}/bin/nvim" /usr/local/bin/nvim
		fi
	fi

	log "Neovim $version installed successfully"
}

verify_installation() {
	if [[ "$DRY_RUN" == "true" ]]; then
		log "DRY-RUN: Skipping installation verification"
		return 0
	fi

	log "Verifying installation..."

	if ! check_command nvim; then
		error_exit "Neovim command not found after installation"
	fi

	local nvim_version
	nvim_version="$(nvim --version | head -n1)"
	log "Installed: $nvim_version"

	log "Installation verified successfully"
}

update_neovim() {
	local platform="$1"
	
	log "Updating Neovim to latest version..."
	
	# Get current version
	local current_version
	current_version="$(nvim --version | head -n1)"
	log "Current version: $current_version"
	
	# Install new version; the current install is replaced only once the new
	# release has downloaded, verified and extracted (YAN-1399).
	install_neovim "$NVIM_VERSION" "$platform"
	
	# Verify new version after update
	verify_installation
	
	log "Neovim update completed successfully"
}

# Parse command line arguments
parse_args() {
	while [[ $# -gt 0 ]]; do
		case "$1" in
		--version)
			NVIM_VERSION="$2"
			shift 2
			;;
		--update)
			shift
			;;
		--install-dir)
			INSTALL_DIR="$2"
			shift 2
			;;
		--dry-run)
			DRY_RUN="true"
			shift
			;;
		-h | --help)
			usage 0
			;;
		*)
			error_exit "Unknown option: $1. Use --help for usage information."
			;;
		esac
	done
}

main() {
	parse_args "$@"

	log "Starting Neovim installation process..."
	[[ "$DRY_RUN" == "true" ]] && log "DRY-RUN MODE: No changes will be made"

	validate_environment

	local platform
	platform="$(detect_platform)"
	log "Detected platform: $platform"

	# Check if nvim is already installed
	if command -v nvim &>/dev/null; then
		local current_version
		current_version="$(nvim --version | head -n1)"
		log "Neovim is already installed: $current_version"
		update_neovim "$platform"
		return 0
	fi

	install_neovim "$NVIM_VERSION" "$platform"
	verify_installation

	log "Neovim installation completed successfully"
}

if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
	main "$@"
fi
