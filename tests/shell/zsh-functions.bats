# shellcheck shell=bash
# zsh/functions.zsh is sourced after common/functions.sh, so any function it
# also defines shadows the maintained cross-platform version (YAN-1435).

load test_helper

setup() {
	FAKEBIN="$BATS_TEST_TMPDIR/bin"
	WORK="$BATS_TEST_TMPDIR/work"
	mkdir -p "$FAKEBIN" "$WORK"
}

# run_fn <shell> <stdin> <script>: load the function files in zshrc order
# (common first, then zsh/functions.zsh for zsh) and run <script> in $WORK.
run_fn() {
	local tested_shell
	tested_shell="$(command -v "$1")" || fail "$1 not found"
	run env -i HOME="$BATS_TEST_TMPDIR" PATH="$FAKEBIN:/usr/bin:/bin" \
		REPO_ROOT="$REPO_ROOT" WORK="$WORK" TEST_TMPDIR="$BATS_TEST_TMPDIR" \
		DOTFILES_OS=linux DOTFILES_NO_AUTO_SETUP=1 \
		"$tested_shell" -f -c '
			source "$REPO_ROOT/common/platform.sh" &&
			source "$REPO_ROOT/common/functions.sh" || exit 1
			if [ -n "${ZSH_VERSION:-}" ]; then
				source "$REPO_ROOT/zsh/functions.zsh" || exit 1
			fi
			cd "$WORK" || exit 1
			'"$3" <<<"$2"
}

# fake_fd: an fd stub that logs its argv, one argument per line.
fake_fd() {
	cat >"$FAKEBIN/fd" <<'STUB'
#!/bin/sh
for a in "$@"; do printf '%s\n' "$a"; done >"$TEST_TMPDIR/fd.log"
STUB
	chmod +x "$FAKEBIN/fd"
}

@test "zsh/functions.zsh redefines no function from common/functions.sh" {
	local common_fns dupes=() fn
	common_fns="$(sed -nE 's/^([A-Za-z_][A-Za-z0-9_-]*)\(\).*/\1/p' "$REPO_ROOT/common/functions.sh")"
	while IFS= read -r fn; do
		grep -qxF "$fn" <<<"$common_fns" && dupes+=("$fn")
	done < <(sed -nE 's/^[[:space:]]*(function[[:space:]]+)?([A-Za-z_][A-Za-z0-9_-]*)[[:space:]]*\(\).*/\2/p' "$REPO_ROOT/zsh/functions.zsh")
	[[ ${#dupes[@]} -eq 0 ]] || fail "shadowed in zsh: ${dupes[*]}"
}

check_extract_overwrite() {
	printf 'hi\n' >"$WORK/again.txt"
	gzip "$WORK/again.txt"
	mkdir -p "$WORK/again"
	touch "$WORK/again/old"
	run_fn "$1" y 'extract again.txt.gz'
	[[ "$status" -eq 0 ]] || fail "exit $status: $output"
	[[ ! -e "$WORK/again/old" ]] || fail "old file kept: $output"
	[[ $(cat "$WORK/again/again.txt") == hi ]] || fail "not extracted: $output"
}

@test "extract overwrites an existing folder on y in Bash" {
	check_extract_overwrite "${TEST_BASH:-bash}"
}

@test "extract overwrites an existing folder on y in zsh" {
	check_extract_overwrite zsh
}

check_f_glob() {
	fake_fd
	run_fn "$1" '' "f '*.txt'"
	[[ "$status" -eq 0 ]] || fail "exit $status: $output"
	[[ $(cat "$BATS_TEST_TMPDIR/fd.log") == $'--glob\n*.txt' ]] || fail "fd argv: $(cat "$BATS_TEST_TMPDIR/fd.log")"
}

@test "f passes a glob to fd as --glob in Bash" {
	check_f_glob "${TEST_BASH:-bash}"
}

@test "f passes a glob to fd as --glob in zsh" {
	check_f_glob zsh
}

check_f_plain() {
	fake_fd
	run_fn "$1" '' 'f index'
	[[ "$status" -eq 0 ]] || fail "exit $status: $output"
	[[ $(cat "$BATS_TEST_TMPDIR/fd.log") == index ]] || fail "fd argv: $(cat "$BATS_TEST_TMPDIR/fd.log")"
}

@test "f passes a plain pattern to fd unchanged in Bash" {
	check_f_plain "${TEST_BASH:-bash}"
}

@test "f passes a plain pattern to fd unchanged in zsh" {
	check_f_plain zsh
}

check_unidecode() {
	run_fn "$1" '' "unidecode 'caf\\u00e9 \\x{263A} \\x41' 'naïve'"
	[[ "$status" -eq 0 ]] || fail "exit $status: $output"
	[[ "$output" == $'café ☺ A naïve' ]] || fail "got: $output"
}

@test "unidecode decodes escapes and keeps UTF-8 input in Bash" {
	check_unidecode "${TEST_BASH:-bash}"
}

@test "unidecode decodes escapes and keeps UTF-8 input in zsh" {
	check_unidecode zsh
}

check_extract_tb2() {
	mkdir -p "$WORK/src"
	printf 'hi\n' >"$WORK/src/inner.txt"
	tar cjf "$WORK/pack.tb2" -C "$WORK/src" inner.txt
	run_fn "$1" '' 'extract pack.tb2'
	[[ "$status" -eq 0 ]] || fail "exit $status: $output"
	[[ $(cat "$WORK/pack/inner.txt") == hi ]] || fail "not extracted: $output"
}

@test "extract unpacks a .tb2 archive in Bash" {
	check_extract_tb2 "${TEST_BASH:-bash}"
}

@test "extract unpacks a .tb2 archive in zsh" {
	check_extract_tb2 zsh
}
