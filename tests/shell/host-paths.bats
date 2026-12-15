# shellcheck shell=bash
# scripts/host-paths-check.sh fails when a tracked file under bash/, zsh/ or
# common/ holds a literal home directory (installers append these to the
# symlinked rc files); $HOME-relative paths and shared system paths pass. Each
# case runs the check against a throwaway git repository.

load test_helper

setup() {
	CHECK="$REPO_ROOT/scripts/host-paths-check.sh"
	FIXTURE="$BATS_TEST_TMPDIR/repo"
	mkdir -p "$FIXTURE/bash" "$FIXTURE/zsh" "$FIXTURE/common" "$FIXTURE/docs"
	git -C "$FIXTURE" init -q
	# shellcheck disable=SC2016
	printf 'export PATH="$HOME/.local/bin:$PATH"\n' >"$FIXTURE/bash/bashrc"
	printf '# zshrc\n' >"$FIXTURE/zsh/zshrc"
	printf '# paths\n' >"$FIXTURE/common/paths.sh"
}

track() {
	git -C "$FIXTURE" add -A
}

@test "a tree with only \$HOME-relative paths passes" {
	track
	run "$CHECK" "$FIXTURE"
	[[ $status -eq 0 && $output == *"host-paths: ok"* ]] || fail "status $status: $output"
}

@test "a Linux home path in bash/ fails" {
	printf 'export PATH="/home/alice/.local/bin:$PATH"\n' >>"$FIXTURE/bash/bashrc"
	track
	run "$CHECK" "$FIXTURE"
	[[ $status -eq 1 && $output == *"hard-coded home path: bash/bashrc:2:"* ]] || fail "status $status: $output"
}

@test "a macOS home path in zsh/ or common/ fails" {
	printf 'export PATH="$PATH:/Users/alice/.lmstudio/bin"\n' >>"$FIXTURE/zsh/zshrc"
	printf 'unwanted_paths+=("/Users/alice/.turso")\n' >>"$FIXTURE/common/paths.sh"
	track
	run "$CHECK" "$FIXTURE"
	[[ $status -eq 1 ]] || fail "status $status: $output"
	[[ $output == *"zsh/zshrc:2:"* && $output == *"common/paths.sh:2:"* ]] || fail "$output"
}

@test "Homebrew on Linux and /Users/Shared are allowed" {
	printf 'eval "$(/home/linuxbrew/.linuxbrew/bin/brew shellenv)"\n' >>"$FIXTURE/bash/bashrc"
	printf 'ls /Users/Shared/data\n' >>"$FIXTURE/common/paths.sh"
	track
	run "$CHECK" "$FIXTURE"
	[[ $status -eq 0 ]] || fail "status $status: $output"
}

@test "a shared path does not hide a home path on the same line" {
	printf 'PATH=/home/linuxbrew/.linuxbrew/bin:/home/alice/bin\n' >>"$FIXTURE/bash/bashrc"
	track
	run "$CHECK" "$FIXTURE"
	[[ $status -eq 1 ]] || fail "status $status: $output"
}

@test "a home directory that only starts with an allowed name fails" {
	printf 'PATH=/home/linuxbrew-alice/bin\n' >>"$FIXTURE/bash/bashrc"
	printf 'ls /Users/SharedAlice/data\n' >>"$FIXTURE/common/paths.sh"
	track
	run "$CHECK" "$FIXTURE"
	[[ $status -eq 1 ]] || fail "status $status: $output"
	[[ $output == *"bash/bashrc:2:"* && $output == *"common/paths.sh:2:"* ]] || fail "$output"
}

@test "a home path outside bash/, zsh/ and common/ is not checked" {
	printf 'Example: /home/alice/.config\n' >"$FIXTURE/docs/notes.md"
	track
	run "$CHECK" "$FIXTURE"
	[[ $status -eq 0 ]] || fail "status $status: $output"
}

@test "an untracked file is not checked" {
	track
	printf 'export PATH="/home/alice/bin:$PATH"\n' >"$FIXTURE/bash/local"
	run "$CHECK" "$FIXTURE"
	[[ $status -eq 0 ]] || fail "status $status: $output"
}

@test "a directory outside a git work tree is an error" {
	run "$CHECK" "$BATS_TEST_TMPDIR/not-a-repo-$$"
	[[ $status -ne 0 && $status -ne 1 ]] || fail "status $status: $output"
}
