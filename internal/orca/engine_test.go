package orca

import (
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yandy-r/dotfiles/internal/symlink"
)

const fixtureSchema = `
PRAGMA journal_mode=WAL;
PRAGMA user_version=3;
CREATE TABLE profile_state_meta (key TEXT PRIMARY KEY NOT NULL, value TEXT NOT NULL);
CREATE TABLE profile_state_documents (
  domain TEXT PRIMARY KEY NOT NULL, payload TEXT NOT NULL,
  domain_version INTEGER NOT NULL, revision INTEGER NOT NULL,
  updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL);
`

type fixture struct {
	t    *testing.T
	home string
	eng  *Engine
}

// newFixture builds a fake $HOME with an Orca profile DB holding the given
// domain payloads (revisions 5, 6, ... in order; meta revision 9), plus an
// unrelated "projects" row that apply must never touch.
func newFixture(t *testing.T, payloads map[string]string) *fixture {
	t.Helper()
	home := t.TempDir()
	dataDir := filepath.Join(home, ".config", "orca")
	db := filepath.Join(dataDir, "profiles", "local-default", "profile-state.db")
	if err := os.MkdirAll(filepath.Dir(db), 0o700); err != nil {
		t.Fatal(err)
	}
	conn, err := open(db, "rwc")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Exec(fixtureSchema); err != nil {
		t.Fatal(err)
	}
	insert := func(domain, payload string, rev int) {
		if _, err := conn.Exec(`INSERT INTO profile_state_documents VALUES (?,?,1,?,1000,?)`,
			domain, payload, rev, Hash(payload)); err != nil {
			t.Fatal(err)
		}
	}
	rev := 5
	for _, name := range []string{"settings", "ui"} {
		if p, ok := payloads[name]; ok {
			insert(name, p, rev)
			rev++
		}
	}
	insert("projects", `{"p":"/home/x/repo"}`, 9)
	if _, err := conn.Exec(`INSERT INTO profile_state_meta VALUES ('profile_id','local-default'),('revision','9')`); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "orca-profile-index.json"),
		[]byte(`{"schemaVersion":1,"activeProfileId":"local-default"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(home, "dotfiles")
	paths, err := ResolvePaths(home, dataDir, repo, "")
	if err != nil {
		t.Fatal(err)
	}
	clock := time.UnixMilli(1_800_000_000_000)
	return &fixture{t: t, home: home, eng: &Engine{
		Paths:   paths,
		Domains: DefaultDomains(),
		InUse:   func(string) ([]Holder, error) { return nil, nil },
		Backup: func(home string, _ []string) (string, error) {
			return filepath.Join(home, "backup"), nil
		},
		Now: func() time.Time { return clock },
	}}
}

func (f *fixture) row(domain string) Row {
	f.t.Helper()
	snap, err := ReadSnapshot(f.eng.Paths.DB, []string{domain})
	if err != nil {
		f.t.Fatal(err)
	}
	return snap.Rows[domain]
}

func (f *fixture) meta() int64 {
	f.t.Helper()
	snap, err := ReadSnapshot(f.eng.Paths.DB, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return snap.MetaRevision
}

func (f *fixture) writeRepo(domain, body string) {
	f.t.Helper()
	if err := writeFileAtomic(f.eng.Paths.RepoFile(domain), []byte(body), 0o644, 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func TestExport_FiltersSortsAndRewrites(t *testing.T) {
	f := newFixture(t, map[string]string{
		"settings": `{"theme":"dark","opencodeSessionCookie":"SECRET","telemetry":{"installId":"ID"},` +
			`"machineName":"box","agentYoloDefaultsMigrated":true,"workspaceDir":"` + "HOME" + `/ws",` +
			`"terminalFontSize":13}`,
		"ui": `{"sidebarWidth":280,"windowBounds":{"x":1},"_flag":true}`,
	})
	// The fixture home is only known now; rewrite the placeholder in place.
	row := f.row("settings")
	payload := strings.ReplaceAll(row.Payload, "HOME", f.home)
	if err := WriteRows(f.eng.Paths.DB, "local-default", []Update{{Domain: "settings", Payload: payload, Expect: row}}, time.Now(), nil); err != nil {
		t.Fatal(err)
	}

	rep, err := f.eng.Export(false)
	if err != nil {
		t.Fatal(err)
	}
	if res := rep.Domains; len(res) != 2 || res[0].Keys != 3 || res[1].Keys != 1 || rep.Keybindings {
		t.Fatalf("results = %+v", rep)
	}
	got, _ := os.ReadFile(f.eng.Paths.RepoFile("settings"))
	want := "{\n  \"terminalFontSize\": 13,\n  \"theme\": \"dark\",\n  \"workspaceDir\": \"~/ws\"\n}\n"
	if string(got) != want {
		t.Errorf("settings.json =\n%s\nwant\n%s", got, want)
	}
	for _, bad := range []string{"SECRET", "installId", "machineName", "Migrated", f.home} {
		if strings.Contains(string(got), bad) {
			t.Errorf("settings.json leaks %q", bad)
		}
	}
	if meta, _ := os.ReadFile(f.eng.Paths.MetaFile()); !strings.Contains(string(meta), `"domainVersion": 1`) {
		t.Errorf("meta.json = %s", meta)
	}

	// A second export is a no-op.
	rep, err = f.eng.Export(false)
	if err != nil || rep.Domains[0].Changed || rep.Domains[1].Changed {
		t.Errorf("re-export changed: %+v %v", rep, err)
	}
}

func TestDiff_ReadOnly(t *testing.T) {
	f := newFixture(t, map[string]string{"settings": `{"theme":"dark","terminalFontSize":13,"brandNew":1}`})
	f.writeRepo("settings", `{"theme":"light","editorWordWrap":true}`)
	before, _ := os.Stat(f.eng.Paths.DB)
	beforeRow := f.row("settings")

	rep, err := f.eng.Diff()
	if err != nil {
		t.Fatal(err)
	}
	diffs := rep.Domains
	s := diffs[0]
	if !slices.Equal(s.Changed, []string{"theme"}) || !slices.Equal(s.RepoOnly, []string{"editorWordWrap"}) ||
		!slices.Equal(s.LiveOnly, []string{"terminalFontSize"}) || !slices.Equal(s.Unmanaged, []string{"brandNew"}) {
		t.Errorf("diff = %+v", s)
	}
	if diffs[1].Exported || !diffs[1].LiveMissing {
		t.Errorf("ui diff = %+v", diffs[1])
	}
	after, _ := os.Stat(f.eng.Paths.DB)
	if !after.ModTime().Equal(before.ModTime()) || f.row("settings") != beforeRow {
		t.Error("Diff modified the DB")
	}
}

func TestApply_MergesAndKeepsInvariants(t *testing.T) {
	f := newFixture(t, map[string]string{
		"settings": `{"theme":"dark","machineName":"box","opencodeSessionCookie":"KEEP","workspaceDir":"/elsewhere"}`,
		"ui":       `{"sidebarWidth":280}`,
	})
	f.writeRepo("settings", `{"theme":"light","workspaceDir":"~/ws"}`)
	f.writeRepo("ui", `{"sidebarWidth":280}`)
	projectsBefore := f.row("projects")

	plan, err := f.eng.PlanApply()
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Updates) != 1 || !slices.Equal(plan.Changed["settings"], []string{"theme", "workspaceDir"}) {
		t.Fatalf("plan = %+v", plan)
	}
	res, err := f.eng.Apply(plan, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.BackupDir == "" {
		t.Error("no backup taken")
	}
	row := f.row("settings")
	live := mustDoc(t, row.Payload)
	if live["theme"] != "light" || live["machineName"] != "box" || live["opencodeSessionCookie"] != "KEEP" ||
		live["workspaceDir"] != f.home+"/ws" {
		t.Errorf("live after apply = %s", row.Payload)
	}
	if row.ContentHash != Hash(row.Payload) || row.Revision != 10 || row.UpdatedAt != 1_800_000_000_000 {
		t.Errorf("row invariants: rev=%d updated=%d hash ok=%v", row.Revision, row.UpdatedAt, row.ContentHash == Hash(row.Payload))
	}
	if f.meta() != 10 {
		t.Errorf("meta revision = %d, want 10", f.meta())
	}
	if f.row("ui").Revision != 6 || f.row("projects") != projectsBefore {
		t.Error("apply touched an unchanged or unmanaged row")
	}

	// Round trip: nothing left to apply, and diff is clean.
	plan, err = f.eng.PlanApply()
	if err != nil || len(plan.Updates) != 0 {
		t.Errorf("second plan = %+v, %v", plan, err)
	}
	rep, _ := f.eng.Diff()
	if rep.Drifted() {
		t.Errorf("still drifted: %+v", rep)
	}
}

func TestApply_RefusesWhileInUse(t *testing.T) {
	f := newFixture(t, map[string]string{"settings": `{"theme":"dark"}`})
	f.writeRepo("settings", `{"theme":"light"}`)
	f.eng.InUse = func(string) ([]Holder, error) { return []Holder{{PID: 42, Name: "orca-ide"}}, nil }
	backedUp := false
	f.eng.Backup = func(string, []string) (string, error) { backedUp = true; return "", nil }
	plan, err := f.eng.PlanApply()
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.eng.Apply(plan, true)
	var inUse *InUseError
	if !errors.As(err, &inUse) || !strings.Contains(err.Error(), "orca-ide (pid 42)") {
		t.Fatalf("err = %v, want InUseError", err)
	}
	if backedUp || f.row("settings").Payload != `{"theme":"dark"}` {
		t.Error("refused apply still backed up or wrote")
	}
}

func TestApply_RefusesVersionMismatchAndSecrets(t *testing.T) {
	f := newFixture(t, map[string]string{"settings": `{"theme":"dark"}`})
	f.writeRepo("settings", `{"theme":"light","opencodeSessionCookie":"x"}`)
	var uk *UnmanagedKeyError
	if _, err := f.eng.PlanApply(); !errors.As(err, &uk) {
		t.Errorf("secret in repo: err = %v", err)
	}

	f.writeRepo("settings", `{"theme":"light"}`)
	conn, err := open(f.eng.Paths.DB, "rw")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE profile_state_documents SET domain_version=2 WHERE domain='settings'`); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	var ve *VersionError
	if _, err := f.eng.PlanApply(); !errors.As(err, &ve) {
		t.Errorf("version mismatch: err = %v", err)
	}
}

func TestWriteRows_StaleRow(t *testing.T) {
	f := newFixture(t, map[string]string{"settings": `{"theme":"dark"}`})
	stale := f.row("settings")
	stale.Revision--
	err := WriteRows(f.eng.Paths.DB, "local-default", []Update{{Domain: "settings", Payload: `{}`, Expect: stale}}, time.Now(), nil)
	var se *StaleRowError
	if !errors.As(err, &se) || f.row("settings").Payload != `{"theme":"dark"}` {
		t.Errorf("err = %v", err)
	}
}

func TestReadSnapshot_RejectsBadHash(t *testing.T) {
	f := newFixture(t, map[string]string{"settings": `{"theme":"dark"}`})
	conn, err := open(f.eng.Paths.DB, "rw")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE profile_state_documents SET payload='{"theme":"x"}' WHERE domain='settings'`); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	var ce *CorruptRowError
	if _, err := ReadSnapshot(f.eng.Paths.DB, []string{"settings"}); !errors.As(err, &ce) {
		t.Errorf("err = %v", err)
	}
}

func TestResolvePaths(t *testing.T) {
	home := t.TempDir()
	data := filepath.Join(home, "orca")
	if p, err := ResolvePaths(home, data, "/r", ""); err != nil || p.ProfileID != DefaultProfileID {
		t.Errorf("no index: %+v %v", p, err)
	}
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(data, "orca-profile-index.json"), []byte(`{"activeProfileId":""}`), 0o600)
	if _, err := ResolvePaths(home, data, "/r", ""); !errors.Is(err, ErrNoProfile) {
		t.Errorf("empty active profile: %v", err)
	}
	for _, bad := range []string{"../x", "a/b", "..", ""} {
		if bad == "" {
			continue
		}
		if _, err := ResolvePaths(home, data, "/r", bad); err == nil {
			t.Errorf("profile %q accepted", bad)
		}
	}
	p, err := ResolvePaths(home, data, "/r", "work")
	if err != nil || p.DB != filepath.Join(data, "profiles", "work", "profile-state.db") || p.RepoDir != "/r/orca/files" {
		t.Errorf("paths = %+v, %v", p, err)
	}
	if DataDir("darwin", "/Users/u", "/Users/u/.config") != "/Users/u/Library/Application Support/orca" {
		t.Error("darwin data dir")
	}
}

func TestProcInUse(t *testing.T) {
	proc := t.TempDir()
	db := filepath.Join(t.TempDir(), "profile-state.db")
	mk := func(pid, comm, target string) {
		fd := filepath.Join(proc, pid, "fd")
		if err := os.MkdirAll(fd, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(proc, pid, "comm"), []byte(comm+"\n"), 0o644)
		if err := os.Symlink(target, filepath.Join(fd, "3")); err != nil {
			t.Fatal(err)
		}
	}
	mk("100", "node", db+"-wal")
	mk("200", "bash", "/dev/null")
	holders, err := ProcInUse(proc)(db)
	if err != nil || len(holders) != 1 || holders[0].PID != 100 || holders[0].Name != "node" {
		t.Errorf("holders = %v, %v", holders, err)
	}
}

func TestLsofInUse_ExcludesSelf(t *testing.T) {
	db := filepath.Join(t.TempDir(), "profile-state.db")
	_ = os.WriteFile(db, nil, 0o600)
	self := os.Getpid()
	out := func(string, ...string) ([]byte, error) {
		return []byte("p" + strconv.Itoa(self) + "\ncdotf\np77\ncOrca\n"), nil
	}
	look := func(string) (string, error) { return "/usr/sbin/lsof", nil }
	hs, err := LsofInUse(look, out)(db)
	if err != nil || len(hs) != 1 || hs[0].PID != 77 {
		t.Errorf("holders = %v, %v", hs, err)
	}
	only := func(string, ...string) ([]byte, error) { return []byte("p" + strconv.Itoa(self) + "\ncdotf\n"), nil }
	if hs, err := LsofInUse(look, only)(db); err != nil || len(hs) != 0 {
		t.Errorf("self only: %v, %v", hs, err)
	}
}

func TestParseLsof(t *testing.T) {
	got := parseLsof("p12\ncOrca Helper\nf3\np40\ncorcad\n")
	if len(got) != 2 || got[0] != (Holder{12, "Orca Helper"}) || got[1] != (Holder{40, "orcad"}) {
		t.Errorf("got %v", got)
	}
}

func TestApply_SeedsFreshProfile(t *testing.T) {
	f := newFixture(t, map[string]string{"settings": `{}`})
	f.writeRepo("settings", `{"theme":"dark","workspaceDir":"~/ws","notifications":{"enabled":true}}`)
	f.writeRepo("ui", `{"sidebarWidth":300}`)
	// Point the engine at a profile Orca never opened.
	fresh, err := ResolvePaths(f.home, filepath.Join(f.home, "fresh"), filepath.Join(f.home, "dotfiles"), "")
	if err != nil {
		t.Fatal(err)
	}
	f.eng.Paths = fresh

	rep, err := f.eng.Diff()
	if err != nil || !rep.Fresh || !rep.Drifted() {
		t.Fatalf("fresh diff = %+v, %v", rep, err)
	}
	plan, err := f.eng.PlanApply()
	if err != nil || plan.Seed == nil || len(plan.Updates) != 0 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	if _, err := f.eng.Apply(plan, true); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(fresh.ProfileDir(), SeedFile))
	if err != nil {
		t.Fatal(err)
	}
	seed := mustDoc(t, string(data))
	if got := mustJSON(t, seed); got != `{"settings":{"notifications":{"enabled":true},"theme":"dark","workspaceDir":"`+
		f.home+`/ws"},"ui":{"sidebarWidth":300}}` {
		t.Errorf("seed = %s", got)
	}
	// Re-running before Orca's first launch is a no-op, and diff agrees...
	if plan, err := f.eng.PlanApply(); err != nil || !plan.Empty() {
		t.Errorf("identical re-seed: %+v, %v", plan, err)
	}
	if rep, err := f.eng.Diff(); err != nil || rep.Drifted() {
		t.Errorf("pending seed reported as drift: %+v %v", rep, err)
	}
	// ...but a different seed over an existing one refuses.
	f.writeRepo("ui", `{"sidebarWidth":301}`)
	var blocked *SeedBlockedError
	if _, err := f.eng.PlanApply(); !errors.As(err, &blocked) {
		t.Errorf("different seed: %v", err)
	}
}

func TestSeedBlockers(t *testing.T) {
	for _, name := range []string{"profile-state.db.authority", "profile-state.db.backup.1-x.db",
		"orca-data.json.bak.0", "orca-data.json.sqlite-export.1.json"} {
		dir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dir, name), nil, 0o600)
		if got, err := seedBlockers(dir); err != nil || got == "" {
			t.Errorf("%s: blocker = %q, %v", name, got, err)
		}
	}
	if got, err := seedBlockers(filepath.Join(t.TempDir(), "missing")); err != nil || got != "" {
		t.Errorf("missing dir: %q %v", got, err)
	}
}

func TestKeybindings_ExportAndApply(t *testing.T) {
	f := newFixture(t, map[string]string{"settings": `{}`})
	live := f.eng.Paths.Keybindings
	if err := os.MkdirAll(filepath.Dir(live), 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"commonOverrides":{"x":"ctrl+k"}}` + "\n"
	_ = os.WriteFile(live, []byte(body), 0o600)

	rep, err := f.eng.Export(false)
	if err != nil || !rep.Keybindings {
		t.Fatalf("export = %+v, %v", rep, err)
	}
	if got, _ := os.ReadFile(f.eng.Paths.RepoKeybindings); string(got) != body {
		t.Errorf("repo keybindings = %q", got)
	}

	// Change the repo copy; apply copies it back, backing the live file up
	// even though Orca holds the DB (keybindings are not in the DB).
	_ = os.WriteFile(f.eng.Paths.RepoKeybindings, []byte(`{"commonOverrides":{}}`), 0o644)
	f.eng.InUse = func(string) ([]Holder, error) { return []Holder{{PID: 1, Name: "orca"}}, nil }
	var backedUp []string
	f.eng.Backup = func(_ string, dests []string) (string, error) { backedUp = dests; return "b", nil }
	plan, err := f.eng.PlanApply()
	if err != nil || !plan.Keybindings || len(plan.Updates) != 0 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	if _, err := f.eng.Apply(plan, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(live); string(got) != `{"commonOverrides":{}}` {
		t.Errorf("live = %q", got)
	}
	if !slices.Equal(backedUp, []string{".orca/keybindings.json"}) {
		t.Errorf("backed up %v", backedUp)
	}

	// An invalid repo file is refused before anything is written.
	_ = os.WriteFile(f.eng.Paths.RepoKeybindings, []byte(`{oops`), 0o644)
	if _, err := f.eng.PlanApply(); err == nil {
		t.Error("invalid keybindings accepted")
	}
}

func TestApply_RefusesWrongSchema(t *testing.T) {
	f := newFixture(t, map[string]string{"settings": `{"theme":"dark"}`})
	f.writeRepo("settings", `{"theme":"light"}`)
	plan, err := f.eng.PlanApply()
	if err != nil {
		t.Fatal(err)
	}
	f.eng.Paths.ProfileID = "other"
	var se *SchemaError
	if _, err := f.eng.Apply(plan, false); !errors.As(err, &se) {
		t.Errorf("profile mismatch: %v", err)
	}
	f.eng.Paths.ProfileID = DefaultProfileID
	conn, _ := open(f.eng.Paths.DB, "rw")
	_, _ = conn.Exec("PRAGMA user_version=4")
	_ = conn.Close()
	if _, err := f.eng.Apply(plan, false); !errors.As(err, &se) {
		t.Errorf("user_version: %v", err)
	}
}

func TestLockInUse(t *testing.T) {
	proc := t.TempDir()
	data := t.TempDir()
	_ = os.MkdirAll(filepath.Join(proc, "77"), 0o755)
	_ = os.MkdirAll(filepath.Join(proc, "sys", "kernel", "random"), 0o755)
	_ = os.WriteFile(filepath.Join(proc, "sys", "kernel", "random", "boot_id"), []byte("boot-1\n"), 0o644)
	stat := "77 (node (x) y) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 1401 20"
	_ = os.WriteFile(filepath.Join(proc, "77", "stat"), []byte(stat), 0o644)
	check := func(lock string, want int) {
		t.Helper()
		_ = os.WriteFile(filepath.Join(data, "orcad.lock"), []byte(lock), 0o600)
		hs, err := LockInUse(data, proc)("")
		if err != nil || len(hs) != want {
			t.Errorf("lock %s: holders=%v err=%v", lock, hs, err)
		}
	}
	check(`{"pid":77,"role":"orcad","bootId":"boot-1","linuxStartTicks":"1401"}`, 1)
	check(`{"pid":77,"role":"orcad","bootId":"boot-1","linuxStartTicks":"9"}`, 0)    // pid reused
	check(`{"pid":77,"role":"orcad","bootId":"boot-0","linuxStartTicks":"1401"}`, 0) // previous boot
	check(`{"pid":78,"role":"desktop"}`, 0)                                          // dead pid
	check(`not json`, 1)                                                             // fail closed
	_ = os.Remove(filepath.Join(data, "orcad.lock"))
	if hs, err := LockInUse(data, proc)(""); err != nil || len(hs) != 0 {
		t.Errorf("no lock: %v %v", hs, err)
	}
}

// TestApply_BackupRestoresViaDotfBackup runs the real backup helper and the
// real `dotf backup restore` engine: the set must hold one self-contained DB
// file (the WAL is checkpointed first) that restores the pre-apply rows.
func TestApply_BackupRestoresViaDotfBackup(t *testing.T) {
	f := newFixture(t, map[string]string{"settings": `{"theme":"dark"}`})
	f.writeRepo("settings", `{"theme":"light"}`)
	f.eng.Backup = symlink.BackupFiles
	plan, err := f.eng.PlanApply()
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.eng.Apply(plan, true)
	if err != nil || res.BackupDir == "" {
		t.Fatalf("apply: %+v %v", res, err)
	}
	sets, err := symlink.ListBackups(f.home)
	if err != nil || len(sets) != 1 || len(sets[0].Entries) != 1 ||
		!strings.HasSuffix(sets[0].Entries[0].Dest, "profile-state.db") {
		t.Fatalf("backup sets = %+v, %v", sets, err)
	}
	if mustDoc(t, f.row("settings").Payload)["theme"] != "light" {
		t.Fatal("apply did not write")
	}
	rep, err := symlink.NewEngine(filepath.Join(f.home, "dotfiles"), f.home).
		Restore(sets[0].ID, symlink.RestoreOptions{Force: true})
	if err != nil {
		t.Fatalf("restore: %+v %v", rep, err)
	}
	row := f.row("settings")
	if row.Payload != `{"theme":"dark"}` || row.Revision != 5 || f.meta() != 9 {
		t.Errorf("restored row = %+v meta=%d", row, f.meta())
	}
}

// TestApply_AbortsWhenOrcaStartsMidWrite covers the window between the first
// in-use check and the commit: the re-check inside the transaction rolls back.
func TestApply_AbortsWhenOrcaStartsMidWrite(t *testing.T) {
	f := newFixture(t, map[string]string{"settings": `{"theme":"dark"}`})
	f.writeRepo("settings", `{"theme":"light"}`)
	calls := 0
	f.eng.InUse = func(string) ([]Holder, error) {
		calls++
		if calls > 1 {
			return []Holder{{PID: 9, Name: "orca desktop"}}, nil
		}
		return nil, nil
	}
	plan, err := f.eng.PlanApply()
	if err != nil {
		t.Fatal(err)
	}
	var inUse *InUseError
	if _, err := f.eng.Apply(plan, false); !errors.As(err, &inUse) || calls != 2 {
		t.Fatalf("err = %v calls = %d", err, calls)
	}
	if row := f.row("settings"); row.Payload != `{"theme":"dark"}` || f.meta() != 9 {
		t.Errorf("write not rolled back: %+v", row)
	}
}

func TestExport_NoPartialWriteOnLaterFailure(t *testing.T) {
	f := newFixture(t, map[string]string{"settings": `{"theme":"dark"}`, "ui": `{"sidebarWidth":1}`})
	conn, err := open(f.eng.Paths.DB, "rw")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE profile_state_documents SET domain_version=2 WHERE domain='ui'`); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	var ve *VersionError
	if _, err := f.eng.Export(false); !errors.As(err, &ve) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(f.eng.Paths.RepoFile("settings")); err == nil {
		t.Error("settings.json written before the ui domain failed")
	}
}

func TestKeybindings_WritesThroughUserSymlink(t *testing.T) {
	f := newFixture(t, map[string]string{"settings": `{}`})
	target := filepath.Join(f.home, "elsewhere", "kb.json")
	_ = os.MkdirAll(filepath.Dir(target), 0o700)
	_ = os.WriteFile(target, []byte(`{"commonOverrides":{"a":"b"}}`), 0o600)
	_ = os.MkdirAll(filepath.Dir(f.eng.Paths.Keybindings), 0o700)
	if err := os.Symlink(target, f.eng.Paths.Keybindings); err != nil {
		t.Fatal(err)
	}
	_ = writeFileAtomic(f.eng.Paths.RepoKeybindings, []byte(`{"commonOverrides":{}}`), 0o644, 0o755)
	f.eng.Backup = symlink.BackupFiles
	plan, err := f.eng.PlanApply()
	if err != nil || !plan.Keybindings {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	res, err := f.eng.Apply(plan, true)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(f.eng.Paths.Keybindings); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("user symlink replaced by a file")
	}
	if got, _ := os.ReadFile(target); string(got) != `{"commonOverrides":{}}` {
		t.Errorf("target = %s", got)
	}
	if got, _ := os.ReadFile(filepath.Join(res.BackupDir, "elsewhere", "kb.json")); string(got) != `{"commonOverrides":{"a":"b"}}` {
		t.Errorf("backup of the link target = %q", got)
	}
}

func TestDiff_MatchesApplyDecisions(t *testing.T) {
	// DB present but no ui row: apply skips it, so diff must not call it drift.
	f := newFixture(t, map[string]string{"settings": `{"theme":"dark"}`})
	f.writeRepo("settings", `{"theme":"dark"}`)
	f.writeRepo("ui", `{"sidebarWidth":1}`)
	rep, err := f.eng.Diff()
	if err != nil || rep.Drifted() {
		t.Errorf("missing row counted as drift: %+v %v", rep, err)
	}
	// A secret in the repo file makes apply refuse, so diff reports drift.
	f.writeRepo("settings", `{"theme":"dark","opencodeSessionCookie":"x"}`)
	if rep, _ := f.eng.Diff(); !rep.Drifted() {
		t.Error("rejected key not reported")
	}
	// A version mismatch fails diff the same way it fails apply.
	f.writeRepo("settings", `{"theme":"dark"}`)
	_ = writeFileAtomic(f.eng.Paths.MetaFile(), []byte(`{"schema":1,"domains":{"settings":{"domainVersion":2}}}`), 0o644, 0o755)
	var ve *VersionError
	if _, err := f.eng.Diff(); !errors.As(err, &ve) {
		t.Errorf("diff version mismatch: %v", err)
	}
}

func TestPlanApply_SeedFlagsReviewKeys(t *testing.T) {
	f := newFixture(t, map[string]string{"settings": `{}`})
	f.writeRepo("settings", `{"agentPermissionDefault":"full-access","theme":"x"}`)
	fresh, err := ResolvePaths(f.home, filepath.Join(f.home, "fresh"), filepath.Join(f.home, "dotfiles"), "")
	if err != nil {
		t.Fatal(err)
	}
	f.eng.Paths = fresh
	plan, err := f.eng.PlanApply()
	if err != nil || plan.Seed == nil || !slices.Equal(plan.Review, []string{"settings.agentPermissionDefault"}) {
		t.Errorf("seed review = %+v, %v", plan, err)
	}
}

func TestPlanApply_FlagsReviewKeys(t *testing.T) {
	f := newFixture(t, map[string]string{"settings": `{"skipDeleteWorktreeConfirm":false,"theme":"x"}`})
	f.writeRepo("settings", `{"skipDeleteWorktreeConfirm":true,"theme":"y"}`)
	plan, err := f.eng.PlanApply()
	if err != nil || !slices.Equal(plan.Review, []string{"settings.skipDeleteWorktreeConfirm"}) {
		t.Errorf("review = %v, %v", plan.Review, err)
	}
}

func TestAnyInUse_FailsClosed(t *testing.T) {
	boom := errors.New("boom")
	free := func(string) ([]Holder, error) { return nil, nil }
	bad := func(string) ([]Holder, error) { return nil, boom }
	if _, err := AnyInUse(free, bad)("db"); !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
}

func TestLsofInUse_Errors(t *testing.T) {
	db := filepath.Join(t.TempDir(), "profile-state.db")
	_ = os.WriteFile(db, nil, 0o600)
	look := func(string) (string, error) { return "/usr/sbin/lsof", nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	if _, err := LsofInUse(missing, nil)(db); err == nil {
		t.Error("missing lsof accepted")
	}
	exit1 := func(string, ...string) ([]byte, error) { return nil, exitErr(t, 1) }
	if hs, err := LsofInUse(look, exit1)(db); err != nil || len(hs) != 0 {
		t.Errorf("exit 1: %v %v", hs, err)
	}
	exit2 := func(string, ...string) ([]byte, error) { return nil, exitErr(t, 2) }
	if _, err := LsofInUse(look, exit2)(db); err == nil {
		t.Error("lsof failure treated as free")
	}
}

func exitErr(t *testing.T, code int) error {
	t.Helper()
	err := osexec.Command("sh", "-c", "exit "+strconv.Itoa(code)).Run()
	if err == nil {
		t.Fatal("expected exit error")
	}
	return err
}

func TestHomeRelative_RejectsOutside(t *testing.T) {
	if _, err := homeRelative("/home/u", []string{"/srv/db"}); err == nil {
		t.Error("path outside $HOME accepted")
	}
	got, err := homeRelative("/home/u", []string{"/home/u/.config/x"})
	if err != nil || got[0] != ".config/x" {
		t.Errorf("got %v %v", got, err)
	}
}

// Orca on Linux keeps the desktop theme's palette in terminalCustomThemes as
// the entry "external:live" and rewrites it on every theme switch. It is never
// exported, never drift, and apply keeps the live one.
func TestHostItems_LivePaletteStaysOnHost(t *testing.T) {
	const live = `{"id":"external:live","name":"System Palette"}`
	const mine = `{"id":"mine","name":"Mine"}`
	settings := func(items string) string { return `{"terminalCustomThemes":[` + items + `]}` }

	t.Run("only the live palette is not drift", func(t *testing.T) {
		f := newFixture(t, map[string]string{"settings": settings(live)})
		f.writeRepo("settings", settings(""))
		rep, err := f.eng.Diff()
		if err != nil {
			t.Fatal(err)
		}
		if rep.Drifted() {
			t.Errorf("diff = %+v, want no drift", rep.Domains[0])
		}
		plan, err := f.eng.PlanApply()
		if err != nil {
			t.Fatal(err)
		}
		if !plan.Empty() {
			t.Errorf("plan = %+v, want empty", plan)
		}
	})

	t.Run("a repo file carrying one is not drift", func(t *testing.T) {
		f := newFixture(t, map[string]string{"settings": settings(mine)})
		f.writeRepo("settings", settings(mine+","+live))
		rep, err := f.eng.Diff()
		if err != nil {
			t.Fatal(err)
		}
		plan, err := f.eng.PlanApply()
		if err != nil {
			t.Fatal(err)
		}
		if rep.Drifted() || !plan.Empty() {
			t.Errorf("diff = %+v plan = %+v, want neither to act", rep.Domains[0], plan)
		}
	})

	t.Run("export drops it and keeps the rest", func(t *testing.T) {
		f := newFixture(t, map[string]string{"settings": settings(live + "," + mine)})
		if _, err := f.eng.Export(false); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(f.eng.Paths.RepoFile("settings"))
		if strings.Contains(string(got), "external:live") || !strings.Contains(string(got), `"mine"`) {
			t.Errorf("settings.json = %s", got)
		}
	})

	t.Run("apply keeps the live one", func(t *testing.T) {
		f := newFixture(t, map[string]string{"settings": settings(live)})
		f.writeRepo("settings", settings(mine))
		plan, err := f.eng.PlanApply()
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Updates) != 1 {
			t.Fatalf("plan = %+v, want one update", plan)
		}
		if want := settings(mine + "," + live); plan.Updates[0].Payload != want {
			t.Errorf("payload = %s, want %s", plan.Updates[0].Payload, want)
		}
	})
}
