package omarchyplugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const hashA = "0123456789abcdef0123456789abcdef01234567"
const hashB = "89abcdef0123456789abcdef0123456789abcdef"

// validList is the spec's example plus a disabled plugin, with real-length hashes.
const validList = `{
  "version": 1,
  "plugins": [
    {
      "id": "jankeesvw.notification-center",
      "url": "https://github.com/jankeesvw/omarchy-notification-center.git",
      "commit": "` + hashA + `",
      "enabled": true,
      "section": "right",
      "after": "omarchy.tray"
    },
    {
      "id": "yandy.hardware-panel",
      "url": "https://github.com/yandy-r/omarchy-hardware-panel.git",
      "commit": "` + hashB + `",
      "enabled": false
    }
  ]
}
`

func TestParseList_RoundTrip(t *testing.T) {
	l, err := ParseList([]byte(validList), CheckURL)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Plugins) != 2 || l.Plugins[0].After != "omarchy.tray" || l.Plugins[1].Enabled {
		t.Fatalf("parsed %+v", l)
	}
	got, err := l.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != validList {
		t.Errorf("round trip:\n got %q\nwant %q", got, validList)
	}
}

func TestEncode_EmptyListIsNotNull(t *testing.T) {
	got, err := List{Version: 1}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"version\": 1,\n  \"plugins\": []\n}\n"
	if string(got) != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if _, err := ParseList(got, CheckURL); err != nil {
		t.Errorf("an empty list must parse back: %v", err)
	}
}

func TestParseList_Rejects(t *testing.T) {
	// A single plugin so each case changes exactly one thing.
	base := func(fields string) string {
		return `{"version": 1, "plugins": [{"id": "a.b", "url": "https://github.com/a/b.git", "commit": "` +
			hashA + `", "enabled": true` + fields + `}]}`
	}
	swap := func(s, old, repl string) string {
		if !strings.Contains(s, old) {
			t.Fatalf("fixture lost %q", old)
		}
		return strings.Replace(s, old, repl, 1)
	}
	second := `{"id": "a.b", "url": "https://github.com/a/c.git", "commit": "` + hashB + `", "enabled": true}`

	cases := []struct {
		name string
		doc  string
		want string
	}{
		{"version", swap(base(""), `"version": 1`, `"version": 2`), "version"},
		{"unknown field", base(`, "branch": "main"`), "branch"},
		{"trailing data", base("") + ` {}`, "trailing"},
		{"duplicate id", swap(base(""), `}]}`, `}, `+second+`]}`), "duplicate"},
		{"reserved id", swap(base(""), `"a.b"`, `"omarchy.clock"`), "reserved"},
		{"traversal id", swap(base(""), `"a.b"`, `"../x"`), "id"},
		{"dotdot id", swap(base(""), `"a.b"`, `"a..b"`), "id"},
		{"empty id", swap(base(""), `"a.b"`, `""`), "id"},
		{"short commit", swap(base(""), hashA, "717221b"), "commit"},
		{"uppercase commit", swap(base(""), hashA, strings.ToUpper(hashA)), "commit"},
		{"unknown section", base(`, "section": "middle"`), "section"},
		{"after without section", base(`, "after": "omarchy.tray"`), "section"},
		{"after is a flag", base(`, "section": "right", "after": "--index"`), "after"},
		{"section on disabled", swap(base(`, "section": "right"`), `"enabled": true`, `"enabled": false`), "enabled"},
	}
	// The unmodified fixture must be valid, or every case above proves nothing.
	if _, err := ParseList([]byte(base(`, "section": "right", "after": "omarchy.tray"`)), CheckURL); err != nil {
		t.Fatalf("base fixture is invalid: %v", err)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseList([]byte(tc.doc), CheckURL)
			if err == nil {
				t.Fatalf("accepted:\n%s", tc.doc)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

func TestParseList_ErrorNamesThePlugin(t *testing.T) {
	doc := `{"version": 1, "plugins": [{"id": "x.y", "url": "https://github.com/a/b.git", "commit": "abc", "enabled": true}]}`
	_, err := ParseList([]byte(doc), CheckURL)
	if err == nil || !strings.Contains(err.Error(), "x.y") {
		t.Errorf("error %v should name plugin x.y", err)
	}
}

func TestParseList_UsesTheURLCheck(t *testing.T) {
	doc := `{"version": 1, "plugins": [{"id": "x.y", "url": "file:///tmp/repo", "commit": "` + hashA + `", "enabled": true}]}`
	if _, err := ParseList([]byte(doc), CheckURL); err == nil || !strings.Contains(err.Error(), "x.y") {
		t.Errorf("CheckURL should reject a file URL naming the plugin, got %v", err)
	}
	if _, err := ParseList([]byte(doc), func(string) error { return nil }); err != nil {
		t.Errorf("a permissive check should accept it: %v", err)
	}
}

func TestParseList_AcceptsEveryBarSection(t *testing.T) {
	for _, s := range Sections {
		doc := `{"version": 1, "plugins": [{"id": "a.b", "url": "https://github.com/a/b.git", "commit": "` +
			hashA + `", "enabled": true, "section": "` + s + `"}]}`
		if _, err := ParseList([]byte(doc), CheckURL); err != nil {
			t.Errorf("section %q: %v", s, err)
		}
	}
}

func TestCheckURL(t *testing.T) {
	if err := CheckURL("https://github.com/a/b.git"); err != nil {
		t.Errorf("a plain https URL must pass: %v", err)
	}
	for _, raw := range []string{
		"http://github.com/a/b.git",
		"git@github.com:a/b.git",
		"ext::sh -c x",
		"--upload-pack=x",
		"https://",
		"https://github.com/a b",
		"",
	} {
		if err := CheckURL(raw); err == nil {
			t.Errorf("CheckURL(%q) accepted it", raw)
		}
	}
	for _, raw := range []string{"https://user:tok@github.com/a/b", "https://tok@github.com/a/b"} {
		err := CheckURL(raw)
		if err == nil {
			t.Fatalf("CheckURL(%q) accepted credentials", raw)
		}
		if strings.Contains(err.Error(), "tok") {
			t.Errorf("the credentials error leaks the secret: %q", err)
		}
	}
}

func TestLoadList(t *testing.T) {
	dir := t.TempDir()

	if _, exists, err := LoadList(filepath.Join(dir, "missing.json"), CheckURL); err != nil || exists {
		t.Errorf("missing file: exists %v, err %v; want false, nil", exists, err)
	}

	path := filepath.Join(dir, "plugins.json")
	if err := os.WriteFile(path, []byte(validList), 0o644); err != nil {
		t.Fatal(err)
	}
	l, exists, err := LoadList(path, CheckURL)
	if err != nil || !exists || len(l.Plugins) != 2 {
		t.Fatalf("LoadList = %+v, %v, %v", l, exists, err)
	}

	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"version": 3, "plugins": []}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, exists, err = LoadList(bad, CheckURL)
	if err == nil || !exists {
		t.Fatalf("a malformed file must be exists=true with an error, got exists %v, err %v", exists, err)
	}
	if !strings.Contains(err.Error(), bad) {
		t.Errorf("error %q should name the file", err)
	}

	// A directory where the file should be is a read error, not "missing".
	if _, _, err := LoadList(dir, CheckURL); err == nil {
		t.Error("a directory must not load as a list")
	}
}

// TestRepoList_Valid guards the committed list: a hand edit that apply would
// refuse fails here instead of on the next host.
func TestRepoList_Valid(t *testing.T) {
	l, exists, err := LoadList(filepath.Join("..", "..", "omarchy", "plugins.json"), CheckURL)
	if err != nil || !exists {
		t.Fatalf("LoadList(omarchy/plugins.json) exists=%t err=%v", exists, err)
	}
	if len(l.Plugins) == 0 {
		t.Error("omarchy/plugins.json lists no plugins")
	}
}
