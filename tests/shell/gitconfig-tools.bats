# shellcheck shell=bash
# Tests for the mergetool/difftool "editor" commands in common/gitconfig
# (YAN-2747): they must work without code-insiders, falling back to code,
# then nvim/vim, and the merge command must pass every input the tool needs.
#
# Each case runs real `git mergetool` / `git difftool` in a temp repo whose
# config copies only the tool commands from common/gitconfig, with stub
# editors on a PATH that holds nothing else editor-like.

load test_helper

setup() {
	STUBS="$BATS_TEST_TMPDIR/stubs"
	CALLS="$BATS_TEST_TMPDIR/calls"
	mkdir -p "$STUBS"
	GIT_BIN="$(command -v git)"
	# /usr/bin:/bin could hold a real code or nvim, so expose only git, the
	# utilities git's mergetool/difftool shell scripts run, and the stubs'
	# needs, through links.
	mkdir -p "$BATS_TEST_TMPDIR/sysbin"
	local tool path
	for tool in git sh cat basename dirname sed mv cp rm mkdir touch cmp tr expr grep mktemp printf env uname head tail wc cut sort ls chmod; do
		path="$(command -v "$tool" 2>/dev/null)" || continue
		[[ "$path" == /* ]] || continue # a builtin with no binary
		ln -s "$path" "$BATS_TEST_TMPDIR/sysbin/$tool"
	done
	TEST_PATH="$STUBS:$BATS_TEST_TMPDIR/sysbin"

	REPO="$BATS_TEST_TMPDIR/repo"
	"$GIT_BIN" init -q -b main "$REPO"
	cd "$REPO" || return 1
	git config user.name test
	git config user.email test@example.invalid
	git config commit.gpgsign false
	local key
	for key in merge.tool diff.tool mergetool.editor.cmd difftool.editor.cmd; do
		git config "$key" "$(git config -f "$REPO_ROOT/common/gitconfig" --get "$key")"
	done
	# git judges an untrusted exit by `test MERGED -nt BACKUP`, which macOS sh
	# resolves to whole seconds, so a stub that writes at once reads as
	# "unchanged". Trust the stub's exit status instead.
	git config mergetool.editor.trustExitCode true
	git config mergetool.prompt false
	git config mergetool.keepBackup false
	git config difftool.prompt false
}

# stub <name>: an editor that records its argv (one per line) and, for a
# merge, writes "resolved" to the result file so git sees a resolution.
stub() {
	cat >"$STUBS/$1" <<STUB
#!/bin/sh
echo "\$0" >"$CALLS"
for a in "\$@"; do echo "\$a" >>"$CALLS"; done
[ "\$2" = --merge ] && echo resolved >"\$6"
[ "\$1" = -d ] && [ \$# -ge 10 ] && echo resolved >"\${10}"
exit 0
STUB
	chmod 755 "$STUBS/$1"
}

# read_argv: load the recorded argv into the array argv (no mapfile: bash 3.2).
read_argv() {
	argv=()
	local line
	while IFS= read -r line; do argv+=("$line"); done <"$CALLS"
}

make_conflict() {
	echo base >f && git add f && git commit -qm base
	git checkout -qb other && echo theirs >f && git commit -qam theirs
	git checkout -q main && echo ours >f && git commit -qam ours
	git merge -q other >/dev/null 2>&1 || true
}

@test "mergetool: falls back to code and passes REMOTE LOCAL BASE MERGED" {
	stub code
	make_conflict
	run env PATH="$TEST_PATH" git mergetool f </dev/null
	[ "$status" -eq 0 ] || fail "git mergetool failed: $output"
	read_argv
	[ "$(basename "${argv[0]}")" = code ] || fail "ran ${argv[0]}, want code"
	[ "${argv[1]}" = --wait ] && [ "${argv[2]}" = --merge ] || fail "argv: ${argv[*]}"
	[[ "${argv[3]}" == *REMOTE* ]] || fail "incoming arg ${argv[3]} is not REMOTE"
	[[ "${argv[4]}" == *LOCAL* ]] || fail "current arg ${argv[4]} is not LOCAL"
	[[ "${argv[5]}" == *BASE* ]] || fail "base arg ${argv[5]} is not BASE"
	[ "${argv[6]}" = ./f ] || fail "result arg ${argv[6]}, want ./f"
	[ "$(cat f)" = resolved ]
}

@test "mergetool: prefers code-insiders when present" {
	stub code-insiders
	stub code
	make_conflict
	run env PATH="$TEST_PATH" git mergetool f </dev/null
	[ "$status" -eq 0 ] || fail "git mergetool failed: $output"
	[ "$(basename "$(head -n1 "$CALLS")")" = code-insiders ]
}

@test "mergetool: falls back to nvim with all four files" {
	stub nvim
	make_conflict
	run env PATH="$TEST_PATH" git mergetool f </dev/null
	[ "$status" -eq 0 ] || fail "git mergetool failed: $output"
	read_argv
	[ "$(basename "${argv[0]}")" = nvim ] && [ "${argv[1]}" = -d ] || fail "argv: ${argv[*]}"
	[ "${argv[6]}" = -- ] || fail "no -- before the files: ${argv[*]}"
	[[ "${argv[7]}" == *LOCAL* && "${argv[8]}" == *BASE* && "${argv[9]}" == *REMOTE* ]] || fail "argv: ${argv[*]}"
	[ "${argv[10]}" = ./f ] || fail "argv: ${argv[*]}"
	[ "$(cat f)" = resolved ]
}

@test "mergetool: no editor at all fails with a clear message" {
	make_conflict
	# The fallback exits 1: the merge fails with the message and f unresolved.
	run env PATH="$TEST_PATH" git mergetool f </dev/null
	[ "$status" -ne 0 ] || fail "git mergetool succeeded without an editor: $output"
	[[ "$output" == *"no code-insiders, code, nvim or vim on PATH"* ]] || fail "output: $output"
	grep -q '^<<<<<<<' f || fail "f no longer has conflict markers"
}

@test "difftool: falls back to vim without code-insiders or code" {
	stub vim
	echo one >f && git add f && git commit -qm one
	echo two >f
	run env PATH="$TEST_PATH" git difftool f </dev/null
	[ "$status" -eq 0 ] || fail "git difftool failed: $output"
	read_argv
	[ "$(basename "${argv[0]}")" = vim ] && [ "${argv[1]}" = -d ] && [ "${argv[2]}" = -- ] || fail "argv: ${argv[*]}"
	[ "${#argv[@]}" -eq 5 ] || fail "argv: ${argv[*]}"
}

# A repository path must reach the editor as a file name: vim reads a leading
# "+" as an Ex command (+!cmd runs a shell) and VS Code a leading "-" as an
# option.
@test "difftool: repository paths are never passed as editor commands or options" {
	local name
	for name in '+!touch pwned' '--extensions-dir=x'; do
		echo one >"$name" && git add -- "$name" && git commit -qm "add $name"
		echo two >"$name"
	done

	stub vim
	run env PATH="$TEST_PATH" git difftool -- '+!touch pwned' </dev/null
	[ "$status" -eq 0 ] || fail "git difftool failed: $output"
	read_argv
	[ "${argv[2]}" = -- ] && [ "${argv[4]}" = './+!touch pwned' ] || fail "argv: ${argv[*]}"

	rm "$STUBS/vim"
	stub code
	run env PATH="$TEST_PATH" git difftool -- '--extensions-dir=x' </dev/null
	[ "$status" -eq 0 ] || fail "git difftool failed: $output"
	read_argv
	[ "${argv[4]}" = './--extensions-dir=x' ] || fail "argv: ${argv[*]}"
}
