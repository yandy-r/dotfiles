package backend

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yandy-r/dotfiles/internal/manifest"
)

// TestFont_ArchiveChange_RemovesOldDir: after font.archive changes and the
// update extracts the new archive, only the new archive's directory remains.
func TestFont_ArchiveChange_RemovesOldDir(t *testing.T) {
	sha := serveFontArchives(t)
	stubSidecar(t, map[string]string{"Mono.zip": sha, "MonoNL.zip": sha})
	b, dir := newFontTest(t, "Mono Nerd Font")

	if err := b.Install(sidecarFont("Mono"), fontInfo); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if err := b.Update(sidecarFont("MonoNL"), fontInfo); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "MonoNL", "Font-Regular.ttf")); err != nil {
		t.Errorf("new archive not extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Mono")); !os.IsNotExist(err) {
		t.Errorf("old archive directory still present (stat err = %v)", err)
	}
	if ps, _ := b.state(sidecarFont("MonoNL"), fontInfo); ps.State != StateCurrent {
		t.Errorf("state after update = %+v, want current", ps)
	}
}

// TestFont_ArchiveChange_KeepsSharedDir: another installed font package
// whose receipt still records the old archive keeps its directory.
func TestFont_ArchiveChange_KeepsSharedDir(t *testing.T) {
	sha := serveFontArchives(t)
	stubSidecar(t, map[string]string{"Mono.zip": sha, "MonoNL.zip": sha})
	b, dir := newFontTest(t, "Mono Nerd Font")

	if err := b.Install(sidecarFont("Mono"), fontInfo); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	other := Receipt{Package: "other-mono", Backend: manifest.BackendFont, Version: "v1", SHA256: sha, Asset: "Mono.zip"}
	if err := b.receipts.write(other); err != nil {
		t.Fatal(err)
	}
	if err := b.Update(sidecarFont("MonoNL"), fontInfo); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Mono", "Font-Regular.ttf")); err != nil {
		t.Errorf("shared old archive directory removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "MonoNL", "Font-Regular.ttf")); err != nil {
		t.Errorf("new archive not extracted: %v", err)
	}
}

// TestFont_ArchiveChange_FailedExtractKeepsOldDir: the old directory is
// removed only after the new archive extracts successfully.
func TestFont_ArchiveChange_FailedExtractKeepsOldDir(t *testing.T) {
	sha := serveFontArchives(t)
	stubSidecar(t, map[string]string{"Mono.zip": sha})
	b, dir := newFontTest(t, "Mono Nerd Font")

	if err := b.Install(sidecarFont("Mono"), fontInfo); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if err := b.Update(sidecarFont("MonoNL"), fontInfo); err == nil {
		t.Fatal("Update() error = nil, want sidecar failure")
	}
	if _, err := os.Stat(filepath.Join(dir, "Mono", "Font-Regular.ttf")); err != nil {
		t.Errorf("old archive directory removed after failed update: %v", err)
	}
}

// TestFont_SameArchive_KeepsDir: reinstalling the same archive never
// removes its own directory.
func TestFont_SameArchive_KeepsDir(t *testing.T) {
	sha := serveFontArchives(t)
	stubSidecar(t, map[string]string{"Mono.zip": sha})
	b, dir := newFontTest(t, "Mono Nerd Font")

	if err := b.Install(sidecarFont("Mono"), fontInfo); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if err := b.Update(sidecarFont("Mono"), fontInfo); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Mono", "Font-Regular.ttf")); err != nil {
		t.Errorf("same-archive directory removed: %v", err)
	}
}

// TestFont_ArchiveChange_UnsafeRecordedNames: a previous receipt naming a
// path outside the fonts directory never causes a deletion there, and the
// fonts directory itself survives an empty or dot recorded name.
func TestFont_ArchiveChange_UnsafeRecordedNames(t *testing.T) {
	for _, asset := range []string{"../outside.zip", "..zip", ".zip", "sub/Mono.zip"} {
		t.Run(asset, func(t *testing.T) {
			sha := serveFontArchives(t)
			stubSidecar(t, map[string]string{"MonoNL.zip": sha})
			b, dir := newFontTest(t, "Mono Nerd Font")

			outside := filepath.Join(filepath.Dir(dir), "outside")
			if err := os.MkdirAll(outside, 0o755); err != nil {
				t.Fatal(err)
			}
			keep := filepath.Join(outside, "keep.ttf")
			if err := os.WriteFile(keep, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			rec := Receipt{Package: "mono", Backend: manifest.BackendFont, Version: "v1", SHA256: sha, Asset: asset}
			if err := b.receipts.write(rec); err != nil {
				t.Fatal(err)
			}
			if err := b.Install(sidecarFont("MonoNL"), fontInfo); err != nil {
				t.Fatalf("Install() error = %v", err)
			}
			if _, err := os.Stat(keep); err != nil {
				t.Errorf("file outside fonts directory removed for asset %q: %v", asset, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "MonoNL", "Font-Regular.ttf")); err != nil {
				t.Errorf("new archive not extracted for asset %q: %v", asset, err)
			}
		})
	}
}

// TestFont_RemoveStaleFontDir_Guards exercises the deletion guard directly:
// separator, dot and empty names remove nothing.
func TestFont_RemoveStaleFontDir_Guards(t *testing.T) {
	b, dir := newFontTest(t, "")
	writeFontDir(t, dir, "Mono")

	for _, old := range []string{"", ".", "..", "/", "../Mono", "sub/Mono", "/Mono"} {
		b.removeStaleFontDir(dir, "mono", old, "MonoNL")
		if _, err := os.Stat(filepath.Join(dir, "Mono", "a.ttf")); err != nil {
			t.Errorf("removeStaleFontDir(%q) removed the fonts directory contents: %v", old, err)
		}
	}
	b.removeStaleFontDir(dir, "mono", "Mono", "MonoNL")
	if _, err := os.Stat(filepath.Join(dir, "Mono")); !os.IsNotExist(err) {
		t.Errorf("removeStaleFontDir(Mono) left directory (stat err = %v)", err)
	}
}

// TestFont_RemoveStaleFontDir_UnlinksSymlinkWithoutFollowing proves
// os.RemoveAll drops a symlink in the fonts directory without touching what it
// points to outside the fonts directory.
func TestFont_RemoveStaleFontDir_UnlinksSymlinkWithoutFollowing(t *testing.T) {
	b, dir := newFontTest(t, "")
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(outside, "keep.ttf")
	if err := os.WriteFile(keep, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "Mono")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	b.removeStaleFontDir(dir, "mono", "Mono", "MonoNL")

	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Errorf("symlink %q still present (lstat err = %v)", link, err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("symlink target file %q was removed: %v", keep, err)
	}
}
