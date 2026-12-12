# shellcheck shell=bash
load test_helper

# omarchy/setup.sh drives an Omarchy host, so every external command it can
# reach is a stub on a private PATH: omarchy, omarchy-shell, xdg-mime, gdbus,
# SecureCRT, the terminal (ghostty) and dotf. Each stub appends its name and
# arguments to $STUB_LOG and exits $<NAME>_EXIT (default 0). The script is
# copied into a throwaway repo so the plugin list is under the test's control.
# Nothing here touches the real HOME, ~/.config/omarchy or a real dotf.

setup() {
	STUB_LOG="$BATS_TEST_TMPDIR/calls.log"
	STUB_BIN="$BATS_TEST_TMPDIR/stubs"
	TOOLS_BIN="$BATS_TEST_TMPDIR/tools"
	FAKE_HOME="$BATS_TEST_TMPDIR/home"
	FAKE_REPO="$BATS_TEST_TMPDIR/repo"
	mkdir -p "$STUB_BIN" "$TOOLS_BIN" "$FAKE_HOME" "$FAKE_REPO/omarchy"
	# setup.sh resolves symlinks in its own path, and macOS temp folders sit
	# behind one (/var -> /private/var).
	FAKE_REPO="$(cd "$FAKE_REPO" && pwd -P)"
	: >"$STUB_LOG"

	local name
	for name in omarchy omarchy-shell xdg-mime gdbus SecureCRT ghostty dotf; do
		make_stub "$name"
	done
	# The script's own helpers, and nothing else, so a real dotf cannot leak in.
	for name in dirname grep tr cat; do
		ln -s "$(command -v "$name")" "$TOOLS_BIN/$name"
	done

	cp "$REPO_ROOT/omarchy/setup.sh" "$FAKE_REPO/omarchy/setup.sh"
	printf '{"version":1,"plugins":[]}\n' >"$FAKE_REPO/omarchy/plugins.json"
	# Both repo widgets are linked, so the script enables them.
	mkdir -p "$FAKE_HOME/.config/omarchy/plugins/dotfiles.disk-activity" \
		"$FAKE_HOME/.config/omarchy/plugins/dotfiles.net-activity"
}

make_stub() {
	local name="$1" var
	var="$(printf '%s' "${name//-/_}" | tr '[:lower:]' '[:upper:]')_EXIT"
	cat >"$STUB_BIN/$name" <<STUB
#!$BASH
printf '%s' '$name' >>"\$STUB_LOG"
[[ "$name" == dotf ]] && printf ' [DOTFILES_ROOT=%s]' "\${DOTFILES_ROOT:-}" >>"\$STUB_LOG"
printf ' %s' "\$@" >>"\$STUB_LOG"
printf '\n' >>"\$STUB_LOG"
exit "\${$var:-0}"
STUB
	chmod +x "$STUB_BIN/$name"
}

# run_setup [ENV=VALUE...] -- [setup.sh args]
# By default dotf is on PATH; set NO_DOTF=1 to take it off.
run_setup() {
	local env_args=()
	while [[ $# -gt 0 && "$1" != "--" ]]; do
		env_args+=("$1")
		shift
	done
	shift
	local path="$STUB_BIN:$TOOLS_BIN"
	if [[ "${NO_DOTF:-}" == 1 ]]; then
		rm -f "$STUB_BIN/dotf"
	fi
	run env -i HOME="$FAKE_HOME" PATH="$path" STUB_LOG="$STUB_LOG" "${env_args[@]}" \
		"$BASH" "$FAKE_REPO/omarchy/setup.sh" "$@"
}

calls() { cat "$STUB_LOG"; }

# Line number of the first call that matches a fixed string, or empty.
line_of() { grep -nF -m1 -- "$1" "$STUB_LOG" | cut -d: -f1; }

@test "setup.sh applies the plugin list after the last widget is enabled" {
	run_setup --
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"

	local enable apply
	enable="$(grep -nF 'omarchy plugin enable' "$STUB_LOG" | tail -n1 | cut -d: -f1)"
	apply="$(line_of 'dotf [DOTFILES_ROOT=')"
	[[ -n "$enable" && -n "$apply" ]] || fail "enable=$enable apply=$apply calls=$(calls)"
	((apply > enable)) || fail "apply ($apply) did not follow the last enable ($enable): $(calls)"

	grep -qxF "dotf [DOTFILES_ROOT=$FAKE_REPO] omarchy plugins apply" "$STUB_LOG" ||
		fail "dotf call or DOTFILES_ROOT wrong: $(calls)"
	# No --yes: the script must ask before it installs third-party code.
	grep -qF -- '--yes' "$STUB_LOG" && fail "--yes was passed: $(calls)"
	[[ "$output" == *"omarchy default browser"* ]] || fail "output=$output"
}

@test "setup.sh --dry-run passes --dry-run to dotf omarchy plugins apply" {
	run_setup -- --dry-run
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	grep -qxF "dotf [DOTFILES_ROOT=$FAKE_REPO] omarchy plugins apply --dry-run" "$STUB_LOG" ||
		fail "calls: $(calls)"
	# Dry run changes nothing else: no omarchy command ran.
	grep -q '^omarchy' "$STUB_LOG" && fail "omarchy ran under --dry-run: $(calls)"
	[[ "$status" -eq 0 ]]
}

@test "setup.sh resolves the repo from its own location, not the caller's cwd or DOTFILES_ROOT" {
	cd "$BATS_TEST_TMPDIR"
	run_setup DOTFILES_ROOT=/elsewhere --
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	grep -qxF "dotf [DOTFILES_ROOT=$FAKE_REPO] omarchy plugins apply" "$STUB_LOG" ||
		fail "calls: $(calls)"
}

@test "setup.sh without dotf prints a plugins: line and carries on" {
	NO_DOTF=1 run_setup --
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	[[ "$output" == *"plugins: "* ]] || fail "output=$output"
	[[ "$output" == *"dotf"* ]] || fail "output=$output"
	grep -qF 'omarchy default browser' "$STUB_LOG" || fail "calls: $(calls)"
}

@test "setup.sh carries on when dotf exits 1 (failure or a declined prompt)" {
	run_setup DOTF_EXIT=1 --
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	[[ "$output" == *"plugins: "* ]] || fail "output=$output"
	grep -qF 'omarchy default browser' "$STUB_LOG" || fail "calls: $(calls)"
	grep -qF 'omarchy default editor' "$STUB_LOG" || fail "calls: $(calls)"
}

@test "setup.sh carries on when dotf is too old to know the plugins group (exit 2)" {
	run_setup DOTF_EXIT=2 --
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	[[ "$output" == *"plugins: "* ]] || fail "output=$output"
	grep -qF 'omarchy default browser' "$STUB_LOG" || fail "calls: $(calls)"
}

@test "setup.sh stops with 130 on Ctrl+C at the dotf prompt" {
	run_setup DOTF_EXIT=130 --
	[[ "$status" -eq 130 ]] || fail "status=$status output=$output"
	grep -qF 'omarchy default browser' "$STUB_LOG" && fail "kept going after Ctrl+C: $(calls)"
	[[ "$status" -eq 130 ]]
}

@test "setup.sh skips the plugins step when the repo has no plugin list" {
	rm "$FAKE_REPO/omarchy/plugins.json"
	run_setup --
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	grep -q '^dotf' "$STUB_LOG" && fail "dotf ran without a list: $(calls)"
	[[ "$output" == *"plugins: "* ]] || fail "output=$output"
	grep -qF 'omarchy default browser' "$STUB_LOG" || fail "calls: $(calls)"
}

@test "setup.sh applies the theme list after the plugins, without --set-current" {
	printf '{"version":1,"themes":[]}\n' >"$FAKE_REPO/omarchy/themes.json"
	run_setup --
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	local plugins themes
	plugins="$(line_of "dotf [DOTFILES_ROOT=$FAKE_REPO] omarchy plugins apply")"
	themes="$(line_of "dotf [DOTFILES_ROOT=$FAKE_REPO] omarchy themes apply")"
	[[ -n "$plugins" && -n "$themes" ]] || fail "calls: $(calls)"
	((themes > plugins)) || fail "themes ($themes) ran before plugins ($plugins): $(calls)"
	grep -qxF "dotf [DOTFILES_ROOT=$FAKE_REPO] omarchy themes apply" "$STUB_LOG" ||
		fail "themes apply got extra arguments: $(calls)"
	grep -qF -- '--set-current' "$STUB_LOG" && fail "--set-current was passed: $(calls)"
	grep -qF 'omarchy default browser' "$STUB_LOG" || fail "calls: $(calls)"
}

@test "setup.sh --dry-run passes --dry-run to dotf omarchy themes apply" {
	printf '{"version":1,"themes":[]}\n' >"$FAKE_REPO/omarchy/themes.json"
	run_setup -- --dry-run
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	grep -qxF "dotf [DOTFILES_ROOT=$FAKE_REPO] omarchy themes apply --dry-run" "$STUB_LOG" ||
		fail "calls: $(calls)"
}

@test "setup.sh skips the themes step when the repo has no theme list" {
	run_setup --
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	grep -qF 'omarchy themes' "$STUB_LOG" && fail "dotf ran without a theme list: $(calls)"
	[[ "$output" == *"themes: no omarchy/themes.json"* ]] || fail "output=$output"
}

@test "setup.sh carries on when dotf omarchy themes apply fails" {
	printf '{"version":1,"themes":[]}\n' >"$FAKE_REPO/omarchy/themes.json"
	run_setup DOTF_EXIT=1 --
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	[[ "$output" == *"themes: dotf omarchy themes apply exited 1"* ]] || fail "output=$output"
	grep -qF 'omarchy default browser' "$STUB_LOG" || fail "calls: $(calls)"
}
