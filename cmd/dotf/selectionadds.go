package main

import (
	"errors"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

// Usage strings for the package additions, shared by install and apply so the
// two flag surfaces cannot drift.
const (
	withFlagUsage = "add this package (and its platform siblings) to the selection (repeatable)"
	allFlagUsage  = "add every optional member of the selected intents"
	// installAllFlagUsage extends allFlagUsage with install's no-intent case.
	installAllFlagUsage = allFlagUsage + "; with no --intent, select every manifest package"
)

var (
	// errWithAndOnly rejects --with beside an explicit target set: --only (or a
	// positional name) replaces the selection, so there is nothing to add to.
	errWithAndOnly = errors.New("--with cannot be combined with --only or package names")
	// errAddsWithAction rejects --with/--all on update or remove: those verbs
	// act only on what they name, never on a widened selection.
	errAddsWithAction = errors.New("--with and --all cannot be combined with --update or --remove")
)

// additionNames returns the package names --all and --with add to a
// selection: every optional member of intents when all is set, then each
// --with name with its platform siblings. Unknown intents contribute nothing
// (callers validate them first).
func additionNames(m *manifest.Manifest, intents []string, all bool, with []string) []string {
	var names []string
	if all {
		for _, name := range intents {
			names = append(names, m.Intents[name].Optional...)
		}
	}
	return append(names, withPlatformSiblings(m, with)...)
}

// withAdditions extends base with the packages --all and --with add (see
// additionNames). It is the second step of the selection order: selection,
// --with/--all, then --skip and requires (filterPackagesForAction). The result
// is in manifest order and deduplicated; an unknown --with name is the same
// usage error as an unknown --only name.
func withAdditions(m *manifest.Manifest, base []manifest.Package, intents []string, all bool, with []string) ([]manifest.Package, error) {
	if err := validatePackageNames(m, with); err != nil {
		return nil, err
	}
	add := additionNames(m, intents, all, with)
	if len(add) == 0 {
		return base, nil
	}
	names := make([]string, 0, len(base)+len(add))
	for _, pkg := range base {
		names = append(names, pkg.Name)
	}
	return packagesByName(m, append(names, add...)), nil
}
