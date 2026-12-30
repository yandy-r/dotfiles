package t3config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/symlink"
)

// liveSettings is a real settings.json with secrets and IDs replaced.
const liveSettings = `{
  "futureKey": true,
  "defaultAutoPull": true,
  "automaticGitFetchInterval": 15000,
  "projectSettingsFolded": true,
  "guestSharingEnabled": true,
  "deviceHosts": ["host-a"],
  "backgroundActivity": {"schemaVersion": 1, "profile": "performance", "overrides": {}},
  "storageCleanup": {"worktreeAfterDays": 8, "worktreeOnMerge": true},
  "mcpServers": {"x": {"env": {"K": "v"}}},
  "textGenerators": {
    "gen": {"kind": "openaiCompatible", "baseUrl": "https://llm.example/v1", "apiKey": "••••••"},
    "broken": {"label": "no kind"}
  },
  "providerInstances": {
    "claude": {"driver": "claudeAgent", "enabled": true, "config": {"homePath": "~/.config/claude", "launchArgs": "--x", "binaryPath": "/opt/claude"}},
    "codex": {"driver": "codex", "config": {"homePath": "/home/me/.codex", "novel": 1}},
    "glm": {"driver": "acpRegistry", "environment": [{"name": "Z_AI_API_KEY", "value": "", "sensitive": true, "valueRedacted": true}]},
    "partial": {"displayName": "no driver"}
  }
}`

func server() FileSpec { return DefaultFiles()[0] }
func client() FileSpec { return DefaultFiles()[1] }

func mustDecode(t *testing.T, s string) map[string]any {
	t.Helper()
	doc, err := Decode([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func names(entries []Entry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, Name(e.Path))
	}
	return out
}

func TestExtract_ServerFixture(t *testing.T) {
	got := Extract(server(), mustDecode(t, liveSettings))
	want := []string{
		"automaticGitFetchInterval", "backgroundActivity", "defaultAutoPull",
		"providerInstances.claude.config.homePath", "providerInstances.claude.driver",
		"providerInstances.claude.enabled", "providerInstances.codex.driver",
		"providerInstances.glm.driver", "storageCleanup.worktreeAfterDays",
		"storageCleanup.worktreeOnMerge", "textGenerators.gen.baseUrl", "textGenerators.gen.kind",
	}
	if !reflect.DeepEqual(names(got.Portable), want) {
		t.Errorf("portable = %v\nwant %v", names(got.Portable), want)
	}
	if w := []string{"futureKey", "providerInstances.codex.config.novel"}; !reflect.DeepEqual(got.Unmanaged, w) {
		t.Errorf("unmanaged = %v, want %v", got.Unmanaged, w)
	}
	if w := []string{"providerInstances.codex.config.homePath", "providerInstances.partial.displayName", "textGenerators.broken.label"}; !reflect.DeepEqual(got.Rejected, w) {
		t.Errorf("rejected = %v, want %v", got.Rejected, w)
	}
}

func TestExtract_ClientStripsMachineState(t *testing.T) {
	got := Extract(client(), mustDecode(t, `{
		"fontSizeCode": 13, "voiceMicrophone": "dev", "voiceMicrophones": [{"kind": "device", "deviceId": "d"}],
		"loadBalancingWeights": {"0e8dfa1c-2b7e-4c3e-9a51-0a4f8f1f2b3c": 5}, "onboardingCompletedAt": "2026-01-01",
		"browserProfiles": [], "browserDefaultProfileId": "p", "browserCustomSearchUrl": "https://kagi.com/search?token=x&q=%s",
		"favorites": [{"provider": "codex", "model": "m"}]}`))
	if want := []string{"favorites", "fontSizeCode"}; !reflect.DeepEqual(names(got.Portable), want) {
		t.Errorf("portable = %v, want %v", names(got.Portable), want)
	}
	if got.Unmanaged != nil {
		t.Errorf("unmanaged = %v", got.Unmanaged)
	}
}

func TestExtract_ValueGuards(t *testing.T) {
	for _, value := range []string{
		`"••••••"`, `{"apiKey": "x"}`, `{"a": {"valueRedacted": true}}`, `[{"client_secret": "x"}]`,
		`"0e8dfa1c-2b7e-4c3e-9a51-0a4f8f1f2b3c"`, `{"0e8dfa1c-2b7e-4c3e-9a51-0a4f8f1f2b3c": 1}`,
		`"sk-` + strings.Repeat("a", 24) + `"`, `"use ghp_` + strings.Repeat("a", 30) + `"`,
		`"file:///home/me/x"`, `"(/Users/me/x)"`, `"a,/home/me"`, `"/mnt/c/Users/me"`, `"C:/Users/me"`,
		`"C:\\\\Users\\\\me"`, `"/var/home/me"`, `"glpat-` + strings.Repeat("a", 20) + `"`,
		`"xoxs-` + strings.Repeat("a", 12) + `"`, `"-----BEGIN ` + `FAKE PRIVATE KEY-----"`,
		`{"/home/me": 1}`, `{"sk-` + strings.Repeat("a", 24) + `": 1}`, `"https://user:pw@host/x"`, `"/home/me/x"`, `"see /Users/me/x"`,
	} {
		got := Extract(server(), mustDecode(t, `{"reviewGuideInstructions": `+value+`}`))
		if len(got.Portable) != 0 || len(got.Rejected) != 1 {
			t.Errorf("%s: portable=%v rejected=%v", value, names(got.Portable), got.Rejected)
		}
	}
	for _, value := range []string{`"~/x"`, `"https://example.com/a"`, `null`, `1.50`, `{"inputCostPerMillionTokens": 1}`} {
		if got := Extract(server(), mustDecode(t, `{"reviewGuideInstructions": `+value+`}`)); len(got.Portable) != 1 {
			t.Errorf("%s was rejected", value)
		}
	}
}

func TestExtract_BaseURLMustBePublic(t *testing.T) {
	for url, ok := range map[string]bool{
		"https://llm.example/v1": true, "http://api.example.com:8080": true,
		"http://localhost:11434": false, "http://10.0.0.5:11434": false, "http://[::1]/": false,
		"https://llm.corp.internal": false, "http://nas.local": false, "https://box.tail1.ts.net": false,
		"http://nas": false, "https://llm.example/v1?api_key=abc": false, "https://llm.example/#k": false,
		"ftp://llm.example": false, "": false,
	} {
		got := Extract(server(), mustDecode(t, `{"textGenerators":{"g":{"kind":"k","baseUrl":"`+url+`"}}}`))
		if (len(got.Portable) == 2) != ok {
			t.Errorf("%q: portable = %v, want ok=%v", url, names(got.Portable), ok)
		}
	}
}

func TestName_IsOneUnambiguousToken(t *testing.T) {
	if got, want := Name([]string{"m", "gpt-5.1:a,b=c%\n"}), "m.gpt-5%2E1%3Aa%2Cb%3Dc%25%0A"; got != want {
		t.Errorf("Name = %q, want %q", got, want)
	}
}

// overlap reports whether one path can match a and, as a prefix, b.
func overlap(a, b []string) bool {
	for i := range a {
		if a[i] != b[i] && a[i] != "*" && b[i] != "*" {
			return false
		}
	}
	return true
}

// A path classified twice would make the outcome depend on rule order.
func TestTable_NoDuplicateOrShadowedRules(t *testing.T) {
	for _, spec := range DefaultFiles() {
		for i, a := range spec.Rules {
			for j, b := range spec.Rules {
				if i != j && len(a.Path) <= len(b.Path) && overlap(a.Path, b.Path) {
					t.Errorf("%s: rule %v covers rule %v", spec.Path, a.Path, b.Path)
				}
			}
		}
	}
}

func TestDecode_Rejects(t *testing.T) {
	for _, s := range []string{"", "[]", "null", `{"a":1} x`, `{"a":1}{}`, `{"a":`} {
		if _, err := Decode([]byte(s)); err == nil {
			t.Errorf("Decode(%q) accepted", s)
		}
	}
}

func TestEncode_SortedStableExact(t *testing.T) {
	out, err := Encode(mustDecode(t, `{"b":1.50,"a":"<&>"}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"a\": \"<&>\",\n  \"b\": 1.50\n}\n"; string(out) != want {
		t.Errorf("Encode = %q, want %q", out, want)
	}
}

func TestMerge(t *testing.T) {
	cases := []struct {
		name, repo, live, want string
		changes                int
	}{
		{"live-only and local keys survive", `{"defaultAutoPull":true}`,
			`{"deviceHosts":["h"],"unknown":1,"branchNamePrefix":"x"}`,
			`{"branchNamePrefix":"x","defaultAutoPull":true,"deviceHosts":["h"],"unknown":1}`, 1},
		{"atomic value is replaced, not deep-merged", `{"backgroundActivity":{"profile":"balanced"}}`,
			`{"backgroundActivity":{"profile":"custom","overrides":{"a":1}}}`,
			`{"backgroundActivity":{"profile":"balanced"}}`, 1},
		{"a secret beside a portable value survives",
			`{"providerInstances":{"g":{"driver":"acp","enabled":false}}}`,
			`{"providerInstances":{"g":{"driver":"acp","enabled":true,"environment":[{"name":"K"}]}}}`,
			`{"providerInstances":{"g":{"driver":"acp","enabled":false,"environment":[{"name":"K"}]}}}`, 1},
		{"a hand-edited repo file cannot write a local key", `{"guestSharingEnabled":true,"mcpServers":{"x":{}}}`, `{}`, `{}`, 0},
		{"null parent counts as absent", `{"storageCleanup":{"worktreeOnMerge":true}}`,
			`{"storageCleanup":null}`, `{"storageCleanup":{"worktreeOnMerge":true}}`, 1},
		{"an absolute homePath is this machine's own", `{"providerInstances":{"c":{"driver":"x","config":{"homePath":"~/.c"}}}}`,
			`{"providerInstances":{"c":{"driver":"x","config":{"homePath":"/srv/c"}}}}`,
			`{"providerInstances":{"c":{"driver":"x","config":{"homePath":"/srv/c"}}}}`, 0},
		{"converged", `{"defaultAutoPull":true}`, `{"defaultAutoPull":true}`, `{"defaultAutoPull":true}`, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			live := mustDecode(t, tc.live)
			changes, err := Merge(server(), live, Extract(server(), mustDecode(t, tc.repo)).Portable)
			if err != nil {
				t.Fatal(err)
			}
			if want := mustDecode(t, tc.want); !reflect.DeepEqual(live, want) {
				t.Errorf("merged = %v, want %v", live, want)
			}
			if len(changes) != tc.changes {
				t.Errorf("changes = %v, want %d", changes, tc.changes)
			}
		})
	}
}

func TestMerge_RefusesUnknownShape(t *testing.T) {
	src := Extract(server(), mustDecode(t, `{"storageCleanup":{"worktreeOnMerge":true}}`)).Portable
	if _, err := Merge(server(), mustDecode(t, `{"storageCleanup":"off"}`), src); err == nil {
		t.Error("merge replaced a non-object parent")
	}
}

type host struct {
	eng              *Engine
	home, base, repo string
	r                *exectest.Fake
}

func newHost(t *testing.T) *host {
	t.Helper()
	h := &host{home: t.TempDir(), repo: t.TempDir(), r: exectest.NewFake()}
	h.base = filepath.Join(h.home, ".t3")
	h.r.AddPath("t3", "/bin/t3")
	h.r.AddCommand("t3", []string{"--version"}, []byte("t3 v0.1.14-nightly.1\n"), nil)
	h.eng = NewEngine(h.repo, h.home, h.base, h.r)
	return h
}

func (h *host) live(name string) string { return filepath.Join(h.base, "userdata", name) }
func (h *host) file(name string) string { return filepath.Join(h.repo, "t3", "files", name) }

func write(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (h *host) inspect(t *testing.T) []*FileState {
	t.Helper()
	states, err := h.eng.InspectAll()
	if err != nil {
		t.Fatal(err)
	}
	return states
}

func TestExport_RoundTripIsNoOpAndClean(t *testing.T) {
	h := newHost(t)
	write(t, h.live("settings.json"), liveSettings, 0o640)
	write(t, h.file("client-settings.json"), `{"fontSizeCode": 13}`, 0o644)

	if _, err := h.eng.Export(h.inspect(t), false); err != nil {
		t.Fatal(err)
	}
	out := read(t, h.file("settings.json"))
	for _, bad := range []string{"apiKey", "API_KEY", "•", "/home/", "mcpServers", "guestSharing", "deviceHosts", "futureKey", "launchArgs"} {
		if strings.Contains(out, bad) {
			t.Errorf("export leaks %q:\n%s", bad, out)
		}
	}
	if got := read(t, h.file(".t3-version")); got != "0.1.14-nightly.1\n" {
		t.Errorf("version = %q", got)
	}
	if got := read(t, h.file("client-settings.json")); got != `{"fontSizeCode": 13}` {
		t.Errorf("exporting without a client file changed its repo copy: %q", got)
	}

	res, err := h.eng.Apply(h.inspect(t), true)
	if err != nil || res.Applied != 0 || res.BackupDir != "" {
		t.Errorf("apply after export = %+v, %v; want a no-op", res, err)
	}
	if read(t, h.live("settings.json")) != liveSettings {
		t.Error("a converged apply rewrote the live file")
	}
	if _, err := os.Stat(h.live("client-settings.json")); err == nil {
		t.Error("apply created a client file on a host that has none")
	}
}

func TestExport_DryRunWritesNothing(t *testing.T) {
	h := newHost(t)
	write(t, h.live("settings.json"), liveSettings, 0o600)
	acts, err := h.eng.Export(h.inspect(t), true)
	if err != nil || acts[0].Kind != "export" {
		t.Fatalf("acts = %+v, %v", acts, err)
	}
	if h.eng.Exported() {
		t.Error("dry run created t3/files")
	}
}

func TestApply_MergesBacksUpAndKeepsMode(t *testing.T) {
	h := newHost(t)
	orig := `{"defaultAutoPull":false,"deviceHosts":["h"]}`
	write(t, h.live("settings.json"), orig, 0o640)
	write(t, h.file("settings.json"), `{"defaultAutoPull":true}`, 0o644)

	res, err := h.eng.Apply(h.inspect(t), true)
	if err != nil || res.Applied != 1 {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	if got := mustDecode(t, read(t, h.live("settings.json"))); !reflect.DeepEqual(got, mustDecode(t, `{"defaultAutoPull":true,"deviceHosts":["h"]}`)) {
		t.Errorf("live = %v", got)
	}
	if fi, _ := os.Stat(h.live("settings.json")); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want 0640", fi.Mode().Perm())
	}
	sets, err := symlink.ListBackups(h.home)
	if err != nil || len(sets) != 1 || sets[0].Path != res.BackupDir {
		t.Fatalf("backups = %+v, %v", sets, err)
	}
	if got := read(t, filepath.Join(res.BackupDir, ".t3/userdata/settings.json")); got != orig {
		t.Errorf("backup = %q", got)
	}
	if left, _ := filepath.Glob(h.live(".dotf-*")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}
}

func TestApply_CreatesMissingServerFileOnly(t *testing.T) {
	h := newHost(t)
	write(t, h.live("environment-id"), "x", 0o600)
	write(t, h.file("settings.json"), `{"defaultAutoPull":true}`, 0o644)
	write(t, h.file("client-settings.json"), `{"fontSizeCode":13}`, 0o644)
	res, err := h.eng.Apply(h.inspect(t), true)
	if err != nil || res.Applied != 1 || res.Actions[0].Kind != "create" || res.Actions[1].Kind != "skip" {
		t.Fatalf("apply = %+v, %v", res, err)
	}
}

// Without backups nothing pins the bytes, so a concurrent save is merged into.
func TestApply_KeepsConcurrentLiveEdit(t *testing.T) {
	h := newHost(t)
	write(t, h.live("settings.json"), `{}`, 0o600)
	write(t, h.file("settings.json"), `{"defaultAutoPull":true}`, 0o644)
	states := h.inspect(t)
	write(t, h.live("settings.json"), `{"branchNamePrefix":"new"}`, 0o600)
	if _, err := h.eng.Apply(states, false); err != nil {
		t.Fatal(err)
	}
	if got := read(t, h.live("settings.json")); !strings.Contains(got, `"branchNamePrefix": "new"`) {
		t.Errorf("concurrent edit lost: %s", got)
	}
}

func TestApply_Symlinks(t *testing.T) {
	h := newHost(t)
	write(t, h.file("settings.json"), `{"defaultAutoPull":true}`, 0o644)
	target := filepath.Join(h.home, "elsewhere.json")
	write(t, target, `{}`, 0o600)
	write(t, h.live("environment-id"), "x", 0o600)
	if err := os.Symlink(target, h.live("settings.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.Apply(h.inspect(t), true); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(h.live("settings.json")); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("apply replaced the symlink")
	}

	inRepo := filepath.Join(h.repo, "x.json")
	write(t, inRepo, `{}`, 0o600)
	_ = os.Remove(h.live("settings.json"))
	if err := os.Symlink(inRepo, h.live("settings.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.Apply(h.inspect(t), true); err == nil || read(t, inRepo) != `{}` {
		t.Errorf("apply wrote machine state into the repo (err=%v)", err)
	}
}

// Exporting through a live link into the repo would replace the live file with
// its filtered subset.
func TestExport_RefusesLiveLinkIntoRepo(t *testing.T) {
	h := newHost(t)
	write(t, h.file("settings.json"), liveSettings, 0o644)
	write(t, h.live("environment-id"), "x", 0o600)
	if err := os.Symlink(h.file("settings.json"), h.live("settings.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.Export(h.inspect(t), false); err == nil {
		t.Error("export accepted a live file inside the repo")
	}
	if read(t, h.file("settings.json")) != liveSettings {
		t.Error("export destroyed the live settings")
	}
}

func TestExport_ReportsRemovedKeys(t *testing.T) {
	h := newHost(t)
	write(t, h.live("settings.json"), `{}`, 0o600)
	write(t, h.file("settings.json"), `{"defaultAutoPull":true}`, 0o644)
	acts, err := h.eng.Export(h.inspect(t), true)
	if err != nil || !reflect.DeepEqual(acts[0].Removed, []string{"defaultAutoPull"}) {
		t.Errorf("acts = %+v, %v", acts, err)
	}
}

func TestApply_BackupFailureReportsNothingWritten(t *testing.T) {
	h := newHost(t)
	write(t, h.live("settings.json"), `{}`, 0o600)
	write(t, h.file("settings.json"), `{"defaultAutoPull":true}`, 0o644)
	// A backup root inside the repo would put live settings in the worktree.
	if err := os.Symlink(h.repo, filepath.Join(h.home, ".config")); err != nil {
		t.Fatal(err)
	}
	res, err := h.eng.Apply(h.inspect(t), true)
	if err == nil || read(t, h.live("settings.json")) != `{}` {
		t.Fatalf("applied without a safe backup: %v", err)
	}
	if a := res.Actions[0]; a.Kind != "skip" || a.Changes != nil {
		t.Errorf("action = %+v, want a skip", a)
	}
	if left, _ := filepath.Glob(filepath.Join(h.repo, "dotfiles_backup_*")); len(left) != 0 {
		t.Errorf("backup written into the repo: %v", left)
	}
}

func TestApply_BacksUpWhenHomeIsSpelledDifferently(t *testing.T) {
	h := newHost(t)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(h.home, alias); err != nil {
		t.Fatal(err)
	}
	write(t, h.live("settings.json"), `{}`, 0o600)
	write(t, h.file("settings.json"), `{"defaultAutoPull":true}`, 0o644)
	h.eng = NewEngine(h.repo, alias, h.base, h.r)
	if res, err := h.eng.Apply(h.inspect(t), true); err != nil || res.BackupDir == "" {
		t.Errorf("apply = %+v, %v", res, err)
	}
}

// ~/.t3 linked to another disk is a common layout and must stay backed up.
func TestApply_BacksUpLinkedBaseOutsideHome(t *testing.T) {
	h := newHost(t)
	if err := os.Symlink(t.TempDir(), h.base); err != nil {
		t.Fatal(err)
	}
	write(t, h.live("settings.json"), `{}`, 0o600)
	write(t, h.file("settings.json"), `{"defaultAutoPull":true}`, 0o644)
	res, err := h.eng.Apply(h.inspect(t), true)
	if err != nil || res.BackupDir == "" || res.Applied != 1 {
		t.Errorf("apply = %+v, %v", res, err)
	}
}

func TestExtract_HidesUnsafeKeyNames(t *testing.T) {
	got := Extract(server(), mustDecode(t, `{"usageModelAliases":{"/home/me":"x"},"/home/me":1}`))
	if all := strings.Join(slices.Concat(got.Rejected, got.Unmanaged), " "); strings.Contains(all, "me") {
		t.Errorf("printed an unsafe key: %s", all)
	}
}

func TestExport_RefusalWritesNothing(t *testing.T) {
	h := newHost(t)
	write(t, h.live("settings.json"), `{"defaultAutoPull":true}`, 0o600)
	write(t, h.file("client-settings.json"), `{}`, 0o644)
	if err := os.Symlink(h.file("client-settings.json"), h.live("client-settings.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.Export(h.inspect(t), false); err == nil {
		t.Error("export accepted a linked client file")
	}
	if _, err := os.Stat(h.file("settings.json")); err == nil {
		t.Error("a refused export still wrote settings.json")
	}
}

func TestApply_OutsideHomeNeedsNoBackup(t *testing.T) {
	h := newHost(t)
	h.base = t.TempDir()
	h.eng = NewEngine(h.repo, h.home, h.base, h.r)
	write(t, h.live("settings.json"), `{}`, 0o600)
	write(t, h.file("settings.json"), `{"defaultAutoPull":true}`, 0o644)
	if _, err := h.eng.Apply(h.inspect(t), true); err == nil || read(t, h.live("settings.json")) != `{}` {
		t.Errorf("wrote without a backup (err=%v)", err)
	}
	if res, err := h.eng.Apply(h.inspect(t), false); err != nil || res.Applied != 1 {
		t.Errorf("--no-backup apply = %+v, %v", res, err)
	}
}

func TestInspect_CorruptLiveFileIsAnError(t *testing.T) {
	h := newHost(t)
	write(t, h.live("settings.json"), `{"a":`, 0o600)
	if _, err := h.eng.InspectAll(); err == nil {
		t.Error("corrupt live file read as absent")
	}
}

// A value this machine guards is neither replaced nor shown.
func TestInspect_KeepsGuardedLiveValue(t *testing.T) {
	h := newHost(t)
	write(t, h.live("settings.json"), `{"reviewGuideInstructions":"see /home/me/x"}`, 0o600)
	write(t, h.file("settings.json"), `{"reviewGuideInstructions":"x"}`, 0o644)
	if st := h.inspect(t)[0]; st.Drifted() {
		t.Errorf("changes = %+v", st.Changes)
	}
}

func TestSearchEngine_CustomStaysLocalBothWays(t *testing.T) {
	custom, named := mustDecode(t, `{"browserSearchEngine":"custom"}`), mustDecode(t, `{"browserSearchEngine":"kagi"}`)
	if got := Extract(client(), custom).Portable; got != nil {
		t.Errorf("custom exported: %v", got)
	}
	if got := Compare(client(), Extract(client(), named).Portable, custom); got != nil {
		t.Errorf("custom replaced: %v", got)
	}
	if got := Extract(client(), named).Portable; len(got) != 1 {
		t.Error("a named engine did not travel")
	}
}

func TestExport_RefusesLinkedFilesDir(t *testing.T) {
	h := newHost(t)
	write(t, h.live("settings.json"), liveSettings, 0o600)
	if err := os.MkdirAll(filepath.Join(h.repo, "t3"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(h.eng.UserData(), filepath.Join(h.repo, "t3", "files")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.Export(h.inspect(t), false); err == nil || read(t, h.live("settings.json")) != liveSettings {
		t.Errorf("export destroyed the live settings (err=%v)", err)
	}
}

// Everything that can happen to a live file between Inspect and Apply.
func TestApply_LiveFileMovesUnderneath(t *testing.T) {
	const repo = `{"defaultAutoPull":true}`
	t.Run("appears: not replaced without a backup", func(t *testing.T) {
		h := newHost(t)
		write(t, h.live("environment-id"), "x", 0o600)
		write(t, h.file("settings.json"), repo, 0o644)
		states := h.inspect(t)
		write(t, h.live("settings.json"), `{"deviceHosts":[]}`, 0o600)
		if _, err := h.eng.Apply(states, true); err == nil || read(t, h.live("settings.json")) != `{"deviceHosts":[]}` {
			t.Errorf("replaced an unbacked file (err=%v)", err)
		}
	})
	t.Run("disappears: the client file is not created", func(t *testing.T) {
		h := newHost(t)
		write(t, h.live("client-settings.json"), `{}`, 0o600)
		write(t, h.file("client-settings.json"), `{"fontSizeCode":13}`, 0o644)
		states := h.inspect(t)
		_ = os.Remove(h.live("client-settings.json"))
		_, err := h.eng.Apply(states, false)
		if _, serr := os.Stat(h.live("client-settings.json")); err == nil || serr == nil {
			t.Errorf("created a client file (err=%v)", err)
		}
	})
	t.Run("converges: not rewritten", func(t *testing.T) {
		h := newHost(t)
		write(t, h.live("settings.json"), `{}`, 0o600)
		write(t, h.file("settings.json"), repo, 0o644)
		states := h.inspect(t)
		write(t, h.live("settings.json"), repo, 0o600)
		res, err := h.eng.Apply(states, true)
		if err != nil || res.Applied != 0 || res.Actions[0].Kind != "skip" || read(t, h.live("settings.json")) != repo {
			t.Errorf("apply = %+v, %v", res, err)
		}
	})
	t.Run("userdata inside the repo: nothing created", func(t *testing.T) {
		h := newHost(t)
		dir := filepath.Join(h.repo, "userdata")
		if err := errors.Join(os.MkdirAll(dir, 0o755), os.MkdirAll(h.base, 0o755), os.Symlink(dir, h.eng.UserData())); err != nil {
			t.Fatal(err)
		}
		write(t, h.file("settings.json"), repo, 0o644)
		if _, err := h.eng.Apply(h.inspect(t), true); err == nil {
			t.Error("created live settings inside the repo")
		}
	})
}

func TestApp(t *testing.T) {
	for out, want := range map[string]AppState{
		"systemd\nt3\nbash\n": AppStopped,
		"t3code\n":            AppRunning,
		"/Applications/T3 Code.app/Contents/MacOS/T3 Code\n": AppRunning,
		"T3-Code-0.1.14-\n": AppRunning,
		"T3_Code-x86_64\n":  AppRunning,
	} {
		h := newHost(t)
		h.r.AddCommand("ps", []string{"-axo", "comm="}, []byte(out), nil)
		if got := h.eng.App(); got != want {
			t.Errorf("App(%q) = %s, want %s", out, got, want)
		}
	}
	h := newHost(t)
	h.r.AddCommand("ps", []string{"-axo", "comm="}, nil, errors.New("no ps"))
	if got := h.eng.App(); got != AppUnknown {
		t.Errorf("App without ps = %s", got)
	}
}

func TestVersionAndBase(t *testing.T) {
	for in, want := range map[string]string{"t3 v0.1.14\n": "0.1.14", "0.2.0": "0.2.0", "garbage": "", "": ""} {
		if got := cleanVersion(in); got != want {
			t.Errorf("cleanVersion(%q) = %q, want %q", in, got, want)
		}
	}
	for _, tc := range []struct {
		a, b string
		want bool
	}{{"0.1.13", "0.1.14-nightly.1", false}, {"0.1.1", "0.2.0", true}, {"", "0.2.0", false}} {
		if got := VersionMismatch(tc.a, tc.b); got != tc.want {
			t.Errorf("VersionMismatch(%q, %q) = %v", tc.a, tc.b, got)
		}
	}
	for _, tc := range []struct{ flag, env, want string }{
		{"", "", "/h/.t3"}, {"", "/srv/t3", "/srv/t3"}, {"~/x", "/srv/t3", "/h/x"},
	} {
		got, err := ResolveBase(tc.flag, func(string) string { return tc.env }, "/h")
		if err != nil || got != tc.want {
			t.Errorf("ResolveBase(%q, %q) = %q, %v", tc.flag, tc.env, got, err)
		}
	}
}
