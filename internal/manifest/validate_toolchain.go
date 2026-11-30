package manifest

import (
	"fmt"
	"regexp"
	"strings"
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

	// goModulePattern is a Go package import path: a dotted host starting with a
	// letter or digit, at least one path element, no element starting with '.'
	// (so no "." / ".." / "..."), and no '@' (the version comes only from tag).
	goModulePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*\.[a-z]{2,}(/[A-Za-z0-9_~-][A-Za-z0-9._~-]*)+$`)

	// goMajorVersionElem is a module major-version path suffix (v2, v3, ...).
	goMajorVersionElem = regexp.MustCompile(`^v[0-9]+$`)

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
// shape for go/uv/mise, and the go binary name (override or derived). Every
// value is passed as a single argv element, never through a shell; these
// shape checks keep a value from starting with '-' or carrying a version
// specifier, so they reduce the chance of flag or specifier smuggling rather
// than guarantee the downstream tool reads it as intended.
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
		case p.Tool == "uv" && p.Tag == "latest":
			// "<pkg>==latest" is not a PEP 440 version; omit tag for latest.
			fail(`uv tag "latest" is not a version; omit tag to install the latest release`)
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
		} else if p.Binary == "" {
			if bin := derivedGoBinary(id); !bareBinaryPattern.MatchString(bin) {
				fail("go binary %q derived from names.go is not a bare executable filename; set binary", bin)
			}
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

// derivedGoBinary mirrors the backend's default go binary name: the import
// path's last element, or the one before it when the last is a /vN suffix.
func derivedGoBinary(importPath string) string {
	parts := strings.Split(importPath, "/")
	name := parts[len(parts)-1]
	if goMajorVersionElem.MatchString(name) && len(parts) > 1 {
		name = parts[len(parts)-2]
	}
	return name
}

var (
	// goExactVersion is a full semantic version as `go install` resolves it
	// exactly: vMAJOR.MINOR.PATCH with optional pre-release/build suffixes.
	goExactVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

	// miseExactVersion is a three-component version (optional leading v and a
	// suffix such as -rc1); shorter ones ("20", "1.2") are mise prefix
	// selectors that resolve to the newest match.
	miseExactVersion = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+([-.+][0-9A-Za-z.-]+)?$`)
)

// IsExactToolchainVersion reports whether tag pins one exact version for tool,
// so an install receipt of it can be compared for current/outdated and an
// update skipped as up-to-date. Anything else is a moving selector — empty,
// "latest", a go module query like "v1" or a branch, a mise prefix like "20"
// or "1.2" — which is always eligible for update. uv tags are always exact:
// they become `<pkg>==<tag>` (and "latest" is rejected by validation). cargo
// and npm take no tag.
func IsExactToolchainVersion(tool, tag string) bool {
	switch tool {
	case "uv":
		return tag != "" && tag != "latest"
	case "go":
		return goExactVersion.MatchString(tag)
	case "mise":
		return miseExactVersion.MatchString(tag)
	default:
		return false
	}
}
