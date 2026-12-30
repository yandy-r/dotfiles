# shellcheck shell=bash
# Regression tests for terminal color exports and redirected jsonpp output:
#   - common/exports.sh exports CLICOLOR=1 for TTY color and does not export
#     FORCE_COLOR globally (bash and zsh);
#   - redirected `jsonpp` (`python3 -m json.tool`) produces valid, ANSI-free JSON
#     after sourcing common/exports.sh and common/aliases.sh (bash and zsh);
#   - full interactive bash/zsh rc startup keeps FORCE_COLOR unset;
#   - on Python 3.14+, explicitly setting FORCE_COLOR=1 reproduces ANSI escape
#     pollution in redirected `python3 -m json.tool`, proving the regression guard.
# Every case runs under env -i with a sandbox PATH so host env vars (including a
# host-level FORCE_COLOR) cannot leak in.

load test_helper

TEST_BASH="${TEST_BASH:-$(command -v bash)}"
[[ "$TEST_BASH" == /* ]] || TEST_BASH="$(command -v "$TEST_BASH")"
TEST_ZSH="$(command -v zsh 2>/dev/null || true)"
[[ -z "$TEST_ZSH" || "$TEST_ZSH" == /* ]] || TEST_ZSH="$(command -v "$TEST_ZSH")"
# Resolve python3 to its real interpreter binary before entering env -i
# sandboxes: pyenv/mise/asdf shims depend on ambient PATH/HOME and fail once
# the environment is cleared. Leave PYTHON3_BIN empty if no usable interpreter
# can start under a minimal env -i environment.
resolve_python3() {
	local candidate resolved
	candidate="$(type -P python3 2>/dev/null || true)"
	[[ -n "$candidate" ]] || return 0
	resolved="$("$candidate" -c 'import sys; print(sys.executable)' 2>/dev/null || true)"
	[[ -n "$resolved" && "$resolved" == /* && -x "$resolved" ]] || resolved="$candidate"
	if env -i PATH="/usr/bin:/bin" "$resolved" -c 'import json' >/dev/null 2>&1; then
		printf '%s\n' "$resolved"
	fi
}

PYTHON3_BIN="$(resolve_python3)"

write_python3_wrapper() {
	local dest="$1" q_py
	q_py="'${PYTHON3_BIN//\'/\'\\\'\'}'"
	printf '#!/bin/sh\nexec %s "$@"\n' "$q_py" >"$dest"
	chmod 755 "$dest"
}

setup() {
	FAKEBIN="$BATS_TEST_TMPDIR/bin"
	FAKE_HOME="$BATS_TEST_TMPDIR/home"
	OUT_JSON="$BATS_TEST_TMPDIR/out.json"
	mkdir -p "$FAKEBIN" "$FAKE_HOME"
	local tool path
	for tool in cat ls mkdir dirname basename tty locale tr grep awk sed id uname hostname stat find diff env sh; do
		path="$(type -P "$tool" 2>/dev/null || true)"
		[[ -n "$path" ]] && ln -sf "$path" "$FAKEBIN/$tool"
	done
	if [[ -n "$PYTHON3_BIN" ]]; then
		write_python3_wrapper "$FAKEBIN/python3"
	fi
}

# Verify a JSON file contains no ANSI escape sequences and parses to {"a": 1}.
assert_clean_json() {
	local file="$1"
	[ -s "$file" ] || fail "expected non-empty JSON output at $file"
	"$PYTHON3_BIN" - "$file" <<'PY'
import json
import sys

path = sys.argv[1]
raw = open(path, "rb").read()
assert b"\x1b" not in raw, f"ANSI escape sequence found in redirected JSON: {raw!r}"
parsed = json.loads(raw.decode("utf-8"))
assert parsed == {"a": 1}, f"unexpected JSON payload: {parsed!r}"
PY
}

field() {
	local esc=$'\e[?1034h'
	grep -a "^@@$1=" <<<"${2//"$esc"/}" | tail -n 1 | cut -d= -f2-
}

expect_field() {
	local key="$1" want="$2" out="$3" got
	got="$(field "$key" "$out")"
	[ "$got" = "$want" ] || fail "$key is '$got', want '$want':
$out"
}

@test "common/exports.sh exports CLICOLOR=1 and leaves FORCE_COLOR unset (bash)" {
	local probe="$BATS_TEST_TMPDIR/exports-bash.sh" out
	cat >"$probe" <<'EOF'
export DOTFILES_NO_AUTO_SETUP=1 DOTFILES_NO_AUTO_COMPLETIONS=1 DOTFILES_NO_AUTO_TOOL_SETUP=1
export DOTFILES_OS=linux DOTFILES_PKG_MGR=apt DOTFILES_CONTAINER=none DOTFILES_ARCH=x86_64
source "$REPO_ROOT/common/platform.sh"
source "$REPO_ROOT/common/exports.sh"
printf '@@CLICOLOR_VAL=%s\n' "${CLICOLOR:-}"
if env | grep -qx 'CLICOLOR=1'; then
	printf '@@CLICOLOR_EXPORTED=yes\n'
else
	printf '@@CLICOLOR_EXPORTED=no\n'
fi
if [ -n "${FORCE_COLOR+x}" ]; then
	printf '@@FORCE_COLOR_SET=yes\n'
else
	printf '@@FORCE_COLOR_SET=no\n'
fi
if env | grep -q '^FORCE_COLOR='; then
	printf '@@FORCE_COLOR_EXPORTED=yes\n'
else
	printf '@@FORCE_COLOR_EXPORTED=no\n'
fi
EOF
	out="$(env -i HOME="$FAKE_HOME" PATH="$FAKEBIN" TERM=xterm-256color \
		REPO_ROOT="$REPO_ROOT" DOTFILES_ROOT="$REPO_ROOT" \
		"$TEST_BASH" "$probe" 2>&1)"
	expect_field CLICOLOR_VAL 1 "$out"
	expect_field CLICOLOR_EXPORTED yes "$out"
	expect_field FORCE_COLOR_SET no "$out"
	expect_field FORCE_COLOR_EXPORTED no "$out"
}

@test "common/exports.sh exports CLICOLOR=1 and leaves FORCE_COLOR unset (zsh)" {
	[[ -n "$TEST_ZSH" ]] || skip "zsh not installed"
	local probe="$BATS_TEST_TMPDIR/exports-zsh.zsh" out
	cat >"$probe" <<'EOF'
export DOTFILES_NO_AUTO_SETUP=1 DOTFILES_NO_AUTO_COMPLETIONS=1 DOTFILES_NO_AUTO_TOOL_SETUP=1
export DOTFILES_OS=linux DOTFILES_PKG_MGR=apt DOTFILES_CONTAINER=none DOTFILES_ARCH=x86_64
source "$REPO_ROOT/common/platform.sh"
source "$REPO_ROOT/common/exports.sh"
printf '@@CLICOLOR_VAL=%s\n' "${CLICOLOR:-}"
if env | grep -qx 'CLICOLOR=1'; then
	printf '@@CLICOLOR_EXPORTED=yes\n'
else
	printf '@@CLICOLOR_EXPORTED=no\n'
fi
if [ -n "${FORCE_COLOR+x}" ]; then
	printf '@@FORCE_COLOR_SET=yes\n'
else
	printf '@@FORCE_COLOR_SET=no\n'
fi
if env | grep -q '^FORCE_COLOR='; then
	printf '@@FORCE_COLOR_EXPORTED=yes\n'
else
	printf '@@FORCE_COLOR_EXPORTED=no\n'
fi
EOF
	out="$(env -i HOME="$FAKE_HOME" PATH="$FAKEBIN" TERM=xterm-256color \
		REPO_ROOT="$REPO_ROOT" DOTFILES_ROOT="$REPO_ROOT" \
		"$TEST_ZSH" -f "$probe" 2>&1)"
	expect_field CLICOLOR_VAL 1 "$out"
	expect_field CLICOLOR_EXPORTED yes "$out"
	expect_field FORCE_COLOR_SET no "$out"
	expect_field FORCE_COLOR_EXPORTED no "$out"
}

@test "redirected jsonpp produces clean JSON with exports.sh and aliases.sh sourced (bash)" {
	[[ -n "$PYTHON3_BIN" ]] || skip "usable python3 not installed"
	local probe="$BATS_TEST_TMPDIR/jsonpp-bash.sh" out
	cat >"$probe" <<'EOF'
export DOTFILES_NO_AUTO_SETUP=1 DOTFILES_NO_AUTO_COMPLETIONS=1 DOTFILES_NO_AUTO_TOOL_SETUP=1
export DOTFILES_OS=linux DOTFILES_PKG_MGR=apt DOTFILES_CONTAINER=none DOTFILES_ARCH=x86_64
source "$REPO_ROOT/common/platform.sh"
source "$REPO_ROOT/common/exports.sh"
shopt -s expand_aliases
source "$REPO_ROOT/common/aliases.sh"
printf '@@JSONPP_ALIAS=%s\n' "$(alias jsonpp 2>/dev/null || echo none)"
printf '{"a":1}\n' | jsonpp >"$OUT_JSON"
EOF
	out="$(env -i HOME="$FAKE_HOME" PATH="$FAKEBIN" TERM=xterm-256color \
		REPO_ROOT="$REPO_ROOT" DOTFILES_ROOT="$REPO_ROOT" OUT_JSON="$OUT_JSON" \
		"$TEST_BASH" "$probe" 2>&1)"
	[[ "$(field JSONPP_ALIAS "$out")" == *'python3 -m json.tool'* ]] ||
		fail "jsonpp alias missing or unexpected: $out"
	assert_clean_json "$OUT_JSON"
}

@test "redirected jsonpp produces clean JSON with exports.sh and aliases.sh sourced (zsh)" {
	[[ -n "$TEST_ZSH" ]] || skip "zsh not installed"
	[[ -n "$PYTHON3_BIN" ]] || skip "usable python3 not installed"
	local probe="$BATS_TEST_TMPDIR/jsonpp-zsh.zsh" out
	cat >"$probe" <<'EOF'
export DOTFILES_NO_AUTO_SETUP=1 DOTFILES_NO_AUTO_COMPLETIONS=1 DOTFILES_NO_AUTO_TOOL_SETUP=1
export DOTFILES_OS=linux DOTFILES_PKG_MGR=apt DOTFILES_CONTAINER=none DOTFILES_ARCH=x86_64
source "$REPO_ROOT/common/platform.sh"
source "$REPO_ROOT/common/exports.sh"
source "$REPO_ROOT/common/aliases.sh"
printf '@@JSONPP_ALIAS=%s\n' "$(alias jsonpp 2>/dev/null || echo none)"
printf '{"a":1}\n' | jsonpp >"$OUT_JSON"
EOF
	out="$(env -i HOME="$FAKE_HOME" PATH="$FAKEBIN" TERM=xterm-256color \
		REPO_ROOT="$REPO_ROOT" DOTFILES_ROOT="$REPO_ROOT" OUT_JSON="$OUT_JSON" \
		"$TEST_ZSH" -f "$probe" 2>&1)"
	[[ "$(field JSONPP_ALIAS "$out")" == *'python3 -m json.tool'* ]] ||
		fail "jsonpp alias missing or unexpected: $out"
	assert_clean_json "$OUT_JSON"
}

@test "interactive bash and zsh startup leave FORCE_COLOR unset and jsonpp clean" {
	[[ -n "$PYTHON3_BIN" ]] || skip "usable python3 not installed"
	local hermetic_home="$BATS_TEST_TMPDIR/rc-home"
	local stub_bin="$BATS_TEST_TMPDIR/rc-stubs"
	mkdir -p "$hermetic_home/bin" "$stub_bin" "$BATS_TEST_TMPDIR/fakebrew"
	local tool
	for tool in starship direnv atuin zoxide mise fzf thefuck carapace eza; do
		printf '#!/bin/sh\nexit 0\n' >"$stub_bin/$tool"
	done
	printf '#!/bin/sh\necho "%s"\n' "$BATS_TEST_TMPDIR/fakebrew" >"$stub_bin/brew"
	write_python3_wrapper "$stub_bin/python3"
	chmod 755 "$stub_bin/"*
	cp "$stub_bin/"* "$hermetic_home/bin/"
	ln -s "$REPO_ROOT/bash/bashrc" "$hermetic_home/.bashrc"
	ln -s "$REPO_ROOT/bash/bash_profile" "$hermetic_home/.bash_profile"
	ln -s "$REPO_ROOT/bash/profile" "$hermetic_home/.profile"
	ln -s "$REPO_ROOT/zsh/zshrc" "$hermetic_home/.zshrc"
	ln -s "$REPO_ROOT/zsh/zprofile" "$hermetic_home/.zprofile"
	printf 'skip_global_compinit=1\n' >"$hermetic_home/.zshenv"

	local rc_path
	rc_path="$stub_bin:/usr/bin:/bin:$(dirname "$TEST_BASH")"
	local out_bash="$BATS_TEST_TMPDIR/rc-bash.json" out
	out="$(env -i HOME="$hermetic_home" PATH="$rc_path" TERM=xterm-256color \
		DOTFILES_ROOT="$REPO_ROOT" USER="${USER:-$(id -un)}" OUT_JSON="$out_bash" \
		"$TEST_BASH" --noediting -i -c '
			printf "@@FORCE_COLOR_SET=%s\n" "${FORCE_COLOR+yes}"
			printf "@@CLICOLOR=%s\n" "${CLICOLOR:-}"
			printf "{\"a\":1}\n" | jsonpp >"$OUT_JSON"
		' 2>&1)"
	expect_field FORCE_COLOR_SET "" "$out"
	expect_field CLICOLOR 1 "$out"
	assert_clean_json "$out_bash"

	if [[ -n "$TEST_ZSH" ]]; then
		local out_zsh="$BATS_TEST_TMPDIR/rc-zsh.json"
		out="$(env -i HOME="$hermetic_home" PATH="$rc_path:$(dirname "$TEST_ZSH")" TERM=xterm-256color \
			DOTFILES_ROOT="$REPO_ROOT" USER="${USER:-$(id -un)}" OUT_JSON="$out_zsh" \
			"$TEST_ZSH" -i -c '
				printf "@@FORCE_COLOR_SET=%s\n" "${FORCE_COLOR+yes}"
				printf "@@CLICOLOR=%s\n" "${CLICOLOR:-}"
				printf "{\"a\":1}\n" | jsonpp >"$OUT_JSON"
			' 2>&1)"
		expect_field FORCE_COLOR_SET "" "$out"
		expect_field CLICOLOR 1 "$out"
		assert_clean_json "$out_zsh"
	fi
}

@test "control: Python 3.14+ injects ANSI escapes into redirected json.tool when FORCE_COLOR=1" {
	[[ -n "$PYTHON3_BIN" ]] || skip "usable python3 not installed"
	if ! "$PYTHON3_BIN" -c 'import sys; sys.exit(0 if sys.version_info >= (3, 14) else 1)'; then
		skip "requires Python 3.14+ (colorized json.tool)"
	fi
	local polluted="$BATS_TEST_TMPDIR/polluted.json"
	printf '{"a":1}\n' | env -i FORCE_COLOR=1 "$PYTHON3_BIN" -m json.tool >"$polluted"
	"$PYTHON3_BIN" - "$polluted" <<'PY'
import json
import sys

raw = open(sys.argv[1], "rb").read()
assert b"\x1b" in raw, f"expected ANSI escapes under FORCE_COLOR=1, got: {raw!r}"
try:
    json.loads(raw.decode("utf-8"))
except json.JSONDecodeError:
    pass
else:
    raise AssertionError("expected JSONDecodeError when FORCE_COLOR=1 pollutes redirected json.tool")
PY
}

# probe_exports <extra env...>: source platform.sh + exports.sh in bash with
# HOME=$FAKE_HOME and print GOPATH, RIPGREP_CONFIG_PATH and PYTHONSTARTUP.
probe_exports() {
	local probe="$BATS_TEST_TMPDIR/exports-paths.sh"
	cat >"$probe" <<'PROBE'
export DOTFILES_NO_AUTO_SETUP=1 DOTFILES_NO_AUTO_COMPLETIONS=1 DOTFILES_NO_AUTO_TOOL_SETUP=1
export DOTFILES_OS=linux DOTFILES_PKG_MGR=apt DOTFILES_CONTAINER=none DOTFILES_ARCH=x86_64
source "$REPO_ROOT/common/platform.sh"
source "$REPO_ROOT/common/exports.sh"
printf '@@GOPATH=%s\n' "${GOPATH:-}"
printf '@@RG=%s\n' "${RIPGREP_CONFIG_PATH-unset}"
printf '@@PYSTART=%s\n' "${PYTHONSTARTUP-unset}"
PROBE
	env -i HOME="$FAKE_HOME" PATH="$FAKEBIN" TERM=xterm \
		REPO_ROOT="$REPO_ROOT" DOTFILES_ROOT="$REPO_ROOT" "$@" \
		"$TEST_BASH" "$probe" 2>&1
}

@test "GOPATH defaults to ~/go and keeps an existing ~/dev/go only when ~/go is absent" {
	expect_field GOPATH "$FAKE_HOME/go" "$(probe_exports)"
	mkdir -p "$FAKE_HOME/dev/go"
	expect_field GOPATH "$FAKE_HOME/dev/go" "$(probe_exports)"
	mkdir -p "$FAKE_HOME/go"
	expect_field GOPATH "$FAKE_HOME/go" "$(probe_exports)"
	expect_field GOPATH /explicit "$(probe_exports GOPATH=/explicit)"
}

@test "RIPGREP_CONFIG_PATH is set only for an existing config, preferring \$XDG_CONFIG_HOME" {
	expect_field RG unset "$(probe_exports XDG_CONFIG_HOME="$FAKE_HOME/xdg")"
	mkdir -p "$FAKE_HOME/.config/ripgrep" "$FAKE_HOME/xdg/ripgrep"
	: >"$FAKE_HOME/.config/ripgrep/config"
	expect_field RG "$FAKE_HOME/.config/ripgrep/config" "$(probe_exports XDG_CONFIG_HOME="$FAKE_HOME/xdg")"
	: >"$FAKE_HOME/xdg/ripgrep/config"
	expect_field RG "$FAKE_HOME/xdg/ripgrep/config" "$(probe_exports XDG_CONFIG_HOME="$FAKE_HOME/xdg")"
}

@test "PYTHONSTARTUP is set only for an existing ~/.pythonrc and keeps a preset value" {
	expect_field PYSTART unset "$(probe_exports)"
	expect_field PYSTART /explicit.py "$(probe_exports PYTHONSTARTUP=/explicit.py)"
	: >"$FAKE_HOME/.pythonrc"
	expect_field PYSTART "$FAKE_HOME/.pythonrc" "$(probe_exports)"
	expect_field PYSTART /explicit.py "$(probe_exports PYTHONSTARTUP=/explicit.py)"
}

# probe_wsl: source platform.sh + exports.sh with DOTFILES_OS/DOTFILES_CONTAINER
# taken from the caller. A WSL distro keeps its family as
# DOTFILES_OS (debian, ...) and is recognized via DOTFILES_CONTAINER=wsl.
probe_wsl() {
	local probe="$BATS_TEST_TMPDIR/exports-wsl.sh"
	cat >"$probe" <<'PROBE'
export DOTFILES_NO_AUTO_SETUP=1 DOTFILES_NO_AUTO_COMPLETIONS=1 DOTFILES_NO_AUTO_TOOL_SETUP=1
export DOTFILES_PKG_MGR=apt DOTFILES_ARCH=x86_64
source "$REPO_ROOT/common/platform.sh"
source "$REPO_ROOT/common/exports.sh"
printf '@@WSLENV=%s\n' "${WSLENV-unset}"
printf '@@TZ=%s\n' "${TZ-unset}"
printf '@@COPY=%s\n' "$(get_copy_command)"
printf '@@PASTE=%s\n' "$(get_paste_command)"
printf '@@OPEN=%s\n' "$(get_open_command)"
PROBE
	env -i HOME="$FAKE_HOME" PATH="$FAKEBIN" TERM=xterm \
		REPO_ROOT="$REPO_ROOT" DOTFILES_ROOT="$REPO_ROOT" "$@" \
		"$TEST_BASH" "$probe" 2>&1
}

@test "WSL distro (DOTFILES_OS=debian, container wsl) gets WSL exports and Windows clipboard/open" {
	local out
	out="$(probe_wsl DOTFILES_OS=debian DOTFILES_CONTAINER=wsl)"
	expect_field WSLENV "USERPROFILE/up:USERNAME/u" "$out"
	# TZ comes only from /etc/timezone; without it TZ stays unset (no forced UTC).
	if [[ -r /etc/timezone ]]; then
		local want_tz=""
		IFS= read -r want_tz </etc/timezone || true
		if [[ -n "$want_tz" ]]; then
			expect_field TZ "$want_tz" "$out"
		else
			expect_field TZ unset "$out"
		fi
	else
		expect_field TZ unset "$out"
	fi
	expect_field COPY clip.exe "$out"
	expect_field PASTE "powershell.exe Get-Clipboard" "$out"
	expect_field OPEN explorer.exe "$out"
	# DOTFILES_OS=wsl (legacy token) is recognized the same way.
	expect_field WSLENV "USERPROFILE/up:USERNAME/u" "$(probe_wsl DOTFILES_OS=wsl DOTFILES_CONTAINER=none)"
}

@test "WSL exports keep an existing WSLENV and TZ instead of overwriting them" {
	local out
	out="$(probe_wsl DOTFILES_OS=debian DOTFILES_CONTAINER=wsl WSLENV="FOO/p:USERNAME/u" TZ=America/New_York)"
	expect_field WSLENV "FOO/p:USERNAME/u:USERPROFILE/up" "$out"
	expect_field TZ America/New_York "$out"
	# An explicitly empty TZ is a setting (UTC), not "unset": it is kept.
	expect_field TZ "" "$(probe_wsl DOTFILES_OS=debian DOTFILES_CONTAINER=wsl TZ=)"
}

@test "non-WSL Linux gets no WSL exports and the X11/xdg helpers" {
	local out
	out="$(probe_wsl DOTFILES_OS=debian DOTFILES_CONTAINER=none)"
	expect_field WSLENV unset "$out"
	expect_field TZ unset "$out"
	expect_field OPEN xdg-open "$out"
}
