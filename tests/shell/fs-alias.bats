# shellcheck shell=bash
# Tests for the `fs` (file size) alias in common/aliases.sh (YAN-1383): macOS
# gets the BSD stat form, every other platform gets the GNU form, and the form
# for the host running the suite prints the size of a real file.

load test_helper

TEST_BASH="${TEST_BASH:-$(command -v bash)}"
TEST_ZSH="$(command -v zsh 2>/dev/null || true)"

# run_fs <shell> <os> <script>: run <script> in a clean shell that has sourced
# the aliases for <os>. The script goes through eval so that aliases defined
# while sourcing apply to it.
run_fs() {
	mkdir -p "$BATS_TEST_TMPDIR/home"
	# shellcheck disable=SC2016
	run env -i HOME="$BATS_TEST_TMPDIR/home" PATH="/usr/bin:/bin" \
		DOTFILES_NO_AUTO_SETUP=1 DOTFILES_OS="$2" DOTFILES_ARCH=x86_64 \
		DOTFILES_CONTAINER=none DOTFILES_PKG_MGR=none \
		"$1" -c '
			[ -z "${BASH_VERSION:-}" ] || shopt -s expand_aliases
			. "$1/common/platform.sh"
			. "$1/common/aliases.sh"
			eval "$2"
		' _ "$REPO_ROOT" "$3"
}

# check_alias <shell>: each platform gets its own stat flavour.
check_alias() {
	local os
	run_fs "$1" macos 'alias fs'
	[[ $status -eq 0 ]] || fail "macos status $status: $output"
	[[ "$output" == *"stat -f "*"%z bytes"* ]] || fail "macos: $output"
	for os in linux debian redhat arch suse wsl; do
		run_fs "$1" "$os" 'alias fs'
		[[ $status -eq 0 ]] || fail "$os status $status: $output"
		[[ "$output" == *"stat --printf="*"%s bytes"* ]] || fail "$os: $output"
	done
}

# check_size <shell>: the alias works against the host's own stat, one line per
# file.
check_size() {
	local os=linux
	[[ "$(uname -s)" != Darwin ]] || os=macos
	printf '12345' >"$BATS_TEST_TMPDIR/five"
	printf '1234567' >"$BATS_TEST_TMPDIR/seven"
	run_fs "$1" "$os" "fs '$BATS_TEST_TMPDIR/five' '$BATS_TEST_TMPDIR/seven'"
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ "$output" == $'5 bytes\n7 bytes' ]] || fail "output: $output"
}

@test "fs uses the platform's stat flavour (bash)" {
	check_alias "$TEST_BASH"
}

@test "fs uses the platform's stat flavour (zsh)" {
	[[ -n "$TEST_ZSH" ]] || skip "zsh not installed"
	check_alias "$TEST_ZSH"
}

@test "fs prints the size of each file (bash)" {
	check_size "$TEST_BASH"
}

@test "fs prints the size of each file (zsh)" {
	[[ -n "$TEST_ZSH" ]] || skip "zsh not installed"
	check_size "$TEST_ZSH"
}
