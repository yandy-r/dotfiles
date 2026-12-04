# shellcheck shell=bash
# Probe code expands in the child shell, not in Bats.
# shellcheck disable=SC2016
load test_helper

# exec_dotf is bootstrap.sh's last step. These tests lift that function out of
# the real script and run it under POSIX sh against a stub dotf that reports
# DOTFILES_ROOT and its argv, so nothing downloads or builds (YAN-1299).
setup() {
	STUB_TMP="$BATS_TEST_TMPDIR/tmp"
	CLONE="$BATS_TEST_TMPDIR/clone"
	ELSEWHERE="$BATS_TEST_TMPDIR/elsewhere"
	mkdir -p "$STUB_TMP" "$CLONE/manifest" "$ELSEWHERE"
	: >"$CLONE/manifest/packages.toml"
	printf '#!/bin/sh\nprintf "root=%%s\\n" "${DOTFILES_ROOT-unset}"\nprintf "args=%%s\\n" "$*"\n' >"$STUB_TMP/dotf"
	chmod +x "$STUB_TMP/dotf"
	sed -n '/^exec_dotf() {$/,/^}$/p' "$REPO_ROOT/bootstrap.sh" >"$BATS_TEST_TMPDIR/exec_dotf.sh"
	[[ -s "$BATS_TEST_TMPDIR/exec_dotf.sh" ]] || fail "exec_dotf not found in bootstrap.sh"
}

# run_exec_dotf <script_dir> [args...]: run exec_dotf from $ELSEWHERE (outside
# the clone) with DOTFILES_ROOT unset unless the caller passes it via env.
run_exec_dotf() {
	local script_dir="$1"
	shift
	run env -u DOTFILES_ROOT ${ROOT_OVERRIDE:+DOTFILES_ROOT="$ROOT_OVERRIDE"} \
		sh -c 'cd "$1" && TMP=$2 BINARY=dotf SCRIPT_DIR=$3 && . "$4" && shift 4 && exec_dotf "$@"' \
		_ "$ELSEWHERE" "$STUB_TMP" "$script_dir" "$BATS_TEST_TMPDIR/exec_dotf.sh" "$@"
}

@test "exec_dotf exports the clone as DOTFILES_ROOT when run from outside it" {
	run_exec_dotf "$CLONE" --headless
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	[[ "$output" == *"root=$CLONE"* ]] || fail "output=$output"
	[[ "$output" == *"args=apply --headless"* ]] || fail "output=$output"
}

@test "exec_dotf keeps an explicit DOTFILES_ROOT" {
	ROOT_OVERRIDE="$BATS_TEST_TMPDIR/explicit" run_exec_dotf "$CLONE"
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	[[ "$output" == *"root=$BATS_TEST_TMPDIR/explicit"* ]] || fail "output=$output"
}

@test "exec_dotf leaves DOTFILES_ROOT unset when the script is not in a clone (curl | sh)" {
	run_exec_dotf "$ELSEWHERE" status
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	[[ "$output" == *"root=unset"* ]] || fail "output=$output"
	[[ "$output" == *"args=status"* ]] || fail "output=$output"
}

@test "exec_dotf leaves DOTFILES_ROOT unset when SCRIPT_DIR is empty" {
	run_exec_dotf ""
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	[[ "$output" == *"root=unset"* ]] || fail "output=$output"
}

# set_repo parses --repo. Lift it, validate_repo_slug and die out of the real
# script and run them under POSIX sh (YAN-1334).
run_set_repo() {
	sed -n -e '/^die() {$/,/^}$/p' -e '/^validate_repo_slug() {$/,/^}$/p' -e '/^set_repo() {$/,/^}$/p' \
		"$REPO_ROOT/bootstrap.sh" >"$BATS_TEST_TMPDIR/set_repo.sh"
	run sh -c '. "$1" && set_repo "$2" && printf "slug=%s origin=%s host=%s\n" "$REPO_SLUG" "$REPO_ORIGIN" "$REPO_HOST"' \
		_ "$BATS_TEST_TMPDIR/set_repo.sh" "$1"
}

@test "set_repo drops a trailing .git from every --repo form" {
	local input
	for input in \
		https://github.com/owner/repo.git \
		https://github.com/owner/repo.git/ \
		git@github.com:owner/repo.git \
		github.com/owner/repo.git \
		owner/repo.git \
		https://github.com/owner/repo \
		owner/repo; do
		run_set_repo "$input"
		[[ "$status" -eq 0 ]] || fail "input=$input status=$status output=$output"
		[[ "$output" == "slug=owner/repo origin=https://github.com/owner/repo host=github.com" ]] ||
			fail "input=$input output=$output"
	done
}

@test "set_repo keeps .git inside a repo name" {
	run_set_repo https://gitlab.example/owner/my.github.io.git
	[[ "$status" -eq 0 ]] || fail "status=$status output=$output"
	[[ "$output" == "slug=owner/my.github.io origin=https://gitlab.example/owner/my.github.io host=gitlab.example" ]] ||
		fail "output=$output"
}
