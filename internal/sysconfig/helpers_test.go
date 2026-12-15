package sysconfig

import (
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

func TestHostsNeedsUpdate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		host    string
		want    bool
	}{
		{name: "no 127.0.1.1 line", content: "127.0.0.1 localhost\n", host: "web01", want: true},
		{name: "wrong hostname", content: "127.0.0.1 localhost\n127.0.1.1 old\n", host: "web01", want: true},
		{name: "already correct", content: "127.0.0.1 localhost\n127.0.1.1 web01\n", host: "web01", want: false},
		{name: "tab separated correct", content: "127.0.1.1\tweb01\n", host: "web01", want: false},
		// YAN-1332: the Debian installer writes the FQDN first and the short
		// name as an alias; that line already carries the hostname.
		{name: "fqdn first short alias", content: "127.0.1.1\tweb01.example.lan web01\n", host: "web01", want: false},
		{name: "name only in comment", content: "127.0.1.1\told # web01\n", host: "web01", want: true},
		{name: "fqdn only no short alias", content: "127.0.1.1\tweb01.example.lan\n", host: "web01", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := hostsNeedsUpdate([]byte(tt.content), tt.host); got != tt.want {
				t.Errorf("hostsNeedsUpdate(%q, %q) = %v, want %v", tt.content, tt.host, got, tt.want)
			}
		})
	}
}

func TestRenderHosts_ReplacesNotDuplicates(t *testing.T) {
	t.Parallel()

	content := []byte("127.0.0.1\tlocalhost\n127.0.1.1\toldname\n::1\tlocalhost\n")
	got := string(renderHosts(content, "web01"))

	if strings.Count(got, "127.0.1.1") != 1 {
		t.Errorf("renderHosts duplicated 127.0.1.1:\n%s", got)
	}
	if !strings.Contains(got, "127.0.1.1\tweb01") {
		t.Errorf("renderHosts missing 127.0.1.1\\tweb01:\n%s", got)
	}
	if strings.Contains(got, "oldname") {
		t.Errorf("renderHosts left stale oldname:\n%s", got)
	}
	if !strings.Contains(got, "127.0.0.1\tlocalhost") {
		t.Errorf("renderHosts dropped 127.0.0.1 localhost:\n%s", got)
	}
	if !strings.Contains(got, "::1\tlocalhost") {
		t.Errorf("renderHosts dropped ::1 localhost:\n%s", got)
	}
}

// TestRenderHosts_PreservesFQDNAlias pins YAN-1332: a rewrite of the
// 127.0.1.1 line keeps the host's domain instead of collapsing the line to the
// bare short name, so `hostname -f` keeps resolving.
func TestRenderHosts_PreservesFQDNAlias(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		host    string
		want    string
	}{
		{
			name:    "renamed host keeps domain",
			content: "127.0.0.1\tlocalhost\n127.0.1.1\told.example.lan old\n",
			host:    "web01",
			want:    "127.0.0.1\tlocalhost\n127.0.1.1\tweb01.example.lan web01\n",
		},
		{
			name:    "fqdn without short alias gains it",
			content: "127.0.1.1\tweb01.example.lan\n",
			host:    "web01",
			want:    "127.0.1.1\tweb01.example.lan web01\n",
		},
		{
			name:    "short alias listed first",
			content: "127.0.1.1 old old.corp.example.com\n",
			host:    "web01",
			want:    "127.0.1.1\tweb01.corp.example.com web01\n",
		},
		{
			name:    "unrelated dotted alias is not a domain",
			content: "127.0.1.1\told other.example.lan\n",
			host:    "web01",
			want:    "127.0.1.1\tweb01\n",
		},
		{
			name:    "dotted name is written as given",
			content: "127.0.1.1\told.example.lan old\n",
			host:    "web01.other.lan",
			want:    "127.0.1.1\tweb01.other.lan\n",
		},
		{
			name:    "comment is not an alias",
			content: "127.0.1.1\told # old.example.lan\n",
			host:    "web01",
			want:    "127.0.1.1\tweb01\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := string(renderHosts([]byte(tt.content), tt.host)); got != tt.want {
				t.Errorf("renderHosts(%q, %q) =\n%q\nwant\n%q", tt.content, tt.host, got, tt.want)
			}
		})
	}
}

func TestRenderHosts_AppendsWhenAbsent(t *testing.T) {
	t.Parallel()

	content := []byte("127.0.0.1\tlocalhost\n")
	got := string(renderHosts(content, "web01"))

	if !strings.Contains(got, "127.0.0.1\tlocalhost") {
		t.Errorf("renderHosts dropped existing line:\n%s", got)
	}
	if !strings.HasSuffix(got, "127.0.1.1\tweb01\n") {
		t.Errorf("renderHosts did not append trailing 127.0.1.1 line:\n%q", got)
	}
}

func TestEtcShellsHasPath(t *testing.T) {
	t.Parallel()

	content := []byte("/bin/sh\n/bin/bash\n/usr/bin/zsh\n")
	if !etcShellsHasPath(content, "/usr/bin/zsh") {
		t.Error("etcShellsHasPath(/usr/bin/zsh) = false, want true")
	}
	if etcShellsHasPath(content, "/opt/homebrew/bin/zsh") {
		t.Error("etcShellsHasPath(/opt/homebrew/bin/zsh) = true, want false")
	}
}

func TestRenderEtcShells(t *testing.T) {
	t.Parallel()

	t.Run("appends when absent", func(t *testing.T) {
		t.Parallel()
		got := string(renderEtcShells([]byte("/bin/sh\n/bin/bash\n"), "/usr/bin/zsh"))
		if !strings.HasSuffix(got, "/usr/bin/zsh\n") {
			t.Errorf("renderEtcShells did not append path:\n%q", got)
		}
	})

	t.Run("unchanged when present", func(t *testing.T) {
		t.Parallel()
		content := []byte("/bin/sh\n/usr/bin/zsh\n")
		got := renderEtcShells(content, "/usr/bin/zsh")
		if string(got) != string(content) {
			t.Errorf("renderEtcShells modified content when path present: %q", got)
		}
	})
}

func TestResolveShellPath(t *testing.T) {
	t.Parallel()

	linux := platform.Info{OS: platform.OSDebian}
	mac := platform.Info{OS: platform.OSMacOS}

	t.Run("existing absolute path returned as-is", func(t *testing.T) {
		t.Parallel()
		fake := exectest.NewFake()
		fake.AddPath("/usr/bin/zsh", "/usr/bin/zsh")
		got := resolveShellPath(fake, "/usr/bin/zsh", linux)
		if got != "/usr/bin/zsh" {
			t.Errorf("resolveShellPath(abs) = %q, want /usr/bin/zsh", got)
		}
	})

	t.Run("nonexistent absolute path not blindly returned", func(t *testing.T) {
		t.Parallel()
		// The absolute path is NOT registered → LookPath fails → resolves to ""
		// (shell domain skipped) rather than being returned as a login shell
		// that would lock the user out.
		got := resolveShellPath(exectest.NewFake(), "/usr/bin/does-not-exist", linux)
		if got != "" {
			t.Errorf("resolveShellPath(missing abs) = %q, want empty (skip)", got)
		}
	})

	t.Run("bare name resolved via LookPath", func(t *testing.T) {
		t.Parallel()
		fake := exectest.NewFake()
		fake.AddPath("zsh", "/usr/bin/zsh")
		got := resolveShellPath(fake, "zsh", linux)
		if got != "/usr/bin/zsh" {
			t.Errorf("resolveShellPath(zsh) = %q, want /usr/bin/zsh", got)
		}
	})

	t.Run("linux candidate fallback", func(t *testing.T) {
		t.Parallel()
		fake := exectest.NewFake()
		fake.AddPath("/home/linuxbrew/.linuxbrew/bin/zsh", "/home/linuxbrew/.linuxbrew/bin/zsh")
		got := resolveShellPath(fake, "zsh", linux)
		if got != "/home/linuxbrew/.linuxbrew/bin/zsh" {
			t.Errorf("resolveShellPath(zsh) = %q, want linuxbrew candidate", got)
		}
	})

	t.Run("macos candidate fallback", func(t *testing.T) {
		t.Parallel()
		fake := exectest.NewFake()
		fake.AddPath("/opt/homebrew/bin/zsh", "/opt/homebrew/bin/zsh")
		got := resolveShellPath(fake, "zsh", mac)
		if got != "/opt/homebrew/bin/zsh" {
			t.Errorf("resolveShellPath(zsh) = %q, want homebrew candidate", got)
		}
	})

	t.Run("not found returns empty", func(t *testing.T) {
		t.Parallel()
		got := resolveShellPath(exectest.NewFake(), "fish", linux)
		if got != "" {
			t.Errorf("resolveShellPath(fish) = %q, want empty", got)
		}
	})
}

func TestNormalizeLocale(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want string
	}{
		{in: "en_US.UTF-8", want: "en_us.utf8"},
		{in: "en_us.utf8", want: "en_us.utf8"},
		{in: "  C.UTF-8  ", want: "c.utf8"},
		{in: "POSIX", want: "posix"},
	}
	for _, tt := range tests {
		if got := normalizeLocale(tt.in); got != tt.want {
			t.Errorf("normalizeLocale(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestLocaleAvailable_NormalizedMatch(t *testing.T) {
	t.Parallel()

	avail := []byte("C\nC.UTF-8\nen_us.utf8\nPOSIX\n")
	if !localeAvailable(avail, "en_US.UTF-8") {
		t.Error("localeAvailable(en_US.UTF-8) = false, want true (utf-8 == utf8, case-insensitive)")
	}
	if localeAvailable(avail, "de_DE.UTF-8") {
		t.Error("localeAvailable(de_DE.UTF-8) = true, want false")
	}
}

func TestResolveLocale_FallbackPrecedence(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		requested string
		avail     string
		want      string
	}{
		{name: "requested available", requested: "en_GB.UTF-8", avail: "en_GB.UTF-8\nC\n", want: "en_GB.UTF-8"},
		{name: "fall to en_US", requested: "de_DE.UTF-8", avail: "en_US.UTF-8\nC.UTF-8\nC\n", want: "en_US.UTF-8"},
		{name: "fall to C.UTF-8", requested: "de_DE.UTF-8", avail: "C\nC.UTF-8\nPOSIX\n", want: "C.UTF-8"},
		{name: "fall to C when nothing else", requested: "de_DE.UTF-8", avail: "POSIX\n", want: "C"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := resolveLocale(tt.requested, []byte(tt.avail)); got != tt.want {
				t.Errorf("resolveLocale(%q) = %q, want %q", tt.requested, got, tt.want)
			}
		})
	}
}

func TestIsBuiltinLocale(t *testing.T) {
	t.Parallel()

	for _, s := range []string{"C", "C.UTF-8", "POSIX", "c.utf8"} {
		if !isBuiltinLocale(s) {
			t.Errorf("isBuiltinLocale(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"en_US.UTF-8", "de_DE.UTF-8"} {
		if isBuiltinLocale(s) {
			t.Errorf("isBuiltinLocale(%q) = true, want false", s)
		}
	}
}

func TestUncommentLocaleGen(t *testing.T) {
	t.Parallel()

	t.Run("uncomments the target line", func(t *testing.T) {
		t.Parallel()
		content := []byte("#en_US.UTF-8 UTF-8\n#de_DE.UTF-8 UTF-8\n")
		got, changed := uncommentLocaleGen(content, "en_US.UTF-8")
		if !changed {
			t.Fatal("uncommentLocaleGen changed = false, want true")
		}
		s := string(got)
		if !strings.Contains(s, "\nen_US.UTF-8 UTF-8") && !strings.HasPrefix(s, "en_US.UTF-8 UTF-8") {
			t.Errorf("uncommentLocaleGen did not uncomment target:\n%s", s)
		}
		if !strings.Contains(s, "#de_DE.UTF-8 UTF-8") {
			t.Errorf("uncommentLocaleGen touched an unrelated line:\n%s", s)
		}
	})

	t.Run("no change when already uncommented", func(t *testing.T) {
		t.Parallel()
		content := []byte("en_US.UTF-8 UTF-8\n")
		_, changed := uncommentLocaleGen(content, "en_US.UTF-8")
		if changed {
			t.Error("uncommentLocaleGen changed = true, want false (already uncommented)")
		}
	})

	// YAN-1333: Arch's stock header lists examples as "#  en_US.UTF-8 UTF-8"
	// (hash, two spaces); only the real "#en_US.UTF-8 UTF-8" entry may change.
	t.Run("arch header examples stay commented", func(t *testing.T) {
		t.Parallel()
		content := []byte("# Configuration file for locale-gen\n" +
			"#\n" +
			"#  Examples:\n" +
			"#  en_US ISO-8859-1\n" +
			"#  en_US.UTF-8 UTF-8\n" +
			"#  de_DE ISO-8859-1\n" +
			"#\n" +
			"#de_DE.UTF-8 UTF-8\n" +
			"#en_US ISO-8859-1\n" +
			"#en_US.UTF-8 UTF-8\n")
		want := strings.Replace(string(content), "\n#en_US.UTF-8 UTF-8\n", "\nen_US.UTF-8 UTF-8\n", 1)
		got, changed := uncommentLocaleGen(content, "en_US.UTF-8")
		if !changed {
			t.Fatal("uncommentLocaleGen changed = false, want true")
		}
		if string(got) != want {
			t.Errorf("uncommentLocaleGen =\n%s\nwant\n%s", got, want)
		}
	})

	t.Run("debian single-space entry is uncommented", func(t *testing.T) {
		t.Parallel()
		content := []byte("# This file lists locales that you wish to have built.\n" +
			"# de_DE.UTF-8 UTF-8\n" +
			"# en_US.UTF-8 UTF-8\n")
		want := "# This file lists locales that you wish to have built.\n" +
			"# de_DE.UTF-8 UTF-8\n" +
			"en_US.UTF-8 UTF-8\n"
		got, changed := uncommentLocaleGen(content, "en_US.UTF-8")
		if !changed {
			t.Fatal("uncommentLocaleGen changed = false, want true")
		}
		if string(got) != want {
			t.Errorf("uncommentLocaleGen =\n%s\nwant\n%s", got, want)
		}
	})

	t.Run("prefers the unspaced entry and uncomments only one", func(t *testing.T) {
		t.Parallel()
		content := []byte("# en_US.UTF-8 UTF-8\n#en_US.UTF-8 UTF-8\n#en_US.UTF-8 UTF-8\n")
		want := "# en_US.UTF-8 UTF-8\nen_US.UTF-8 UTF-8\n#en_US.UTF-8 UTF-8\n"
		got, changed := uncommentLocaleGen(content, "en_US.UTF-8")
		if !changed {
			t.Fatal("uncommentLocaleGen changed = false, want true")
		}
		if string(got) != want {
			t.Errorf("uncommentLocaleGen =\n%s\nwant\n%s", got, want)
		}
	})

	t.Run("no change when an active entry already exists", func(t *testing.T) {
		t.Parallel()
		content := []byte("#en_US.UTF-8 UTF-8\nen_US.UTF-8 UTF-8\n")
		got, changed := uncommentLocaleGen(content, "en_US.UTF-8")
		if changed || string(got) != string(content) {
			t.Errorf("uncommentLocaleGen changed = %v, want false and unchanged content", changed)
		}
	})

	t.Run("no change when only header examples match", func(t *testing.T) {
		t.Parallel()
		content := []byte("#  Examples:\n#  en_US.UTF-8 UTF-8\n##en_US.UTF-8 UTF-8\n#\ten_US.UTF-8 UTF-8\n")
		got, changed := uncommentLocaleGen(content, "en_US.UTF-8")
		if changed || string(got) != string(content) {
			t.Errorf("uncommentLocaleGen changed = %v, want false and unchanged content:\n%s", changed, got)
		}
	})
}
