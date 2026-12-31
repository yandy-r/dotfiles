# shellcheck shell=bash
# The branchlet wrapper lives in common/, so bash and zsh behave alike: no
# arguments cds into the worktree the menu prints, arguments pass through.

load test_helper

setup() {
	STUB="$BATS_TEST_TMPDIR/bin"
	DEST="$BATS_TEST_TMPDIR/worktree"
	mkdir -p "$STUB" "$DEST"
	cat >"$STUB/branchlet" <<EOF2
#!/bin/sh
if [ "\$1" = --from-wrapper ]; then echo "$DEST"; else echo "args=\$*"; fi
EOF2
	chmod 755 "$STUB/branchlet"
}

# wrapper_in <shell> <script>: run <script> with common/functions.sh sourced.
wrapper_in() {
	run env -i HOME="$BATS_TEST_TMPDIR" PATH="$STUB:/usr/bin:/bin" DOTFILES_ROOT="$REPO_ROOT" \
		"$1" -c 'source "$DOTFILES_ROOT/common/platform.sh"; source "$DOTFILES_ROOT/common/functions.sh"; '"$2"
}

assert_wrapper() {
	wrapper_in "$1" 'branchlet >/dev/null; pwd -P'
	[[ $status -eq 0 && $output == "$(cd "$DEST" && pwd -P)" ]] || fail "$1 cd: status $status: $output"
	wrapper_in "$1" 'branchlet list --all'
	[[ $status -eq 0 && $output == "args=list --all" ]] || fail "$1 args: status $status: $output"
}

@test "bash: branchlet cds into the chosen worktree and passes arguments through" {
	assert_wrapper bash
}

@test "zsh: branchlet cds into the chosen worktree and passes arguments through" {
	command -v zsh >/dev/null 2>&1 || skip "zsh not installed"
	assert_wrapper zsh
}
