package exectest

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec"
)

func TestFake_Output_RoutesByNameAndArgs(t *testing.T) {
	f := NewFake()
	f.AddCommand("git", []string{"status"}, []byte("clean\n"), nil)
	f.AddCommand("git", []string{"status", "--short"}, []byte(""), nil)

	out, err := f.Output("git", "status")
	if err != nil {
		t.Fatalf("Output(git, status) error = %v, want nil", err)
	}
	if got, want := string(out), "clean\n"; got != want {
		t.Errorf("Output(git, status) = %q, want %q", got, want)
	}

	out, err = f.Output("git", "status", "--short")
	if err != nil {
		t.Fatalf("Output(git, status, --short) error = %v, want nil", err)
	}
	if got, want := string(out), ""; got != want {
		t.Errorf("Output(git, status, --short) = %q, want %q", got, want)
	}

	if len(f.Calls) != 2 {
		t.Fatalf("len(Calls) = %d, want 2", len(f.Calls))
	}
	if f.Calls[0].Name != "git" || len(f.Calls[0].Args) != 1 || f.Calls[0].Args[0] != "status" {
		t.Errorf("Calls[0] = %+v, want {git [status]}", f.Calls[0])
	}
}

func TestFake_Output_UnregisteredCommandErrors(t *testing.T) {
	f := NewFake()

	if _, err := f.Output("git", "status"); err == nil {
		t.Error("Output() error = nil, want error for unregistered command")
	}
}

func TestFake_Output_PropagatesCannedError(t *testing.T) {
	f := NewFake()
	wantErr := errors.New("boom")
	f.AddCommand("brew", []string{"list"}, nil, wantErr)

	_, err := f.Output("brew", "list")
	if !errors.Is(err, wantErr) {
		t.Errorf("Output() error = %v, want %v", err, wantErr)
	}
}

func TestFake_Run_RecordsArgv(t *testing.T) {
	f := NewFake()

	if err := f.Run("brew", "install", "git"); err != nil {
		t.Fatalf("Run(brew, install, git) error = %v, want nil", err)
	}

	if len(f.Calls) != 1 {
		t.Fatalf("len(Calls) = %d, want 1", len(f.Calls))
	}
	if f.Calls[0].Name != "brew" || len(f.Calls[0].Args) != 2 ||
		f.Calls[0].Args[0] != "install" || f.Calls[0].Args[1] != "git" {
		t.Errorf("Calls[0] = %+v, want {brew [install git]}", f.Calls[0])
	}
}

func TestFake_Run_PropagatesCannedError(t *testing.T) {
	f := NewFake()
	wantErr := errors.New("install failed")
	f.RunErrors[CommandKey("brew", "install", "git")] = wantErr

	err := f.Run("brew", "install", "git")
	if !errors.Is(err, wantErr) {
		t.Errorf("Run() error = %v, want %v", err, wantErr)
	}
}

func TestFake_Run_UnregisteredCommandSucceeds(t *testing.T) {
	f := NewFake()

	if err := f.Run("brew", "install", "git"); err != nil {
		t.Errorf("Run() error = %v, want nil for unregistered command", err)
	}
}

func TestFake_RunDir_RecordsDirAndArgv(t *testing.T) {
	f := NewFake()

	if err := f.RunDir("/clone/dest", "/clone/dest/install", "--all"); err != nil {
		t.Fatalf("RunDir() error = %v, want nil", err)
	}

	if len(f.Calls) != 1 {
		t.Fatalf("len(Calls) = %d, want 1", len(f.Calls))
	}
	c := f.Calls[0]
	if c.Dir != "/clone/dest" || c.Name != "/clone/dest/install" ||
		len(c.Args) != 1 || c.Args[0] != "--all" {
		t.Errorf("Calls[0] = %+v, want {Dir:/clone/dest Name:/clone/dest/install Args:[--all]}", c)
	}
}

func TestFake_RunDir_PropagatesCannedError(t *testing.T) {
	f := NewFake()
	wantErr := errors.New("post-install failed")
	f.RunErrors[CommandKey("/clone/dest/install", "--all")] = wantErr

	if err := f.RunDir("/clone/dest", "/clone/dest/install", "--all"); !errors.Is(err, wantErr) {
		t.Errorf("RunDir() error = %v, want %v", err, wantErr)
	}
}

func TestFake_LookPath_HitAndMiss(t *testing.T) {
	f := NewFake()
	f.AddPath("git", "/usr/bin/git")

	path, err := f.LookPath("git")
	if err != nil {
		t.Fatalf("LookPath(git) error = %v, want nil", err)
	}
	if got, want := path, "/usr/bin/git"; got != want {
		t.Errorf("LookPath(git) = %q, want %q", got, want)
	}

	if _, err := f.LookPath("nope"); err == nil {
		t.Error("LookPath(nope) error = nil, want error")
	}
}

func TestFake_WithContext_StaysCompatible(t *testing.T) {
	f := NewFake()
	f.AddCommand("git", []string{"status"}, []byte("ok\n"), nil)

	r := exec.WithContext(context.Background(), f)

	out, err := r.Output("git", "status")
	if err != nil {
		t.Fatalf("Output() error = %v, want nil", err)
	}
	if got, want := string(out), "ok\n"; got != want {
		t.Errorf("Output() = %q, want %q", got, want)
	}
	if err := r.Run("brew", "install", "git"); err != nil {
		t.Errorf("Run() error = %v, want nil", err)
	}
	if err := r.RunDir("/d", "cmd", "--flag"); err != nil {
		t.Errorf("RunDir() error = %v, want nil", err)
	}
	if _, err := r.LookPath("git"); err == nil {
		t.Error("LookPath(git) error = nil, want not-found error (Fake unchanged)")
	}

	calls := f.CallsSnapshot()
	if len(calls) != 3 {
		t.Fatalf("len(Calls) = %d, want 3", len(calls))
	}
	if calls[2].Dir != "/d" || calls[2].Name != "cmd" {
		t.Errorf("Calls[2] = %+v, want {Dir:/d Name:cmd}", calls[2])
	}
}

func TestFake_RunWithStdout_RoutesThroughRunStdout(t *testing.T) {
	var buf bytes.Buffer
	f := NewFake()
	if err := exec.RunWithStdout(f, &buf, "pacman", "-S", "x"); err != nil {
		t.Fatal(err)
	}
	if calls := f.CallsSnapshot(); len(calls) != 1 || calls[0].Name != "pacman" {
		t.Errorf("fake calls = %+v", calls)
	}
}
