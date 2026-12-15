# shellcheck shell=bash
# Tests that bin/lint.sh --go (bin/style.sh lint) in a git scope runs the
# package-wide golangci-lint when the only Go change is a deletion (YAN-1386).
# A deleted .go file can break the packages that still use its symbols, so a
# staged `git rm foo.go` must not print "No staged Go files." and pass.
# Format stays on added/changed files only: there is nothing to gofmt in a
# deleted file.
#
# Hermetic: each test builds a throwaway git repo in the bats tmpdir and puts
# recording golangci-lint/gofmt/goimports shims first on PATH. Nothing touches
# the network and no Go toolchain is needed.

load test_helper

LINT_SH="$REPO_ROOT/bin/lint.sh"
FORMAT_SH="$REPO_ROOT/bin/format.sh"

setup() {
	PROJ="$BATS_TEST_TMPDIR/proj"
	SHIMS="$BATS_TEST_TMPDIR/shims"
	CALLS="$BATS_TEST_TMPDIR/calls"
	mkdir -p "$PROJ/internal/foo" "$SHIMS"
	: >"$CALLS"
	git -C "$PROJ" init -q
	git -C "$PROJ" config user.email test@example.invalid
	git -C "$PROJ" config user.name test
	printf 'module example.invalid/proj\n\ngo 1.26\n' >"$PROJ/go.mod"
	printf 'package foo\n\nfunc Bar() int { return 1 }\n' >"$PROJ/internal/foo/bar.go"
	printf 'package foo\n\nfunc Baz() int { return Bar() }\n' >"$PROJ/internal/foo/baz.go"
	git -C "$PROJ" add -A
	git -C "$PROJ" commit -q -m init
	# Each shim records its name and arguments (one call per line), then
	# exits with $SHIM_STATUS (default 0).
	local tool
	for tool in golangci-lint gofmt goimports; do
		cat >"$SHIMS/$tool" <<SHIM
#!/bin/sh
printf '%s %s\n' "$tool" "\$*" >>"$CALLS"
exit "\${SHIM_STATUS:-0}"
SHIM
		chmod +x "$SHIMS/$tool"
	done
}

run_in_proj() {
	run env -u PROJECT_ROOT -u GO_PROJECT_DIR PATH="$SHIMS:$PATH" \
		bash -c 'cd "$1" && shift && bash "$@"' _ "$PROJ" "$@"
}

@test "--staged runs golangci-lint when the only staged Go change is a deletion" {
	git -C "$PROJ" rm -q internal/foo/bar.go

	run_in_proj "$LINT_SH" --staged --go
	[ "$status" -eq 0 ] || fail "lint failed: $output"
	[[ "$output" != *"No staged Go files."* ]] || fail "deletion skipped the lint: $output"
	grep -qx 'golangci-lint run ./...' "$CALLS" || fail "golangci-lint not run: $(cat "$CALLS")"
}

@test "a golangci-lint failure on a deletion-only commit fails the lint" {
	git -C "$PROJ" rm -q internal/foo/bar.go

	SHIM_STATUS=1 run_in_proj "$LINT_SH" --staged --go
	[ "$status" -ne 0 ] || fail "golangci-lint failure passed: $output"
}

@test "--unstaged and --modified run golangci-lint for a working-tree deletion" {
	rm "$PROJ/internal/foo/bar.go"

	run_in_proj "$LINT_SH" --unstaged --go
	[ "$status" -eq 0 ] || fail "lint --unstaged failed: $output"
	run_in_proj "$LINT_SH" --modified --go
	[ "$status" -eq 0 ] || fail "lint --modified failed: $output"
	[ "$(grep -cx 'golangci-lint run ./...' "$CALLS")" -eq 2 ] ||
		fail "golangci-lint calls: $(cat "$CALLS")"
}

@test "--staged still skips golangci-lint when no Go file is staged" {
	printf 'notes\n' >"$PROJ/README"
	git -C "$PROJ" add README
	rm "$PROJ/internal/foo/bar.go" # unstaged: outside the --staged scope

	run_in_proj "$LINT_SH" --staged --go
	[ "$status" -eq 0 ] || fail "lint failed: $output"
	[[ "$output" == *"No staged Go files."* ]] || fail "expected the skip notice: $output"
	[ ! -s "$CALLS" ] || fail "a Go tool ran: $(cat "$CALLS")"
}

@test "format --staged leaves a deleted Go file out of gofmt and goimports" {
	git -C "$PROJ" rm -q internal/foo/bar.go

	run_in_proj "$FORMAT_SH" --staged --go
	[ "$status" -eq 0 ] || fail "format failed: $output"
	[[ "$output" == *"No staged Go files."* ]] || fail "expected the skip notice: $output"
	[ ! -s "$CALLS" ] || fail "a Go formatter ran: $(cat "$CALLS")"
}

@test "--staged runs golangci-lint when a Go file is renamed to a non-Go name" {
	git -C "$PROJ" mv internal/foo/bar.go internal/foo/bar.go.txt

	run_in_proj "$LINT_SH" --staged --go
	[ "$status" -eq 0 ] || fail "lint failed: $output"
	grep -qx 'golangci-lint run ./...' "$CALLS" || fail "golangci-lint not run: $(cat "$CALLS")"
}
