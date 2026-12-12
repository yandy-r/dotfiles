#!/usr/bin/env bash
# Run the hermetic shell regression set locally: every scripts/test-*.sh driver
# the Shell workflow (.github/workflows/shell.yml, `regression` job) runs, then
# the bats-core suite in tests/shell. `npm run test:shell` calls this.
#
#   scripts/run-shell-tests.sh           run the drivers, then bats
#   scripts/run-shell-tests.sh --list    print every allowlisted driver, one per line
#   scripts/run-shell-tests.sh --no-bats run the drivers only
#
# Every scripts/test-*.sh must be listed below; an unlisted driver fails the run
# so a new test cannot silently stay out of the local set. Add it here and as a
# step in shell.yml (tests/shell/shell-test-set.bats checks both lists).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

# Hermetic on Linux and macOS: temp HOME, stub tools, no network.
PORTABLE_TESTS=(
  test-shell-local-hook.sh
  test-shell-parity.sh
  test-bash-prompt.sh
  test-shell-startup-cache.sh
  test-platform-predicates.sh
  test-shell-startup-smoke.sh
)

# Hermetic on Linux only: the fixtures lean on GNU userland (stat -c, apt/dnf
# stubs) and are not verified on macOS, so CI runs them on Linux only too.
LINUX_TESTS=(
  test-cursor-export-secrets.sh
  test-install-codex.sh
  test-install-omp.sh
  test-install-agy.sh
  test-install-muse-code.sh
  test-install-opencode.sh
  test-install-playwright-cli.sh
  test-install-aws-tools.sh
  test-tea-tools.sh
)

usage() {
  sed -n '2,12p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
}

run_bats=1
case "${1:-}" in
  --list)
    printf '%s\n' "${PORTABLE_TESTS[@]}" "${LINUX_TESTS[@]}"
    exit 0
    ;;
  --no-bats) run_bats=0 ;;
  -h | --help)
    usage
    exit 0
    ;;
  "") ;;
  *)
    echo "run-shell-tests: unknown argument: $1" >&2
    usage >&2
    exit 2
    ;;
esac

# Every driver on disk must be allowlisted.
unlisted=()
for path in "$SCRIPT_DIR"/test-*.sh; do
  [[ -e "$path" ]] || continue
  name="$(basename "$path")"
  listed=0
  for known in "${PORTABLE_TESTS[@]}" "${LINUX_TESTS[@]}"; do
    if [[ "$known" == "$name" ]]; then
      listed=1
      break
    fi
  done
  if [[ "$listed" -eq 0 ]]; then
    unlisted+=("$name")
  fi
done
if [[ "${#unlisted[@]}" -gt 0 ]]; then
  echo "run-shell-tests: not in the allowlist: ${unlisted[*]}" >&2
  echo "Add each one to scripts/run-shell-tests.sh and .github/workflows/shell.yml." >&2
  exit 1
fi

tests=("${PORTABLE_TESTS[@]}")
if [[ "$(uname -s)" == "Linux" ]]; then
  tests+=("${LINUX_TESTS[@]}")
else
  echo "run-shell-tests: skipping ${#LINUX_TESTS[@]} Linux-only drivers on $(uname -s)"
fi

failed=()
for name in "${tests[@]}"; do
  echo "==> $name"
  if ! bash "$SCRIPT_DIR/$name"; then
    failed+=("$name")
  fi
done

if [[ "$run_bats" -eq 1 ]]; then
  echo "==> bats tests/shell"
  if ! command -v bats >/dev/null 2>&1; then
    echo "run-shell-tests: bats not found; install bats-core v1.11.1 (docs/development/testing.md) or pass --no-bats" >&2
    failed+=("bats tests/shell (bats missing)")
  elif ! bats "$REPO_ROOT/tests/shell"; then
    failed+=("bats tests/shell")
  fi
fi

if [[ "${#failed[@]}" -gt 0 ]]; then
  echo "run-shell-tests: FAILED: ${failed[*]}" >&2
  exit 1
fi
echo "run-shell-tests: all passed"
