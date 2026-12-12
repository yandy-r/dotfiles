package omarchythemes

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/gitpin"
)

const hashA = "0123456789abcdef0123456789abcdef01234567"

const validList = `{
  "version": 1,
  "current": "eva-01",
  "themes": [
    {
      "name": "eva-01",
      "url": "https://github.com/ql1max/omarchy-eva-01",
      "commit": "` + hashA + `"
    },
    {
      "name": "tokyo-night",
      "builtin": true
    }
  ]
}
`

func TestParseList_RoundTrip(t *testing.T) {
	l, err := ParseList([]byte(validList), nil)
	if err != nil {
		t.Fatal(err)
	}
	if l.Current != "eva-01" || len(l.Themes) != 2 || !l.Themes[1].Builtin || l.Themes[1].Source() != "builtin" || l.Themes[0].Source() != "git" {
		t.Fatalf("parsed %+v", l)
	}
	data, err := l.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != validList {
		t.Errorf("Encode did not round-trip:\n%s", data)
	}
}

func TestEncode_EmptyListIsNotNull(t *testing.T) {
	data, err := List{Version: listVersion}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"themes": []`) || strings.Contains(string(data), "current") {
		t.Errorf("empty list encodes as %s", data)
	}
}

func TestParseList_Rejects(t *testing.T) {
	git := func(name, url, commit string) string {
		return `{"name":"` + name + `","url":"` + url + `","commit":"` + commit + `"}`
	}
	ok := git("eva-01", "https://github.com/a/b", hashA)
	doc := func(current string, themes ...string) string {
		cur := ""
		if current != "" {
			cur = `"current":"` + current + `",`
		}
		return `{"version":1,` + cur + `"themes":[` + strings.Join(themes, ",") + `]}`
	}
	tests := []struct {
		name, data, want string
	}{
		{"version", `{"version":2,"themes":[]}`, "unsupported version"},
		{"unknown field", `{"version":1,"themes":[],"extra":1}`, "unknown field"},
		{"unknown theme field", doc("", `{"name":"a","builtin":true,"x":1}`), "unknown field"},
		{"trailing data", `{"version":1,"themes":[]} {}`, "trailing data"},
		{"uppercase name", doc("", git("Eva", "https://github.com/a/b", hashA)), "invalid name"},
		{"dot name", doc("", git(".hidden", "https://github.com/a/b", hashA)), "invalid name"},
		{"slash name", doc("", git("a/b", "https://github.com/a/b", hashA)), "invalid name"},
		{"dash first", doc("", git("-a", "https://github.com/a/b", hashA)), "invalid name"},
		{"short hash", doc("", git("a", "https://github.com/a/b", "abc123")), "40-character"},
		{"uppercase hash", doc("", git("a", "https://github.com/a/b", strings.ToUpper(hashA))), "40-character"},
		{"ssh url", doc("", git("a", "git@github.com:a/b.git", hashA)), "https://"},
		{"credentials", doc("", git("a", "https://u:p@github.com/a/b", hashA)), "credentials"},
		{"builtin with url", doc("", `{"name":"nord","builtin":true,"url":"https://github.com/a/b"}`), "no url or commit"},
		{"builtin with commit", doc("", `{"name":"nord","builtin":true,"commit":"`+hashA+`"}`), "no url or commit"},
		{"duplicate", doc("", ok, ok), "duplicate theme name"},
		{"current not listed", doc("nord", ok), "not listed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseList([]byte(tt.data), nil)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}

func TestParseList_ErrorNamesTheThemeNotTheURL(t *testing.T) {
	data := `{"version":1,"themes":[{"name":"eva","url":"https://u:secret@h/a","commit":"` + hashA + `"}]}`
	_, err := ParseList([]byte(data), nil)
	if err == nil || !strings.Contains(err.Error(), `"eva"`) || strings.Contains(err.Error(), "secret") {
		t.Errorf("err = %v", err)
	}
}

func TestLoadList(t *testing.T) {
	dir := t.TempDir()
	l, exists, err := LoadList(filepath.Join(dir, "none.json"), nil)
	if err != nil || exists || l.Themes != nil {
		t.Fatalf("missing file: %+v %v %v", l, exists, err)
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, exists, err := LoadList(bad, nil); err == nil || !exists || !strings.Contains(err.Error(), bad) {
		t.Errorf("bad file: exists=%v err=%v", exists, err)
	}
}

// TestRepoList_Valid keeps the committed list readable by the production rules.
func TestRepoList_Valid(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	path := filepath.Join(filepath.Dir(file), "..", "..", "omarchy", "themes.json")
	if _, err := os.Stat(path); err != nil {
		t.Skip("no omarchy/themes.json yet")
	}
	if _, _, err := LoadList(path, gitpin.CheckURL); err != nil {
		t.Fatal(err)
	}
}
