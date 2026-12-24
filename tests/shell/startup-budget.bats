# shellcheck shell=bash
# Startup time budget modes of scripts/test-shell-startup-smoke.sh (YAN-2459):
# a miss fails by default and only warns with SHELL_STARTUP_BUDGET_ADVISORY=1;
# functional checks stay hard in both modes. A 0 ms budget forces the miss.

load test_helper

TEST_BASH="${TEST_BASH:-$(command -v bash)}"

setup() {
	# Each case runs the whole driver (about 12 s on hosted macOS, whose job is
	# close to its timeout) and the logic is OS-independent: Linux is enough.
	[[ "$(uname -s)" == Linux ]] || skip "Linux only"
	# The driver skips timing without $EPOCHREALTIME (bash < 5).
	[[ -n "$(bash -c 'echo "${EPOCHREALTIME:-}"')" ]] || skip "needs bash 5 for timing"
}

# smoke <env assignments...>: run the driver with one timed run per shell.
smoke() {
	run env -u SHELL_STARTUP_BUDGET_ADVISORY -u GITHUB_ACTIONS \
		TEST_BASH="$TEST_BASH" SHELL_STARTUP_RUNS=1 SHELL_STARTUP_BUDGET_MS=0 "$@" \
		bash "$REPO_ROOT/scripts/test-shell-startup-smoke.sh"
}

@test "startup budget miss fails by default" {
	smoke
	[[ "$status" -ne 0 ]]
	[[ "$output" == *"FAIL: "*"exceeds budget 0ms"* ]]
}

@test "advisory mode warns on a budget miss and never reports it as ok" {
	smoke SHELL_STARTUP_BUDGET_ADVISORY=1
	[[ "$status" -eq 0 ]]
	[[ "$output" == *"WARN: "*"exceeds budget 0ms"* ]]
	[[ "$output" == *"bash -i -c exit: best of 1: "* ]]
	[[ "$output" != *"ok: startup time budget"* ]]
	[[ "$output" != *"::warning::"* ]]
}

@test "advisory mode emits a workflow warning under GitHub Actions" {
	smoke SHELL_STARTUP_BUDGET_ADVISORY=1 GITHUB_ACTIONS=true
	[[ "$status" -eq 0 ]]
	[[ "$output" == *"::warning::"*"exceeds budget 0ms"* ]]
}

@test "advisory mode still fails when a timed run writes to stderr" {
	# Noise from the third `-i -c exit` on: after the quiet-startup check and
	# the warm-up, so only the timed run can catch it.
	local noisy="$BATS_TEST_TMPDIR/noisy/bash"
	mkdir -p "${noisy%/*}"
	cat >"$noisy" <<WRAPPER
#!/bin/sh
if [ "\$*" = "-i -c exit" ]; then
	echo x >>"$BATS_TEST_TMPDIR/count"
	[ "\$(wc -l <"$BATS_TEST_TMPDIR/count")" -lt 3 ] || echo startup-noise >&2
fi
exec "$TEST_BASH" "\$@"
WRAPPER
	chmod 755 "$noisy"
	smoke SHELL_STARTUP_BUDGET_ADVISORY=1 TEST_BASH="$noisy"
	[[ "$status" -ne 0 ]]
	[[ "$output" == *"(run 0): startup wrote to stderr: startup-noise"* ]]
}
