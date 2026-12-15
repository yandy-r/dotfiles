package manifest_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

// TestValidate_URLJSONField pins url_json_field to the routes that read it:
// the url route of app-artifact and pkg-url (YAN-1412).
func TestValidate_URLJSONField(t *testing.T) {
	t.Parallel()

	const pkgURL = `
name = "tool"
backend = "pkg-url"
pkg_name = "tool"
format = "rpm"
gpg_key_url = "https://example.com/key.gpg"
gpg_fingerprint = "60E84ED21B4DB0D4F69D3BB12853479C5FE4F798"
url_json_field = "download_url"
`
	sha := `sha256 = "` + strings.Repeat("a", 64) + `"`

	tests := []struct {
		name    string
		pkg     string
		wantErr string
	}{
		{"pkg-url rolling url route accepted", pkgURL + `url = "https://example.com/api/latest"` + "\nclass = \"rolling\"", ""},
		{"pkg-url pinned url route accepted", pkgURL + `url = "https://example.com/api/latest"` + "\n" + sha, ""},
		{"app-artifact url route accepted", `
name = "tool"
backend = "app-artifact"
url = "https://example.com/api/latest"
url_json_field = "download_url"
class = "rolling"
app = { icon = "https://example.com/tool.png" }`, ""},
		{"repo route rejected", `
name = "tool"
backend = "app-artifact"
repo = "o/tool"
class = "rolling"
asset = "tool-*.AppImage"
url_json_field = "download_url"
app = { icon = "https://example.com/tool.png" }`, "url_json_field requires the url route"},
		{"other backend rejected", `
name = "tool"
backend = "script-url"
url = "https://example.com/install.sh"
url_json_field = "download_url"`, "url_json_field is only valid for the app-artifact and pkg-url backends"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := manifest.Parse(strings.NewReader("[[package]]" + tt.pkg + "\n"))
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Parse() error = %v, want nil", err)
				}
				return
			}
			var valErr *manifest.ValidationError
			if !errors.As(err, &valErr) {
				t.Fatalf("Parse() error = %v, want *manifest.ValidationError", err)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Parse() error = %q, want substring %q", err.Error(), tt.wantErr)
			}
		})
	}
}
