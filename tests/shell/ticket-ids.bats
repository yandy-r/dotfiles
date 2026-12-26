# shellcheck shell=bash
# scripts/ticket-ids-check.sh fails when a tracked non-test file names a
# ticket id. Each case runs the check against a throwaway git repository.

load test_helper

setup() {
	CHECK="$REPO_ROOT/scripts/ticket-ids-check.sh"
	FIXTURE="$BATS_TEST_TMPDIR/repo"
	mkdir -p "$FIXTURE/common" "$FIXTURE/docs" "$FIXTURE/tests"
	git -C "$FIXTURE" init -q
	printf '# why this is here\n' >"$FIXTURE/common/a.sh"
}

track() {
	git -C "$FIXTURE" add -A
}

@test "ticket ids in docs and tests pass" {
	printf 'YAN-1\n' >"$FIXTURE/docs/a.md"
	printf '# YAN-2\n' >"$FIXTURE/tests/a.bats"
	printf '// YAN-3\n' >"$FIXTURE/a_test.go"
	track
	run "$CHECK" "$FIXTURE"
	[[ $status -eq 0 && $output == *"ticket-ids: ok"* ]] || fail "status $status: $output"
}

@test "a ticket id in non-test code fails" {
	printf '# broken before (YAN-4)\n' >>"$FIXTURE/common/a.sh"
	track
	run "$CHECK" "$FIXTURE"
	[[ $status -eq 1 && $output == *"ticket id: common/a.sh:2:"* ]] || fail "status $status: $output"
}

@test "a directory outside git exits 2" {
	mkdir "$BATS_TEST_TMPDIR/plain"
	GIT_CEILING_DIRECTORIES="$BATS_TEST_TMPDIR" run "$CHECK" "$BATS_TEST_TMPDIR/plain"
	[[ $status -eq 2 ]] || fail "status $status: $output"
}
