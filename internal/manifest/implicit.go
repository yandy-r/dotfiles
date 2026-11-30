package manifest

import "slices"

// applyImplicitRequires appends each toolchain package's provider (see
// ToolchainProvider) to its Requires when absent, so every Requires reader —
// validation (unknown/cycle checks), install expansion and ordering, the
// prerequisite gate, and lock selection — sees the same edges. It is
// idempotent, never adds a self-reference, leaves non-toolchain packages and
// unknown tools untouched, and copies before appending so a Requires slice
// shared with another manifest (Merge clones the base) is never mutated.
func applyImplicitRequires(m *Manifest) {
	for i := range m.Packages {
		p := &m.Packages[i]
		provider, ok := toolchainProviderFor(*p)
		if !ok || provider == p.Name || slices.Contains(p.Requires, provider) {
			continue
		}
		p.Requires = append(slices.Clone(p.Requires), provider)
	}
}
