package symlink

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yandy-r/dotfiles/internal/platform"
)

func TestRequiresDir_GatesPlanAndValidate(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	specs := []LinkSpec{{Src: "f", Dest: ".app/f", Facet: FacetAll, RequiresDir: ".app"}}
	eng, info := NewEngine(repo, home), platform.Info{OS: platform.OSArch}

	for _, want := range []int{0, 1} {
		plan, err := eng.Plan(specs, info, Options{})
		if err != nil {
			t.Fatal(err)
		}
		results, _ := eng.Validate(specs, info, Options{})
		if len(plan.Actions) != want || len(results) != want {
			t.Errorf("actions=%d results=%d, want %d", len(plan.Actions), len(results), want)
		}
		if err := os.MkdirAll(filepath.Join(home, ".app"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBackupFiles(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "a"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	dir, err := BackupFiles(home, []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	sets, err := ListBackups(home)
	if err != nil || len(sets) != 1 || sets[0].Path != dir || len(sets[0].Entries) != 1 {
		t.Errorf("sets = %+v, %v", sets, err)
	}
	if _, err := BackupFiles(home, []string{"../x"}); err == nil {
		t.Error("escaping dest accepted")
	}
	if d, err := BackupFiles(home, []string{"missing"}); err == nil || d != "" {
		t.Errorf("missing source = %q, %v", d, err)
	}
}
