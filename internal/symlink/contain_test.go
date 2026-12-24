package symlink

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yandy-r/dotfiles/internal/platform"
)

// assertTreeUnchanged fails when root no longer matches want.
func assertTreeUnchanged(t *testing.T, root string, want map[string]string) {
	t.Helper()
	got := snapshotTree(t, root)
	if maps.Equal(got, want) {
		return
	}
	for p, v := range got {
		if want[p] != v {
			t.Errorf("repo path %s = %q, want %q", p, v, want[p])
		}
	}
	for p := range want {
		if _, ok := got[p]; !ok {
			t.Errorf("repo path %s was removed", p)
		}
	}
	t.FailNow()
}

// mkfifo creates a FIFO at p, creating its parents.
func mkfifo(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatalf("Mkfifo error = %v", err)
	}
}

// swapForLink moves dir aside and puts a symlink to target in its place.
func swapForLink(t *testing.T, dir, target string) {
	t.Helper()
	if err := os.Rename(dir, dir+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, dir); err != nil {
		t.Fatal(err)
	}
}

// applyPausedAt runs eng.Apply until it blocks reading fifo, calls swap, then
// feeds the FIFO data and returns Apply's error. The FIFO holds Apply inside
// an action, after its containment check and before its write.
func applyPausedAt(t *testing.T, eng *Engine, plan *Plan, opts Options, fifo string, swap func()) error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := eng.Apply(plan, opts)
		done <- err
	}()
	var w *os.File
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		var err error
		// Succeeds only once Apply has the FIFO open for reading.
		if w, err = os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			break
		}
		select {
		case aerr := <-done:
			t.Fatalf("Apply() returned before reading %s: %v", fifo, aerr)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("Apply never read %s: %v", fifo, err)
		}
	}
	swap()
	if _, err := w.WriteString("payload"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("Apply did not finish")
		return nil
	}
}

// mustPlan plans specs on a Debian host.
func mustPlan(t *testing.T, eng *Engine, specs []LinkSpec, opts Options) *Plan {
	t.Helper()
	plan, err := eng.Plan(specs, platform.Info{OS: platform.OSDebian}, opts)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	return plan
}

// TestApply_CopyParentSwappedMidApply swaps the copy dest's parent for a link
// into the repo while Apply is inside that copy (blocked reading its source).
// The write must not reach the repo.
func TestApply_CopyParentSwappedMidApply(t *testing.T) {
	repoRoot, home := t.TempDir(), t.TempDir()
	victim := filepath.Join(repoRoot, "victim")
	writeFile(t, filepath.Join(victim, "settings.json"), []byte("tracked"))
	src := filepath.Join(repoRoot, "app/settings.json")
	mkfifo(t, src)
	destDir := filepath.Join(home, ".config/app")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatal(err)
	}
	want := snapshotTree(t, repoRoot)

	eng := NewEngine(repoRoot, home)
	plan := mustPlan(t, eng, []LinkSpec{{Src: "app/settings.json", Dest: ".config/app/settings.json", Copy: true}}, Options{})
	err := applyPausedAt(t, eng, plan, Options{}, src, func() { swapForLink(t, destDir, victim) })

	assertTreeUnchanged(t, repoRoot, want)
	// The copy went to the directory that was checked, now moved aside.
	if err != nil {
		t.Fatalf("Apply() error = %v, want nil", err)
	}
	if got := readString(t, filepath.Join(destDir+".real", "settings.json")); got != "payload" {
		t.Errorf("copy = %q, want %q", got, "payload")
	}
}

// TestApply_BackupRootSwappedMidApply swaps ~/.config (the backup dir's
// parent) for a link into the repo while Apply is copying a backup. Neither
// the copy nor the manifest may reach the repo.
func TestApply_BackupRootSwappedMidApply(t *testing.T) {
	repoRoot, home := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(repoRoot, "one"), []byte("repo one"))
	victim := filepath.Join(repoRoot, "victim")
	writeFile(t, filepath.Join(victim, "keep"), []byte("tracked"))
	fifo := filepath.Join(home, ".one")
	mkfifo(t, fifo)
	want := snapshotTree(t, repoRoot)

	eng := NewEngine(repoRoot, home)
	opts := Options{Backup: true}
	plan := mustPlan(t, eng, []LinkSpec{{Src: "one", Dest: ".one"}}, opts)
	config := filepath.Join(home, ".config")
	err := applyPausedAt(t, eng, plan, opts, fifo, func() { swapForLink(t, config, victim) })

	assertTreeUnchanged(t, repoRoot, want)
	if err != nil {
		t.Fatalf("Apply() error = %v, want nil", err)
	}
	dir := filepath.Join(config+".real", filepath.Base(plan.BackupDir))
	if got := readString(t, filepath.Join(dir, ".one")); got != "payload" {
		t.Errorf("backup copy = %q, want %q", got, "payload")
	}
	if got := entryKinds(mustReadManifest(t, dir)); got[".one"] != BackupKindFile {
		t.Errorf("manifest entries = %v, want .one", got)
	}
}

// TestApply_ParentSwapRace flips a parent dir between a real dir and a link
// into the repo as fast as it can while Apply removes, links, copies, backs up
// and creates dirs under it. Apply may fail, but the repo must never change.
func TestApply_ParentSwapRace(t *testing.T) {
	for _, swapped := range []string{".config/app", ".config"} {
		t.Run(swapped, func(t *testing.T) {
			repoRoot := t.TempDir()
			specs := []LinkSpec{
				{Src: "src/file", Dest: ".config/app/file"},
				{Src: "src/dir", Dest: ".config/app/dir", IsDir: true},
				{Src: "src/copy", Dest: ".config/app/copy", Copy: true},
				{Src: "src/new", Dest: ".config/app/sub/new"},
			}
			writeFile(t, filepath.Join(repoRoot, "src/file"), []byte("src file"))
			writeFile(t, filepath.Join(repoRoot, "src/dir/f"), []byte("src dir"))
			writeFile(t, filepath.Join(repoRoot, "src/copy"), []byte("src copy"))
			writeFile(t, filepath.Join(repoRoot, "src/new"), []byte("src new"))
			// The repo dir the link points at mirrors the dests' names, so a
			// redirected remove, link or copy clobbers a tracked file.
			victim := filepath.Join(repoRoot, "victim")
			for _, base := range []string{victim, filepath.Join(victim, "app")} {
				writeFile(t, filepath.Join(base, "file"), []byte("tracked"))
				writeFile(t, filepath.Join(base, "dir/f"), []byte("tracked"))
				writeFile(t, filepath.Join(base, "copy"), []byte("tracked"))
			}
			want := snapshotTree(t, repoRoot)

			applied := 0
			for range 400 {
				home := t.TempDir()
				app := filepath.Join(home, ".config/app")
				writeFile(t, filepath.Join(app, "file"), []byte("user"))
				writeFile(t, filepath.Join(app, "dir/f"), []byte("user"))
				writeFile(t, filepath.Join(app, "copy"), []byte("user"))
				eng := NewEngine(repoRoot, home)
				opts := Options{Backup: true}
				plan := mustPlan(t, eng, specs, opts)

				dir := filepath.Join(home, swapped)
				link := filepath.Join(home, "link")
				mkSymlink(t, victim, link)
				stop, stopped := make(chan struct{}), make(chan struct{})
				go func() {
					defer close(stopped)
					for {
						select {
						case <-stop:
							return
						default:
						}
						_ = os.Rename(dir, dir+".real")
						_ = os.Rename(link, dir)
						_ = os.Rename(dir, link)
						_ = os.Rename(dir+".real", dir)
					}
				}()
				report, _ := eng.Apply(plan, opts)
				close(stop)
				<-stopped
				applied += len(report.Applied)
				assertTreeUnchanged(t, repoRoot, want)
			}
			t.Logf("%d actions applied while racing", applied)
		})
	}
}

// TestApply_RequiredDirInsideRepo_Refused covers ensureRequiredDirs: a missing
// required dir whose parent resolves into the repo is refused, while one that
// already exists (a supported parent-dir link) needs nothing and is left alone.
func TestApply_RequiredDirInsideRepo_Refused(t *testing.T) {
	setup := func(t *testing.T) (repoRoot, home string, eng *Engine) {
		repoRoot, home = t.TempDir(), t.TempDir()
		writeFile(t, filepath.Join(repoRoot, "bashrc"), []byte("repo"))
		writeFile(t, filepath.Join(repoRoot, "share/keep"), []byte("tracked"))
		mkSymlink(t, filepath.Join(repoRoot, "share"), filepath.Join(home, ".local/share"))
		return repoRoot, home, NewEngine(repoRoot, home)
	}
	specs := []LinkSpec{{Src: "bashrc", Dest: ".bashrc"}}

	t.Run("missing", func(t *testing.T) {
		repoRoot, home, eng := setup(t)
		want := snapshotTree(t, repoRoot)
		_, err := eng.Apply(mustPlan(t, eng, specs, Options{}), Options{})
		var inRepo *DestInRepoError
		if !errors.As(err, &inRepo) {
			t.Errorf("Apply() error = %v, want *DestInRepoError", err)
		} else if inRepo.Dest != ".local/share/applications" {
			t.Errorf("Dest = %q, want .local/share/applications", inRepo.Dest)
		}
		assertTreeUnchanged(t, repoRoot, want)
		if _, err := os.Lstat(filepath.Join(home, ".bashrc")); !os.IsNotExist(err) {
			t.Errorf("Lstat(.bashrc) error = %v, want not exist (refused before linking)", err)
		}
	})
	t.Run("existing", func(t *testing.T) {
		repoRoot, home, eng := setup(t)
		if err := os.Mkdir(filepath.Join(repoRoot, "share/applications"), 0o755); err != nil {
			t.Fatal(err)
		}
		want := snapshotTree(t, repoRoot)
		if _, err := eng.Apply(mustPlan(t, eng, specs, Options{}), Options{}); err != nil {
			t.Fatalf("Apply() error = %v, want nil", err)
		}
		assertTreeUnchanged(t, repoRoot, want)
		if !isSymlink(t, filepath.Join(home, ".bashrc")) {
			t.Error(".bashrc was not linked")
		}
	})
}

// TestApply_BackupDirInsideRepo_Refused covers the backup dir and its lock
// file: nothing may be created or written where either resolves into the repo.
func TestApply_BackupDirInsideRepo_Refused(t *testing.T) {
	for _, tt := range []struct {
		name string
		link string // $HOME-relative link into the repo
		// reuse is Options.BackupDir relative to $HOME; empty for a fresh dir.
		reuse string
	}{
		{name: "lock", link: ".config"},
		{name: "reused", link: "alt", reuse: "alt/" + BackupDirPrefix + "1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repoRoot, home := t.TempDir(), t.TempDir()
			writeFile(t, filepath.Join(repoRoot, "bashrc"), []byte("repo"))
			cfg := filepath.Join(repoRoot, "cfg")
			writeFile(t, filepath.Join(cfg, "keep"), []byte("tracked"))
			writeFile(t, filepath.Join(home, ".bashrc"), []byte("user"))
			mkSymlink(t, cfg, filepath.Join(home, tt.link))
			opts := Options{Backup: true}
			if tt.reuse != "" {
				opts.BackupDir = filepath.Join(home, tt.reuse)
				if err := os.Mkdir(opts.BackupDir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			want := snapshotTree(t, repoRoot)

			eng := NewEngine(repoRoot, home)
			_, err := eng.Apply(mustPlan(t, eng, []LinkSpec{{Src: "bashrc", Dest: ".bashrc"}}, opts), opts)
			var inRepo *DestInRepoError
			if !errors.As(err, &inRepo) {
				t.Errorf("Apply() error = %v, want *DestInRepoError", err)
			}
			assertTreeUnchanged(t, repoRoot, want)
			if got := readString(t, filepath.Join(home, ".bashrc")); got != "user" {
				t.Errorf(".bashrc = %q, want untouched", got)
			}
		})
	}
}

// TestApply_BackupDirContainsRepo_Refused: a reused backup dir above the repo
// is outside it, yet a copy's path below that dir can still land on a repo file.
func TestApply_BackupDirContainsRepo_Refused(t *testing.T) {
	home := t.TempDir()
	outer := filepath.Join(home, "outer")
	repoRoot := filepath.Join(outer, "app")
	writeFile(t, filepath.Join(repoRoot, "bashrc"), []byte("tracked"))
	writeFile(t, filepath.Join(home, "app/bashrc"), []byte("user"))
	want := snapshotTree(t, repoRoot)

	eng := NewEngine(repoRoot, home)
	opts := Options{Backup: true, BackupDir: outer}
	_, err := eng.Apply(mustPlan(t, eng, []LinkSpec{{Src: "bashrc", Dest: "app/bashrc"}}, opts), opts)
	if err == nil {
		t.Error("Apply() error = nil, want refusal")
	}
	assertTreeUnchanged(t, repoRoot, want)
	if got := readString(t, filepath.Join(home, "app/bashrc")); got != "user" {
		t.Errorf("dest = %q, want untouched", got)
	}
}

// TestBackupDirAndLock_InsideRepo_Refused calls the two creators directly:
// through Apply the lock file's refusal always comes first.
func TestBackupDirAndLock_InsideRepo_Refused(t *testing.T) {
	repoRoot, home := t.TempDir(), t.TempDir()
	cfg := filepath.Join(repoRoot, "cfg")
	writeFile(t, filepath.Join(cfg, "keep"), []byte("tracked"))
	mkSymlink(t, cfg, filepath.Join(home, ".config"))
	want := snapshotTree(t, repoRoot)
	eng := NewEngine(repoRoot, home)
	rootReal, err := eng.resolveRepoRoot()
	if err != nil {
		t.Fatal(err)
	}

	for name, create := range map[string]func() error{
		"backup dir": func() error {
			_, err := createBackupDir(newBackupBase(home, time.Now()), rootReal)
			return err
		},
		"lock": func() error {
			_, err := eng.LockBackupWrites()
			return err
		},
	} {
		var inRepo *DestInRepoError
		if err := create(); !errors.As(err, &inRepo) {
			t.Errorf("%s error = %v, want *DestInRepoError", name, err)
		}
	}
	assertTreeUnchanged(t, repoRoot, want)
}

// TestApply_SymlinkedParentOutsideRepo keeps the supported layout working:
// ~/.config may itself be an absolute symlink to a dir outside the repo.
func TestApply_SymlinkedParentOutsideRepo(t *testing.T) {
	repoRoot, home, data := t.TempDir(), t.TempDir(), t.TempDir()
	buildTestSources(t, repoRoot)
	mkSymlink(t, data, filepath.Join(home, ".config"))
	writeFile(t, filepath.Join(data, "nvim/init.lua"), []byte("user init"))

	report := planApply(t, repoRoot, home, testSpecs, platform.Info{OS: platform.OSDebian}, Options{Backup: true})

	if !isSymlink(t, filepath.Join(data, "nvim")) {
		t.Error(".config/nvim was not linked through the symlinked ~/.config")
	}
	if !strings.HasPrefix(report.BackupDir, filepath.Join(home, ".config")) {
		t.Errorf("BackupDir = %q, want it under ~/.config", report.BackupDir)
	}
	if got := readString(t, filepath.Join(report.BackupDir, ".config/nvim/init.lua")); got != "user init" {
		t.Errorf("backup = %q, want %q", got, "user init")
	}
}

// TestOpenOutsideRepo covers what the opened handle is checked against: where
// the directory really is, whatever path or symlink led to it.
func TestOpenOutsideRepo(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "home/.config/dotfiles")
	writeFile(t, filepath.Join(repo, "zsh/zshrc"), []byte("tracked"))
	home := filepath.Join(base, "home")
	mkSymlink(t, filepath.Join(repo, "zsh"), filepath.Join(home, "abs"))
	mkSymlink(t, ".config/dotfiles", filepath.Join(home, "rel"))
	mkfifo(t, filepath.Join(home, "fifo"))
	mkSymlink(t, filepath.Join(repo, "gone"), filepath.Join(home, "dangling"))
	if err := os.MkdirAll(filepath.Join(base, "home/.config/dotfiles2"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := snapshotTree(t, repo)

	for _, tt := range []struct {
		dir     string
		create  bool
		wantErr bool
		inRepo  bool
	}{
		{dir: ""},
		{dir: ".config"},
		{dir: ".config/dotfiles2"},
		{dir: ".config/new/sub", create: true},
		{dir: ".config/absent", wantErr: true},
		{dir: ".config/dotfiles", wantErr: true, inRepo: true},
		{dir: ".config/dotfiles/zsh", wantErr: true, inRepo: true},
		{dir: "abs", wantErr: true, inRepo: true},
		{dir: "rel", wantErr: true, inRepo: true},
		{dir: "abs/new", create: true, wantErr: true, inRepo: true},
		{dir: "rel/new/sub", create: true, wantErr: true, inRepo: true},
		{dir: "dangling", create: true, wantErr: true},
		{dir: "fifo", create: true, wantErr: true},
	} {
		t.Run(tt.dir, func(t *testing.T) {
			r, err := openOutsideRepo("dest", filepath.Join(home, tt.dir), repo, tt.create)
			if r != nil {
				defer func() { _ = r.Close() }()
			}
			if (err != nil) != tt.wantErr {
				t.Fatalf("openOutsideRepo() error = %v, wantErr %v", err, tt.wantErr)
			}
			var inRepo *DestInRepoError
			if errors.As(err, &inRepo) != tt.inRepo {
				t.Errorf("error = %v, want *DestInRepoError: %v", err, tt.inRepo)
			}
			assertTreeUnchanged(t, repo, want)
		})
	}
}

// TestWriteFileIn_NeverFollowsSymlink covers a dest swapped for a symlink that
// stays below its own parent: ~/.config holds the repo in the default layout,
// so os.Root's confinement alone would let the write through.
func TestWriteFileIn_NeverFollowsSymlink(t *testing.T) {
	config := t.TempDir()
	repo := filepath.Join(config, "dotfiles")
	writeFile(t, filepath.Join(repo, "tracked"), []byte("tracked"))
	mkSymlink(t, "dotfiles/tracked", filepath.Join(config, "live"))
	mkSymlink(t, "dotfiles/new", filepath.Join(config, "dangling"))
	want := snapshotTree(t, repo)
	dir, err := os.OpenRoot(config)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	for _, name := range []string{"live", "dangling"} {
		if err := writeFileIn(dir, name, strings.NewReader("payload"), 0o644); err == nil {
			t.Errorf("writeFileIn(%q) error = nil, want refusal", name)
		}
	}
	assertTreeUnchanged(t, repo, want)
}

// TestRestore_SafetyBackupInsideRepo_Refused: restore --force must not create
// its safety backup in the repo, nor replace the real file without one.
func TestRestore_SafetyBackupInsideRepo_Refused(t *testing.T) {
	repoRoot, home := t.TempDir(), t.TempDir()
	cfg := filepath.Join(repoRoot, "cfg")
	if err := os.Mkdir(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	mkSymlink(t, cfg, filepath.Join(home, ".config"))
	makeBackup(t, home, "100", time.Now(), map[string]string{".bashrc": "old"},
		[]BackupEntry{{Dest: ".bashrc", Kind: BackupKindFile}})
	writeFile(t, filepath.Join(home, ".bashrc"), []byte("user"))

	_, err := NewEngine(repoRoot, home).Restore("100", RestoreOptions{Force: true})
	var inRepo *DestInRepoError
	if !errors.As(err, &inRepo) {
		t.Errorf("Restore() error = %v, want *DestInRepoError", err)
	}
	if dirs, _ := filepath.Glob(filepath.Join(cfg, BackupDirPrefix+"*")); len(dirs) != 1 {
		t.Errorf("backup dirs in repo = %v, want only the original", dirs)
	}
	if got := readString(t, filepath.Join(home, ".bashrc")); got != "user" {
		t.Errorf(".bashrc = %q, want untouched", got)
	}
}
