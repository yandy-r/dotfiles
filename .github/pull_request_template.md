## Summary

<!-- Brief description of what this PR does and why -->

Closes #<!-- issue number -->

## Evidence

<!--
Run /ycc:pr-evidence (the ycc pr-evidence skill) before opening or updating the PR.
Paste proof the change works: a test that fails on the base and passes on the branch,
before/after command or API output, or log lines. UI changes: before/after screenshots.
Performance changes: base-vs-branch benchmarks.
Docs/CI/dependency-only PRs write one line instead, e.g. `Evidence: none needed (docs-only change).`
"Tests pass" alone is not evidence.
-->

## Changes

-

## Type of Change

- [ ] Bug fix (non-breaking change that fixes an issue)
- [ ] New feature (non-breaking change that adds functionality)
- [ ] Refactor (no functional changes)
- [ ] Breaking change (fix or feature that would cause existing functionality to change)
- [ ] Documentation
- [ ] Build / CI
- [ ] Chore

## Testing

- [ ] `npm run lint` passes
- [ ] `bin/lint.sh --modified --docs` passes (if Markdown touched)
- [ ] `bash -l -c 'true'` and `zsh -l -c 'true'` succeed after change
- [ ] `dotf link --dry-run` is clean (if symlink layout touched)
- [ ] `shellcheck` clean for modified shell scripts

## Platform Verification

<!-- Tick the platforms where you actually exercised the change -->

- [ ] Linux (Arch)
- [ ] Linux (Ubuntu/Debian)
- [ ] Linux (Fedora)
- [ ] Linux (openSUSE)
- [ ] macOS (Apple Silicon)
- [ ] macOS (Intel)
- [ ] WSL
- [ ] Not platform-sensitive

## Reviewer Notes

<!-- Anything reviewers should know: risks, areas needing extra scrutiny, migration notes -->
