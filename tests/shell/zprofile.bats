# shellcheck shell=bash
# Regression test for YAN-1439: zsh/zprofile must call fix_homebrew_path_order
# on macOS only (matching finalize_path in common/paths.sh). On Linux its
# reordering pushes prepended entries such as mise shims behind /usr/bin in
# every login shell, and children inherit that PATH.
#
# zprofile is run against a fixture DOTFILES_ROOT whose platform.sh/paths.sh
# stubs pin is_macos and record whether fix_homebrew_path_order ran, so the
# result does not depend on the host OS.

load test_helper

TEST_ZSH="$(command -v zsh 2>/dev/null || true)"

# zprofile_calls_fix <is_macos-exit-status>: print "called" or "skipped".
zprofile_calls_fix() {
	local root="$BATS_TEST_TMPDIR/root-$1"
	mkdir -p "$root/common"
	printf 'is_macos() { return %s; }\n' "$1" >"$root/common/platform.sh"
	printf 'fix_homebrew_path_order() { FIX_CALLED=1; }\n' >"$root/common/paths.sh"
	# shellcheck disable=SC2016 # expanded by the child zsh
	env -i HOME="$BATS_TEST_TMPDIR" PATH=/usr/bin:/bin DOTFILES_ROOT="$root" \
		"$TEST_ZSH" -f -c '
			source "$1"
			if [[ -n "${FIX_CALLED:-}" ]]; then echo called; else echo skipped; fi
		' zsh "$REPO_ROOT/zsh/zprofile"
}

@test "zprofile: fix_homebrew_path_order is skipped on Linux" {
	[[ -n "$TEST_ZSH" ]] || skip "zsh not installed"
	run zprofile_calls_fix 1
	[ "$status" -eq 0 ]
	[ "$output" = skipped ]
}

@test "zprofile: fix_homebrew_path_order still runs on macOS" {
	[[ -n "$TEST_ZSH" ]] || skip "zsh not installed"
	run zprofile_calls_fix 0
	[ "$status" -eq 0 ]
	[ "$output" = called ]
}

# zprofile_fix_count <setup>: run <setup> in a zsh, then source zprofile twice
# in it and once in a child zsh; print "<parent-calls> <child-calls>
# <exported>", where <exported> is yes when the guard reached the child's env.
zprofile_fix_count() {
	local root="$BATS_TEST_TMPDIR/root-count"
	mkdir -p "$root/common"
	printf 'is_macos() { return 0; }\n' >"$root/common/platform.sh"
	# shellcheck disable=SC2016 # expanded when the stub is sourced
	printf 'fix_homebrew_path_order() { FIX_CALLS=$(( ${FIX_CALLS:-0} + 1 )); }\n' >"$root/common/paths.sh"
	# shellcheck disable=SC2016 # expanded by the child zsh
	env -i HOME="$BATS_TEST_TMPDIR" PATH=/usr/bin:/bin DOTFILES_ROOT="$root" \
		"$TEST_ZSH" -f -c '
			eval "$2"
			source "$1"; source "$1"
			child=$("$0" -f -c "source \"\$1\"; echo \${FIX_CALLS:-0}" "$0" "$1")
			if env | grep -q "^ZPROFILE_LOADED="; then exported=yes; else exported=no; fi
			echo "${FIX_CALLS:-0} $child $exported"
		' "$TEST_ZSH" "$REPO_ROOT/zsh/zprofile" "$1"
}

@test "zprofile: guard is per-shell and not exported (YAN-1377)" {
	[[ -n "$TEST_ZSH" ]] || skip "zsh not installed"
	run zprofile_fix_count ':'
	[ "$status" -eq 0 ]
	# Re-sourcing is a no-op; the child (a new tmux pane) runs its own fix.
	[ "$output" = "1 1 no" ] || fail "got: $output"
}

@test "zprofile: an inherited exported guard does not block the child" {
	[[ -n "$TEST_ZSH" ]] || skip "zsh not installed"
	run zprofile_fix_count 'export ZPROFILE_LOADED=1'
	[ "$status" -eq 0 ]
	[ "${output%% *}" = 1 ] || fail "got: $output"
}
