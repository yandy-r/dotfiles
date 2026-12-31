# shellcheck shell=bash
# Tests for the shared helpers in bin/lib/installer.sh (is_interactive,
# is_non_interactive, prompt_confirmation, system_mise_provides, log,
# error_exit) and the preserved prompting/non-interactive behavior and cleanup
# fixes across bin/install-*.sh.
#
# Hermetic: HOME and PATH point into BATS_TEST_TMPDIR; nothing downloads or
# touches the host.

load test_helper

LIB="$REPO_ROOT/bin/lib/installer.sh"

# make_sandbox_tools DIR [EXCLUDED_CMD...]: symlink standard host userland
# binaries into DIR while excluding commands that must never resolve to real
# host installs (e.g. espanso, op, coderabbit, uv, pipx).
make_sandbox_tools() {
	local dir="$1"
	shift
	mkdir -p "$dir"
	local tool name skip_list=" $* "
	for tool in /usr/bin/* /bin/*; do
		[[ -e "$tool" || -L "$tool" ]] || continue
		name="${tool##*/}"
		[[ "$skip_list" == *" $name "* ]] && continue
		[[ -e "$dir/$name" || -L "$dir/$name" ]] || ln -s "$tool" "$dir/$name"
	done
}

# run_with_pty INPUT CMD [ARGS...]: run CMD under a real PTY (portable across
# Linux and macOS via python3's pty module), feed INPUT once the prompt
# appears, capture combined output, and exit with CMD's exit code.
run_with_pty() {
	local input="$1"
	shift
	command -v python3 >/dev/null 2>&1 || skip "python3 required for PTY test"
	run python3 - "$input" "$@" <<'PY'
import os, pty, select, sys, time

feed = sys.argv[1].encode()
cmd = sys.argv[2:]
pid, fd = pty.fork()
if pid == 0:
    os.execvp(cmd[0], cmd)

out = bytearray()
sent = False
reaped = False
status = 0
start = time.monotonic()
deadline = start + 10.0
while time.monotonic() < deadline:
    r, _, _ = select.select([fd], [], [], 0.1)
    if r:
        try:
            chunk = os.read(fd, 4096)
        except OSError:
            break
        if not chunk:
            break
        out.extend(chunk)
        if feed and not sent and b"[y/N]:" in out:
            os.write(fd, feed)
            sent = True
    else:
        wpid, wstatus = os.waitpid(pid, os.WNOHANG)
        if wpid == pid:
            reaped = True
            status = wstatus
            break
        if feed and not sent and (time.monotonic() - start) >= 2.0:
            os.write(fd, feed)
            sent = True
else:
    os.kill(pid, 9)

try:
    while True:
        chunk = os.read(fd, 4096)
        if not chunk:
            break
        out.extend(chunk)
except OSError:
    pass
os.close(fd)
if not reaped:
    _, status = os.waitpid(pid, 0)
sys.stdout.buffer.write(out)
if os.WIFEXITED(status):
    sys.exit(os.WEXITSTATUS(status))
if os.WIFSIGNALED(status):
    sys.exit(128 + os.WTERMSIG(status))
sys.exit(1)
PY
}

# ---------------------------------------------------------------- lib helpers

@test "installer.sh: is_interactive returns 1 without a TTY" {
	run bash -c 'DOTFILES_NO_AUTO_SETUP=1 source "$1" && is_interactive' _ "$LIB" </dev/null
	[[ "$status" -eq 1 ]]
}

@test "installer.sh: is_interactive returns 0 on a PTY" {
	run_with_pty "" bash -c 'DOTFILES_NO_AUTO_SETUP=1 source "$1" && is_interactive' _ "$LIB"
	[[ "$status" -eq 0 ]] || fail "status $status: $output"
}

@test "installer.sh: is_non_interactive accepts NON_INTERACTIVE=true, NON_INTERACTIVE=1, NONINTERACTIVE=1" {
	local pair
	for pair in "NON_INTERACTIVE=true" "NON_INTERACTIVE=1" "NONINTERACTIVE=1"; do
		run env -i PATH="$PATH" HOME="$BATS_TEST_TMPDIR" "$pair" \
			bash -c 'DOTFILES_NO_AUTO_SETUP=1 source "$1" && is_non_interactive' _ "$LIB"
		[[ "$status" -eq 0 ]] || fail "$pair should be non-interactive (status $status)"
	done

	for pair in "NON_INTERACTIVE=false" "NON_INTERACTIVE=0" "NONINTERACTIVE=0"; do
		run env -i PATH="$PATH" HOME="$BATS_TEST_TMPDIR" "$pair" \
			bash -c 'DOTFILES_NO_AUTO_SETUP=1 source "$1" && is_non_interactive' _ "$LIB"
		[[ "$status" -eq 1 ]] || fail "$pair should not be non-interactive (status $status)"
	done
}

@test "installer.sh: prompt_confirmation auto-approves with NON_INTERACTIVE, NONINTERACTIVE, or FORCE_INSTALL" {
	local pair
	for pair in "NON_INTERACTIVE=true" "NON_INTERACTIVE=1" "NONINTERACTIVE=1" "FORCE_INSTALL=true"; do
		run env -i PATH="$PATH" HOME="$BATS_TEST_TMPDIR" "$pair" NO_COLOR=1 \
			bash -c 'DOTFILES_NO_AUTO_SETUP=1 LOG_PREFIX="[TEST]" source "$1" && prompt_confirmation "Continue?"' _ "$LIB" </dev/null
		[[ "$status" -eq 0 ]] || fail "$pair failed: $output"
		[[ "$output" == *"auto-approving"* ]] || fail "$pair output: $output"
	done
}

@test "installer.sh: prompt_confirmation fails non-interactively without env approval" {
	run env -i PATH="$PATH" HOME="$BATS_TEST_TMPDIR" NO_COLOR=1 \
		bash -c 'DOTFILES_NO_AUTO_SETUP=1 LOG_PREFIX="[TEST]" source "$1" && prompt_confirmation "Continue?"' _ "$LIB" </dev/null
	[[ "$status" -eq 1 ]] || fail "expected exit 1, got $status: $output"
	[[ "$output" == *"Non-interactive shell detected"* ]] || fail "output: $output"
}

@test "installer.sh: prompt_confirmation accepts y/yes and rejects n/empty on a PTY" {
	local ans
	for ans in $'y\n' $'Y\n' $'yes\n' $'YES\n'; do
		run_with_pty "$ans" env NON_INTERACTIVE=false FORCE_INSTALL=false NONINTERACTIVE=0 NO_COLOR=1 \
			bash -c 'DOTFILES_NO_AUTO_SETUP=1 LOG_PREFIX="[TEST]" source "$1" && prompt_confirmation "Proceed?"' _ "$LIB"
		[[ "$status" -eq 0 ]] || fail "answer '$ans' failed ($status): $output"
	done

	for ans in $'n\n' $'no\n' $'\n'; do
		run_with_pty "$ans" env NON_INTERACTIVE=false FORCE_INSTALL=false NONINTERACTIVE=0 NO_COLOR=1 \
			bash -c 'DOTFILES_NO_AUTO_SETUP=1 LOG_PREFIX="[TEST]" source "$1" && prompt_confirmation "Proceed?"' _ "$LIB"
		[[ "$status" -eq 1 ]] || fail "answer '$ans' should decline ($status): $output"
	done
}

@test "installer.sh: system_mise_provides matches bare and quoted keys only under [tools]" {
	local conf="$BATS_TEST_TMPDIR/mise-conf"
	mkdir -p "$conf"
	cat >"$conf/tools.toml" <<'EOF'
[env]
other = "1"

[tools] # comment
claude = { version = "latest" }
  "oh-my-pi" = "1.0.0"
  'antigravity-cli' = { version = "latest" }

[settings]
ignored = true
EOF

	# Matches bare, double-quoted, and single-quoted keys across mise path kinds.
	run env DOTF_SYSTEM_MISE_CONF_DIR="$conf" bash -c '
		DOTFILES_NO_AUTO_SETUP=1 source "$1"
		system_mise_provides "/home/u/.local/share/mise/shims/claude" claude || exit 1
		system_mise_provides "/home/u/.local/share/mise/installs/oh-my-pi/bin/omp" oh-my-pi || exit 1
		system_mise_provides "/home/u/.local/share/mise/command-wrappers/agy" antigravity-cli || exit 1
	' _ "$LIB"
	[[ "$status" -eq 0 ]] || fail "expected match: $output"

	# Rejects non-mise paths, keys outside [tools], and undeclared tools.
	run env DOTF_SYSTEM_MISE_CONF_DIR="$conf" bash -c '
		DOTFILES_NO_AUTO_SETUP=1 source "$1"
		! system_mise_provides "/usr/local/bin/claude" claude || exit 1
		! system_mise_provides "/home/u/.local/share/mise/shims/other" other || exit 1
		! system_mise_provides "/home/u/.local/share/mise/shims/ignored" ignored || exit 1
		! system_mise_provides "/home/u/.local/share/mise/shims/missing" missing || exit 1
	' _ "$LIB"
	[[ "$status" -eq 0 ]] || fail "unexpected match: $output"
}

@test "installer.sh: log writes to stderr, honors timestamps, and error_exit exits with code" {
	run env NO_COLOR=1 bash -c '
		LOG_PREFIX="[UNIT]"
		INSTALLER_LOG_TIMESTAMPS=true
		DOTFILES_NO_AUTO_SETUP=1 source "$1"
		log "hello world"
	' _ "$LIB"
	[[ "$status" -eq 0 ]] || fail "$output"
	[[ "$output" =~ \[UNIT\]\ \[[0-9]{4}-[0-9]{2}-[0-9]{2}\ [0-9]{2}:[0-9]{2}:[0-9]{2}\]\ hello\ world ]] ||
		fail "unexpected timestamped log: $output"

	run env NO_COLOR=1 bash -c '
		LOG_PREFIX="[UNIT]"
		DOTFILES_NO_AUTO_SETUP=1 source "$1"
		error_exit "boom" 42
	' _ "$LIB"
	[[ "$status" -eq 42 ]] || fail "expected 42, got $status"
	[[ "$output" == *"[UNIT]"*"boom"* ]] || fail "output: $output"
}

# ---------------------------------------------------------------- per-installer behavior

@test "install-coderabbit.sh: --update runs cleanup_shell_config_modifications only once" {
	local fakebin="$BATS_TEST_TMPDIR/bin"
	local cleanup_log="$BATS_TEST_TMPDIR/cleanup.log"
	mkdir -p "$fakebin" "$BATS_TEST_TMPDIR/home"
	: >"$cleanup_log"

	printf '#!/bin/sh\necho "0.7.5"\n' >"$fakebin/coderabbit"
	printf '#!/bin/sh\necho "echo installed"\n' >"$fakebin/curl"
	chmod +x "$fakebin/coderabbit" "$fakebin/curl"

	run env -i HOME="$BATS_TEST_TMPDIR/home" PATH="$fakebin:/usr/bin:/bin" \
		CLEANUP_LOG="$cleanup_log" NO_COLOR=1 \
		bash -c '
			source "$1"
			cleanup_shell_config_modifications() { echo "$1" >>"$CLEANUP_LOG"; }
			main --update
		' _ "$REPO_ROOT/bin/install-coderabbit.sh" </dev/null
	[[ "$status" -eq 0 ]] || fail "status $status: $output"
	local calls
	calls="$(wc -l <"$cleanup_log" | tr -d " ")"
	[[ "$calls" -eq 1 ]] || fail "expected 1 shell-config cleanup call on --update, got $calls"
}

@test "install-coderabbit.sh: declines remote script non-interactively without approval" {
	local fakebin="$BATS_TEST_TMPDIR/bin"
	local tools="$BATS_TEST_TMPDIR/tools"
	local curl_log="$BATS_TEST_TMPDIR/curl.log"
	mkdir -p "$fakebin" "$BATS_TEST_TMPDIR/home"
	make_sandbox_tools "$tools" coderabbit curl
	: >"$curl_log"

	printf '#!/bin/sh\necho "curl $*" >>"%s"\n' "$curl_log" >"$fakebin/curl"
	chmod +x "$fakebin/curl"

	run env -i HOME="$BATS_TEST_TMPDIR/home" PATH="$fakebin:$tools" \
		NO_COLOR=1 \
		bash "$REPO_ROOT/bin/install-coderabbit.sh" --install </dev/null
	[[ "$status" -eq 0 ]] || fail "status $status: $output"
	[[ "$output" == *"Installation cancelled by user"* ]] || fail "output: $output"
	[[ ! -s "$curl_log" ]] || fail "curl ran despite declined confirmation"
}

@test "install-espanso.sh: --dry-run auto-approves, FORCE_INSTALL alone does not, NON_INTERACTIVE does" {
	local fakebin="$BATS_TEST_TMPDIR/bin"
	local tools="$BATS_TEST_TMPDIR/tools"
	local log_file="$BATS_TEST_TMPDIR/espanso.log"
	mkdir -p "$fakebin" "$BATS_TEST_TMPDIR/home"
	make_sandbox_tools "$tools" espanso rpm dnf sudo id uname
	: >"$log_file"

	# Fake an rpm/dnf Fedora Linux host without terra-release installed.
	cat >"$fakebin/uname" <<'EOF'
#!/bin/sh
case "${1:-}" in
	-m) echo x86_64 ;;
	*) echo Linux ;;
esac
EOF
	printf '#!/bin/sh\nexit 1\n' >"$fakebin/rpm"
	cat >"$fakebin/dnf" <<EOF
#!/bin/sh
echo "dnf \$*" >>"$log_file"
case "\$*" in
	*espanso-x11*)
		printf '#!/bin/sh\necho "espanso 2.3.0"\n' >"$fakebin/espanso"
		chmod +x "$fakebin/espanso"
		;;
esac
EOF
	printf '#!/bin/sh\necho "sudo $*" >>"%s"\nexec "$@"\n' "$log_file" >"$fakebin/sudo"
	printf '#!/bin/sh\necho 1000\n' >"$fakebin/id"
	chmod +x "$fakebin/uname" "$fakebin/rpm" "$fakebin/dnf" "$fakebin/sudo" "$fakebin/id"

	# Write an os-release fixture so common/platform.sh detects redhat.
	local osrel
	osrel="$(make_os_release "$BATS_TEST_TMPDIR/os-release" "ID=fedora")"

	# 1. --dry-run on non-TTY succeeds without NON_INTERACTIVE and runs nothing.
	run env -i HOME="$BATS_TEST_TMPDIR/home" PATH="$fakebin:$tools" \
		DOTFILES_OS_RELEASE_FILE="$osrel" NO_COLOR=1 \
		bash "$REPO_ROOT/bin/install-espanso.sh" --method terra --x11 --no-service --dry-run </dev/null
	[[ "$status" -eq 0 ]] || fail "dry-run failed ($status): $output"
	[[ "$output" == *"DRY-RUN:"* ]] || fail "dry-run output: $output"
	[[ ! -s "$log_file" ]] || fail "dry-run executed commands: $(cat "$log_file")"

	# 2. --force alone must NOT auto-approve Terra repo addition non-interactively.
	run env -i HOME="$BATS_TEST_TMPDIR/home" PATH="$fakebin:$tools" \
		DOTFILES_OS_RELEASE_FILE="$osrel" NO_COLOR=1 \
		bash "$REPO_ROOT/bin/install-espanso.sh" --method terra --x11 --no-service --force </dev/null
	[[ "$status" -eq 0 ]] || fail "--force decline status $status: $output"
	[[ "$output" == *"Cancelled by user"* ]] || fail "--force output: $output"
	[[ "$output" != *"FORCE_INSTALL=true"* ]] || fail "misleading FORCE_INSTALL hint: $output"
	[[ ! -s "$log_file" ]] || fail "--force executed commands without NON_INTERACTIVE: $(cat "$log_file")"

	# 3. NON_INTERACTIVE=true approves Terra repo addition and reaches dnf.
	run env -i HOME="$BATS_TEST_TMPDIR/home" PATH="$fakebin:$tools" \
		DOTFILES_OS_RELEASE_FILE="$osrel" NON_INTERACTIVE=true NO_COLOR=1 \
		bash "$REPO_ROOT/bin/install-espanso.sh" --method terra --x11 --no-service </dev/null
	[[ "$status" -eq 0 ]] || fail "NON_INTERACTIVE failed ($status): $output"
	grep -q 'dnf install -y .*terra-release' "$log_file" || fail "dnf log: $(cat "$log_file")"
}

@test "install-graphify.sh: pipx migration preserves non-interactive error, dry-run, force, and interactive decline" {
	local fakebin="$BATS_TEST_TMPDIR/bin"
	local tools="$BATS_TEST_TMPDIR/tools"
	local log_file="$BATS_TEST_TMPDIR/graphify.log"
	mkdir -p "$fakebin" "$BATS_TEST_TMPDIR/home/.local/bin"
	make_sandbox_tools "$tools" uv pipx graphify
	: >"$log_file"

	# Fake uv reporting graphifyy not yet installed, and pipx reporting it installed.
	cat >"$fakebin/uv" <<EOF
#!/bin/sh
echo "uv \$*" >>"$log_file"
if [ "\$1" = "--color" ]; then shift 2; fi
case "\$1 \$2" in
	"tool list") exit 0 ;;
	"tool dir") echo "$BATS_TEST_TMPDIR/uv-tools" ;;
	"tool install")
		mkdir -p "$BATS_TEST_TMPDIR/uv-tools/graphifyy/bin"
		printf '#!/bin/sh\nexit 0\n' >"$BATS_TEST_TMPDIR/uv-tools/graphifyy/bin/python"
		printf '#!/bin/sh\necho "graphify 0.9.95"\n' >"$BATS_TEST_TMPDIR/uv-tools/graphifyy/bin/graphify"
		printf '#!/bin/sh\necho "graphify 0.9.95"\n' >"$fakebin/graphify"
		chmod +x "$BATS_TEST_TMPDIR/uv-tools/graphifyy/bin/python" \
			"$BATS_TEST_TMPDIR/uv-tools/graphifyy/bin/graphify" \
			"$fakebin/graphify"
		;;
esac
EOF
	cat >"$fakebin/pipx" <<EOF
#!/bin/sh
echo "pipx \$*" >>"$log_file"
if [ "\$1" = "list" ]; then
	echo "graphifyy 0.9.95"
fi
EOF
	chmod +x "$fakebin/uv" "$fakebin/pipx"

	# 1. Non-interactive without approval fails before uninstalling pipx.
	run env -i HOME="$BATS_TEST_TMPDIR/home" PATH="$fakebin:$tools" NO_COLOR=1 \
		bash "$REPO_ROOT/bin/install-graphify.sh" --install </dev/null
	[[ "$status" -ne 0 ]] || fail "expected non-zero exit without approval: $output"
	[[ "$output" == *"Set NON_INTERACTIVE=true or pass --force to approve"* ]] || fail "output: $output"
	! grep -q '^pipx uninstall' "$log_file" || fail "pipx uninstall ran without approval"

	# 2. --dry-run succeeds and prints DRY-RUN without running pipx uninstall.
	: >"$log_file"
	run env -i HOME="$BATS_TEST_TMPDIR/home" PATH="$fakebin:$tools" NO_COLOR=1 \
		bash "$REPO_ROOT/bin/install-graphify.sh" --install --dry-run </dev/null
	[[ "$status" -eq 0 ]] || fail "dry-run failed ($status): $output"
	[[ "$output" == *"DRY-RUN: pipx uninstall graphifyy"* ]] || fail "dry-run output: $output"
	! grep -q '^pipx uninstall' "$log_file" || fail "dry-run executed pipx uninstall"

	# 3. Interactive decline ('n') keeps pipx and continues install cleanly.
	: >"$log_file"
	run_with_pty $'n\n' env -i HOME="$BATS_TEST_TMPDIR/home" PATH="$fakebin:$tools" NO_COLOR=1 \
		bash "$REPO_ROOT/bin/install-graphify.sh" --install --extras sql
	[[ "$status" -eq 0 ]] || fail "interactive decline failed ($status): $output"
	[[ "$output" == *"WARNING: keeping the pipx install"* ]] || fail "output: $output"
	! grep -q '^pipx uninstall' "$log_file" || fail "pipx uninstall ran after 'n'"

	# 4. NON_INTERACTIVE=true uninstalls the pipx copy.
	: >"$log_file"
	rm -f "$fakebin/graphify"
	run env -i HOME="$BATS_TEST_TMPDIR/home" PATH="$fakebin:$tools" NON_INTERACTIVE=true NO_COLOR=1 \
		bash "$REPO_ROOT/bin/install-graphify.sh" --install --extras sql </dev/null
	[[ "$status" -eq 0 ]] || fail "NON_INTERACTIVE failed ($status): $output"
	grep -q '^pipx uninstall graphifyy$' "$log_file" || fail "log: $(cat "$log_file")"
}

@test "install-1password-cli.sh: declines sudo prompt non-interactively and honors DOTFILES_OS/ARCH overrides" {
	local fakebin="$BATS_TEST_TMPDIR/bin"
	local tools="$BATS_TEST_TMPDIR/tools"
	local curl_log="$BATS_TEST_TMPDIR/curl.log"
	mkdir -p "$fakebin" "$BATS_TEST_TMPDIR/home"
	make_sandbox_tools "$tools" op curl unzip gpg uname brew
	: >"$curl_log"

	cat >"$fakebin/uname" <<'EOF'
#!/bin/sh
case "${1:-}" in
	-m) echo x86_64 ;;
	*) echo Linux ;;
esac
EOF
	printf '#!/bin/sh\necho "curl $*" >>"%s"\n' "$curl_log" >"$fakebin/curl"
	printf '#!/bin/sh\nexit 0\n' >"$fakebin/unzip"
	printf '#!/bin/sh\nexit 0\n' >"$fakebin/gpg"
	printf '#!/bin/sh\nexit 0\n' >"$fakebin/brew"
	chmod +x "$fakebin/uname" "$fakebin/curl" "$fakebin/unzip" "$fakebin/gpg" "$fakebin/brew"

	local osrel
	osrel="$(make_os_release "$BATS_TEST_TMPDIR/os-release" "ID=ubuntu")"

	run env -i HOME="$BATS_TEST_TMPDIR/home" PATH="$fakebin:$tools" \
		DOTFILES_OS_RELEASE_FILE="$osrel" NO_COLOR=1 \
		bash "$REPO_ROOT/bin/install-1password-cli.sh" --install --version 2.30.0 </dev/null
	[[ "$status" -eq 0 ]] || fail "status $status: $output"
	[[ "$output" == *"Installation cancelled by user"* ]] || fail "output: $output"
	[[ ! -s "$curl_log" ]] || fail "curl ran despite declined prompt: $(cat "$curl_log")"

	# Caller-supplied DOTFILES_OS/DOTFILES_ARCH overrides must not be overwritten.
	run env -i HOME="$BATS_TEST_TMPDIR/home" PATH="$fakebin:$tools" \
		DOTFILES_OS=macos DOTFILES_ARCH=arm64 NO_COLOR=1 \
		bash "$REPO_ROOT/bin/install-1password-cli.sh" --install --dry-run </dev/null
	[[ "$status" -eq 0 ]] || fail "macos override dry-run failed ($status): $output"
	[[ "$output" == *"DRY-RUN: brew install --cask 1password-cli"* ]] || fail "override output: $output"
}

@test "installers do not create XDG directories on --help" {
	local script fresh_home
	for script in \
		install-1password-cli.sh \
		install-agy.sh \
		install-brew.sh \
		install-claude-desktop-rpm.sh \
		install-codex.sh \
		install-espanso.sh \
		install-graphify.sh \
		install-muse-code.sh \
		install-neovim.sh \
		install-omp.sh \
		install-playwright-cli.sh; do
		fresh_home="$BATS_TEST_TMPDIR/home-${script%.sh}"
		mkdir -p "$fresh_home"
		run env -i HOME="$fresh_home" PATH="/usr/bin:/bin" NO_COLOR=1 \
			bash "$REPO_ROOT/bin/$script" --help </dev/null
		[[ "$status" -eq 0 ]] || fail "$script --help failed ($status): $output"
		[[ -z "$(ls -A "$fresh_home")" ]] || fail "$script --help wrote to HOME: $(ls -A "$fresh_home")"
	done
}

# ---------------------------------------------------------------- structural guard

@test "no bin/install-*.sh redefines shared installer.sh helpers" {
	local f
	for f in "$REPO_ROOT"/bin/install-*.sh; do
		run bash -n "$f"
		[[ "$status" -eq 0 ]] || fail "syntax error in $f: $output"

		case "$(basename "$f")" in
			install-aws-tools.sh | install-azure-cli.sh) continue ;;
		esac

		grep -q 'lib/installer\.sh' "$f" || fail "$f does not source bin/lib/installer.sh"
		if grep -Eq '^[[:space:]]*(function[[:space:]]+)?(is_interactive|is_non_interactive|prompt_confirmation|confirm|system_mise_provides|log|error_exit)[[:space:]]*\(\)' "$f"; then
			fail "$f locally redefines a shared installer.sh helper"
		fi
	done
}
