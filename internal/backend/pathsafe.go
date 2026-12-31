package backend

import (
	"fmt"
	"path/filepath"
	"strings"
)

// containedJoin joins rel onto root and returns the cleaned path, rejecting any
// rel that is empty, absolute, or escapes root via ".." segments (as well as an
// empty root). It is the single path-containment primitive shared by the
// git-clone, custom-script, archive-extraction, and app-artifact backends. A
// rejected path yields a typed error rather than a silently clamped join.
func containedJoin(root, rel string) (string, error) {
	if root == "" {
		return "", fmt.Errorf("root path is empty")
	}
	if rel == "" {
		return "", fmt.Errorf("path is empty")
	}

	clean := filepath.Clean(rel)
	if filepath.IsAbs(rel) || filepath.IsAbs(clean) {
		return "", fmt.Errorf("reject absolute path %q (must be relative)", rel)
	}
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("reject path traversal %q", rel)
	}

	cleanRoot := filepath.Clean(root)
	target := filepath.Clean(filepath.Join(cleanRoot, clean))
	relToRoot, err := filepath.Rel(cleanRoot, target)
	if err != nil {
		return "", fmt.Errorf("resolve path %q: %w", rel, err)
	}
	if relToRoot == ".." || strings.HasPrefix(relToRoot, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("reject path traversal %q: escapes %q", rel, cleanRoot)
	}

	return target, nil
}
