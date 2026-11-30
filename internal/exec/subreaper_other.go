//go:build !linux

package exec

// EnableSubreaper is a no-op off Linux: there is no subreaper, so an orphaned
// descendant re-parents to init and KillDescendants cannot reach it.
func EnableSubreaper() error { return nil }
