package fsutil

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestXDGHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	custom := filepath.Join(t.TempDir(), "custom")

	cases := []struct {
		name     string
		env      string
		fn       func(string) string
		fallback string
	}{
		{"data", "XDG_DATA_HOME", XDGDataHome, filepath.Join(home, ".local", "share")},
		{"config", "XDG_CONFIG_HOME", XDGConfigHome, filepath.Join(home, ".config")},
		{"cache", "XDG_CACHE_HOME", XDGCacheHome, filepath.Join(home, ".cache")},
		{"state", "XDG_STATE_HOME", XDGStateHome, filepath.Join(home, ".local", "state")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.env, custom+string(filepath.Separator))
			if got := tc.fn(home); got != custom {
				t.Errorf("absolute env: got %q, want %q", got, custom)
			}

			t.Setenv(tc.env, "relative/path")
			if got := tc.fn(home); got != tc.fallback {
				t.Errorf("relative env: got %q, want %q", got, tc.fallback)
			}

			t.Setenv(tc.env, "")
			if got := tc.fn(home); got != tc.fallback {
				t.Errorf("empty env: got %q, want %q", got, tc.fallback)
			}
		})
	}
}

func TestUserXDGHome(t *testing.T) {
	home := t.TempDir()
	custom := t.TempDir()
	t.Setenv("HOME", home)

	cases := []struct {
		name     string
		env      string
		fn       func() (string, error)
		fallback string
	}{
		{"data", "XDG_DATA_HOME", UserXDGDataHome, filepath.Join(home, ".local", "share")},
		{"cache", "XDG_CACHE_HOME", UserXDGCacheHome, filepath.Join(home, ".cache")},
		{"state", "XDG_STATE_HOME", UserXDGStateHome, filepath.Join(home, ".local", "state")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.env, custom)
			got, err := tc.fn()
			if err != nil || got != custom {
				t.Fatalf("absolute env: got (%q, %v), want (%q, nil)", got, err, custom)
			}

			t.Setenv(tc.env, "relative/dir")
			got, err = tc.fn()
			if err != nil || got != tc.fallback {
				t.Fatalf("relative env: got (%q, %v), want (%q, nil)", got, err, tc.fallback)
			}

			t.Setenv(tc.env, "")
			got, err = tc.fn()
			if err != nil || got != tc.fallback {
				t.Fatalf("empty env: got (%q, %v), want (%q, nil)", got, err, tc.fallback)
			}
		})
	}
}

func TestXDGDataDirs(t *testing.T) {
	sep := string(filepath.ListSeparator)

	t.Setenv("XDG_DATA_DIRS", "")
	if got, want := XDGDataDirs(), []string{"/usr/local/share", "/usr/share"}; !slices.Equal(got, want) {
		t.Errorf("empty XDG_DATA_DIRS = %v, want %v", got, want)
	}

	t.Setenv("XDG_DATA_DIRS", "rel1"+sep+"./rel2")
	if got, want := XDGDataDirs(), []string{"/usr/local/share", "/usr/share"}; !slices.Equal(got, want) {
		t.Errorf("relative-only XDG_DATA_DIRS = %v, want %v", got, want)
	}

	t.Setenv("XDG_DATA_DIRS", "/opt/share/"+sep+"relative"+sep+"/var/share")
	if got, want := XDGDataDirs(), []string{"/opt/share", "/var/share"}; !slices.Equal(got, want) {
		t.Errorf("mixed XDG_DATA_DIRS = %v, want %v", got, want)
	}
}
