//go:build unix

package privilege

import (
	"context"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func stubGroupLookup(t *testing.T, fn func(uid uint32) ([]string, error)) {
	t.Helper()
	orig := lookupGroupIDs
	lookupGroupIDs = fn
	t.Cleanup(func() { lookupGroupIDs = orig })
}

func TestDropCredential_setsTargetUsersSupplementaryGroups(t *testing.T) {
	var gotUID uint32
	stubGroupLookup(t, func(uid uint32) ([]string, error) {
		gotUID = uid
		return []string{"1000", "10", "998", "10"}, nil
	})

	cred := dropCredential(User{Name: "alice", UID: 1000, GID: 1000})

	if gotUID != 1000 {
		t.Errorf("group lookup uid = %d, want 1000", gotUID)
	}
	if cred.Uid != 1000 || cred.Gid != 1000 {
		t.Errorf("Uid/Gid = %d/%d, want 1000/1000", cred.Uid, cred.Gid)
	}
	if cred.NoSetGroups {
		t.Error("NoSetGroups = true: the child would inherit the parent's (root's) groups")
	}
	want := []uint32{1000, 10, 998}
	if !slices.Equal(cred.Groups, want) {
		t.Errorf("Groups = %v, want %v", cred.Groups, want)
	}
}

func TestDropCredential_addsPrimaryGIDWhenLookupOmitsIt(t *testing.T) {
	stubGroupLookup(t, func(uint32) ([]string, error) {
		return []string{"10"}, nil
	})

	cred := dropCredential(User{Name: "alice", UID: 1000, GID: 1000})

	want := []uint32{1000, 10}
	if !slices.Equal(cred.Groups, want) {
		t.Errorf("Groups = %v, want %v", cred.Groups, want)
	}
}

func TestDropCredential_lookupFailureFallsBackToPrimaryGIDOnly(t *testing.T) {
	stubGroupLookup(t, func(uint32) ([]string, error) {
		return nil, errors.New("no such user")
	})

	cred := dropCredential(User{Name: "alice", UID: 1000, GID: 1000})

	if cred.NoSetGroups {
		t.Error("NoSetGroups = true on lookup failure: root's groups would leak")
	}
	if want := []uint32{1000}; !slices.Equal(cred.Groups, want) {
		t.Errorf("Groups = %v, want %v", cred.Groups, want)
	}
}

func TestDropCredential_skipsUnparseableGroupIDs(t *testing.T) {
	stubGroupLookup(t, func(uint32) ([]string, error) {
		return []string{"wheel", "10", "-1", "4294967296"}, nil
	})

	cred := dropCredential(User{Name: "alice", UID: 1000, GID: 1000})

	if want := []uint32{1000, 10}; !slices.Equal(cred.Groups, want) {
		t.Errorf("Groups = %v, want %v", cred.Groups, want)
	}
}

func TestDropCredential_skipsInvalidGIDSentinel(t *testing.T) {
	stubGroupLookup(t, func(uint32) ([]string, error) {
		return []string{"4294967295", "10"}, nil
	})

	cred := dropCredential(User{Name: "alice", UID: 1000, GID: 1000})

	if want := []uint32{1000, 10}; !slices.Equal(cred.Groups, want) {
		t.Errorf("Groups = %v, want %v", cred.Groups, want)
	}
}

func TestDropCredential_capsGroupCountAtPlatformMax(t *testing.T) {
	ids := make([]string, 0, maxGroups()+10)
	for i := range maxGroups() + 10 {
		ids = append(ids, strconv.Itoa(2000+i))
	}
	stubGroupLookup(t, func(uint32) ([]string, error) { return ids, nil })

	cred := dropCredential(User{Name: "alice", UID: 1000, GID: 1000})

	if got := len(cred.Groups); got != maxGroups() {
		t.Fatalf("len(Groups) = %d, want %d", got, maxGroups())
	}
	if cred.Groups[0] != 1000 {
		t.Errorf("Groups[0] = %d, want primary gid 1000", cred.Groups[0])
	}
}

func TestDropCommand_setsExplicitGroupsCredential(t *testing.T) {
	stubGroupLookup(t, func(uint32) ([]string, error) {
		return []string{"10"}, nil
	})

	cmd := dropCommand(context.Background(), []string{"true"}, "/home/alice", User{Name: "alice", UID: 1000, GID: 1000})

	if cmd.SysProcAttr == nil || cmd.SysProcAttr.Credential == nil {
		t.Fatal("SysProcAttr.Credential is nil")
	}
	cred := cmd.SysProcAttr.Credential
	if cred.NoSetGroups {
		t.Error("NoSetGroups = true: the child would inherit root's groups")
	}
	if cred.Uid != 1000 || cred.Gid != 1000 || !slices.Equal(cred.Groups, []uint32{1000, 10}) {
		t.Errorf("Credential = %+v, want uid/gid 1000 with groups [1000 10]", *cred)
	}
	if !slices.Contains(cmd.Env, "HOME=/home/alice") || !slices.Contains(cmd.Env, "USER=alice") {
		t.Errorf("Env = %v, want HOME and USER for alice", cmd.Env)
	}
}

func TestLookupGroupIDs_currentUserIncludesPasswdGID(t *testing.T) {
	acct, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		t.Skipf("current account not resolvable by os/user: %v", err)
	}
	ids, err := lookupGroupIDs(uint32(os.Getuid()))
	if err != nil {
		t.Skipf("groups of current account not resolvable by os/user: %v", err)
	}
	if !slices.Contains(ids, acct.Gid) {
		t.Errorf("lookupGroupIDs(%d) = %v, want it to contain passwd gid %s", os.Getuid(), ids, acct.Gid)
	}
}

// TestDropper_cancelKillsCommand is the YAN-2539 regression pin: a canceled
// context stops the in-flight command and its children promptly. As root (CI's
// Fedora container job) it covers the credential drop; otherwise the direct run.
func TestDropper_cancelKillsCommand(t *testing.T) {
	dir := t.TempDir()
	if os.Geteuid() == 0 {
		t.Setenv("SUDO_USER", "nobody")
		t.Setenv("SUDO_UID", "65534")
		t.Setenv("SUDO_GID", "65534")
		// Only the dropped uid may write the pid file: root signals that pid.
		if err := os.Chmod(filepath.Dir(dir), 0o711); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(dir, 65534, 65534); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	testCancelKills(t, dir, func(ctx context.Context, argv []string) error {
		return NewDropper(ctx).Run(argv, dir)
	})
}

// TestDropCommand_cancelKillsCommand runs the credential-dropping command
// itself without root, by "dropping" to the current user.
func TestDropCommand_cancelKillsCommand(t *testing.T) {
	stubGroupLookup(t, func(uint32) ([]string, error) { return nil, nil })
	u := User{Name: "self", UID: uint32(os.Getuid()), GID: uint32(os.Getgid())}
	dir := t.TempDir()

	testCancelKills(t, dir, func(ctx context.Context, argv []string) error {
		cmd := dropCommand(ctx, argv, dir, u)
		// setgroups(2) needs root; changing to one's own uid and gid does not.
		cmd.SysProcAttr.Credential.NoSetGroups = true
		return cmd.Run()
	})
}

// testCancelKills runs a shell with a background sleep through run, cancels
// the context, and requires run to return and the sleep to die promptly.
func testCancelKills(t *testing.T, dir string, run func(context.Context, []string) error) {
	t.Helper()
	pidfile := filepath.Join(dir, "sleep.pid")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"sh", "-c", `sleep 30 & echo $! > "$1"; wait`, "sh", pidfile})
	}()

	pid := 0
	for deadline := time.Now().Add(5 * time.Second); pid == 0; time.Sleep(20 * time.Millisecond) {
		select {
		case err := <-done:
			t.Fatalf("command exited before cancellation: %v", err)
		default:
		}
		if data, err := os.ReadFile(pidfile); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && n > 0 {
				pid = n
			}
		}
		if pid == 0 && time.Now().After(deadline) {
			t.Fatal("sleep child never started")
		}
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

	cancel()
	// Shorter than the command's 5s WaitDelay, which would otherwise hide a
	// broken Cancel by killing only the direct child.
	select {
	case err := <-done:
		if err == nil {
			t.Error("Run() error = nil, want a cancellation error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("command still running 3s after cancel")
	}

	for deadline := time.Now().Add(2 * time.Second); !processGone(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("sleep child %d survived the cancel", pid)
		}
	}
}

// processGone reports whether pid has exited. A Linux zombie counts: PID 1 of
// a container may never reap an orphan.
func processGone(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return true
	}
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	return err == nil && strings.Contains(string(stat), ") Z ")
}
