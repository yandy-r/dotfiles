# shellcheck shell=bash
# Tests that mise/config.toml holds the only golangci-lint pin and that a
# missing binary fails the Go lint (YAN-1075).

load test_helper

setup() {
	VERSION_SH="$REPO_ROOT/scripts/golangci-lint-version.sh"
	CONFIG="$BATS_TEST_TMPDIR/config.toml"
}

@test "golangci-lint-version.sh prints the mise/config.toml pin" {
	run bash "$VERSION_SH"
	[[ $status -eq 0 ]] || fail "status $status: $output"
	grep -Fqx "golangci-lint = \"$output\"" "$REPO_ROOT/mise/config.toml" ||
		fail "not the mise pin: $output"
}

@test "golangci-lint-version.sh rejects a missing or inexact pin" {
	local line
	for line in 'shellcheck = "0.10.0"' 'golangci-lint = "latest"' 'golangci-lint = "2.12"'; do
		printf '[tools]\n%s\n' "$line" >"$CONFIG"
		run bash "$VERSION_SH" "$CONFIG"
		[[ $status -eq 1 ]] || fail "accepted $line: $output"
	done
}

@test "workflows and the cursor installer read the pin instead of repeating it" {
	local version file
	version="$(bash "$VERSION_SH")"
	for file in .github/workflows/go.yml .github/workflows/shell.yml .cursor/install.sh; do
		grep -Eq '="v?\$\(.*scripts/golangci-lint-version\.sh' "$REPO_ROOT/$file" || fail "$file does not read the pin"
		! grep -Fq "$version" "$REPO_ROOT/$file" || fail "$file repeats the pin $version"
	done
}

@test "lint --go fails when golangci-lint is missing" {
	local bin="$BATS_TEST_TMPDIR/bin" proj="$BATS_TEST_TMPDIR/proj" tool
	mkdir -p "$bin" "$proj"
	for tool in bash cat dirname env find git grep readlink sed sort; do
		ln -s "$(type -P "$tool")" "$bin/$tool"
	done
	git -C "$proj" init -q
	printf 'module example.invalid/proj\n\ngo 1.26\n' >"$proj/go.mod"
	run env -u PROJECT_ROOT -u GO_PROJECT_DIR PATH="$bin" \
		bash -c 'cd "$1" && bash "$2" --go' _ "$proj" "$REPO_ROOT/bin/lint.sh"
	[[ $status -eq 1 ]] || fail "status $status: $output"
	[[ $output == *"Missing required command: golangci-lint"* ]] || fail "output: $output"
	[[ $output == *"FAILED: Go was not linted."* ]] || fail "output: $output"
}
