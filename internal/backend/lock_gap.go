package backend

import (
	"fmt"

	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// LockGap says why lock does not freeze pkg on the host described by info, or
// "" when it does or does not have to. It is offline: it compares the lock with
// the manifest and never resolves an artifact. Only a pinned package of a
// lockable backend that applies to this host can have a gap: its lock row is
// stale (Install refuses it, see staleLockReason), or it has no row for this
// platform and the manifest carries no checksum of its own. An inline checksum
// is as strong an anchor as a lock row, so it closes the second gap.
func (e *Engine) LockGap(pkg manifest.Package, info platform.Info, lock *lockfile.Lock) string {
	if !lockfile.Pinnable(pkg) {
		return ""
	}
	if _, ok := e.backends[pkg.Backend].(lockable); !ok {
		return ""
	}
	if ok, err := e.Applicable(pkg, info); err != nil || !ok {
		return ""
	}
	if lp, ok := lock.Package(pkg.Name); ok {
		if why := staleLockReason(pkg, lp); why != "" {
			return why
		}
	}
	osTok, archTok := releaseTokens(info)
	if _, ok := lock.Artifact(pkg.Name, osTok, archTok); ok || inlineChecksum(pkg, info) != "" {
		return ""
	}
	return fmt.Sprintf("no locked artifact for %s/%s", osTok, archTok)
}

// inlineChecksum is the checksum the manifest itself gives pkg on this host.
// Only the repo route reads the per-target checksums map (see resolveArtifact).
func inlineChecksum(pkg manifest.Package, info platform.Info) string {
	if pkg.Repo == "" {
		return pkg.SHA256
	}
	return offlineChecksum(pkg, info)
}
