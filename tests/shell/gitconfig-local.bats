# shellcheck shell=bash
# Regression tests for common/gitconfig host-only settings (YAN-2751):
# machine-specific values such as coderabbit.machineId must never be committed
# in common/gitconfig; hosts set them in ~/.gitconfig.local via [include].

load test_helper

@test "common/gitconfig does not commit a coderabbit.machineId" {
	run git config -f "$REPO_ROOT/common/gitconfig" --no-includes --list
	[[ $status -eq 0 ]] || fail "common/gitconfig failed to parse (status $status)"

	run git config -f "$REPO_ROOT/common/gitconfig" --no-includes --get-all coderabbit.machineId
	if [[ $status -eq 0 ]]; then
		fail "common/gitconfig must not define coderabbit.machineId (set it in ~/.gitconfig.local)"
	fi
	[[ $status -eq 1 ]] || fail "unexpected git config exit $status"

	run grep -qiE '^[[:space:]]*\[coderabbit([[:space:]]|\])' "$REPO_ROOT/common/gitconfig"
	if [[ $status -eq 0 ]]; then
		fail "common/gitconfig must not contain a [coderabbit] section"
	fi
}

@test "common/gitconfig includes ~/.gitconfig.local for host-only settings" {
	run git config -f "$REPO_ROOT/common/gitconfig" --no-includes --get-all include.path
	[[ $status -eq 0 ]] || fail "common/gitconfig has no include.path entries (status $status)"
	# shellcheck disable=SC2088 # matching the literal tilde path stored in common/gitconfig
	grep -Fqx '~/.gitconfig.local' <<<"$output" ||
		fail "common/gitconfig must include ~/.gitconfig.local; got: $output"

	local fakehome="$BATS_TEST_TMPDIR/home"
	mkdir -p "$fakehome/.config"
	ln -s "$REPO_ROOT/common/gitconfig" "$fakehome/.gitconfig"

	# Writing to ~/.gitconfig.local sets the key for git without touching common/gitconfig.
	run bash -c '
		unset GIT_CONFIG_GLOBAL
		HOME="$1" XDG_CONFIG_HOME="$1/.config" GIT_CONFIG_NOSYSTEM=1 \
			git config --file "$1/.gitconfig.local" coderabbit.machineId "cli/test-host-id"
	' _ "$fakehome"
	[[ $status -eq 0 ]] || fail "git config --file failed ($status): $output"

	# Normal `git config --get` enables --includes by default, so it resolves
	# values from ~/.gitconfig.local via the [include] in common/gitconfig.
	run bash -c '
		cd "$1" || exit 1
		unset GIT_CONFIG_GLOBAL
		HOME="$1" XDG_CONFIG_HOME="$1/.config" GIT_CONFIG_NOSYSTEM=1 \
			git config --get coderabbit.machineId
	' _ "$fakehome"
	[[ $status -eq 0 && $output == "cli/test-host-id" ]] ||
		fail "expected cli/test-host-id from included ~/.gitconfig.local, got status=$status output=$output"

	run git config -f "$REPO_ROOT/common/gitconfig" --no-includes --get-all coderabbit.machineId
	[[ $status -eq 1 ]] || fail "writing ~/.gitconfig.local must not modify common/gitconfig"
}

@test "repo .gitignore ignores local gitconfig override files" {
	local path
	for path in .gitconfig.local common/gitconfig.local; do
		run git -C "$REPO_ROOT" -c core.excludesfile=/dev/null check-ignore -q "$path"
		[[ $status -eq 0 ]] || fail ".gitignore does not ignore $path (status $status)"
	done
}
