# shellcheck shell=bash
# Probe code expands in the child shell, not in Bats.
# shellcheck disable=SC2016
# YAN-1427: python_venv (common/tools.sh) activates the nearest ancestor .venv,
# keeps it active in project subdirectories, deactivates it only after leaving
# the project, and never deactivates a venv the user activated by hand.
# Hermetic: the venvs are fixture activate scripts under $BATS_TEST_TMPDIR.
load test_helper

setup() {
	TEST_BASH="${TEST_BASH:-$(command -v bash)}"
	V="$BATS_TEST_TMPDIR/v"
	mkdir -p "$V/proj/.venv/bin" "$V/proj/src/deep" "$V/other" "$V/manual/bin"
	local d
	for d in "$V/proj/.venv" "$V/manual"; do
		printf '%s\n' "VIRTUAL_ENV='$d'" \
			'deactivate() { unset VIRTUAL_ENV; unset -f deactivate; }' >"$d/bin/activate"
	done
	chmod -R go-w "$V"
}

# venv_probe <shell> <code>: run <code> with python_venv loaded; prints output.
venv_probe() {
	local tested_shell
	tested_shell="$(command -v "$1")" || fail "$1 not found"
	run env -i HOME="$BATS_TEST_TMPDIR" PATH="/usr/bin:/bin" TERM=dumb \
		DOTFILES_ROOT="$REPO_ROOT" DOTFILES_OS=linux V="$V" \
		DOTFILES_NO_AUTO_SETUP=1 DOTFILES_NO_AUTO_TOOL_SETUP=1 "$tested_shell" -c '
			source "$DOTFILES_ROOT/common/platform.sh" 2>/dev/null
			source "$DOTFILES_ROOT/common/tools.sh" 2>/dev/null
			at() { cd "$1" && python_venv && printf "%s=%s\n" "$2" "${VIRTUAL_ENV:-none}"; }
			eval "$1"
		' _ "$2"
}

check_subdirs_keep_venv() {
	venv_probe "$1" 'at "$V/proj" root; at "$V/proj/src" src; at "$V/proj/src/deep" deep; at "$V/other" out'
	[[ "$status" -eq 0 ]] || fail "exit $status: $output"
	[[ "$output" == "root=$V/proj/.venv"$'\n'"src=$V/proj/.venv"$'\n'"deep=$V/proj/.venv"$'\n'"out=none" ]] ||
		fail "got: $output"
}

@test "python_venv keeps the project venv in subdirectories in Bash" {
	check_subdirs_keep_venv "$TEST_BASH"
}

@test "python_venv keeps the project venv in subdirectories in zsh" {
	check_subdirs_keep_venv zsh
}

check_subdir_entry() {
	venv_probe "$1" 'at "$V/proj/src/deep" deep; at "$V/other" out'
	[[ "$status" -eq 0 ]] || fail "exit $status: $output"
	[[ "$output" == "deep=$V/proj/.venv"$'\n'"out=none" ]] || fail "got: $output"
}

@test "python_venv finds the nearest ancestor .venv in Bash" {
	check_subdir_entry "$TEST_BASH"
}

@test "python_venv finds the nearest ancestor .venv in zsh" {
	check_subdir_entry zsh
}

check_manual_venv_kept() {
	venv_probe "$1" 'source "$V/manual/bin/activate"; at "$V/other" out; at "$V/proj" proj; at "$V/other" back'
	[[ "$status" -eq 0 ]] || fail "exit $status: $output"
	[[ "$output" == "out=$V/manual"$'\n'"proj=$V/manual"$'\n'"back=$V/manual" ]] || fail "got: $output"
}

@test "python_venv leaves a manually activated venv alone in Bash" {
	check_manual_venv_kept "$TEST_BASH"
}

@test "python_venv leaves a manually activated venv alone in zsh" {
	check_manual_venv_kept zsh
}
