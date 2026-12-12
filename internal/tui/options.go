// Package tui provides pure, TTY-free helpers that translate a decoded
// provisioning manifest into huh form primitives and derived selections.
// Nothing in this file touches a terminal: no form.Run(), no I/O. That
// keeps intent-to-option and selection-to-package mapping unit-testable
// without a TTY, while the interactive form wiring lives elsewhere.
package tui

import (
	"fmt"
	"slices"
	"sort"

	"charm.land/huh/v2"

	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// IntentOptions builds one huh.Option per manifest intent, keyed by the
// intent's name so the caller can round-trip the selected values straight
// back into manifest.Manifest.Intents lookups. Manifest defaults and explicitly
// requested intents are pre-checked. Intents are
// sorted by name for deterministic output, since map iteration order is
// randomized by the Go runtime.
func IntentOptions(m *manifest.Manifest, requested ...string) []huh.Option[string] {
	names := make([]string, 0, len(m.Intents))
	for name := range m.Intents {
		names = append(names, name)
	}
	sort.Strings(names)

	options := make([]huh.Option[string], 0, len(names))
	for _, name := range names {
		intent := m.Intents[name]

		label := name
		if intent.Description != "" {
			label = fmt.Sprintf("%s — %s", name, intent.Description)
		}

		options = append(options, huh.NewOption(label, name).Selected(intent.Default || slices.Contains(requested, name)))
	}

	return options
}

// PackagesForIntents returns the deduped, stable-sorted union of package
// names referenced by the given selected intent names. Unknown intent
// names are silently skipped (the caller is expected to have sourced
// `selected` from IntentOptions, whose values are always valid intent
// keys).
//
// huh's accessible mode can double-report pre-selected multiselect options
// (charmbracelet/huh#547), an effect that worsens with more pre-checked
// options. Deduping here, rather than trusting the selection to already be
// unique, keeps the resulting package list correct regardless of how the
// selection was produced.
func PackagesForIntents(m *manifest.Manifest, selected []string) []string {
	packages := make([]string, 0)

	for _, name := range selected {
		intent, ok := m.Intents[name]
		if !ok {
			continue
		}

		// Automatic members only; optional members are not pre-selected
		// (the wizard offers them unticked in a later change, YAN-2756).
		packages = append(packages, intent.Packages...)
	}

	return dedupeSorted(packages)
}

// Applies reports whether pkg can install on the host described by info. The
// wizard takes it from the caller (cmd/dotf wraps backend.Engine.Applicable),
// so this package stays free of backend wiring and tests can stub it.
type Applies func(pkg manifest.Package, info platform.Info) bool

// PackagesForHost returns PackagesForIntents narrowed to the packages applies
// admits on info. An app with one manifest entry per install base (e.g.
// teams-for-linux, -arm64, -macos, -arch) lists every sibling in its intent,
// but only one of them can install on a given host; without this filter the
// wizard offered all of them, so the app appeared once per base even though
// the rest would only report as not applicable. A name with no manifest
// package entry has nothing to evaluate and is kept, as is everything when
// applies is nil.
func PackagesForHost(m *manifest.Manifest, selected []string, info platform.Info, applies Applies) []string {
	return forHost(m, PackagesForIntents(m, selected), info, applies)
}

// Extras are packages the wizard adds, ticked, to the set the selected intents
// resolve to: the `--with` and `--all` additions of `dotf apply`. The zero
// value adds nothing.
type Extras struct {
	// With lists named packages, already expanded with their platform
	// siblings. They are offered whatever intents are selected.
	With []string
	// All adds every optional member of the selected intents.
	All bool
}

// names returns the package names e adds for the selected intents.
func (e Extras) names(m *manifest.Manifest, selected []string) []string {
	var out []string
	if e.All {
		for _, name := range selected {
			out = append(out, m.Intents[name].Optional...)
		}
	}
	return append(out, e.With...)
}

// forHost narrows names to the packages applies admits on info (see
// PackagesForHost).
func forHost(m *manifest.Manifest, names []string, info platform.Info, applies Applies) []string {
	if applies == nil {
		return names
	}

	byName := make(map[string]manifest.Package, len(m.Packages))
	for _, pkg := range m.Packages {
		byName[pkg.Name] = pkg
	}

	return slices.DeleteFunc(names, func(name string) bool {
		pkg, ok := byName[name]
		return ok && !applies(pkg, info)
	})
}

// WizardHost returns the host the Packages step evaluates applicability
// against: detected with the OS the user confirmed in the first step. The
// packages phase installs through the package manager it detects after the
// Homebrew bootstrap, so the wizard models that manager rather than trusting a
// pre-bootstrap probe: on an overridden OS it is that OS's native manager, and
// on macOS it is Homebrew even before brew is installed (apply always
// bootstraps it there).
func WizardHost(detected platform.Info, os platform.OS) platform.Info {
	host := detected
	if os != detected.OS {
		host.OS = os
		host.PkgMgr = nativePkgMgr(os)
	}
	if host.OS == platform.OSMacOS {
		host.PkgMgr = platform.PkgMgrHomebrew
	}
	return host
}

// nativePkgMgr is the primary package manager of an OS family, used when the
// user overrides the detected OS and the probed manager no longer describes it.
func nativePkgMgr(os platform.OS) platform.PkgMgr {
	switch os {
	case platform.OSMacOS:
		return platform.PkgMgrHomebrew
	case platform.OSDebian:
		return platform.PkgMgrAPT
	case platform.OSRedHat:
		return platform.PkgMgrDNF
	case platform.OSArch:
		return platform.PkgMgrPacman
	case platform.OSSUSE:
		return platform.PkgMgrZypper
	default:
		return platform.PkgMgrUnknown
	}
}

// PackageOptions builds the Packages multiselect's options for the given
// selected intents that applies admits on info (see PackagesForHost),
// preserving the user's per-package check state across
// re-evaluations. huh v2 re-runs the field's OptionsFunc whenever the bound
// intent selection changes and then overwrites the bound value with every
// option marked selected, so pre-checking all options unconditionally would
// silently revert the user's deselections (the guarantee in cmd/dotf/apply.go
// is that the exact confirmed set — including deselections — is honored).
//
// offered is the caller-owned memory of package names shown on previous
// evaluations; PackageOptions adds every name it returns. A package never
// offered before arrives checked (the first visit checks everything, and a
// newly added intent's packages default to checked); a previously offered
// package keeps the user's state from selected.
func PackageOptions(m *manifest.Manifest, intents []string, info platform.Info, applies Applies, offered map[string]struct{}, selected []string) []huh.Option[string] {
	return packageOptions(m, intents, Extras{}, info, applies, offered, selected)
}

// packageOptions is PackageOptions with extras added to the intents' packages.
// An extra is new on its first evaluation, so it arrives checked like any
// newly offered package.
func packageOptions(m *manifest.Manifest, intents []string, extras Extras, info platform.Info, applies Applies, offered map[string]struct{}, selected []string) []huh.Option[string] {
	all := append(PackagesForIntents(m, intents), extras.names(m, intents)...)
	names := forHost(m, dedupeSorted(all), info, applies)

	options := make([]huh.Option[string], 0, len(names))
	for _, name := range names {
		_, seen := offered[name]
		checked := slices.Contains(selected, name)
		options = append(options, huh.NewOption(name, name).Selected(!seen || checked))
		offered[name] = struct{}{}
	}

	return options
}

// packageSelectYOffset is the number of non-option lines (title +
// description) huh's updateViewportSize subtracts from a MultiSelect's
// height before sizing the options viewport.
const packageSelectYOffset = 2

// packageSelectHeight returns the explicit field height for the Packages
// multiselect: one row per package the manifest could ever resolve (the
// union across intents can never exceed the flat package list) plus the
// title/description offset huh subtracts. Without an explicit height, huh
// v2's OptionsFunc pins the field at defaultHeight (10, i.e. 8 visible
// rows) regardless of terminal size, silently hiding pre-checked options
// below the fold. With one, tall terminals show every row, and huh's
// WindowSizeMsg shrink clamp still bounds the field on short terminals,
// where cursor movement scrolls the list.
func packageSelectHeight(m *manifest.Manifest) int {
	return len(m.Packages) + packageSelectYOffset
}

// dedupeSorted returns the stable-sorted deduplication of items. huh's
// accessible mode can double-report pre-selected multiselect options
// (charmbracelet/huh#547); callers use this as the final defense against
// duplicate selections landing in derived package lists.
func dedupeSorted(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	deduped := make([]string, 0, len(items))

	for _, item := range items {
		if _, dup := seen[item]; dup {
			continue
		}
		seen[item] = struct{}{}
		deduped = append(deduped, item)
	}

	sort.Strings(deduped)

	return deduped
}
