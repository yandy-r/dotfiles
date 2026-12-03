# shellcheck shell=bash
load test_helper

# Exercise main on a graphical Linux host, with CLI work and downloads stubbed.
run_installer() {
	HOME="$BATS_TEST_TMPDIR" DISPLAY=:99 run bash -c '
		source "$1"
		shift
		uname() {
			case "$1" in
				-s) echo Linux ;;
				-m) echo x86_64 ;;
			esac
		}
		install_atuin() { echo "CLI install requested"; }
		configure_atuin() { :; }
		import_existing_history() { :; }
		curl() {
			echo "Desktop download requested"
			return 22
		}
		main "$@"
	' _ "$REPO_ROOT/bin/install-atuin.sh" "$@"
}

@test "Atuin installs only the CLI by default on a graphical host" {
	run_installer
	[[ "$status" -eq 0 ]] || fail "status $status: $output"
	[[ "$output" == *"CLI install requested"* ]]
	[[ "$output" != *"Desktop download requested"* ]]
}

@test "Atuin --desktop attempts the desktop download alongside the CLI" {
	run_installer --desktop
	[[ "$status" -eq 0 ]] || fail "status $status: $output"
	[[ "$output" == *"CLI install requested"* ]]
	[[ "$output" == *"Desktop download requested"* ]]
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
