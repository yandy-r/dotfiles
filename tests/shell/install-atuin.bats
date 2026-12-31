# shellcheck shell=bash
load test_helper

# Exercise main on a graphical host, with CLI work and downloads stubbed.
# UNAME_S/UNAME_M pick the platform (default Linux/x86_64); HAVE picks the
# package managers that resolve (default apt-get).
run_installer() {
	HOME="$BATS_TEST_TMPDIR" DISPLAY=:99 UNAME_S="${UNAME_S:-Linux}" UNAME_M="${UNAME_M:-x86_64}" \
		HAVE="${HAVE-apt-get}" run bash -c '
		source "$1"
		shift
		uname() {
			case "$1" in
				-s) echo "$UNAME_S" ;;
				-m) echo "$UNAME_M" ;;
			esac
		}
		command() {
			if [[ "$1" == "-v" ]]; then
				case " apt-get dnf zypper " in
					*" $2 "*) [[ " $HAVE " == *" $2 "* ]]; return ;;
				esac
			fi
			builtin command "$@"
		}
		install_atuin() { echo "CLI install requested"; }
		import_existing_history() { :; }
		curl() {
			echo "Desktop download requested" >&2
			return 22
		}
		main "$@"
	' _ "$REPO_ROOT/bin/install-atuin.sh" "$@"
}

# Print the package kind and asset suffix for the stubbed platform.
platform_of() {
	DISPLAY=:99 UNAME_S="$1" UNAME_M="$2" HAVE="${3:-}" run bash -c '
		source "$1"
		uname() {
			case "$1" in
				-s) echo "$UNAME_S" ;;
				-m) echo "$UNAME_M" ;;
			esac
		}
		command() {
			if [[ "$1" == "-v" ]]; then
				case " apt-get dnf zypper " in
					*" $2 "*) [[ " $HAVE " == *" $2 "* ]]; return ;;
				esac
			fi
			builtin command "$@"
		}
		p="$(get_desktop_platform)"
		echo "platform=$p suffix=$(desktop_asset_suffix "$p")"
	' _ "$REPO_ROOT/bin/install-atuin.sh"
}

@test "Atuin installs only the CLI by default on a graphical host" {
	run_installer
	[[ "$status" -eq 0 ]] || fail "status $status: $output"
	[[ "$output" == *"CLI install requested"* ]]
	[[ "$output" != *"Desktop download requested"* ]]
}

@test "Atuin --desktop attempts the desktop download and fails clearly when it cannot" {
	run_installer --desktop
	[[ "$status" -eq 1 ]] || fail "status $status: $output"
	[[ "$output" == *"CLI install requested"* ]]
	[[ "$output" == *"Desktop download requested"* ]]
	[[ "$output" == *"Desktop installation failed; the CLI was installed"* ]]
}

@test "Atuin --desktop fails with an unsupported-platform message on Intel macOS" {
	UNAME_S=Darwin UNAME_M=x86_64 run_installer --desktop
	[[ "$status" -eq 1 ]] || fail "status $status: $output"
	[[ "$output" == *"Unsupported platform for atuin desktop: Darwin/x86_64"* ]]
	[[ "$output" != *"Desktop download requested"* ]]
}

@test "Atuin --desktop fails with an unsupported-platform message without apt, dnf or zypper" {
	HAVE="" run_installer --desktop
	[[ "$status" -eq 1 ]] || fail "status $status: $output"
	[[ "$output" == *"Unsupported platform for atuin desktop: Linux/x86_64"* ]]
	[[ "$output" != *"Desktop download requested"* ]]
}

@test "Atuin desktop platforms map to the release asset names" {
	platform_of Darwin arm64
	[[ "$output" == "platform=dmg-aarch64 suffix=_aarch64.dmg" ]] || fail "$output"
	platform_of Linux x86_64 apt-get
	[[ "$output" == "platform=deb-amd64 suffix=_amd64.deb" ]] || fail "$output"
	platform_of Linux aarch64 apt-get
	[[ "$output" == "platform=deb-arm64 suffix=_arm64.deb" ]] || fail "$output"
	platform_of Linux x86_64 dnf
	[[ "$output" == "platform=rpm-x86_64 suffix=.x86_64.rpm" ]] || fail "$output"
	platform_of Linux aarch64 zypper
	[[ "$output" == "platform=rpm-aarch64 suffix=.aarch64.rpm" ]] || fail "$output"
}

@test "Atuin --no-desktop can cancel a desktop opt-in" {
	run_installer --desktop --no-desktop
	[[ "$status" -eq 0 ]] || fail "status $status: $output"
	[[ "$output" == *"CLI install requested"* ]]
	[[ "$output" != *"Desktop download requested"* ]]
}

@test "Atuin help describes the CLI default and desktop opt-in" {
	run_installer --help
	[[ "$status" -eq 0 ]] || fail "status $status: $output"
	[[ "$output" == *"Install the Atuin CLI by default"* ]]
	[[ "$output" == *"--desktop"*"Also attempt to install the desktop application"* ]]
	[[ "$output" != *"CLI install requested"* ]]
}

@test "Atuin does not write a default config.toml (managed by dotf link)" {
	run_installer
	[[ "$status" -eq 0 ]] || fail "status $status: $output"
	[[ ! -e "$BATS_TEST_TMPDIR/.config/atuin/config.toml" ]] || fail "install-atuin.sh created config.toml"
}
