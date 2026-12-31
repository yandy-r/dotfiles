package backend

import (
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// A lock row is keyed by package name only. resolveArtifactLocked must honor it
// only while its backend, tag and URL still describe the manifest package;
// otherwise a tag bump or an overlay would install the lock's old (or a hybrid)
// artifact.
func TestResolveArtifactLocked_StaleRow(t *testing.T) {
	info := platform.Info{OS: platform.OSRedHat, Arch: platform.ArchX86_64}
	osTok, archTok := releaseTokens(info)
	lockedSHA := strings.Repeat("a", 64)
	manifestSHA := strings.Repeat("b", 64)

	repoLock := lockfile.LockedPackage{
		Name: "tool", Backend: string(manifest.BackendPkgURL), Tag: "v0.64.1",
		Artifacts: []lockfile.Artifact{{OS: osTok, Arch: archTok, Asset: "tool_0.64.1.rpm", SHA256: lockedSHA}},
	}
	urlLock := lockfile.LockedPackage{
		Name: "tool", Backend: string(manifest.BackendPkgURL), URL: "https://vendor.example/tool-1.rpm",
		Artifacts: []lockfile.Artifact{{SHA256: lockedSHA}},
	}
	repoPkg := manifest.Package{
		Name: "tool", Backend: manifest.BackendPkgURL, Repo: "myfork/tool", Tag: "v0.70.0",
		Asset: "tool_0.70.0.rpm", SHA256: manifestSHA,
	}
	urlPkg := manifest.Package{
		Name: "tool", Backend: manifest.BackendPkgURL, URL: "https://vendor.example/tool-2.rpm", SHA256: manifestSHA,
	}

	tests := []struct {
		name    string
		pkg     manifest.Package
		lp      lockfile.LockedPackage
		wantErr string
		wantURL string
		wantSHA string
	}{
		{
			name:    "tag bump on a pinned package fails closed",
			pkg:     repoPkg,
			lp:      repoLock,
			wantErr: "locked at v0.64.1 but the manifest pins v0.70.0; run `dotf lock`",
		},
		{
			name: "tag bump on a pinned package locked only for another platform still fails closed",
			pkg:  repoPkg,
			lp: lockfile.LockedPackage{
				Name: "tool", Backend: string(manifest.BackendPkgURL), Tag: "v0.64.1",
				Artifacts: []lockfile.Artifact{{OS: "darwin", Arch: "arm64", Asset: "tool_0.64.1.rpm", SHA256: lockedSHA}},
			},
			wantErr: "locked at v0.64.1 but the manifest pins v0.70.0; run `dotf lock`",
		},
		{
			name:    "tag bump on an unpinned package follows the manifest",
			pkg:     withClass(repoPkg, manifest.ClassRolling),
			lp:      repoLock,
			wantURL: "https://github.com/myfork/tool/releases/download/v0.70.0/tool_0.70.0.rpm",
			wantSHA: manifestSHA,
		},
		{
			name:    "moved URL on a pinned package fails closed",
			pkg:     urlPkg,
			lp:      urlLock,
			wantErr: "locked for https://vendor.example/tool-1.rpm but the manifest uses https://vendor.example/tool-2.rpm",
		},
		{
			name:    "backend change on a pinned package fails closed",
			pkg:     withBackend(urlPkg, manifest.BackendAppArtifact),
			lp:      withURL(urlLock, urlPkg.URL),
			wantErr: "locked for backend pkg-url but the manifest uses app-artifact",
		},
		{
			name:    "matching tag uses the lock",
			pkg:     withTag(repoPkg, "v0.64.1"),
			lp:      repoLock,
			wantURL: "https://github.com/myfork/tool/releases/download/v0.64.1/tool_0.64.1.rpm",
			wantSHA: lockedSHA,
		},
		{
			name:    "matching URL uses the lock",
			pkg:     urlPkg,
			lp:      withURL(urlLock, urlPkg.URL),
			wantURL: urlPkg.URL,
			wantSHA: lockedSHA,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lock := &lockfile.Lock{Version: lockfile.Version, Packages: []lockfile.LockedPackage{tt.lp}}
			a, err := resolveArtifactLocked(tt.pkg, info, []string{".rpm"}, lock)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("error = %v", err)
			}
			if a.URL != tt.wantURL || a.SHA256 != tt.wantSHA {
				t.Errorf("artifact = {URL: %q, SHA256: %q}, want {%q, %q}", a.URL, a.SHA256, tt.wantURL, tt.wantSHA)
			}
		})
	}
}

func withClass(p manifest.Package, c manifest.Class) manifest.Package { p.Class = c; return p }

func withBackend(p manifest.Package, b manifest.Backend) manifest.Package { p.Backend = b; return p }

func withTag(p manifest.Package, tag string) manifest.Package { p.Tag = tag; return p }

func withURL(lp lockfile.LockedPackage, u string) lockfile.LockedPackage { lp.URL = u; return lp }
