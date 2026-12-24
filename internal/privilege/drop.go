//go:build unix

package privilege

import (
	"context"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"os/user"
	"runtime"
	"strconv"
	"sync"
	"syscall"

	"github.com/yandy-r/dotfiles/internal/exec"
)

// Dropper runs commands as the real user when the current process is root.
type Dropper interface {
	Run(argv []string, home string) error
}

type unixDropper struct{ ctx context.Context }

// NewDropper returns a Dropper that drops root credentials on unix when euid
// is zero. When not root, commands run directly without credential changes.
// Canceling ctx kills the in-flight command and its descendants, as
// exec.WithContext does for a Runner.
func NewDropper(ctx context.Context) Dropper {
	return unixDropper{ctx: ctx}
}

func (d unixDropper) Run(argv []string, home string) error {
	if len(argv) == 0 {
		return errors.New("privilege: empty argv")
	}

	if os.Geteuid() != 0 {
		return exec.WithContext(d.ctx, exec.New()).Run(argv[0], argv[1:]...)
	}

	u, err := RealUser()
	if err != nil {
		return err
	}

	return dropCommand(d.ctx, argv, home, u).Run()
}

// dropCommand builds the command that runs argv as u with u's credentials,
// bound to ctx.
func dropCommand(ctx context.Context, argv []string, home string, u User) *osexec.Cmd {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	// Keep the attributes CommandContext set: its cancel relies on Setpgid.
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Credential = dropCredential(u)
	cmd.Env = dropEnv(u.Name, home)
	cmd.Stdin = os.Stdin
	cmd.Stdout = exec.ChildStdout()
	cmd.Stderr = os.Stderr
	return cmd
}

// lookupGroupIDs returns the supplementary group IDs of the account with the
// given uid. Tests may temporarily override this value.
//
// Release binaries are built with CGO_ENABLED=0. On Linux that makes os/user
// read only /etc/passwd and /etc/group (no NSS: sssd, LDAP, userdb), so a
// directory-only account fails the lookup and falls back to its primary gid.
// On darwin os/user calls libc getgrouplist, which covers Directory Services.
var lookupGroupIDs = func(uid uint32) ([]string, error) {
	acct, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err != nil {
		return nil, err
	}
	return acct.GroupIds()
}

// maxGroups is the most supplementary groups setgroups(2) accepts. Linux
// allows 65536; darwin and the BSDs cap NGROUPS_MAX at 16.
func maxGroups() int {
	if runtime.GOOS == "linux" {
		return 65536
	}
	return 16
}

// invalidGID is (gid_t)-1, which setgroups(2) rejects.
const invalidGID = ^uint32(0)

// groupWarned records the uids already warned about, so a run that drops
// privilege for many commands warns once instead of once per command.
var groupWarned sync.Map

func warnGroupsOnce(uid uint32, format string, args ...any) {
	if _, dup := groupWarned.LoadOrStore(uid, true); dup {
		return
	}
	fmt.Fprintf(os.Stderr, "dotf: warning: "+format+"\n", args...)
}

// dropCredential builds the credential for a child that runs as u: its uid,
// primary gid, and its own supplementary groups. Groups is always set and
// NoSetGroups stays false, so the child never inherits the elevated parent's
// group list. When the account's groups cannot be resolved, the child gets
// only the primary gid (least privilege) and a warning goes to stderr.
func dropCredential(u User) *syscall.Credential {
	groups := []uint32{u.GID}
	ids, err := lookupGroupIDs(u.UID)
	if err != nil {
		warnGroupsOnce(u.UID,
			"cannot resolve supplementary groups for %s (uid %d): %v; running with primary group %d only",
			u.Name, u.UID, err, u.GID)
	}
	limit := maxGroups()
	seen := map[uint32]bool{u.GID: true}
	dropped := 0
	for _, id := range ids {
		gid, err := strconv.ParseUint(id, 10, 32)
		if err != nil || uint32(gid) == invalidGID {
			continue
		}
		g := uint32(gid)
		if seen[g] {
			continue
		}
		seen[g] = true
		if len(groups) >= limit {
			dropped++
			continue
		}
		groups = append(groups, g)
	}
	if dropped > 0 {
		warnGroupsOnce(u.UID,
			"%s (uid %d) has more supplementary groups than this platform allows (%d); %d dropped",
			u.Name, u.UID, limit, dropped)
	}
	return &syscall.Credential{Uid: u.UID, Gid: u.GID, Groups: groups}
}

func dropEnv(user, home string) []string {
	return []string{
		"HOME=" + home,
		"USER=" + user,
		"LOGNAME=" + user,
		"PATH=" + os.Getenv("PATH"),
	}
}

var _ Dropper = unixDropper{}
