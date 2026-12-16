# shellcheck shell=bash
# Tests for bin/git-url-replace.sh (YAN-1407): only remote.<name>.url and
# pushurl values are rewritten, every supported URL form becomes a valid
# scp-like URL, and "Modified" counts only files whose values changed.
# Hermetic: every config lives in the test tmpdir.

load test_helper

GIT_URL_REPLACE="$REPO_ROOT/bin/git-url-replace.sh"

setup() {
	ROOT="$BATS_TEST_TMPDIR/repos"
	CONFIG="$ROOT/one/.git/config"
	mkdir -p "$ROOT/one/.git"
	: >"$CONFIG"
}

cfg() {
	git config --file "$CONFIG" "$@"
}

replace() {
	run "${TEST_BASH:-bash}" "$GIT_URL_REPLACE" "$@" "$ROOT"
}

# assert_url <old> <new>: a remote set to <old> holds <new> after a run.
assert_url() {
	cfg remote.origin.url "$1"
	replace
	[[ $status -eq 0 ]] || fail "status $status: $output"
	local got
	got="$(cfg --get remote.origin.url)"
	[[ $got == "$2" ]] || fail "$1 became $got, want $2"
}

@test "each supported URL form becomes a valid scp-like URL" {
	local want=git@gitea:yandy/repo.git
	assert_url git@github.com:user/repo.git "$want"
	assert_url 'git@[::1]:user/repo.git' "$want"
	assert_url ssh://git@github.com/user/repo.git "$want"
	assert_url ssh://git@github.com:22/user/repo.git "$want"
	assert_url 'ssh://git@[::1]:2222/user/repo.git' "$want"
	assert_url https://github.com/user/repo.git "$want"
	assert_url https://git.example.com:8443/user/repo.git "$want"
	assert_url http://github.com/user/repo git@gitea:yandy/repo
}

@test "unsupported URL forms are left alone" {
	local url
	for url in /srv/git/repo.git ../repo.git file:///srv/git/repo.git \
		git@host:/srv/git/repo.git deploy@host:user/repo.git gh:user/repo \
		ssh://git@host:22/repo.git; do
		assert_url "$url" "$url"
	done
	[[ $output == *"Modified 0 file(s)"* ]] || fail "output: $output"
}

@test "only remote url and pushurl values are rewritten" {
	local up=https://github.com/user/repo.git
	cfg remote.origin.url "$up"
	cfg remote.origin.pushurl ssh://git@github.com:22/user/repo.git
	cfg 'remote.My.Fork.url' "$up"
	cfg remote.origin.proxy https://proxy.example.com/a/b
	cfg lfs.url "$up/info/lfs"
	cfg submodule.vendor.url "$up"
	cfg url.https://github.com/user/.insteadOf git@github.com:user/
	cfg branch.main.description "see $up"
	local before
	before="$(cfg --list | grep -v '^remote\..*url=')"

	replace
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ "$(cfg --list | grep -v '^remote\..*url=')" == "$before" ]] ||
		fail "non-remote values changed: $(cfg --list)"
	local key
	for key in remote.origin.url remote.origin.pushurl remote.My.Fork.url; do
		[[ "$(cfg --get "$key")" == git@gitea:yandy/repo.git ]] || fail "$key: $(cfg --get "$key")"
	done
}

@test "every value of a multi-valued url is handled on its own" {
	cfg --add remote.origin.url https://github.com/user/a.git
	cfg --add remote.origin.url /srv/git/a.git
	cfg --add remote.origin.url git@github.com:user/b.git
	replace --host forge --user me
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ "$(cfg --get-all remote.origin.url)" == $'git@forge:me/a.git\n/srv/git/a.git\ngit@forge:me/b.git' ]] ||
		fail "values: $(cfg --get-all remote.origin.url)"
}

@test "Modified counts only files whose values changed" {
	cfg remote.origin.url git@gitea:yandy/repo.git
	cfg lfs.url https://github.com/user/repo.git/info/lfs
	mkdir -p "$ROOT/two/.git"
	git config --file "$ROOT/two/.git/config" remote.origin.url https://github.com/user/two.git

	replace
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output == *"Found 2 .git/config"*"Modified 1 file(s)"* ]] || fail "output: $output"
	replace
	[[ $output == *"Modified 0 file(s)"* ]] || fail "second run: $output"
}

@test "dry run reports the change and writes nothing" {
	cfg remote.origin.url ssh://git@github.com:22/user/repo.git
	printf 'mine\n' >"$CONFIG.bak"
	local before
	before="$(cat "$CONFIG")"
	replace --dry-run --verbose
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output == *"NEW: remote.origin.url = git@gitea:yandy/repo.git"* ]] || fail "output: $output"
	[[ $output == *"Would modify 1 file(s)"* ]] || fail "output: $output"
	[[ "$(cat "$CONFIG")" == "$before" ]] || fail "config changed: $(cat "$CONFIG")"
	[[ "$(cat "$CONFIG.bak")" == mine ]] || fail "config.bak was touched"
}

@test "a run leaves no temporary files and keeps an existing config.bak" {
	cfg remote.origin.url https://github.com/user/repo.git
	printf 'mine\n' >"$CONFIG.bak"
	replace
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ "$(cat "$CONFIG.bak")" == mine ]] || fail "config.bak was touched"
	[[ "$(ls -A "$ROOT/one/.git")" == $'config\nconfig.bak' ]] || fail "left: $(ls -A "$ROOT/one/.git")"
}

@test "an unreadable config fails the run and is not counted" {
	printf '[remote "origin"\n\turl = https://github.com/user/repo.git\n' >"$CONFIG"
	local before
	before="$(cat "$CONFIG")"
	replace
	[[ $status -eq 1 ]] || fail "status $status: $output"
	[[ $output == *"Modified 0 file(s)"* ]] || fail "output: $output"
	[[ "$(cat "$CONFIG")" == "$before" ]] || fail "config changed: $(cat "$CONFIG")"
}

@test "a failed write restores the original config" {
	cfg remote.origin.url https://github.com/user/a.git
	cfg remote.other.url https://github.com/user/b.git
	local before bin="$BATS_TEST_TMPDIR/bin"
	before="$(cat "$CONFIG")"
	mkdir -p "$bin"
	# git that refuses to write the second remote.
	printf '#!/usr/bin/env bash\n[[ " $* " == *" --replace-all remote.other.url "* ]] && exit 4\nexec "%s" "$@"\n' \
		"$(type -P git)" >"$bin/git"
	chmod +x "$bin/git"
	PATH="$bin:$PATH" replace
	[[ $status -eq 1 ]] || fail "status $status: $output"
	[[ $output == *"Modified 0 file(s)"* ]] || fail "output: $output"
	[[ "$(cat "$CONFIG")" == "$before" ]] || fail "config not restored: $(cat "$CONFIG")"
	[[ "$(ls -A "$ROOT/one/.git")" == config ]] || fail "left: $(ls -A "$ROOT/one/.git")"
}
