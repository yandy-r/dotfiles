# shellcheck shell=bash
# Probe code expands in the child shell, not in Bats.
# shellcheck disable=SC2016
# YAZI_FILE_ONE is the path yazi uses to run file(1) for MIME detection.
# setup_yazi must leave it alone, whatever other tools are installed.

load test_helper

setup() {
	TEST_BASH="${TEST_BASH:-$(command -v bash)}"
	TEST_ZSH="$(command -v zsh || true)"
	FAKEBIN="$BATS_TEST_TMPDIR/bin"
	mkdir -p "$FAKEBIN"
	local tool
	for tool in yazi fzf; do
		printf '#!/bin/sh\nexit 0\n' >"$FAKEBIN/$tool"
		chmod +x "$FAKEBIN/$tool"
	done
}

# Run setup_yazi in a clean child shell with fake yazi and fzf on PATH, then
# print YAZI_FILE_ONE and whether the yy wrapper was defined. Extra arguments
# are NAME=VALUE pairs for the child's environment.
probe_yazi() {
	local shell="$1"
	shift
	run env -i HOME="$BATS_TEST_TMPDIR" PATH="$FAKEBIN:/usr/bin:/bin" TERM=dumb \
		DOTFILES_ROOT="$REPO_ROOT" DOTFILES_OS=linux \
		DOTFILES_NO_AUTO_SETUP=1 DOTFILES_NO_AUTO_TOOL_SETUP=1 "$@" "$shell" -c '
			source "$DOTFILES_ROOT/common/platform.sh"
			source "$DOTFILES_ROOT/common/tools.sh"
			setup_yazi
			typeset -f yy >/dev/null && echo "yy=defined"
			echo "YAZI_FILE_ONE=${YAZI_FILE_ONE-unset}"
		'
	[[ "$status" -eq 0 ]] || fail "${shell##*/}: $output"
}

@test "setup_yazi does not set YAZI_FILE_ONE when fzf is installed" {
	local shell
	for shell in "$TEST_BASH" ${TEST_ZSH:+"$TEST_ZSH"}; do
		probe_yazi "$shell"
		[[ "$output" == $'yy=defined\nYAZI_FILE_ONE=unset' ]] || fail "${shell##*/}: $output"
	done
}

@test "setup_yazi keeps a YAZI_FILE_ONE the user already set" {
	local shell
	for shell in "$TEST_BASH" ${TEST_ZSH:+"$TEST_ZSH"}; do
		probe_yazi "$shell" YAZI_FILE_ONE=/opt/file/bin/file
		[[ "$output" == $'yy=defined\nYAZI_FILE_ONE=/opt/file/bin/file' ]] || fail "${shell##*/}: $output"
	done
}
