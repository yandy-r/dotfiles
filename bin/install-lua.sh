#!/usr/bin/env bash

# Install Lua 5.1 and LuaRocks
# Required for LazyVim and Neovim plugins
# Supports macOS, Linux (Ubuntu, Fedora, Arch, openSUSE), and other Unix-like systems

set -euo pipefail

# Constants
SCRIPT_NAME="$(basename "${0}")"
readonly SCRIPT_NAME
readonly LOG_PREFIX="[LUA-INSTALL]"
# Shared logging and platform detection.
# shellcheck source=bin/lib/installer.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/installer.sh"
# Not readonly yet: --lua-version / --rocks-version override these in
# parse_args, and main locks them once parsing is done (YAN-1395).
LUA_VERSION="${LUA_VERSION:-5.1}"
LUAROCKS_VERSION="${LUAROCKS_VERSION:-3.11.1}"

# Homebrew formulae on macOS, shared by install and uninstall so --uninstall
# removes what --install added (YAN-1397). The interpreters are tried in order
# (luajit, then lua as the fallback); luarocks comes last on install and is
# removed first on uninstall, since it depends on an interpreter.
MACOS_LUA_FORMULAE=(luajit lua)
readonly MACOS_LUA_FORMULAE
readonly MACOS_LUAROCKS_FORMULA="luarocks"

# Configuration
ACTION="${ACTION:-install}"
FORCE_INSTALL="${FORCE_INSTALL:-false}"
INSTALL_DIR="${INSTALL_DIR:-/usr/local}"

# Usage function
usage() {
	cat <<EOF
Usage: $SCRIPT_NAME [OPTIONS]

Install Lua 5.1 and LuaRocks for LazyVim/Neovim plugin support.

OPTIONS:
    --install           Install Lua and LuaRocks (default)
    --uninstall         Uninstall Lua and LuaRocks
    --lua-version VER   Lua version to install (default: 5.1)
    --rocks-version VER LuaRocks version to install (default: 3.11.1)
    --install-dir DIR   Installation directory (default: /usr/local)
    --force             Force installation even if already installed
    -h, --help          Show this help message

ENVIRONMENT VARIABLES:
    ACTION             Action to perform (install, uninstall)
    LUA_VERSION        Lua version (default: 5.1)
    LUAROCKS_VERSION   LuaRocks version (default: 3.11.1)
    FORCE_INSTALL      Force installation (true/false)
    INSTALL_DIR        Installation directory

EXAMPLES:
    $SCRIPT_NAME --install
    $SCRIPT_NAME --uninstall
    $SCRIPT_NAME --lua-version 5.1 --rocks-version 3.11.1
    FORCE_INSTALL=true $SCRIPT_NAME

INSTALLATION METHODS (by platform):
    macOS:
        1. Homebrew: brew install luajit (or lua) luarocks
        
    Linux (Ubuntu/Debian):
        1. APT: apt install lua5.1 liblua5.1-dev luarocks
        
    Linux (Fedora/RHEL):
        1. DNF/YUM: dnf install lua luarocks
        
    Linux (Arch):
        1. Pacman: pacman -S lua51 luarocks
        
    Linux (openSUSE):
        1. Zypper: zypper install lua51 lua51-devel luarocks

    Fallback (all platforms):
        2. Build from source (requires build tools)

PREREQUISITES:
    - For package manager methods: respective package manager
    - For source build: gcc, make, readline-devel, ncurses-devel
EOF
	exit "${1:-0}"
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

# Check if Lua is already installed
check_lua_installed() {
	if command -v lua &>/dev/null; then
		local version
		version="$(lua -v 2>&1 | head -n1)"
		log "Lua is already installed: ${version}"
		return 0
	else
		return 1
	fi
}

# Check if LuaRocks is already installed
check_luarocks_installed() {
	if command -v luarocks &>/dev/null; then
		local version
		version="$(luarocks --version 2>&1 | head -n1)"
		log "LuaRocks is already installed: ${version}"
		return 0
	else
		return 1
	fi
}

# Install Lua and LuaRocks on macOS via Homebrew
install_lua_macos() {
	log "Installing Lua and LuaRocks on macOS..."

	if ! command -v brew &>/dev/null; then
		error_exit "Homebrew not found. Please install Homebrew first."
	fi

	# Note: Neovim comes with LuaJIT (Lua 5.1 compatible) built-in
	# We install LuaJIT separately for LuaRocks compatibility
	# LuaJIT is Lua 5.1 API compatible and works with most Lua 5.1 code
	
	# Install the first interpreter formula that works: LuaJIT (Lua 5.1
	# compatible), falling back to plain lua.
	local lua_package installed_pkg=""
	for lua_package in "${MACOS_LUA_FORMULAE[@]}"; do
		if brew list --formula "$lua_package" &>/dev/null; then
			log_success "$lua_package is already installed"
			installed_pkg="$lua_package"
			break
		fi
		log "Installing $lua_package via Homebrew..."
		if brew install "$lua_package"; then
			installed_pkg="$lua_package"
			break
		fi
		log_warning "Failed to install $lua_package via Homebrew, trying fallback..."
	done
	[[ -n $installed_pkg ]] || error_exit "Failed to install Lua via Homebrew"

	# Install LuaRocks
	if ! brew list --formula "$MACOS_LUAROCKS_FORMULA" &>/dev/null; then
		log "Installing $MACOS_LUAROCKS_FORMULA..."
		if ! brew install "$MACOS_LUAROCKS_FORMULA"; then
			error_exit "Failed to install $MACOS_LUAROCKS_FORMULA via Homebrew"
		fi
	else
		log_success "$MACOS_LUAROCKS_FORMULA is already installed"
	fi

	log_success "Lua and LuaRocks installed successfully via Homebrew"
}

# Install Lua and LuaRocks on Debian/Ubuntu
install_lua_debian() {
	log "Installing Lua and LuaRocks on Debian/Ubuntu..."

	# Update package lists
	log "Updating package lists..."
	if ! sudo apt update; then
		error_exit "Failed to update apt package lists"
	fi

	# Install Lua 5.1 and development files
	local packages=(
		"lua5.1"
		"liblua5.1-0-dev"
		"luarocks"
	)

	log "Installing packages: ${packages[*]}"
	if ! sudo apt install -y "${packages[@]}"; then
		error_exit "Failed to install Lua packages via apt"
	fi

	log_success "Lua and LuaRocks installed successfully via apt"
}

# Install Lua and LuaRocks on Fedora/RHEL
install_lua_redhat() {
	log "Installing Lua and LuaRocks on Fedora/RHEL..."

	local pkg_cmd
	if command -v dnf &>/dev/null; then
		pkg_cmd="dnf"
	elif command -v yum &>/dev/null; then
		pkg_cmd="yum"
	else
		error_exit "No package manager found (dnf or yum required)"
	fi

	# Install Lua and LuaRocks
	local packages=(
		"lua"
		"lua-devel"
		"luarocks"
	)

	log "Installing packages: ${packages[*]}"
	if ! sudo "$pkg_cmd" install -y "${packages[@]}"; then
		error_exit "Failed to install Lua packages via $pkg_cmd"
	fi

	log_success "Lua and LuaRocks installed successfully via $pkg_cmd"
}

# Install Lua and LuaRocks on Arch Linux
install_lua_arch() {
	log "Installing Lua and LuaRocks on Arch Linux..."

	# Install Lua 5.1 and LuaRocks
	local packages=(
		"lua51"
		"luarocks"
	)

	log "Installing packages: ${packages[*]}"
	if ! sudo pacman -S --needed --noconfirm "${packages[@]}"; then
		error_exit "Failed to install Lua packages via pacman"
	fi

	log_success "Lua and LuaRocks installed successfully via pacman"
}

# Install Lua and LuaRocks on openSUSE
install_lua_suse() {
	log "Installing Lua and LuaRocks on openSUSE..."

	# Install Lua 5.1 and LuaRocks
	local packages=(
		"lua51"
		"lua51-devel"
		"luarocks"
	)

	log "Installing packages: ${packages[*]}"
	if ! sudo zypper install -y "${packages[@]}"; then
		error_exit "Failed to install Lua packages via zypper"
	fi

	log_success "Lua and LuaRocks installed successfully via zypper"
}

# Build Lua from source (fallback method)
build_lua_from_source() {
	log "Building Lua from source..."
	log_warning "This is a fallback method and requires build tools"

	# Check for required build tools
	local required_tools=("gcc" "make" "curl")
	for tool in "${required_tools[@]}"; do
		if ! command -v "$tool" &>/dev/null; then
			error_exit "Required tool not found: $tool"
		fi
	done

	local temp_dir
	temp_dir="$(mktemp -d -t lua-build-XXXXXX)"
	local lua_tarball="${temp_dir}/lua-${LUA_VERSION}.tar.gz"
	local lua_url="https://www.lua.org/ftp/lua-${LUA_VERSION}.tar.gz"

	log "Using temporary directory: ${temp_dir}"
	log "Downloading Lua ${LUA_VERSION}..."
	if ! curl -fsSL "$lua_url" -o "$lua_tarball"; then
		rm -rf "$temp_dir"
		error_exit "Failed to download Lua source"
	fi

	log "Extracting Lua source..."
	if ! tar -xzf "$lua_tarball" -C "$temp_dir"; then
		rm -rf "$temp_dir"
		error_exit "Failed to extract Lua source"
	fi

	log "Building Lua..."
	local lua_src_dir="${temp_dir}/lua-${LUA_VERSION}"
	
	# Detect platform for make target
	local make_target
	if [[ "$(uname)" == "Darwin" ]]; then
		make_target="macosx"
	else
		make_target="linux"
	fi

	if ! (cd "$lua_src_dir" && make "$make_target" test); then
		rm -rf "$temp_dir"
		error_exit "Failed to build Lua"
	fi

	log "Installing Lua to ${INSTALL_DIR}..."
	if [[ -w "$INSTALL_DIR" ]]; then
		(cd "$lua_src_dir" && make install INSTALL_TOP="$INSTALL_DIR")
	else
		log "Elevated privileges required to install to ${INSTALL_DIR}"
		if ! prompt_confirmation "Do you want to proceed with sudo?"; then
			rm -rf "$temp_dir"
			error_exit "Installation cancelled"
		fi
		(cd "$lua_src_dir" && sudo make install INSTALL_TOP="$INSTALL_DIR")
	fi

	rm -rf "$temp_dir"
	log_success "Lua built and installed from source"
}

# Build LuaRocks from source
build_luarocks_from_source() {
	log "Building LuaRocks from source..."

	# Check for required build tools
	local required_tools=("gcc" "make" "curl")
	for tool in "${required_tools[@]}"; do
		if ! command -v "$tool" &>/dev/null; then
			error_exit "Required tool not found: $tool"
		fi
	done

	# Check if Lua is installed
	if ! command -v lua &>/dev/null; then
		error_exit "Lua must be installed before building LuaRocks"
	fi

	local temp_dir
	temp_dir="$(mktemp -d -t luarocks-build-XXXXXX)"
	local rocks_tarball="${temp_dir}/luarocks-${LUAROCKS_VERSION}.tar.gz"
	local rocks_url="https://luarocks.org/releases/luarocks-${LUAROCKS_VERSION}.tar.gz"

	log "Using temporary directory: ${temp_dir}"
	log "Downloading LuaRocks ${LUAROCKS_VERSION}..."
	if ! curl -fsSL "$rocks_url" -o "$rocks_tarball"; then
		rm -rf "$temp_dir"
		error_exit "Failed to download LuaRocks source"
	fi

	log "Extracting LuaRocks source..."
	if ! tar -xzf "$rocks_tarball" -C "$temp_dir"; then
		rm -rf "$temp_dir"
		error_exit "Failed to extract LuaRocks source"
	fi

	log "Configuring and building LuaRocks..."
	local rocks_src_dir="${temp_dir}/luarocks-${LUAROCKS_VERSION}"
	
	if ! (cd "$rocks_src_dir" && ./configure --prefix="$INSTALL_DIR" --with-lua-include="${INSTALL_DIR}/include"); then
		rm -rf "$temp_dir"
		error_exit "Failed to configure LuaRocks"
	fi

	if ! (cd "$rocks_src_dir" && make); then
		rm -rf "$temp_dir"
		error_exit "Failed to build LuaRocks"
	fi

	log "Installing LuaRocks to ${INSTALL_DIR}..."
	if [[ -w "$INSTALL_DIR" ]]; then
		(cd "$rocks_src_dir" && make install)
	else
		log "Elevated privileges required to install to ${INSTALL_DIR}"
		if ! prompt_confirmation "Do you want to proceed with sudo?"; then
			rm -rf "$temp_dir"
			error_exit "Installation cancelled"
		fi
		(cd "$rocks_src_dir" && sudo make install)
	fi

	rm -rf "$temp_dir"
	log_success "LuaRocks built and installed from source"
}

# Uninstall the Homebrew formulae install_lua_macos can add: luarocks first,
# then each interpreter. Only installed formulae are touched, and any failed
# removal fails the run so callers never report a half-removed install.
uninstall_lua_macos() {
	if ! command -v brew &>/dev/null; then
		log_warning "Homebrew not found; nothing to uninstall"
		return 0
	fi

	local formula failed=()
	for formula in "$MACOS_LUAROCKS_FORMULA" "${MACOS_LUA_FORMULAE[@]}"; do
		brew list --formula "$formula" &>/dev/null || continue
		log "Uninstalling $formula via Homebrew..."
		brew uninstall "$formula" || failed+=("$formula")
	done

	if [[ ${#failed[@]} -gt 0 ]]; then
		error_exit "Failed to uninstall via Homebrew: ${failed[*]}"
	fi
	log_success "Lua and LuaRocks uninstalled via Homebrew"
}

# Uninstall Lua and LuaRocks
uninstall_lua() {
	log "Uninstalling Lua and LuaRocks..."

	local os_type
	os_type="$(installer_os)"

	case "$os_type" in
	"macos")
		uninstall_lua_macos
		;;
	"debian")
		sudo apt remove -y lua5.1 liblua5.1-0-dev luarocks
		log_success "Lua and LuaRocks uninstalled via apt"
		;;
	"redhat")
		local pkg_cmd
		pkg_cmd="$(command -v dnf || command -v yum)"
		sudo "$pkg_cmd" remove -y lua lua-devel luarocks
		log_success "Lua and LuaRocks uninstalled via $pkg_cmd"
		;;
	"arch")
		sudo pacman -R --noconfirm lua51 luarocks
		log_success "Lua and LuaRocks uninstalled via pacman"
		;;
	"suse")
		sudo zypper remove -y lua51 lua51-devel luarocks
		log_success "Lua and LuaRocks uninstalled via zypper"
		;;
	*)
		log_warning "Manual uninstall required for ${os_type}"
		;;
	esac
}

# Verify installation
verify_installation() {
	log "Verifying Lua and LuaRocks installation..."

	local lua_found=false
	local luarocks_found=false

	# Check for lua or lua5.1
	if command -v lua &>/dev/null; then
		local lua_version
		lua_version="$(lua -v 2>&1 | head -n1)"
		log_success "Lua installed: ${lua_version}"
		log_success "Location: $(command -v lua)"
		lua_found=true
	elif command -v lua5.1 &>/dev/null; then
		local lua_version
		lua_version="$(lua5.1 -v 2>&1 | head -n1)"
		log_success "Lua 5.1 installed: ${lua_version}"
		log_success "Location: $(command -v lua5.1)"
		lua_found=true
	else
		log_warning "Lua not found in PATH"
	fi

	# Check for luarocks
	if command -v luarocks &>/dev/null; then
		local rocks_version
		rocks_version="$(luarocks --version 2>&1 | head -n1)"
		log_success "LuaRocks installed: ${rocks_version}"
		log_success "Location: $(command -v luarocks)"
		luarocks_found=true
	else
		log_warning "LuaRocks not found in PATH"
	fi

	if [[ "$lua_found" == "true" ]] && [[ "$luarocks_found" == "true" ]]; then
		log_success "Installation verified successfully!"
		return 0
	else
		log_warning "Installation verification incomplete"
		return 1
	fi
}

# Main installation function
install_lua_main() {
	log "Starting Lua and LuaRocks installation..."

	# Check if already installed and not forcing
	if [[ "$FORCE_INSTALL" != "true" ]]; then
		local lua_installed=false
		local rocks_installed=false
		
		check_lua_installed && lua_installed=true
		check_luarocks_installed && rocks_installed=true
		
		if [[ "$lua_installed" == "true" ]] && [[ "$rocks_installed" == "true" ]]; then
			log_success "Lua and LuaRocks are already installed"
			verify_installation
			return 0
		fi
	fi

	# Detect OS
	local os_type
	os_type="$(installer_os)"
	log "Detected OS: ${os_type}"

	# Install based on OS
	case "$os_type" in
	"macos")
		install_lua_macos
		;;
	"debian" | "wsl")
		install_lua_debian
		;;
	"redhat")
		install_lua_redhat
		;;
	"arch")
		install_lua_arch
		;;
	"suse")
		install_lua_suse
		;;
	*)
		log_warning "Unsupported OS: ${os_type}, attempting source build..."
		build_lua_from_source
		build_luarocks_from_source
		;;
	esac

	# Verify installation
	verify_installation

	log_success "Lua and LuaRocks installation completed successfully"
}

# Parse command line arguments
parse_args() {
	while [[ $# -gt 0 ]]; do
		case "$1" in
		--install)
			ACTION="install"
			shift
			;;
		--uninstall)
			ACTION="uninstall"
			shift
			;;
		--lua-version)
			[[ $# -ge 2 && -n "$2" ]] || error_exit "--lua-version requires a value"
			LUA_VERSION="$2"
			shift 2
			;;
		--rocks-version)
			[[ $# -ge 2 && -n "$2" ]] || error_exit "--rocks-version requires a value"
			LUAROCKS_VERSION="$2"
			shift 2
			;;
		--install-dir)
			INSTALL_DIR="$2"
			shift 2
			;;
		--force)
			FORCE_INSTALL="true"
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

# Main function
main() {
	parse_args "$@"
	readonly LUA_VERSION LUAROCKS_VERSION

	case "$ACTION" in
	"install")
		install_lua_main
		;;
	"uninstall")
		uninstall_lua
		;;
	*)
		error_exit "Invalid action: $ACTION. Use --help for usage information."
		;;
	esac
}

# Execute main function if script is run directly
if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
	main "$@"
fi
