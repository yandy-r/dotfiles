package manifest

import (
	"fmt"
	"regexp"
)

// toolchainProviders maps each toolchain tool to the manifest package that
// provides its executable. Every toolchain package implicitly requires its
// tool's provider (see applyImplicitRequires), so the provider is installed and
// ordered first. Kept in lockstep with knownToolchainTools by
// TestToolchainProviders_CoverKnownTools.
var toolchainProviders = map[string]string{
	"cargo": "rust",
	"npm":   "mise",
	"go":    "mise",
	"uv":    "uv",
	"mise":  "mise",
}

// ToolchainProvider returns the manifest package that provides tool's
// executable (cargo -> rust, uv -> uv, npm/go/mise -> mise). ok is false for an
// unknown tool.
func ToolchainProvider(tool string) (string, bool) {
	provider, ok := toolchainProviders[tool]
	return provider, ok
}

// toolchainProviderFor returns the implicit provider of a toolchain package, or
// ok=false for any other backend or an unknown tool.
func toolchainProviderFor(p Package) (string, bool) {
	if p.Backend != BackendToolchain {
		return "", false
	}
	return ToolchainProvider(p.Tool)
}

// toolchainVersionTools are the toolchain tools that read Package.Tag as the
// version to install. cargo and npm do not, so a tag there is rejected rather
// than silently ignored.
var toolchainVersionTools = map[string]bool{
	"go":   true,
	"uv":   true,
	"mise": true,
}

var (
	// toolchainTagPattern bounds a toolchain version pin to a plain token: no
	// leading '-' (flag smuggling), whitespace, or specifier operators.
	toolchainTagPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

	// goModulePattern is a Go package import path: a dotted host, at least one
	// path element, no '@' (the version comes only from tag).
	goModulePattern = regexp.MustCompile(`^[a-z0-9.-]+\.[a-z]{2,}(/[A-Za-z0-9._~-]+)+$`)

	// pypiNamePattern is a bare PEP 508 project name: no extras or specifiers.
	pypiNamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$`)

	// miseToolPattern is a mise registry short name or a backend-qualified id
	// (e.g. "aqua:astral-sh/ruff"); no '@' before the colon (the version comes
	// only from tag).
	miseToolPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*(:[A-Za-z0-9._/@-]+)?$`)

	// bareBinaryPattern is a plain executable filename (no path separator, no
	// leading '-' or '.').
	bareBinaryPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)
)

// validateToolchain checks the per-tool fields of a toolchain package whose
// tool is already known: the tag (version tools only), the install identifier
// shape for go/uv/mise, and binary (go only). Every value becomes a single argv
// element, so these checks stop flag injection and malformed specifiers rather
// than shell injection.
func validateToolchain(p Package) []error {
	var errs []error
	fail := func(format string, args ...any) {
		errs = append(errs, &ValidationError{Package: p.Name, Msg: fmt.Sprintf(format, args...)})
	}

	if p.Tag != "" {
		switch {
		case !toolchainVersionTools[p.Tool]:
			fail("tag is not supported for toolchain tool %q", p.Tool)
		case !toolchainTagPattern.MatchString(p.Tag):
			fail("toolchain tag %q must be a plain version token (letters, digits, . _ + -; no leading -)", p.Tag)
		}
	}

	id := p.Name
	if v, ok := p.Names[p.Tool]; ok && v != "" {
		id = v
	}
	switch p.Tool {
	case "go":
		if p.Names["go"] == "" {
			fail("toolchain tool go requires names.go (the package import path)")
		} else if !goModulePattern.MatchString(id) {
			fail("names.go %q is not a Go package import path (host.tld/path, no @version)", id)
		}
	case "uv":
		if !pypiNamePattern.MatchString(id) {
			fail("uv package name %q is not a bare PyPI project name (no extras or specifiers)", id)
		}
	case "mise":
		if !miseToolPattern.MatchString(id) {
			fail("mise tool id %q is not a registry name or backend:id (no @version)", id)
		}
	}

	if p.Binary != "" {
		switch {
		case p.Tool != "go":
			fail("binary is only valid for toolchain tool go")
		case !bareBinaryPattern.MatchString(p.Binary):
			fail("binary %q must be a bare executable filename", p.Binary)
		}
	}

	return errs
}
