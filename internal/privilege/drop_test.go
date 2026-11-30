//go:build unix

package privilege

import (
	"errors"
	"os"
	"os/user"
	"slices"
	"strconv"
	"testing"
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

	cmd := dropCommand([]string{"true"}, "/home/alice", User{Name: "alice", UID: 1000, GID: 1000})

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
