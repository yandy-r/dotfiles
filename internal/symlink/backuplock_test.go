package symlink

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yandy-r/dotfiles/internal/platform"
)

// flock conflicts between two opens of the same file even inside one process,
// so these tests exercise the real lock without spawning a second dotf.

// TestPruneBackups_CannotRemoveSetApplyIsWriting runs the race from YAN-1448:
// prune --keep 0 while Apply sits between creating its backup dir and writing
// the manifest. A FIFO at the second dest holds Apply there, inside its copy.
func TestPruneBackups_CannotRemoveSetApplyIsWriting(t *testing.T) {
	repoRoot, home := t.TempDir(), t.TempDir()
	specs := []LinkSpec{{Src: "one", Dest: ".one"}, {Src: "two", Dest: ".two"}}
	writeFile(t, filepath.Join(repoRoot, "one"), []byte("repo one"))
	writeFile(t, filepath.Join(repoRoot, "two"), []byte("repo two"))
	writeFile(t, filepath.Join(home, ".one"), []byte("user one"))
	fifo := filepath.Join(home, ".two")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("Mkfifo error = %v", err)
	}

	eng := NewEngine(repoRoot, home)
	opts := Options{Backup: true}
	plan, err := eng.Plan(specs, platform.Info{OS: platform.OSDebian}, opts)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, aerr := eng.Apply(plan, opts)
		done <- aerr
	}()

	// Opening a FIFO for writing without blocking succeeds only once Apply has
	// it open for reading, i.e. after .one was copied.
	var w *os.File
	for deadline := time.Now().Add(10 * time.Second); w == nil; time.Sleep(5 * time.Millisecond) {
		w, err = os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			break
		}
		select {
		case aerr := <-done:
			t.Fatalf("Apply() returned early: %v", aerr)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("Apply never reached the second backup: %v", err)
		}
	}
	defer func() { _ = w.Close() }()

	if sets, err := ListBackups(home); err != nil || len(sets) != 0 {
		t.Fatalf("ListBackups = %+v, %v; want none before the manifest is written", sets, err)
	}
	dirs, err := filepath.Glob(filepath.Join(BackupRoot(home), BackupDirPrefix+"*"))
	if err != nil || len(dirs) != 1 {
		t.Fatalf("backup dirs = %v, %v; want one", dirs, err)
	}
	inProgress := []BackupSet{{ID: strings.TrimPrefix(filepath.Base(dirs[0]), BackupDirPrefix), Path: dirs[0]}}
	start := time.Now()
	removed, err := PruneBackups(home, inProgress, 100*time.Millisecond)
	var lockErr *BackupLockError
	if !errors.As(err, &lockErr) || len(removed) != 0 {
		t.Fatalf("PruneBackups = %v, %v; want *BackupLockError and nothing removed", removed, err)
	}
	if waited := time.Since(start); waited > 5*time.Second {
		t.Errorf("PruneBackups blocked for %s, want about 100ms", waited)
	}

	if _, err := w.WriteString("user two"); err != nil {
		t.Fatalf("write fifo: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close fifo: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Apply() error = %v", err)
	}

	// The selection made mid-run is stale now: the finished set is kept.
	if removed, err := PruneBackups(home, inProgress, 0); err == nil || !strings.Contains(err.Error(), "changed since") || len(removed) != 0 {
		t.Errorf("PruneBackups(stale selection) = %v, %v; want a changed-since error", removed, err)
	}
	sets, err := ListBackups(home)
	if err != nil || len(sets) != 1 || len(sets[0].Entries) != 2 {
		t.Fatalf("ListBackups = %+v, %v; want one set with both entries", sets, err)
	}
	for rel, want := range map[string]string{".one": "user one", ".two": "user two"} {
		got, err := os.ReadFile(filepath.Join(sets[0].Path, rel))
		if err != nil || string(got) != want {
			t.Errorf("backup %s = %q (err %v), want %q", rel, got, err, want)
		}
	}

	// With the writer gone and a fresh selection, prune removes it.
	if removed, err := PruneBackups(home, sets, 0); err != nil || len(removed) != 1 {
		t.Errorf("PruneBackups(idle) = %v, %v; want the set removed", removed, err)
	}
}

// TestBackupWriters_RefuseWhilePruning checks that every writer gives up
// before changing anything when a prune outlasts its wait.
func TestBackupWriters_RefuseWhilePruning(t *testing.T) {
	orig := backupWriteLockWait
	t.Cleanup(func() { backupWriteLockWait = orig })
	backupWriteLockWait = 0

	repoRoot, home := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(repoRoot, "one"), []byte("repo one"))
	user := filepath.Join(home, ".one")
	writeFile(t, user, []byte("user one"))
	id := filepath.Base(mustBackupFiles(t, home, ".one"))
	writeFile(t, user, []byte("user one, edited"))

	release, err := lockBackups(home, syscall.LOCK_EX, 0, "")
	if err != nil {
		t.Fatalf("lockBackups error = %v", err)
	}
	defer release()

	eng := NewEngine(repoRoot, home)
	writers := map[string]func() error{
		"Apply": func() error {
			opts := Options{Backup: true}
			plan, err := eng.Plan([]LinkSpec{{Src: "one", Dest: ".one"}}, platform.Info{OS: platform.OSDebian}, opts)
			if err != nil {
				t.Fatalf("Plan() error = %v", err)
			}
			_, err = eng.Apply(plan, opts)
			return err
		},
		"Restore": func() error {
			_, err := eng.Restore(id, RestoreOptions{Force: true})
			return err
		},
		"BackupFiles": func() error {
			_, err := BackupFiles(home, []string{".one"})
			return err
		},
	}
	linkSpec := LinkSpec{Src: "two", Dest: ".two"}
	writeFile(t, filepath.Join(repoRoot, "two"), []byte("repo two"))
	link := filepath.Join(home, ".two")
	mkSymlink(t, filepath.Join(repoRoot, "two"), link)
	writers["Unlink"] = func() error {
		_, err := eng.Unlink([]LinkSpec{linkSpec}, UnlinkOptions{All: true, Restore: true})
		if !isSymlink(t, link) {
			t.Error("Unlink removed the link without the lock")
		}
		return err
	}
	for name, write := range writers {
		t.Run(name, func(t *testing.T) {
			var lockErr *BackupLockError
			if err := write(); !errors.As(err, &lockErr) {
				t.Fatalf("error = %v, want *BackupLockError", err)
			}
			if got, err := os.ReadFile(user); err != nil || string(got) != "user one, edited" {
				t.Errorf("user file = %q (err %v), want it untouched", got, err)
			}
			if sets, err := ListBackups(home); err != nil || len(sets) != 1 {
				t.Errorf("ListBackups = %+v, %v; want only the seeded set", sets, err)
			}
		})
	}
}

func mustBackupFiles(t *testing.T, home string, dests ...string) string {
	t.Helper()
	dir, err := BackupFiles(home, dests)
	if err != nil {
		t.Fatalf("BackupFiles error = %v", err)
	}
	return dir
}

// TestPruneBackups_RefusesWithoutLockFile pins what makes the unlocked
// fallback for shared holders safe: where the lock file cannot be created,
// writers go on but prune deletes nothing.
func TestPruneBackups_RefusesWithoutLockFile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("running as root; permission checks do not apply")
	}
	home := t.TempDir()
	dir := makeBackup(t, home, "1000", time.Unix(1000, 0).UTC(), map[string]string{".x": "x"},
		[]BackupEntry{{Dest: ".x", Kind: BackupKindFile}})
	sets, err := ListBackups(home)
	if err != nil || len(sets) != 1 {
		t.Fatalf("ListBackups = %+v, %v; want one set", sets, err)
	}
	if err := os.Chmod(BackupRoot(home), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(BackupRoot(home), 0o755) })

	release, err := LockBackupWrites(home)
	if err != nil {
		t.Fatalf("LockBackupWrites error = %v, want the unlocked fallback", err)
	}
	release()
	if removed, err := PruneBackups(home, sets, 0); !errors.Is(err, os.ErrPermission) || len(removed) != 0 {
		t.Errorf("PruneBackups = %v, %v; want a permission error", removed, err)
	}
	if got := readString(t, filepath.Join(dir, ".x")); got != "x" {
		t.Errorf("backup copy = %q, want it untouched", got)
	}
}
