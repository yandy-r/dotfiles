# shellcheck shell=bash
# With the Lua compositor config, `hyprctl dispatch X` evaluates
# hl.dispatch(X), so the older `dispatch name args` form is a syntax error, and
# `hyprctl keyword` is not available (YAN-3769).
#
# hyprctl is always a stub that records its arguments: no test can reach a real
# compositor.

load test_helper

setup() {
	export HYPRCTL_LOG="$BATS_TEST_TMPDIR/hyprctl.log"
	export LOGGER_LOG="$BATS_TEST_TMPDIR/logger.log"
	: >"$HYPRCTL_LOG"
	: >"$LOGGER_LOG"
	ACPI="$REPO_ROOT/monitor-auto-switch/acpi"
}

assert_calls() {
	local want
	want="$(cat)"
	[[ "$(cat "$HYPRCTL_LOG")" == "$want" ]] ||
		fail "hyprctl calls differ: $(diff <(printf '%s\n' "$want") "$HYPRCTL_LOG")"
}

# Load hypr-utils.sh behind function stubs (it resets PATH, so PATH stubs would
# not be seen), then replace the parts that need root or real hardware.
write_utils_stub() {
	UTILS_STUB="$BATS_TEST_TMPDIR/utils-stub.sh"
	cat >"$UTILS_STUB" <<-EOF
		hyprctl() {
			printf '%s\n' "\$*" >>"$HYPRCTL_LOG"
			case "\$1" in
			activeworkspace) printf '{\n    "id": %s,\n}\n' 10 ;;
			*) printf '%s\n' "\${HYPRCTL_REPLY:-ok}"; return "\${HYPRCTL_STATUS:-0}" ;;
			esac
		}
		logger() { printf '%s\n' "\$*" >>"$LOGGER_LOG"; }
		flock() { :; }
		sleep() { :; }
		pgrep() { return 1; }
		notify-send() { :; }
		source "$ACPI/hypr-utils.sh" 2>/dev/null
		export_hypr_env() { :; }
		run_as_hypr() { "\$@"; }
		detect_external_monitor() { :; }
		monitor_connected() { [ "\${DOCKED:-1}" = 1 ]; }
	EOF
}

# Run an acpi entry script with /etc/acpi/hypr-utils.sh replaced by the stub.
run_acpi() {
	write_utils_stub
	sed -e "s|/etc/acpi/hypr-utils.sh|$UTILS_STUB|" -e 's/^sleep .*//' \
		-e 's/^  sleep 3$/  :/' "$ACPI/$1" >"$BATS_TEST_TMPDIR/$1"
	run "${TEST_BASH:-bash}" "$BATS_TEST_TMPDIR/$1"
}

docked_calls() {
	local ws
	echo 'dispatch hl.dsp.focus({ workspace = "10" })'
	echo 'activeworkspace -j'
	for ws in 1 2 3 4 5 6 7 8 9; do
		echo "eval hl.workspace_rule({ workspace = \"$ws\", monitor = \"DP-2\", default = true })"
		echo "dispatch hl.dsp.focus({ workspace = \"$ws\" })"
		echo "dispatch hl.dsp.workspace.move({ workspace = \"$ws\", monitor = \"DP-2\" })"
	done
	echo 'dispatch hl.dsp.focus({ monitor = "DP-2" })'
	echo 'dispatch hl.dsp.focus({ workspace = "1" })'
}

@test "lid and startup scripts drive a docked session with Lua dispatchers" {
	local script
	for script in lid-open.sh lid-close.sh check-lid-on-startup.sh; do
		: >"$HYPRCTL_LOG"
		run_acpi "$script"
		[[ $status -eq 0 ]] || fail "$script exit $status: $output"
		docked_calls | assert_calls
	done
}

@test "lid and startup scripts dispatch nothing without an external monitor" {
	local script
	export DOCKED=0
	for script in lid-open.sh lid-close.sh check-lid-on-startup.sh; do
		run_acpi "$script"
		[[ $status -eq 0 ]] || fail "$script exit $status: $output"
		[[ ! -s "$HYPRCTL_LOG" ]] || fail "$script called: $(cat "$HYPRCTL_LOG")"
	done
}

@test "a rejected request is logged and does not stop the lid script" {
	local reply_status
	# 0.55 exits 0 on a Lua error; later releases exit 7.
	for reply_status in 0 7; do
		: >"$HYPRCTL_LOG"
		: >"$LOGGER_LOG"
		HYPRCTL_REPLY='error: no such monitor' HYPRCTL_STATUS=$reply_status run_acpi lid-open.sh
		[[ $status -eq 0 ]] || fail "exit $status: $output"
		docked_calls | assert_calls
		grep -qF 'hyprctl dispatch hl.dsp.focus({ monitor = "DP-2" }) failed: error: no such monitor' "$LOGGER_LOG" ||
			fail "failure not logged: $(cat "$LOGGER_LOG")"
	done
}

@test "click-to-focus switches workspace, focuses and raises the window" {
	command -v jq >/dev/null || skip "jq not installed"
	"${TEST_BASH:-bash}" -c '((BASH_VERSINFO[0] >= 4))' || skip "needs bash 4+"
	mkdir "$BATS_TEST_TMPDIR/bin"
	cat >"$BATS_TEST_TMPDIR/bin/hyprctl" <<-'EOF'
		#!/bin/sh
		case "$1" in
		clients) echo '[{"address":"0xabc123","class":"firefox","initialClass":"firefox","workspace":{"id":3}}]' ;;
		activeworkspace) echo '{"id": 1}' ;;
		*) printf '%s\n' "$*" >>"$HYPRCTL_LOG" ;;
		esac
	EOF
	chmod +x "$BATS_TEST_TMPDIR/bin/hyprctl"

	PATH="$BATS_TEST_TMPDIR/bin:$PATH" NOTIFY_DESKTOP_ENTRY=firefox \
		run "${TEST_BASH:-bash}" "$REPO_ROOT/bin/hypr-focus-app-window.sh"
	[[ $status -eq 0 ]] || fail "exit $status: $output"
	assert_calls <<-'EOF'
		dispatch hl.dsp.focus({ workspace = "3" })
		dispatch hl.dsp.focus({ window = "address:0xabc123" })
		dispatch hl.dsp.window.alter_zorder({ mode = "top" })
	EOF
}

# hypridle and wlogout hand the command to `sh -c`, so run it the same way to
# check the quoting as well as the text.
run_config_command() {
	/bin/sh -c 'hyprctl() { printf "%s\n" "$*" >>"$HYPRCTL_LOG"; }; eval "$1"' _ "$1"
}

@test "hypridle turns displays off and on with the Lua dpms dispatcher" {
	local key
	for key in after_sleep_cmd on-timeout on-resume; do
		run_config_command "$(sed -n "s/^ *$key = \(hyprctl .*\)/\1/p" "$REPO_ROOT/hypr/hypridle.conf")"
	done
	assert_calls <<-'EOF'
		dispatch hl.dsp.dpms({ action = "enable" })
		dispatch hl.dsp.dpms({ action = "disable" })
		dispatch hl.dsp.dpms({ action = "enable" })
	EOF
}

@test "wlogout logs out with the Lua exit dispatcher" {
	run_config_command "$(sed -n 's/^ "action" : "\(hyprctl .*\)",$/\1/p' "$REPO_ROOT/wlogout/layout")"
	assert_calls <<<'dispatch hl.dsp.exit()'
}

@test "no tracked script or config uses the pre-Lua hyprctl forms" {
	run git -C "$REPO_ROOT" grep -nE \
		"(hyprctl|hypr) (keyword|dispatch +[\"']?[a-z]+([ \"']|\$))" \
		-- . ':!*.md' ':!tests'
	[[ $status -eq 1 ]] || fail "pre-Lua hyprctl call: $output"
}
