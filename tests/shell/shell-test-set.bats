# shellcheck shell=bash
# Every scripts/test-*.sh driver runs both locally (scripts/run-shell-tests.sh,
# `npm run test:shell`) and in CI (.github/workflows/shell.yml) (YAN-1442).

load test_helper

setup() {
	RUNNER="$REPO_ROOT/scripts/run-shell-tests.sh"
	WORKFLOW="$REPO_ROOT/.github/workflows/shell.yml"
}

@test "every scripts/test-*.sh is in the run-shell-tests.sh allowlist" {
	run bash "$RUNNER" --list
	[[ $status -eq 0 ]] || fail "--list status $status: $output"
	local listed="$output" path name missing=""
	for path in "$REPO_ROOT"/scripts/test-*.sh; do
		name="$(basename "$path")"
		grep -Fqx "$name" <<<"$listed" || missing+=" $name"
	done
	[[ -z $missing ]] || fail "not allowlisted:$missing"
}

@test "every allowlisted driver exists and is run by shell.yml" {
	run bash "$RUNNER" --list
	[[ $status -eq 0 ]] || fail "--list status $status: $output"
	local name missing=""
	while IFS= read -r name; do
		[[ -f "$REPO_ROOT/scripts/$name" ]] || missing+=" $name(no file)"
		grep -Fq "bash scripts/$name" "$WORKFLOW" || missing+=" $name(not in shell.yml)"
	done <<<"$output"
	[[ -z $missing ]] || fail "missing:$missing"
}

@test "npm run test:shell calls run-shell-tests.sh" {
	grep -Fq '"test:shell": "scripts/run-shell-tests.sh"' "$REPO_ROOT/package.json" ||
		fail "package.json has no test:shell script pointing at scripts/run-shell-tests.sh"
}

@test "an unknown argument is rejected" {
	run bash "$RUNNER" --bogus
	[[ $status -eq 2 ]] || fail "status $status: $output"
}
