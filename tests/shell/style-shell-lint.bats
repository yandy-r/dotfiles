# shellcheck shell=bash
# Tests that bin/lint.sh --shell (bin/style.sh lint) finds shell files by name
# and shebang, not only by the .sh suffix (YAN-1353): the bash rc files and
# extensionless scripts go to shellcheck, zsh files to `zsh -n`.
#
# Hermetic: each test builds a throwaway git repo in the bats tmpdir and puts a
# recording shellcheck shim first on PATH. Nothing touches the network.

load test_helper

LINT_SH="$REPO_ROOT/bin/lint.sh"

setup() {
	PROJ="$BATS_TEST_TMPDIR/proj"
	SHIMS="$BATS_TEST_TMPDIR/shims"
	ARGS="$BATS_TEST_TMPDIR/shellcheck.args"
	mkdir -p "$PROJ/bash" "$PROJ/zsh" "$PROJ/bin" "$SHIMS"
	git -C "$PROJ" init -q
	# shellcheck shim: record each file argument (one per line), then exit
	# with $SHELLCHECK_STATUS (default 0).
	cat >"$SHIMS/shellcheck" <<SHIM
#!/bin/sh
for a in "\$@"; do case "\$a" in -*) ;; *) printf '%s\n' "\${a##*/proj/}" >>"$ARGS" ;; esac; done
exit "\${SHELLCHECK_STATUS:-0}"
SHIM
	chmod +x "$SHIMS/shellcheck"
}

run_lint() {
	run env -u PROJECT_ROOT PATH="$SHIMS:$PATH" \
		bash -c 'cd "$1" && shift && bash "$@"' _ "$PROJ" "$LINT_SH" --shell "$@"
}

@test "shellcheck gets .sh, the bash rc files and bash-shebang scripts only" {
	printf 'echo a\n' >"$PROJ/a.sh"
	printf '# shellcheck shell=bash\necho rc\n' >"$PROJ/bash/bashrc"
	printf '# shellcheck shell=sh\necho p\n' >"$PROJ/bash/profile"
	printf '#!/usr/bin/env bash\necho tool\n' >"$PROJ/bin/tool"
	printf '#!/bin/sh\necho posix\n' >"$PROJ/bin/posix"
	printf '#!/usr/bin/env python3\nprint(1)\n' >"$PROJ/bin/pytool"
	printf '#!/usr/bin/env bash\necho x\n' >"$PROJ/bin/notes.txt"
	printf 'plain text\n' >"$PROJ/README"
	git -C "$PROJ" add -A

	run_lint
	[ "$status" -eq 0 ] || fail "lint failed: $output"
	run sort "$ARGS"
	[ "$output" = "$(printf '%s\n' a.sh bash/bashrc bash/profile bin/posix bin/tool)" ] ||
		fail "shellcheck got: $output"
}

@test "zsh files go to zsh -n, not shellcheck, and a parse error fails the lint" {
	command -v zsh >/dev/null 2>&1 || skip "zsh not installed"
	printf 'echo a\n' >"$PROJ/a.sh"
	printf 'echo ok\n' >"$PROJ/zsh/zshrc"
	printf '#!/usr/bin/env zsh\nif then\n' >"$PROJ/bin/broken-zsh"
	git -C "$PROJ" add -A

	run_lint
	[ "$status" -ne 0 ] || fail "zsh parse error passed: $output"
	[[ "$output" == *"=== Shell: zsh -n ==="* ]] || fail "no zsh -n section: $output"
	run cat "$ARGS"
	[ "$output" = "a.sh" ] || fail "shellcheck got zsh files: $output"
}

@test "a shellcheck finding in an extensionless script fails the lint" {
	printf '#!/usr/bin/env bash\necho tool\n' >"$PROJ/bin/tool"
	git -C "$PROJ" add -A

	SHELLCHECK_STATUS=1 run_lint
	[ "$status" -ne 0 ] || fail "shellcheck failure passed: $output"
}

@test "--staged lints only staged extensionless scripts" {
	printf '#!/usr/bin/env bash\necho staged\n' >"$PROJ/bin/staged"
	printf '#!/usr/bin/env bash\necho loose\n' >"$PROJ/bin/loose"
	git -C "$PROJ" add bin/staged

	run_lint --staged
	[ "$status" -eq 0 ] || fail "lint failed: $output"
	run cat "$ARGS"
	[ "$output" = "bin/staged" ] || fail "shellcheck got: $output"
}
