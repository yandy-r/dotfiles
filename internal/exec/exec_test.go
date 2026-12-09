package exec

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestOSRunner_Output_PassesArgvThrough(t *testing.T) {
	r := New()

	out, err := r.Output("echo", "hi")
	if err != nil {
		t.Fatalf("Output() error = %v, want nil", err)
	}
	if got, want := string(out), "hi\n"; got != want {
		t.Errorf("Output() = %q, want %q", got, want)
	}
}

func TestOSRunner_LookPath(t *testing.T) {
	r := New()

	if _, err := r.LookPath("echo"); err != nil {
		t.Errorf("LookPath(%q) error = %v, want nil", "echo", err)
	}

	if _, err := r.LookPath("definitely-not-a-real-command-xyz"); err == nil {
		t.Errorf("LookPath(%q) error = nil, want error", "definitely-not-a-real-command-xyz")
	}
}

func TestOSRunner_RunDir_RunsInWorkingDir(t *testing.T) {
	r := New()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "marker"), []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	// `test -f marker` resolves marker relative to CWD, so it succeeds only
	// when RunDir set the working directory to dir.
	if err := r.RunDir(dir, "test", "-f", "marker"); err != nil {
		t.Errorf("RunDir(dir, test -f marker) error = %v, want nil (should run in dir)", err)
	}

	other := t.TempDir()
	if err := r.RunDir(other, "test", "-f", "marker"); err == nil {
		t.Errorf("RunDir(other, test -f marker) error = nil, want failure (marker absent in other)")
	}
}

var _ Runner = New()

func TestRunWithStdout_RedirectsStdout(t *testing.T) {
	var buf bytes.Buffer
	if err := RunWithStdout(New(), &buf, "echo", "hi"); err != nil {
		t.Fatalf("RunWithStdout: %v", err)
	}
	if buf.String() != "hi\n" {
		t.Errorf("stdout = %q, want %q", buf.String(), "hi\n")
	}
}
