# shellcheck shell=bash
# `dotf setup fingerprint` runs bin/setup-fingerprint.sh as the user, and its
# enable mode used to exit 1 on the root check. It now re-runs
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

# The PAM tests source the script and pass scratch files, never /etc/pam.d.

# with_script <code> [args...]: run code with the script's functions loaded.
with_script() {
	local code="$1"
	shift
	run env PATH="$STUB_BIN:$PATH" "${TEST_BASH:-bash}" -c "source '$SCRIPT'; $code" _ "$@"
}

# make_pam_file: a stock 0644 PAM file, alone in its directory.
make_pam_file() {
	PAM_DIR="$BATS_TEST_TMPDIR/pam.d"
	PAM_FILE="$PAM_DIR/sudo"
	mkdir -p "$PAM_DIR"
	printf '#%%PAM-1.0\nauth include system-auth\n' >"$PAM_FILE"
	chmod 644 "$PAM_FILE"
}

assert_mode_0644() {
	local listing
	listing="$(ls -l "$1")"
	[[ $listing == -rw-r--r--* ]] || fail "expected mode 0644: $listing"
}

@test "adding the fprintd line leaves the PAM file mode 0644" {
	make_pam_file
	with_script 'umask 077; configure_pam_file "$1"' "$PAM_FILE"
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ "$(<"$PAM_FILE")" == $'auth sufficient pam_fprintd.so\n#%PAM-1.0\nauth include system-auth' ]] || fail "$(<"$PAM_FILE")"
	assert_mode_0644 "$PAM_FILE"
}

@test "removing the fprintd line leaves the PAM file mode 0644" {
	make_pam_file
	printf 'auth sufficient pam_fprintd.so\nauth include system-auth\n' >"$PAM_FILE"
	with_script 'umask 077; remove_pam_line "$1"' "$PAM_FILE"
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ "$(<"$PAM_FILE")" == 'auth include system-auth' ]] || fail "$(<"$PAM_FILE")"
	assert_mode_0644 "$PAM_FILE"
}

@test "a re-run repairs a configured PAM file left at mode 0600" {
	make_pam_file
	printf 'auth sufficient pam_fprintd.so\n' >"$PAM_FILE"
	chmod 600 "$PAM_FILE"
	with_script 'configure_pam_file "$1"' "$PAM_FILE"
	[[ $status -eq 0 ]] || fail "status $status: $output"
	assert_mode_0644 "$PAM_FILE"
}

@test "the PAM file is replaced by a rename inside its own directory" {
	make_pam_file
	with_script 'mv() { printf "mv-from:%s\n" "$(dirname "${@: -2:1}")"; command mv "$@"; }
		configure_pam_file "$1"; remove_pam_line "$1"' "$PAM_FILE"
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ "$(grep -c "^mv-from:$PAM_DIR\$" <<<"$output")" -eq 2 ]] || fail "$output"
}

@test "a failed replace keeps the PAM file and leaves no temp file" {
	make_pam_file
	with_script 'mv() { return 1; }; configure_pam_file "$1"' "$PAM_FILE"
	[[ $status -ne 0 ]] || fail "expected a failure: $output"
	[[ "$(<"$PAM_FILE")" == $'#%PAM-1.0\nauth include system-auth' ]] || fail "$(<"$PAM_FILE")"
	assert_mode_0644 "$PAM_FILE"
	[[ "$(ls -A "$PAM_DIR")" == $'sudo\nsudo.pre-fingerprint' ]] || fail "$(ls -A "$PAM_DIR")"
}

@test "the closing Hyprlock message matches the shipped hyprlock.conf" {
	grep -A1 'fingerprint {' "$REPO_ROOT/hypr/hyprlock.conf" | grep -q 'enabled = false' ||
		fail "hyprlock.conf changed its fingerprint default; update the script message"
	with_script 'validate_arch() { :; }; install_fprintd() { :; }; check_fingerprint_hardware() { :; }
		configure_pam() { :; }; enroll_fingerprint() { :; }; enable_fingerprint_auth'
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output != *"already enabled"* ]] || fail "$output"
	[[ $output == *"For Hyprlock: off by default"* ]] || fail "$output"
}
