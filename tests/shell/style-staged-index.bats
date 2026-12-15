# shellcheck shell=bash
# Tests that bin/lint.sh --staged (bin/style.sh lint) checks the staged
# content, which is what `git commit` records, and not the working-tree copy
# of the staged files (YAN-1385). When the working tree differs from the
# index, the lint runs in a temporary checkout of the index.
#
# Hermetic: each test builds a throwaway git repo in the bats tmpdir and puts
# recording shellcheck and golangci-lint shims first on PATH. A shim fails
# when a file it checks holds the word BAD. Nothing touches the network.

load test_helper

LINT_SH="$REPO_ROOT/bin/lint.sh"

setup() {
	PROJ="$BATS_TEST_TMPDIR/proj"
	SHIMS="$BATS_TEST_TMPDIR/shims"
	CALLS="$BATS_TEST_TMPDIR/calls"
	SNAP_TMP="$BATS_TEST_TMPDIR/tmp"
	mkdir -p "$PROJ/internal/foo" "$SHIMS" "$SNAP_TMP"
	# Physical paths: on macOS the bats tmpdir sits under the /var symlink,
	# while git and pwd -P report /private/var.
	PROJ="$(cd -P "$PROJ" && pwd)"
	SNAP_TMP="$(cd -P "$SNAP_TMP" && pwd)"
	: >"$CALLS"
	git -C "$PROJ" init -q
	git -C "$PROJ" config user.email test@example.invalid
	git -C "$PROJ" config user.name test
	printf 'echo ok\n' >"$PROJ/a.sh"
	printf 'module example.invalid/proj\n\ngo 1.26\n' >"$PROJ/go.mod"
	printf 'package foo\n\nfunc Bar() int { return 1 }\n' >"$PROJ/internal/foo/bar.go"
	git -C "$PROJ" add -A
	git -C "$PROJ" commit -q -m init

	# The shellcheck shim records each file argument and fails if one holds BAD.
	cat >"$SHIMS/shellcheck" <<SHIM
#!/bin/sh
rc=0
for a in "\$@"; do
	case "\$a" in -*) continue ;; esac
	printf 'shellcheck %s\n' "\$a" >>"$CALLS"
	grep -q BAD "\$a" && rc=1
done
exit \$rc
SHIM
	# The golangci-lint shim records the directory it runs in and fails if a
	# Go file under it holds BAD.
	cat >"$SHIMS/golangci-lint" <<SHIM
#!/bin/sh
printf 'golangci-lint %s\n' "\$(pwd -P)" >>"$CALLS"
if grep -rq --include='*.go' BAD .; then exit 1; fi
exit 0
SHIM
	chmod +x "$SHIMS/shellcheck" "$SHIMS/golangci-lint"
}

run_lint() {
	run env -u PROJECT_ROOT -u GO_PROJECT_DIR TMPDIR="$SNAP_TMP" PATH="$SHIMS:$PATH" \
		bash -c 'cd "$1" && shift && bash "$@"' _ "$PROJ" "$LINT_SH" "$@"
}

assert_snapshot_removed() {
	[ -z "$(ls -A "$SNAP_TMP")" ] || fail "snapshot left behind: $(ls -A "$SNAP_TMP")"
}

@test "a bad staged file fails even when its working-tree copy is clean" {
	printf 'echo BAD\n' >"$PROJ/a.sh"
	git -C "$PROJ" add a.sh
	printf 'echo fixed\n' >"$PROJ/a.sh"

	run_lint --staged --shell
	[ "$status" -ne 0 ] || fail "staged BAD content passed: $output"
	[[ "$output" == *"linting the staged content"* ]] || fail "no snapshot notice: $output"
	grep -q "^shellcheck $SNAP_TMP/style-staged\..*/proj/a.sh\$" "$CALLS" ||
		fail "shellcheck did not read the snapshot: $(cat "$CALLS")"
	assert_snapshot_removed
}

@test "a clean staged file passes even when its working-tree copy is bad" {
	printf 'echo staged\n' >"$PROJ/a.sh"
	git -C "$PROJ" add a.sh
	printf 'echo BAD\n' >"$PROJ/a.sh"

	run_lint --staged --shell
	[ "$status" -eq 0 ] || fail "unstaged BAD content failed the lint: $output"
	assert_snapshot_removed
}

@test "untracked files stay out of the snapshot" {
	printf 'echo staged\n' >"$PROJ/a.sh"
	git -C "$PROJ" add a.sh
	printf 'echo BAD\n' >"$PROJ/loose.sh"
	printf 'package foo\n\nvar BAD = 1\n' >"$PROJ/internal/foo/loose.go"
	printf 'package foo\n\nfunc Bar() int { return 2 }\n' >"$PROJ/internal/foo/bar.go"
	git -C "$PROJ" add internal/foo/bar.go

	run_lint --staged --shell --go
	[ "$status" -eq 0 ] || fail "an untracked file reached the lint: $output"
	run grep -c '^shellcheck ' "$CALLS"
	[ "$output" = 1 ] || fail "shellcheck calls: $(cat "$CALLS")"
	assert_snapshot_removed
}

@test "golangci-lint sees the staged Go tree, not unstaged edits" {
	printf 'package foo\n\nfunc Bar() int { return BAD }\n' >"$PROJ/internal/foo/bar.go"
	git -C "$PROJ" add internal/foo/bar.go
	printf 'package foo\n\nfunc Bar() int { return 2 }\n' >"$PROJ/internal/foo/bar.go"

	run_lint --staged --go
	[ "$status" -ne 0 ] || fail "staged BAD Go content passed: $output"
	grep -q "^golangci-lint $SNAP_TMP/style-staged\..*/proj\$" "$CALLS" ||
		fail "golangci-lint did not run in the snapshot: $(cat "$CALLS")"
	assert_snapshot_removed
}

@test "a working tree that matches the index is linted in place" {
	printf 'echo staged\n' >"$PROJ/a.sh"
	git -C "$PROJ" add a.sh

	run_lint --staged --shell
	[ "$status" -eq 0 ] || fail "lint failed: $output"
	[[ "$output" != *"linting the staged content"* ]] || fail "needless snapshot: $output"
	grep -qx "shellcheck $PROJ/a.sh" "$CALLS" || fail "shellcheck calls: $(cat "$CALLS")"
}

@test "--fix --staged works on the working-tree copy" {
	printf 'echo staged\n' >"$PROJ/a.sh"
	git -C "$PROJ" add a.sh
	printf 'echo BAD\n' >"$PROJ/a.sh"

	run_lint --fix --staged --shell
	[ "$status" -ne 0 ] || fail "--fix did not read the working tree: $output"
	grep -qx "shellcheck $PROJ/a.sh" "$CALLS" || fail "shellcheck calls: $(cat "$CALLS")"
}

@test "index flags that hide a working-tree edit do not skip the snapshot" {
	local flag
	for flag in assume-unchanged skip-worktree; do
		printf 'echo BAD\n' >"$PROJ/a.sh"
		git -C "$PROJ" add a.sh
		git -C "$PROJ" update-index "--$flag" a.sh
		printf 'echo fixed\n' >"$PROJ/a.sh"

		run_lint --staged --shell
		[ "$status" -ne 0 ] || fail "$flag hid the staged BAD content: $output"
		grep -q "^shellcheck $SNAP_TMP/style-staged\..*/proj/a.sh\$" "$CALLS" ||
			fail "$flag: shellcheck did not read the snapshot: $(cat "$CALLS")"
		assert_snapshot_removed
		: >"$CALLS"
		git -C "$PROJ" update-index "--no-$flag" a.sh
	done
}

@test "a skip-worktree file is exported to the snapshot" {
	printf 'echo staged\n' >"$PROJ/a.sh"
	git -C "$PROJ" add a.sh
	git -C "$PROJ" update-index --skip-worktree a.sh
	printf 'loose\n' >"$PROJ/loose.txt"

	run_lint --staged --shell
	[ "$status" -eq 0 ] || fail "lint failed: $output"
	# The shim's grep reports a path that does not exist.
	[[ "$output" != *"No such file"* ]] || fail "a.sh is missing from the snapshot: $output"
	assert_snapshot_removed
}

@test "the lint stops when the temporary directory cannot be created" {
	printf 'echo staged\n' >"$PROJ/a.sh"
	git -C "$PROJ" add a.sh
	printf 'echo edited\n' >"$PROJ/a.sh"
	SNAP_TMP="$BATS_TEST_TMPDIR/missing"

	run_lint --staged --shell
	[ "$status" -ne 0 ] || fail "lint passed without a snapshot: $output"
	[[ "$output" == *"Could not create a temporary directory"* ]] || fail "no error message: $output"
	[[ "$output" != *"check out the index to /proj"* ]] || fail "tried to export to the root: $output"
	[ ! -s "$CALLS" ] || fail "a linter ran: $(cat "$CALLS")"
}

@test "an empty index has nothing to lint" {
	git -C "$PROJ" rm -rq --cached .

	run_lint --staged --shell
	[ "$status" -eq 0 ] || fail "lint failed on an empty index: $output"
	[ ! -s "$CALLS" ] || fail "a linter ran: $(cat "$CALLS")"
	assert_snapshot_removed
}
