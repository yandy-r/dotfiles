package backend

import (
	"testing"

	"github.com/yandy-r/dotfiles/internal/lockfile"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// jsonFieldPkg is a pinned release-API package: url is a JSON endpoint whose
// download_url field names the real artifact (YAN-1412).
func jsonFieldPkg(sha string) manifest.Package {
	return manifest.Package{
		Name:         "app",
		Backend:      manifest.BackendPkgURL,
		URL:          "https://example.com/api/latest?platform=linux",
		URLJSONField: "download_url",
		SHA256:       sha,
	}
}

func stubReleaseAPI(t *testing.T, artifactBody []byte) {
	t.Helper()
	fakeHTTPGet(t, map[string][]byte{
		"/api/latest?platform=linux": []byte(`{"download_url":"https://downloads.example.com/app-1.2.3.rpm"}`),
		"/app-1.2.3.rpm":             artifactBody,
	})
}

func TestResolveArtifact_URLJSONFieldCarriesInlineSHA(t *testing.T) {
	stubReleaseAPI(t, nil)
	sha := sha256Hex([]byte("pinned"))

	a, err := resolveArtifact(jsonFieldPkg(sha), platform.Info{}, nil)
	if err != nil {
		t.Fatalf("resolveArtifact() error = %v", err)
	}
	if a.URL != "https://downloads.example.com/app-1.2.3.rpm" || a.Asset != "app-1.2.3.rpm" {
		t.Errorf("artifact = %+v, want the resolved download_url", a)
	}
	if a.SHA256 != sha {
		t.Errorf("SHA256 = %q, want inline pin %q", a.SHA256, sha)
	}
}

func TestResolveArtifactLocked_URLJSONFieldReResolvesAPI(t *testing.T) {
	stubReleaseAPI(t, nil)
	lockedSHA := sha256Hex([]byte("locked"))
	pkg := jsonFieldPkg("")
	lock := &lockfile.Lock{
		Version: lockfile.Version,
		Packages: []lockfile.LockedPackage{{
			Name: pkg.Name, Backend: string(pkg.Backend), URL: pkg.URL,
			Artifacts: []lockfile.Artifact{{SHA256: lockedSHA}},
		}},
	}

	a, err := resolveArtifactLocked(pkg, platform.Info{}, nil, lock)
	if err != nil {
		t.Fatalf("resolveArtifactLocked() error = %v", err)
	}
	if a.URL != "https://downloads.example.com/app-1.2.3.rpm" {
		t.Errorf("URL = %q, want the artifact from the API, not the API endpoint", a.URL)
	}
	if a.SHA256 != lockedSHA {
		t.Errorf("SHA256 = %q, want locked %q", a.SHA256, lockedSHA)
	}
}

func TestLockArtifact_URLJSONFieldHashesResolvedArtifact(t *testing.T) {
	body := []byte("rpm-bytes")
	stubReleaseAPI(t, body)

	got, err := lockArtifact(jsonFieldPkg(""), platform.Info{}, nil)
	if err != nil {
		t.Fatalf("lockArtifact() error = %v", err)
	}
	if want := sha256Hex(body); got.SHA256 != want {
		t.Errorf("SHA256 = %q, want hash of the artifact %q", got.SHA256, want)
	}
}
