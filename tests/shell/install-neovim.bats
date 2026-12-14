# shellcheck shell=bash
# An update keeps the current Neovim until the new release is in place
# (YAN-1399). curl, nvim, ln and sudo are stubbed; nothing leaves the sandbox.

load test_helper

PLATFORM=linux-x86_64

setup() {
	INSTALL="$BATS_TEST_TMPDIR/opt"
	mkdir -p "$INSTALL"
	# A release tarball whose nvim prints "new".
	local src="$BATS_TEST_TMPDIR/src"
	mkdir -p "$src/nvim-$PLATFORM/bin"
	printf '#!/bin/sh\necho new\n' >"$src/nvim-$PLATFORM/bin/nvim"
	chmod +x "$src/nvim-$PLATFORM/bin/nvim"
	FIXTURE="$BATS_TEST_TMPDIR/nvim.tar.gz"
	tar -C "$src" -czf "$FIXTURE" "nvim-$PLATFORM"
	# An archive without the nvim binary.
	mkdir -p "$BATS_TEST_TMPDIR/empty/nvim-$PLATFORM"
	EMPTY="$BATS_TEST_TMPDIR/empty.tar.gz"
	tar -C "$BATS_TEST_TMPDIR/empty" -czf "$EMPTY" "nvim-$PLATFORM"
}

# Put an existing install in place whose nvim prints "old".
existing_install() {
	mkdir -p "$INSTALL/nvim-$PLATFORM/bin"
	printf '#!/bin/sh\necho old\n' >"$INSTALL/nvim-$PLATFORM/bin/nvim"
	chmod +x "$INSTALL/nvim-$PLATFORM/bin/nvim"
}

# MODE picks what the release download returns: ok, empty, 404 or junk.
run_update() {
	MODE="$1" INSTALL_DIR="$INSTALL" FIXTURE="$FIXTURE" EMPTY="$EMPTY" TMPDIR="$BATS_TEST_TMPDIR" \
		run bash -c '
		source "$1"
		curl() {
			local out="" url=""
			while [[ $# -gt 0 ]]; do
				case "$1" in
					-o) out="$2"; shift ;;
					-*) ;;
					*) url="$1" ;;
				esac
				shift
			done
			case "$url" in
				*.sha256sum)
					[[ -n "${SIDECAR:-}" ]] || return 22
					printf "%s\n" "$SIDECAR"
					return 0
					;;
				*/shasum.txt)
					[[ -n "${SHASUMS:-}" ]] || return 22
					printf "%s\n" "$SHASUMS"
					return 0
					;;
			esac
			case "$MODE" in
				ok) cp "$FIXTURE" "$out" ;;
				empty) cp "$EMPTY" "$out" ;;
				junk) echo "<html>Not Found</html>" >"$out" ;;
				*) return 22 ;;
			esac
		}
		nvim() { echo "NVIM v0.old"; }
		ln() { echo "ln $*"; }
		sudo() { echo "unexpected sudo $*" >&2; return 1; }
		update_neovim "$2"
	' _ "$REPO_ROOT/bin/install-neovim.sh" "$PLATFORM"
}

leftovers() {
	find "$INSTALL" -mindepth 1 -maxdepth 1 ! -name "nvim-$PLATFORM"
}

@test "a failed download keeps the existing install" {
	existing_install
	run_update 404
	[[ $status -ne 0 ]] || fail "expected failure: $output"
	[[ "$("$INSTALL/nvim-$PLATFORM/bin/nvim")" == old ]] || fail "existing install gone: $output"
	[[ -z "$(leftovers)" ]] || fail "leftovers: $(leftovers)"
}

@test "a download that is not an archive keeps the existing install" {
	existing_install
	run_update junk
	[[ $status -ne 0 ]] || fail "expected failure: $output"
	[[ "$("$INSTALL/nvim-$PLATFORM/bin/nvim")" == old ]] || fail "existing install gone: $output"
	[[ -z "$(leftovers)" ]] || fail "leftovers: $(leftovers)"
}

@test "an archive without nvim keeps the existing install and removes the staging dir" {
	existing_install
	run_update empty
	[[ $status -ne 0 ]] || fail "expected failure: $output"
	[[ $output == *"existing installation was left in place"* ]] || fail "$output"
	[[ "$("$INSTALL/nvim-$PLATFORM/bin/nvim")" == old ]] || fail "existing install gone: $output"
	[[ -z "$(leftovers)" ]] || fail "leftovers: $(leftovers)"
}

@test "a successful update replaces the install and cleans up" {
	existing_install
	run_update ok
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ "$("$INSTALL/nvim-$PLATFORM/bin/nvim")" == new ]] || fail "not replaced: $output"
	[[ -z "$(leftovers)" ]] || fail "leftovers: $(leftovers)"
	[[ $output != *"unexpected sudo"* ]] || fail "$output"
}

@test "a fresh install works with no existing install" {
	run_update ok
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ "$("$INSTALL/nvim-$PLATFORM/bin/nvim")" == new ]] || fail "not installed: $output"
	[[ -z "$(leftovers)" ]] || fail "leftovers: $(leftovers)"
}

@test "a failed move restores the previous install" {
	existing_install
	mkdir -p "$INSTALL/staged"
	STAGED="$INSTALL/staged" run bash -c '
		source "$1"
		INSTALL_DIR="$2"
		mv() { if [[ "$1" == "$STAGED" ]]; then return 1; fi; command mv "$@"; }
		swap_in_neovim "$STAGED" "$2/nvim-linux-x86_64"
	' _ "$REPO_ROOT/bin/install-neovim.sh" "$INSTALL"
	[[ $status -ne 0 ]] || fail "expected failure: $output"
	[[ "$("$INSTALL/nvim-$PLATFORM/bin/nvim")" == old ]] || fail "not restored: $output"
	rm -rf "$INSTALL/staged"
	[[ -z "$(leftovers)" ]] || fail "leftovers: $(leftovers)"
}

@test "--help still exits 0 when run directly" {
	run bash "$REPO_ROOT/bin/install-neovim.sh" --help
	[[ $status -eq 0 ]] || fail "status $status: $output"
}

# Checksums (YAN-1400): the published hash is compared with the download's
# hash directly, whatever name the temp file has.
fixture_sum() {
	if command -v sha256sum >/dev/null; then
		sha256sum "$FIXTURE" | awk '{print $1}'
	else
		shasum -a 256 "$FIXTURE" | awk '{print $1}'
	fi
}

@test "a matching .sha256sum sidecar verifies and installs" {
	existing_install
	SIDECAR="$(fixture_sum)  nvim-$PLATFORM.tar.gz" run_update ok
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output == *"Checksum verification passed"* ]] || fail "$output"
	[[ "$("$INSTALL/nvim-$PLATFORM/bin/nvim")" == new ]] || fail "not replaced: $output"
}

@test "an upper-case sidecar hash still matches" {
	SIDECAR="$(fixture_sum | tr 'a-f' 'A-F')  nvim-$PLATFORM.tar.gz" run_update ok
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output == *"Checksum verification passed"* ]] || fail "$output"
}

@test "a mismatched sidecar fails and keeps the existing install" {
	existing_install
	SIDECAR="$(printf '0%.0s' {1..64})  nvim-$PLATFORM.tar.gz" run_update ok
	[[ $status -ne 0 ]] || fail "expected failure: $output"
	[[ $output == *"Checksum mismatch"* ]] || fail "$output"
	[[ "$("$INSTALL/nvim-$PLATFORM/bin/nvim")" == old ]] || fail "existing install gone: $output"
	[[ -z "$(leftovers)" ]] || fail "leftovers: $(leftovers)"
}

@test "without a sidecar the release shasum.txt is used" {
	SHASUMS="$(printf '%s  nvim-other.tar.gz\n%s  nvim-%s.tar.gz' "$(printf '1%.0s' {1..64})" "$(fixture_sum)" "$PLATFORM")" \
		run_update ok
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output == *"Checksum verification passed"* ]] || fail "$output"
}

@test "a shasum.txt mismatch fails" {
	SHASUMS="$(printf '2%.0s' {1..64})  nvim-$PLATFORM.tar.gz" run_update ok
	[[ $status -ne 0 ]] || fail "expected failure: $output"
	[[ $output == *"Checksum mismatch"* ]] || fail "$output"
}

@test "with no published checksum the install warns and proceeds" {
	run_update ok
	[[ $status -eq 0 ]] || fail "status $status: $output"
	[[ $output == *"No published checksum found"* ]] || fail "$output"
}

@test "the usage example names a release with the current asset naming" {
	run bash "$REPO_ROOT/bin/install-neovim.sh" --help
	[[ $output != *"v0.10.0"* ]] || fail "$output"
	[[ $output == *"--version v0.10.4"* ]] || fail "$output"
}
