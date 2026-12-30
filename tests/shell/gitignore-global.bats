# shellcheck shell=bash
# common/gitignore is the user-wide excludes file (~/.gitignore), so an over-broad
# pattern silently drops real source files from every repository on the host.

load test_helper

setup() {
	REPO="$BATS_TEST_TMPDIR/repo"
	GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git init -q "$REPO"
}

# check_global <path>: 0 when common/gitignore ignores it, 1 when it does not.
check_global() {
	GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 \
		git -C "$REPO" -c core.excludesfile="$REPO_ROOT/common/gitignore" \
		check-ignore -q --no-index "$1"
}

@test "common/gitignore does not ignore source files named like debug* or *.project" {
	local path
	for path in debug.go src/debugger/main.go debug/handler.ts app.project src/my.project/main.c; do
		run check_global "$path"
		[[ $status -eq 1 ]] || fail "$path should not be ignored (status $status)"
	done
}

@test "common/gitignore still ignores debug.log and IDE project files" {
	local path
	for path in debug.log sub/debug.log .project sub/.project .pydevproject app.sublime-project; do
		run check_global "$path"
		[[ $status -eq 0 ]] || fail "$path should be ignored (status $status)"
	done
}
