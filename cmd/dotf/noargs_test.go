package main

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/exec/exectest"
)

// TestNoArgCommands_RejectStrayArgument covers YAN-2728: a command that takes
// no positional arguments must exit 2 on one before it reads or changes
// anything. Before the fix the flag parser stopped at the stray word, so
// `dotf link extra --dry-run` dropped --dry-run and linked for real.
func TestNoArgCommands_RejectStrayArgument(t *testing.T) {
	type runFn func([]string, io.Writer, io.Writer, exec.Runner) int

	cmds := []struct {
		name string
		run  runFn
		flag string // a valid flag to place after the stray word
	}{
		{"link", runLink, "--dry-run"},
		{"apply", runApply, "--dry-run"},
		{"sysconfig", runSysconfig, "--dry-run"},
		{"lock", runLock, "--dry-run"},
		{"plan", runPlan, "--json"},
		{"doctor", runDoctor, "--json"},
		{"status", runStatus, "--json"},
		{"diff", runDiff, "--json"},
	}

	for _, c := range cmds {
		for _, args := range [][]string{
			{"extra", c.flag},
			{c.flag, "extra"},
			{"extra"},
		} {
			t.Run(c.name+"/"+strings.Join(args, "_"), func(t *testing.T) {
				repoRoot := t.TempDir()
				home := t.TempDir()
				t.Setenv("DOTFILES_ROOT", repoRoot)
				t.Setenv("HOME", home)
				t.Setenv("XDG_CONFIG_HOME", home+"/.config")
				t.Setenv("XDG_CACHE_HOME", home+"/.cache")
				t.Setenv("XDG_STATE_HOME", home+"/.local/state")
				// Make apply non-interactive: exit 2 must win over its exit 3.
				t.Setenv("CI", "true")

				fake := exectest.NewFake()
				var stdout, stderr bytes.Buffer
				code := c.run(args, &stdout, &stderr, fake)

				if code != 2 {
					t.Fatalf("%s %q code = %d, want 2; stderr=%q", c.name, args, code, stderr.String())
				}
				if stdout.Len() != 0 {
					t.Errorf("stdout = %q, want empty", stdout.String())
				}
				if !strings.Contains(stderr.String(), `"extra"`) {
					t.Errorf("stderr = %q, want it to name the stray argument", stderr.String())
				}
				if !strings.Contains(stderr.String(), c.name) {
					t.Errorf("stderr = %q, want it to name the command %q", stderr.String(), c.name)
				}
				if calls := fake.CallsSnapshot(); len(calls) != 0 {
					t.Errorf("runner called %d times before the usage error, want 0: %+v", len(calls), calls)
				}
				entries, err := os.ReadDir(home)
				if err != nil {
					t.Fatalf("ReadDir(home) error = %v", err)
				}
				if len(entries) != 0 {
					t.Errorf("$HOME has %d entries after a rejected run, want 0", len(entries))
				}
			})
		}
	}
}
