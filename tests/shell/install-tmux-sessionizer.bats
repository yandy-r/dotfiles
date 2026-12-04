# shellcheck shell=bash
# Tests for bin/install-tmux-sessionizer.sh (YAN-1402): without cargo the
# installer must fail, so the custom-script backend does not report tms as
# installed; an existing tms and an available cargo keep working.
# Hermetic: HOME is the test tmpdir and PATH holds only stub tools.

load test_helper

setup() {
	FAKEHOME="$BATS_TEST_TMPDIR/home"
	FAKEBIN="$BATS_TEST_TMPDIR/bin"
	STUB_LOG="$BATS_TEST_TMPDIR/stub.log"
	mkdir -p "$FAKEHOME" "$FAKEBIN"
	: >"$STUB_LOG"
	SCRIPT="$REPO_ROOT/bin/install-tmux-sessionizer.sh"
	TEST_BASH="$(command -v bash)"
}

run_installer() {
	run env -i HOME="$FAKEHOME" PATH="$FAKEBIN" STUB_LOG="$STUB_LOG" "$TEST_BASH" "$SCRIPT"
}

@test "no cargo: fails with the runtimes hint" {
	run_installer
	[ "$status" -ne 0 ] || fail "exit 0 without cargo: $output"
	[[ "$output" == *"cargo not found"* ]] || fail "output: $output"
	[[ "$output" != *"Skipping"* ]] || fail "still reports a skip: $output"
}

@test "cargo only in ~/.cargo/env: installs through it" {
	mkdir -p "$FAKEHOME/.cargo/bin"
	# shellcheck disable=SC2016 # expanded by the stub and by sourcing env
	printf '#!/bin/sh\necho "cargo $*" >>"$STUB_LOG"\n' >"$FAKEHOME/.cargo/bin/cargo"
	chmod 755 "$FAKEHOME/.cargo/bin/cargo"
	# shellcheck disable=SC2016
	printf 'export PATH="%s/.cargo/bin:$PATH"\n' "$FAKEHOME" >"$FAKEHOME/.cargo/env"
	run_installer
	[ "$status" -eq 0 ] || fail "output: $output"
	grep -q '^cargo install --git https://github.com/jrmoulton/tmux-sessionizer tmux-sessionizer$' "$STUB_LOG" ||
		fail "cargo not invoked as expected: $(cat "$STUB_LOG")"
}

@test "tms already present: succeeds without cargo" {
	printf '#!/bin/sh\nexit 0\n' >"$FAKEBIN/tms"
	chmod 755 "$FAKEBIN/tms"
	run_installer
	[ "$status" -eq 0 ] || fail "output: $output"
	[[ "$output" == *"already installed"* ]] || fail "output: $output"
}
