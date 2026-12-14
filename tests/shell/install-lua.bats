# shellcheck shell=bash
# --lua-version / --rocks-version used to abort on readonly defaults (YAN-1395).

load test_helper

# Run main with the install and uninstall work stubbed out; the stubs print the
# versions main settled on.
run_installer() {
	run bash -c '
		source "$1"
		shift
		install_lua_main() { echo "install lua=$LUA_VERSION rocks=$LUAROCKS_VERSION"; }
		uninstall_lua() { echo "uninstall"; }
		main "$@"
	' _ "$REPO_ROOT/bin/install-lua.sh" "$@"
}

@test "--help exits 0 after --lua-version" {
	run bash "$REPO_ROOT/bin/install-lua.sh" --lua-version 5.1 --help
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output != *"readonly variable"* ]] || fail "$output"
}

@test "--lua-version and --rocks-version override the defaults" {
	run_installer --lua-version 5.4.6 --rocks-version 3.12.0
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output == *"install lua=5.4.6 rocks=3.12.0"* ]] || fail "$output"
}

@test "defaults apply without flags" {
	LUA_VERSION='' LUAROCKS_VERSION='' run_installer
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output == *"install lua=5.1 rocks=3.11.1"* ]] || fail "$output"
}

@test "environment variables still set the versions" {
	LUA_VERSION=5.3.6 LUAROCKS_VERSION=3.9.2 run_installer
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output == *"install lua=5.3.6 rocks=3.9.2"* ]] || fail "$output"
}

@test "versions are readonly once parsing is done" {
	run bash -c '
		source "$1"
		install_lua_main() { LUA_VERSION=9.9; }
		main
	' _ "$REPO_ROOT/bin/install-lua.sh"
	[[ $status -ne 0 ]] || fail "expected failure, got: $output"
	[[ $output == *"readonly variable"* ]] || fail "$output"
}

@test "a version flag without a value is rejected" {
	run_installer --lua-version
	[[ $status -eq 1 ]] || fail "status $status: $output"
	[[ $output == *"--lua-version requires a value"* ]] || fail "$output"
	run_installer --rocks-version
	[[ $status -eq 1 ]] || fail "status $status: $output"
	[[ $output == *"--rocks-version requires a value"* ]] || fail "$output"
}

# macOS: install and uninstall share one formula list (YAN-1397). brew is a
# stub over a fake installed set ($INSTALLED); every call is logged.
run_macos() {
	INSTALLED="${INSTALLED-}" FAIL="${FAIL-}" run bash -c '
		source "$1"
		shift
		installer_os() { echo macos; }
		command() {
			if [[ "$1" == "-v" && "$2" == "brew" ]]; then return 0; fi
			builtin command "$@"
		}
		brew() {
			echo "brew $*" >&2
			case "$1" in
				list) [[ " $INSTALLED " == *" ${!#} "* ]] ;;
				install|uninstall) [[ " $FAIL " != *" $2 "* ]] ;;
			esac
		}
		"$@"
	' _ "$REPO_ROOT/bin/install-lua.sh" "$@"
}

@test "macOS install adds luajit and luarocks" {
	INSTALLED='' run_macos install_lua_macos
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output == *"brew install luajit"* ]] || fail "$output"
	[[ $output == *"brew install luarocks"* ]] || fail "$output"
	! grep -qx 'brew install lua' <<<"$output" || fail "$output"
}

@test "macOS install falls back to lua when luajit fails" {
	INSTALLED='' FAIL='luajit' run_macos install_lua_macos
	[[ $status -eq 0 ]] || fail "status $status: $output"
	grep -qx 'brew install luajit' <<<"$output" || fail "$output"
	grep -qx 'brew install lua' <<<"$output" || fail "$output"
}

@test "macOS uninstall removes luarocks, luajit and lua when installed" {
	INSTALLED='luajit lua luarocks' run_macos uninstall_lua_macos
	[[ $status -eq 0 ]] || fail "status $status: $output"
	local removed
	removed="$(grep '^brew uninstall' <<<"$output")"
	[[ $removed == $'brew uninstall luarocks\nbrew uninstall luajit\nbrew uninstall lua' ]] ||
		fail "removed: $removed"
	[[ $output != *"lua@5.1"* ]] || fail "$output"
}

@test "macOS uninstall skips formulae that are not installed" {
	INSTALLED='luajit' run_macos uninstall_lua_macos
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ "$(grep '^brew uninstall' <<<"$output")" == "brew uninstall luajit" ]] || fail "$output"
}

@test "macOS uninstall fails when a formula cannot be removed" {
	INSTALLED='lua luarocks' FAIL='lua' run_macos uninstall_lua_macos
	[[ $status -eq 1 ]] || fail "status $status: $output"
	[[ $output == *"Failed to uninstall via Homebrew: lua"* ]] || fail "$output"
	[[ $output == *"brew uninstall luarocks"* ]] || fail "$output"
}

@test "uninstall_lua dispatches to the macOS formula list" {
	INSTALLED='luajit luarocks' run_macos uninstall_lua
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output == *"brew uninstall luarocks"* && $output == *"brew uninstall luajit"* ]] || fail "$output"
}
