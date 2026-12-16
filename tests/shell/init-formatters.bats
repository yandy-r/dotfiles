# shellcheck shell=bash
# Tests for the .golangci.yml summary counts of bin/init-formatters.sh --go
# (YAN-1407): a file that was kept counts as skipped, not overwritten.
# Hermetic: files are generated into the test tmpdir.

load test_helper

setup() {
	TARGET="$BATS_TEST_TMPDIR/project"
	CFG="$TARGET/.golangci.yml"
	mkdir -p "$TARGET"
	printf 'mine\n' >"$CFG"
}

init_go() {
	run "${TEST_BASH:-bash}" "$REPO_ROOT/bin/init-formatters.sh" --go "$@" --target "$TARGET"
	[[ $status -eq 0 ]] || fail "status $status: $output"
}

# assert_counts <created> <overwritten> <skipped>
assert_counts() {
	[[ $output == *"Created: $1"*"Overwritten: $2"*"Skipped: $3"*"Failed: 0"* ]] || fail "output: $output"
}

@test "--yes keeps an existing .golangci.yml and counts it as skipped" {
	init_go --yes
	assert_counts 0 0 1
	[[ "$(cat "$CFG")" == mine ]] || fail "config changed"
}

@test "--yes --dry-run counts an existing .golangci.yml as skipped" {
	init_go --yes --dry-run
	assert_counts 0 0 1
	[[ "$(cat "$CFG")" == mine ]] || fail "config changed"
}

@test "declining the prompt counts as skipped, accepting as overwritten" {
	init_go <<<n
	assert_counts 0 0 1
	[[ "$(cat "$CFG")" == mine ]] || fail "config changed"
	init_go <<<y
	assert_counts 0 1 0
	grep -qx 'version: "2"' "$CFG" || fail "config not written"
}

@test "--force overwrites and a missing file is created" {
	init_go --force
	assert_counts 0 1 0
	grep -qx 'version: "2"' "$CFG" || fail "config not written"
	rm "$CFG"
	init_go --yes
	assert_counts 1 0 0
	[[ -f $CFG ]] || fail "config not created"
}
