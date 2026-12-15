# shellcheck shell=bash
# `dotf setup fingerprint` runs bin/setup-fingerprint.sh as the user, and its
# enable mode used to exit 1 on the root check (YAN-1401). It now re-runs
# itself through sudo; a stub sudo records the re-run instead of elevating.

load test_helper

setup() {
	[[ $EUID -ne 0 ]] || skip "the sudo re-run only happens for a non-root user"
	STUB_BIN="$BATS_TEST_TMPDIR/bin"
	mkdir -p "$STUB_BIN"
	printf '#!/bin/sh\nprintf "sudo-argv:"\nprintf " %%s" "$@"\nprintf "\\n"\n' >"$STUB_BIN/sudo"
	chmod +x "$STUB_BIN/sudo"
	SCRIPT="$REPO_ROOT/bin/setup-fingerprint.sh"
}

run_script() {
	run env PATH="$STUB_BIN:$PATH" "$@"
}

@test "enable mode re-runs the script as root through sudo" {
	run_script NON_INTERACTIVE=true "${TEST_BASH:-bash}" "$SCRIPT"
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output != *"requires root privileges. Run with"* ]] || fail "$output"
	[[ $output == *"sudo-argv: -- env NON_INTERACTIVE=true FORCE_INSTALL=false NONINTERACTIVE=0 "*" $SCRIPT"* ]] || fail "$output"
}

@test "remove mode passes its flag to the sudo re-run" {
	run_script FORCE_INSTALL=true "${TEST_BASH:-bash}" "$SCRIPT" --remove
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output == *"sudo-argv: -- env NON_INTERACTIVE=false FORCE_INSTALL=true NONINTERACTIVE=0 "*" $SCRIPT --remove"* ]] || fail "$output"
}

@test "status mode stays unprivileged" {
	run_script "${TEST_BASH:-bash}" "$SCRIPT" --status
	[[ $output != *"sudo-argv:"* ]] || fail "$output"
}
