# shellcheck shell=bash
# Tests for bin/tmux-session-manager.sh start when there is nothing usable to
# restore: it must still start the server and exit 0.
# Hermetic: HOME is the test tmpdir and TMUX_BIN is a stub, so no tmux server
# is ever started.

load test_helper

setup() {
	FAKEHOME="$BATS_TEST_TMPDIR/home"
	RESURRECT="$FAKEHOME/.local/share/tmux/resurrect"
	STUB_LOG="$BATS_TEST_TMPDIR/tmux.log"
	TMUX_STUB="$BATS_TEST_TMPDIR/tmux"
	mkdir -p "$RESURRECT"
	: >"$STUB_LOG"
	# shellcheck disable=SC2016 # expanded by the stub
	printf '#!/bin/sh\necho "$*" >>"$STUB_LOG"\n' >"$TMUX_STUB"
	chmod 755 "$TMUX_STUB"
}

run_start() {
	run env HOME="$FAKEHOME" TMUX_BIN="$TMUX_STUB" STUB_LOG="$STUB_LOG" \
		bash "$REPO_ROOT/bin/tmux-session-manager.sh" start
}

assert_started_without_restore() {
	[ "$status" -eq 0 ] || fail "exit $status: $output"
	grep -q '^new-session -d -s __boot__$' "$STUB_LOG" || fail "no server start: $(cat "$STUB_LOG")"
	[[ "$output" == *"skipping restore"* ]] || fail "output: $output"
}

@test "start: no save directory yet" {
	rmdir "$RESURRECT"
	run_start
	assert_started_without_restore
}

@test "start: no save files" {
	run_start
	assert_started_without_restore
}

@test "start: only empty save files" {
	: >"$RESURRECT/tmux_resurrect_20260101T000000.txt"
	ln -s tmux_resurrect_20260101T000000.txt "$RESURRECT/last"
	run_start
	assert_started_without_restore
}

@test "start: relinks last to the newest non-empty save" {
	echo newest-mtime >"$RESURRECT/tmux_resurrect_20260101T000000.txt"
	echo older >"$RESURRECT/tmux_resurrect_20260102T000000.txt"
	: >"$RESURRECT/tmux_resurrect_20260103T000000.txt"
	touch -t 202601020000 "$RESURRECT/tmux_resurrect_20260101T000000.txt"
	touch -t 202601010000 "$RESURRECT/tmux_resurrect_20260102T000000.txt"
	ln -s tmux_resurrect_20260103T000000.txt "$RESURRECT/last"
	run_start
	[ "$status" -eq 0 ] || fail "exit $status: $output"
	[ "$(readlink "$RESURRECT/last")" = tmux_resurrect_20260101T000000.txt ] ||
		fail "last -> $(readlink "$RESURRECT/last")"
}
