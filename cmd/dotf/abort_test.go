package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/yandy-r/dotfiles/internal/tui"
)

func TestReportAbort(t *testing.T) {
	var stderr bytes.Buffer
	code := reportAbort(&stderr)

	if code != 130 {
		t.Errorf("reportAbort code = %d, want 130", code)
	}
	if got, want := stderr.String(), "dotf: aborted\n"; got != want {
		t.Errorf("reportAbort stderr = %q, want %q", got, want)
	}
}

func TestWizardExit(t *testing.T) {
	t.Run("abort maps to 130 and clean line", func(t *testing.T) {
		var stderr bytes.Buffer
		code := wizardExit(&stderr, tui.ErrAborted)
		if code != 130 {
			t.Errorf("code = %d, want 130", code)
		}
		if got, want := stderr.String(), "dotf: aborted\n"; got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
	})

	t.Run("wrapped abort still classified", func(t *testing.T) {
		var stderr bytes.Buffer
		code := wizardExit(&stderr, fmt.Errorf("run wizard: %w", tui.ErrAborted))
		if code != 130 {
			t.Errorf("code = %d, want 130", code)
		}
	})

	t.Run("real error maps to 1 with diagnostic", func(t *testing.T) {
		var stderr bytes.Buffer
		code := wizardExit(&stderr, errors.New("boom"))
		if code != 1 {
			t.Errorf("code = %d, want 1", code)
		}
		if got, want := stderr.String(), "dotf: boom\n"; got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
	})
}

func TestMapAbortExit(t *testing.T) {
	t.Run("active context leaves code untouched", func(t *testing.T) {
		var stderr bytes.Buffer
		code := 0
		mapAbortExit(context.Background(), &stderr, &code)
		if code != 0 || stderr.Len() != 0 {
			t.Errorf("got code=%d stderr=%q, want 0 and empty", code, stderr.String())
		}
	})

	t.Run("canceled context maps non-usage code to 130", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var stderr bytes.Buffer
		code := 1
		mapAbortExit(ctx, &stderr, &code)
		if code != abortExitCode || stderr.String() != "dotf: aborted\n" {
			t.Errorf("got code=%d stderr=%q, want %d and abort line", code, stderr.String(), abortExitCode)
		}
	})

	t.Run("canceled context preserves exit-2 usage error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var stderr bytes.Buffer
		code := 2
		mapAbortExit(ctx, &stderr, &code)
		if code != 2 || stderr.Len() != 0 {
			t.Errorf("got code=%d stderr=%q, want 2 and empty", code, stderr.String())
		}
	})
}
