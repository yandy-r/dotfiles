# shellcheck shell=bash
# Tests for aliases in common/aliases.sh that were wrong on one platform or
# shadowed a real command: topc/topm and free branch on the
# platform, rmdir and dd are left alone, and chrome passes its arguments on.
# Also cleanup-temp, which must never glob /tmp, and the DNS cache aliases.

load test_helper

TEST_BASH="${TEST_BASH:-$(command -v bash)}"
TEST_ZSH="$(command -v zsh 2>/dev/null || true)"

# run_aliases <shell> <os> <script>: run <script> in a clean shell that has
# sourced the aliases for <os>, with $BATS_TEST_TMPDIR/bin first on PATH. The
# script goes through eval so that aliases defined while sourcing apply to it.
run_aliases() {
	mkdir -p "$BATS_TEST_TMPDIR/home" "$BATS_TEST_TMPDIR/bin"
	# shellcheck disable=SC2016
	run env -i HOME="$BATS_TEST_TMPDIR/home" \
		PATH="$BATS_TEST_TMPDIR/bin:/usr/bin:/bin" \
		DOTFILES_NO_AUTO_SETUP=1 DOTFILES_OS="$2" DOTFILES_ARCH=x86_64 \
		DOTFILES_CONTAINER=none DOTFILES_PKG_MGR=none \
		"$1" -c '
			[ -z "${BASH_VERSION:-}" ] || shopt -s expand_aliases
			. "$1/common/platform.sh"
			. "$1/common/aliases.sh"
			eval "$2"
		' _ "$REPO_ROOT" "$3"
}

# fake_bin <name>: a stub on PATH that prints its name and arguments.
fake_bin() {
	mkdir -p "$BATS_TEST_TMPDIR/bin"
	printf '#!/bin/sh\necho "%s $*"\n' "$1" >"$BATS_TEST_TMPDIR/bin/$1"
	chmod +x "$BATS_TEST_TMPDIR/bin/$1"
}

check_platform_aliases() {
	local os
	run_aliases "$1" macos 'alias topc; alias topm; alias free'
	[[ $status -eq 0 ]] || fail "macos status $status: $output"
	[[ "$output" == *"command top -o cpu"* ]] || fail "macos topc: $output"
	[[ "$output" == *"command top -o mem"* ]] || fail "macos topm: $output"
	[[ "$output" == *"vm_stat"* ]] || fail "macos free: $output"
	for os in linux debian redhat arch suse wsl; do
		run_aliases "$1" "$os" 'alias topc; alias topm; alias free'
		[[ $status -eq 0 ]] || fail "$os status $status: $output"
		[[ "$output" == *"command top -o %CPU"* ]] || fail "$os topc: $output"
		[[ "$output" == *"command top -o %MEM"* ]] || fail "$os topm: $output"
		[[ "$output" == *"free -h"* ]] || fail "$os free: $output"
		[[ "$output" != *"vm_stat"* ]] || fail "$os free: $output"
	done
}

check_no_shadowing() {
	run_aliases "$1" linux '
		alias rmdir >/dev/null 2>&1 && echo "rmdir aliased"
		alias dd >/dev/null 2>&1 && echo "dd aliased"
		alias dny'
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ "$output" != *"rmdir aliased"* ]] || fail "rmdir: $output"
	[[ "$output" != *"dd aliased"* ]] || fail "dd: $output"
	[[ "$output" == *"direnv deny"* ]] || fail "dny: $output"
}

check_chrome() {
	fake_bin google-chrome
	run_aliases "$1" linux 'chrome https://example.com --new-window'
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ "$output" == "google-chrome https://example.com --new-window" ]] ||
		fail "google-chrome: $output"

	# The fallback case needs no real google-chrome on the base PATH, or the
	# function would (correctly) launch it instead of the stub.
	if PATH=/usr/bin:/bin command -v google-chrome >/dev/null 2>&1; then
		return 0
	fi
	rm -f "$BATS_TEST_TMPDIR/bin/google-chrome"
	fake_bin chrome
	run_aliases "$1" linux 'chrome https://example.com'
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ "$output" == "chrome https://example.com" ]] || fail "chrome: $output"
}

# systemctl has no flush verb, so Linux gets cleardns only.
check_dns_aliases() {
	run_aliases "$1" linux 'alias cleardns; alias flush 2>/dev/null || echo "flush undefined"'
	[[ $status -eq 0 ]] || fail "linux status $status: $output"
	[[ "$output" == *"systemctl restart systemd-resolved"* ]] || fail "linux cleardns: $output"
	[[ "$output" == *"flush undefined"* ]] || fail "linux flush: $output"

	run_aliases "$1" macos 'alias flush'
	[[ $status -eq 0 ]] || fail "macos status $status: $output"
	[[ "$output" == *"dscacheutil -flushcache"* ]] || fail "macos flush: $output"
}

# cleanup-temp is only printed here, never run.
check_cleanup_temp() {
	fake_bin systemd-tmpfiles
	# shellcheck disable=SC2016
	run_aliases "$1" linux '. "$1/common/linux/aliases.sh"; alias cleanup-temp'
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ "$output" == *"systemd-tmpfiles --clean --prefix=/tmp --prefix=/var/tmp"* ]] ||
		fail "cleanup-temp: $output"
	[[ "$output" != *"rm -"* && "$output" != *"*"* ]] || fail "cleanup-temp: $output"

	# Without systemd-tmpfiles there is no alias, not a fallback to rm.
	# shellcheck disable=SC2016
	run_aliases "$1" linux '
		. "$1/common/linux/aliases.sh"
		unalias cleanup-temp
		PATH="$HOME/empty"
		. "$1/common/linux/aliases.sh"
		alias cleanup-logs
		alias cleanup-temp 2>/dev/null || echo "cleanup-temp undefined"'
	[[ "$output" == *"journalctl"* ]] || fail "cleanup-logs: $output"
	[[ "$output" == *"cleanup-temp undefined"* ]] || fail "no tmpfiles: $output"
}

@test "topc/topm/free use the platform's form (bash)" {
	check_platform_aliases "$TEST_BASH"
}

@test "topc/topm/free use the platform's form (zsh)" {
	[[ -n "$TEST_ZSH" ]] || skip "zsh not installed"
	check_platform_aliases "$TEST_ZSH"
}

@test "rmdir and dd are not shadowed; direnv deny is dny (bash)" {
	check_no_shadowing "$TEST_BASH"
}

@test "rmdir and dd are not shadowed; direnv deny is dny (zsh)" {
	[[ -n "$TEST_ZSH" ]] || skip "zsh not installed"
	check_no_shadowing "$TEST_ZSH"
}

@test "chrome passes its arguments to the browser (bash)" {
	check_chrome "$TEST_BASH"
}

@test "chrome passes its arguments to the browser (zsh)" {
	[[ -n "$TEST_ZSH" ]] || skip "zsh not installed"
	check_chrome "$TEST_ZSH"
}

@test "cleanup-temp cleans by age and never globs /tmp (bash)" {
	check_cleanup_temp "$TEST_BASH"
}

@test "cleanup-temp cleans by age and never globs /tmp (zsh)" {
	[[ -n "$TEST_ZSH" ]] || skip "zsh not installed"
	check_cleanup_temp "$TEST_ZSH"
}

@test "flush is macOS only; Linux clears DNS with cleardns (bash)" {
	check_dns_aliases "$TEST_BASH"
}

@test "flush is macOS only; Linux clears DNS with cleardns (zsh)" {
	[[ -n "$TEST_ZSH" ]] || skip "zsh not installed"
	check_dns_aliases "$TEST_ZSH"
}
