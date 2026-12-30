# shellcheck shell=bash
# Shared helpers in common/functions.sh, run in both Bash and zsh. Includes the
# helpers moved from the old zsh-only zsh/functions.zsh.

load test_helper

setup() {
	FAKEBIN="$BATS_TEST_TMPDIR/bin"
	WORK="$BATS_TEST_TMPDIR/work"
	mkdir -p "$FAKEBIN" "$WORK"
}

# run_fn <shell> <stdin> <script>: load common/functions.sh the way both rc
# files do and run <script> in $WORK.
run_fn() {
	local tested_shell
	tested_shell="$(command -v "$1")" || fail "$1 not found"
	run env -i HOME="$BATS_TEST_TMPDIR" PATH="$FAKEBIN:/usr/bin:/bin" \
		REPO_ROOT="$REPO_ROOT" WORK="$WORK" TEST_TMPDIR="$BATS_TEST_TMPDIR" \
		DOTFILES_OS=linux DOTFILES_NO_AUTO_SETUP=1 \
		"$tested_shell" -f -c '
			source "$REPO_ROOT/common/platform.sh" &&
			source "$REPO_ROOT/common/functions.sh" || exit 1
			cd "$WORK" || exit 1
			'"$3" <<<"$2"
}

# fake_logger <name>...: stubs that append "<name> <argv joined by |>" to argv.log.
fake_logger() {
	local name
	for name in "$@"; do
		cat >"$FAKEBIN/$name" <<STUB
#!/bin/sh
{ printf '%s' "$name"; for a in "\$@"; do printf '|%s' "\$a"; done; printf '\n'; } >>"\$TEST_TMPDIR/argv.log"
STUB
		chmod +x "$FAKEBIN/$name"
	done
}

# fake_fd: an fd stub that logs its argv, one argument per line.
fake_fd() {
	cat >"$FAKEBIN/fd" <<'STUB'
#!/bin/sh
for a in "$@"; do printf '%s\n' "$a"; done >"$TEST_TMPDIR/fd.log"
STUB
	chmod +x "$FAKEBIN/fd"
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

MOVED_HELPERS="aws-lambda-update az-get-aks-creds tf-plan tf-apply tf-refresh tf-output tf-destroy
rsync-ssh-win rsync-win rsync_ssh cpd_ssh cp_p cpd_p rcp rcpd dc-restart dc-frestart dc-start dc-stop
dc-rm dc-pull-all dc-pull dc-up dc-down docker-stop-all d-rmi docker-rm-containers digga cisco_type5 tdl"

check_moved_helpers_defined() {
	run_fn "$1" '' '
		for fn in '"$(printf '%s' "$MOVED_HELPERS" | tr '\n' ' ')"'; do
			typeset -f "$fn" >/dev/null || echo "missing: $fn"
		done
		for fn in cd_go_proj tf-m-out eks-bastion-ssh get-eks-dashboard-token; do
			typeset -f "$fn" >/dev/null && echo "still defined: $fn"
		done
		true
	'
	[[ "$status" -eq 0 ]] || fail "exit $status: $output"
	[[ -z "$output" ]] || fail "$output"
}

@test "moved helpers load and removed ones are gone in Bash" {
	check_moved_helpers_defined "${TEST_BASH:-bash}"
}

@test "moved helpers load and removed ones are gone in zsh" {
	check_moved_helpers_defined zsh
}

check_optional_args() {
	fake_logger terraform docker rsync
	run_fn "$1" '' 'tf-output; tf-output vpc_id; dc-restart; dc-restart "my app"; rcp "a b.txt" host/mod/dir'
	[[ "$status" -eq 0 ]] || fail "exit $status: $output"
	[[ $(cat "$BATS_TEST_TMPDIR/argv.log") == "terraform|output
terraform|output|vpc_id
docker|compose|restart
docker|compose|restart|my app
rsync|-tvau|-h|--exclude|.DS_Store|--exclude|node_modules|--progress|a b.txt|rsync://host/mod/dir" ]] ||
		fail "argv: $(cat "$BATS_TEST_TMPDIR/argv.log")"
}

@test "moved helpers quote given args and drop missing ones in Bash" {
	check_optional_args "${TEST_BASH:-bash}"
}

@test "moved helpers quote given args and drop missing ones in zsh" {
	check_optional_args zsh
}

check_digga() {
	fake_logger dig
	run_fn "$1" '' 'digga example.com'
	[[ "$status" -eq 0 ]] || fail "exit $status: $output"
	local types
	types="$(cut -d'|' -f4 "$BATS_TEST_TMPDIR/argv.log" | tr '\n' ' ')"
	[[ "$types" == "A AAAA CNAME MX NS TXT SOA CAA " ]] || fail "types: $types"
	! grep -qi '|any|' "$BATS_TEST_TMPDIR/argv.log" || fail "ANY query sent"
}

@test "digga queries a fixed set of record types, never ANY, in Bash" {
	check_digga "${TEST_BASH:-bash}"
}

@test "digga queries a fixed set of record types, never ANY, in zsh" {
	check_digga zsh
}

check_docker_stop_all() {
	cat >"$FAKEBIN/docker" <<'STUB'
#!/bin/sh
if [ "$1" = ps ]; then printf 'aaa111\nbbb222\n'; exit 0; fi
{ printf 'docker'; for a in "$@"; do printf '|%s' "$a"; done; printf '\n'; } >>"$TEST_TMPDIR/argv.log"
STUB
	printf '#!/bin/sh\nexec "$@"\n' >"$FAKEBIN/sudo"
	chmod +x "$FAKEBIN/docker" "$FAKEBIN/sudo"
	run_fn "$1" '' 'docker-stop-all'
	[[ "$status" -eq 0 ]] || fail "exit $status: $output"
	[[ $(cat "$BATS_TEST_TMPDIR/argv.log") == "docker|container|stop|aaa111|bbb222" ]] ||
		fail "argv: $(cat "$BATS_TEST_TMPDIR/argv.log")"
}

@test "docker-stop-all passes each container ID separately in Bash" {
	check_docker_stop_all "${TEST_BASH:-bash}"
}

@test "docker-stop-all passes each container ID separately in zsh" {
	check_docker_stop_all zsh
}

# fake_curl_headers <header line>...: a curl stub that prints a CRLF response head.
fake_curl_headers() {
	printf '%s\r\n' "$@" '' >"$BATS_TEST_TMPDIR/headers"
	printf '#!/bin/sh\ncat "$TEST_TMPDIR/headers"\n' >"$FAKEBIN/curl"
	chmod +x "$FAKEBIN/curl"
}

check_httpcompression() {
	local header
	for header in 'content-encoding: gzip' 'Content-Encoding: gzip'; do
		fake_curl_headers 'HTTP/2 200' "$header"
		run_fn "$1" '' 'httpcompression https://example.com'
		[[ "$status" -eq 0 ]] || fail "exit $status: $output"
		[[ "${output%$'\r'}" == "https://example.com is encoded using gzip" ]] || fail "$header: $output"
	done
	fake_curl_headers 'HTTP/2 200' 'content-type: text/html'
	run_fn "$1" '' 'httpcompression https://example.com'
	[[ "$output" == "https://example.com is not using any encoding" ]] || fail "no encoding: $output"
}

@test "httpcompression matches the header in any case in Bash" {
	check_httpcompression "${TEST_BASH:-bash}"
}

@test "httpcompression matches the header in any case in zsh" {
	check_httpcompression zsh
}

check_qr() {
	fake_logger curl qrencode
	run_fn "$1" '' 'qr "a b"'
	[[ "$status" -eq 0 ]] || fail "exit $status: $output"
	[[ $(cat "$BATS_TEST_TMPDIR/argv.log") == "qrencode|-t|UTF8|a b" ]] ||
		fail "argv: $(cat "$BATS_TEST_TMPDIR/argv.log")"

	# Hide any host qrencode; the curl stub stays available.
	rm "$BATS_TEST_TMPDIR/argv.log"
	run_fn "$1" '' 'has_command() { [ "$1" != qrencode ] && command -v "$1" >/dev/null 2>&1; }; qr "a b"'
	[[ ! -e "$BATS_TEST_TMPDIR/argv.log" ]] || fail "sent: $(cat "$BATS_TEST_TMPDIR/argv.log")"
	[[ "$output" == "QR code generation not available" ]] || fail "got: $output"
}

@test "qr only uses qrencode and never sends the text anywhere in Bash" {
	check_qr "${TEST_BASH:-bash}"
}

@test "qr only uses qrencode and never sends the text anywhere in zsh" {
	check_qr zsh
}

check_cdf_newest() {
	local name
	mkdir -p "$BATS_TEST_TMPDIR/.local/share"
	# GTK writes the oldest entry first.
	{
		printf '<xbel version="1.0">\n'
		for name in oldest middle newest; do
			mkdir -p "$WORK/$name"
			printf '  <bookmark href="file://%s/%s/f.txt" added="2026-01-01T00:00:00Z">\n  </bookmark>\n' "$WORK" "$name"
		done
		printf '</xbel>\n'
	} >"$BATS_TEST_TMPDIR/.local/share/recently-used.xbel"
	run_fn "$1" '' 'cdf && pwd'
	[[ "$status" -eq 0 ]] || fail "exit $status: $output"
	[[ "$output" == "$WORK/newest" ]] || fail "got: $output"
}

@test "cdf goes to the newest recently-used folder on Linux in Bash" {
	check_cdf_newest "${TEST_BASH:-bash}"
}

@test "cdf goes to the newest recently-used folder on Linux in zsh" {
	check_cdf_newest zsh
}
