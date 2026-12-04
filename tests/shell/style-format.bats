# shellcheck shell=bash
# Tests that bin/format.sh (bin/style.sh format) reports formatter failures
# (YAN-1380). The run_*_format helpers are called as `run_x_format || exit_code=1`,
# which turns off `set -e` inside them, so each tool's status must be returned
# explicitly. Before the fix, scoped runs (--staged/--modified/--unstaged) ended
# with an unconditional `return 0` and printed "All formatting complete." with
# exit 0 even when the formatter failed.
#
# Hermetic: each test builds a throwaway git repo in the bats tmpdir and puts
# failing shims for cargo/npx/gofmt/goimports first on PATH. No real formatter
# runs and nothing touches the network.

load test_helper

FORMAT_SH="$REPO_ROOT/bin/format.sh"

setup() {
	PROJ="$BATS_TEST_TMPDIR/proj"
	SHIMS="$BATS_TEST_TMPDIR/shims"
	mkdir -p "$PROJ" "$SHIMS"
	git -C "$PROJ" init -q
	git -C "$PROJ" config user.email test@example.invalid
	git -C "$PROJ" config user.name test
	git -C "$PROJ" config commit.gpgsign false
}

# shim NAME STATUS: an executable NAME on $SHIMS that exits STATUS.
shim() {
	printf '#!/bin/sh\necho "%s: shim failure" >&2\nexit %s\n' "$1" "$2" >"$SHIMS/$1"
	chmod +x "$SHIMS/$1"
}

run_format() {
	run env -u PROJECT_ROOT -u RUST_PROJECT_DIR -u TS_PROJECT_DIR -u GO_PROJECT_DIR \
		PATH="$SHIMS:$PATH" bash -c 'cd "$1" && shift && bash "$@"' _ "$PROJ" "$FORMAT_SH" "$@"
}

@test "scoped rust format fails when cargo fmt fails" {
	shim cargo 1
	printf '[package]\nname = "x"\n' >"$PROJ/Cargo.toml"
	printf 'fn main(){\n' >"$PROJ/bad.rs"
	git -C "$PROJ" add bad.rs Cargo.toml

	run_format --staged --rust
	[ "$status" -ne 0 ]
	[[ "$output" != *"All formatting complete."* ]] || fail "printed success: $output"
}

@test "full-tree rust format fails when cargo fmt fails" {
	shim cargo 1
	printf '[package]\nname = "x"\n' >"$PROJ/Cargo.toml"

	run_format --rust
	[ "$status" -ne 0 ]
	[[ "$output" != *"All formatting complete."* ]] || fail "printed success: $output"
}

@test "scoped ts format fails when biome fails" {
	shim npx 1
	printf '{}\n' >"$PROJ/package.json"
	printf 'const x = (\n' >"$PROJ/bad.ts"
	git -C "$PROJ" add bad.ts package.json

	run_format --staged --ts
	[ "$status" -ne 0 ]
	[[ "$output" != *"All formatting complete."* ]] || fail "printed success: $output"
}

@test "go format fails when gofmt fails even if goimports succeeds" {
	shim gofmt 2
	shim goimports 0
	printf 'module example.invalid/x\n\ngo 1.22\n' >"$PROJ/go.mod"
	printf 'package x\nfunc (\n' >"$PROJ/bad.go"
	git -C "$PROJ" add bad.go go.mod

	run_format --staged --go
	[ "$status" -ne 0 ]
	[[ "$output" != *"All formatting complete."* ]] || fail "printed success: $output"
}

@test "scoped rust format still succeeds when cargo fmt succeeds" {
	shim cargo 0
	printf '[package]\nname = "x"\n' >"$PROJ/Cargo.toml"
	printf 'fn main() {}\n' >"$PROJ/ok.rs"
	git -C "$PROJ" add ok.rs Cargo.toml

	run_format --staged --rust
	[ "$status" -eq 0 ]
	[[ "$output" == *"All formatting complete."* ]]
}
