# shellcheck shell=bash
# Tests for cleanup_shell_config_modifications in bin/lib/installer.sh
# (YAN-1392). The function used to be copy-pasted into install-claude.sh,
# install-atuin.sh and install-coderabbit.sh as
#   sed -i.tmp ... "$config" || grep -v ... > "$config.tmp" && mv "$config.tmp" "$config"
# which bash parses as (sed || grep) && mv: on success mv put sed's backup of
# the ORIGINAL file back, so nothing was ever removed. It also edited symlinked
# (repo-managed) rc files and left a backup on every run that merely mentioned
# the tool.
#
# Hermetic: HOME is the bats tmpdir; the library is sourced in a subshell.

load test_helper

LIB="$REPO_ROOT/bin/lib/installer.sh"

setup() {
	FAKEHOME="$BATS_TEST_TMPDIR/home"
	mkdir -p "$FAKEHOME"
}

cleanup() {
	run env HOME="$FAKEHOME" NO_COLOR=1 bash -c 'source "$1" && cleanup_shell_config_modifications "$2"' _ "$LIB" "$1"
}

backups() {
	find "$FAKEHOME" -maxdepth 1 -name '*.backup.*' | wc -l | tr -d ' '
}

@test "removes the installer's lines and keeps everything else" {
	printf '%s\n' 'alias ll="ls -l"' '# claude installer' 'export PATH="$HOME/.claude/bin:$PATH"' 'export CLAUDE_INSTALL=1' 'export claude_INSTALL=1' 'echo done' >"$FAKEHOME/.bashrc"

	cleanup claude
	[ "$status" -eq 0 ] || fail "cleanup failed: $output"
	run cat "$FAKEHOME/.bashrc"
	[ "$output" = "$(printf '%s\n' 'alias ll="ls -l"' 'export CLAUDE_INSTALL=1' 'echo done')" ] || fail "rc now: $output"
	[ "$(backups)" -eq 1 ] || fail "want one backup"
}

@test "keeps the file's mode and inode" {
	printf '%s\n' 'keep' '# atuin' >"$FAKEHOME/.zshrc"
	chmod 600 "$FAKEHOME/.zshrc"
	before="$(ls -i "$FAKEHOME/.zshrc" | awk '{print $1}')"

	cleanup atuin
	[ "$status" -eq 0 ] || fail "cleanup failed: $output"
	[ "$(cat "$FAKEHOME/.zshrc")" = keep ]
	[ "$(ls -i "$FAKEHOME/.zshrc" | awk '{print $1}')" = "$before" ] || fail "inode changed"
	[ "$(ls -l "$FAKEHOME/.zshrc" | cut -c1-10)" = "-rw-------" ] || fail "mode changed"
}

@test "empties a file whose every line is the installer's" {
	printf '%s\n' '# coderabbit' 'export PATH="$HOME/.coderabbit/bin:$PATH"' >"$FAKEHOME/.profile"

	cleanup coderabbit
	[ "$status" -eq 0 ] || fail "cleanup failed: $output"
	[ ! -s "$FAKEHOME/.profile" ] || fail "not emptied: $(cat "$FAKEHOME/.profile")"
}

@test "leaves a symlinked rc file and its target untouched" {
	repo="$BATS_TEST_TMPDIR/repo"
	mkdir -p "$repo"
	printf '%s\n' '# atuin fallback' 'source "$HOME/.atuin/bin/env"' >"$repo/zshrc"
	ln -s "$repo/zshrc" "$FAKEHOME/.zshrc"

	cleanup atuin
	[ "$status" -eq 0 ] || fail "cleanup failed: $output"
	[ -L "$FAKEHOME/.zshrc" ] || fail "symlink replaced"
	[ "$(cat "$repo/zshrc")" = "$(printf '%s\n' '# atuin fallback' 'source "$HOME/.atuin/bin/env"')" ] || fail "target edited"
	[ "$(backups)" -eq 0 ] || fail "backup made for a symlink"
}

@test "a file that only mentions the tool is not touched or backed up" {
	printf '%s\n' 'eval "$(atuin init zsh)"' >"$FAKEHOME/.zshrc"

	cleanup atuin
	[ "$status" -eq 0 ] || fail "cleanup failed: $output"
	[ "$(cat "$FAKEHOME/.zshrc")" = 'eval "$(atuin init zsh)"' ]
	[ "$(backups)" -eq 0 ] || fail "backup made with nothing to remove"
}
