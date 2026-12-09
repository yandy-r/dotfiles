package exec

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWithContext_RunDir_PreservesBehavior(t *testing.T) {
	r := WithContext(context.Background(), New())

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "marker"), []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if err := r.RunDir(dir, "test", "-f", "marker"); err != nil {
		t.Errorf("RunDir(dir, test -f marker) error = %v, want nil (should run in dir)", err)
	}

	other := t.TempDir()
	if err := r.RunDir(other, "test", "-f", "marker"); err == nil {
		t.Errorf("RunDir(other, test -f marker) error = nil, want failure (marker absent in other)")
	}
}

func TestWithContext_Output_Uncanceled(t *testing.T) {
	r := WithContext(context.Background(), New())

	out, err := r.Output("echo", "hi")
	if err != nil {
		t.Fatalf("Output() error = %v, want nil", err)
	}
	if got, want := string(out), "hi\n"; got != want {
		t.Errorf("Output() = %q, want %q", got, want)
	}
}

func TestWithContext_PreCanceled_RunFailsFast(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	r := WithContext(ctx, New())
	start := time.Now()
	if err := r.Run("sleep", "30"); err == nil {
		t.Error("Run() error = nil, want error for pre-canceled context")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("Run() took %v with pre-canceled context, want prompt failure", elapsed)
	}
}
