# shellcheck shell=bash
# hypr/record-screen.sh: cancelling the region selection must never fall back
# to recording the whole screen (YAN-3768).
#
# PATH holds only the stubs and a few linked coreutils, so a real slurp or
# wf-recorder on the host can never run.

load test_helper

setup() {
	STUBS="$BATS_TEST_TMPDIR/bin"
	export RECORDER_LOG="$BATS_TEST_TMPDIR/wf-recorder.args"
	export NOTIFY_LOG="$BATS_TEST_TMPDIR/notify.args"
	mkdir -p "$STUBS"

	local tool
	for tool in mkdir date mktemp rm tail; do
		ln -s "$(command -v "$tool")" "$STUBS/$tool"
	done

	stub wf-recorder 'printf "%s\n" "$@" >"$RECORDER_LOG"'
	stub notify-send 'printf "%s\n" "$*" >>"$NOTIFY_LOG"'
	stub pgrep 'exit 1'
	stub pkill 'exit 1'
	stub sleep ':'
}

stub() {
	printf '#!/bin/sh\n%s\n' "$2" >"$STUBS/$1"
	chmod +x "$STUBS/$1"
}

run_record() {
	run env PATH="$STUBS" HYPR_WF_RECORDER_CODEC=libx264 \
		HYPR_SCREENRECORD_DIR="$BATS_TEST_TMPDIR/recordings" \
		/bin/sh "$REPO_ROOT/hypr/record-screen.sh" "$@"
}

assert_not_recorded() {
	[[ ! -e "$RECORDER_LOG" ]] ||
		fail "wf-recorder started with: $(tr '\n' ' ' <"$RECORDER_LOG")"
}

@test "region: a cancelled selection exits 0 without recording" {
	stub slurp 'echo "selection cancelled" >&2; exit 1'
	run_record region
	[[ $status -eq 0 ]] || fail "exit $status: $output"
	assert_not_recorded
}

@test "region: an empty selection exits 0 without recording" {
	stub slurp 'exit 0'
	run_record region
	[[ $status -eq 0 ]] || fail "exit $status: $output"
	assert_not_recorded
}

@test "region: a selection is recorded with its geometry" {
	stub slurp 'echo "10,20 300x400"'
	run_record region
	[[ $status -eq 0 ]] || fail "exit $status: $output"
	[[ "$(head -n 2 "$RECORDER_LOG")" == $'-g\n10,20 300x400' ]] ||
		fail "args: $(cat "$RECORDER_LOG")"
}

@test "region: a missing slurp fails without recording" {
	run_record region
	[[ $status -eq 1 ]] || fail "exit $status: $output"
	grep -Fq "slurp is required" "$NOTIFY_LOG" || fail "no notification"
	assert_not_recorded
}

@test "screen: records the full screen without a geometry" {
	run_record screen
	[[ $status -eq 0 ]] || fail "exit $status: $output"
	[[ "$(head -n 1 "$RECORDER_LOG")" == "-c" ]] ||
		fail "args: $(cat "$RECORDER_LOG")"
}

@test "an unknown mode fails without recording" {
	run_record bogus
	[[ $status -eq 1 ]] || fail "exit $status: $output"
	assert_not_recorded
}
