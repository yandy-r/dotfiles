package backend

import (
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

func TestLockGap(t *testing.T) {
	const name = "tool"
	host := platform.Info{OS: platform.OSRedHat, Arch: platform.ArchX86_64, PkgMgr: platform.PkgMgrDNF}
	row := func(tag, os string) *lockfile.Lock {
		return &lockfile.Lock{Version: lockfile.Version, Packages: []lockfile.LockedPackage{{
			Name: name, Backend: "github-release", Tag: tag,
			Artifacts: []lockfile.Artifact{{OS: os, Arch: "amd64", SHA256: "abc"}},
		}}}
	}
	ghr := manifest.Package{Name: name, Backend: manifest.BackendGitHubRelease, Repo: "o/r", Tag: "v2"}
	inline := ghr
	inline.SHA256 = "abc"
	perTarget := ghr
	perTarget.Checksums = map[string]string{targetKey(host): "abc"}
	urlOnly := manifest.Package{
		Name: name, Backend: manifest.BackendAppArtifact, URL: "https://x.test/a", Class: manifest.ClassPinned,
		Checksums: perTarget.Checksums,
	}
	macOnly := ghr
	macOnly.OS = "macos"

	tests := []struct {
		name string
		pkg  manifest.Package
		lock *lockfile.Lock
		want string // substring; "" means no gap
	}{
		{"covered", ghr, row("v2", "redhat"), ""},
		{"other platform only", ghr, row("v2", "arch"), "no locked artifact for redhat/amd64"},
		{"not in the lock", ghr, &lockfile.Lock{Version: 1}, "no locked artifact"},
		{"nil lock", ghr, nil, "no locked artifact"},
		{"stale tag", ghr, row("v1", "redhat"), "locked at v1 but the manifest pins v2"},
		{"stale tag wins over inline checksum", inline, row("v1", "redhat"), "locked at v1"},
		{"inline checksum", inline, nil, ""},
		{"per-target checksum", perTarget, nil, ""},
		// The URL route verifies only sha256, never the per-target map.
		{"per-target checksum on a url", urlOnly, nil, "no locked artifact"},
		{"not for this host", macOnly, nil, ""},
		{"rolling script", manifest.Package{Name: name, Backend: manifest.BackendScriptURL, URL: "https://x.test/i.sh"}, nil, ""},
		{"pinned but not lockable", manifest.Package{Name: name, Backend: manifest.BackendCustomScript, Class: manifest.ClassPinned}, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := exectest.NewFake()
			got := Default(fake, nil, "", tt.lock).LockGap(tt.pkg, host, tt.lock)
			if (tt.want == "") != (got == "") || !strings.Contains(got, tt.want) {
				t.Errorf("LockGap() = %q, want %q", got, tt.want)
			}
			if calls := fake.CallsSnapshot(); len(calls) != 0 {
				t.Errorf("LockGap ran commands: %v", calls)
			}
		})
	}
}
