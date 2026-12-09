package brew

import (
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// installerCalled reports whether the official Homebrew installer was invoked
// through f (a constant `bash -c <script> bash <Homebrew/install URL>` call).
func installerCalled(f *exectest.Fake) bool {
	for _, c := range f.CallsSnapshot() {
		if c.Name == "bash" && len(c.Args) == 4 && c.Args[0] == "-c" && c.Args[1] == installScript && strings.Contains(c.Args[3], "Homebrew/install") {
			return true
		}
	}
	return false
}

// brewVerified reports whether the post-install `<bin> --version` check ran.
func brewVerified(f *exectest.Fake, bin string) bool {
	for _, c := range f.CallsSnapshot() {
		if c.Name == bin && len(c.Args) == 1 && c.Args[0] == "--version" {
			return true
		}
	}
	return false
}

func TestApplicable(t *testing.T) {
	tests := []struct {
		name     string
		info     platform.Info
		homebrew string
		want     bool
	}{
		{"macOS always bootstraps", platform.Info{OS: platform.OSMacOS}, "", true},
		{"macOS explicit true bootstraps", platform.Info{OS: platform.OSMacOS}, "true", true},
		{"macOS explicit false skips the bootstrap", platform.Info{OS: platform.OSMacOS}, "false", false},
		{"linux default is a no-op", platform.Info{OS: platform.OSArch}, "", false},
		{"linux opt-in bootstraps linuxbrew", platform.Info{OS: platform.OSDebian}, "true", true},
		{"linux explicit false is a no-op", platform.Info{OS: platform.OSDebian}, "false", false},
		{"linux opt-in on arm64 is declined (no aarch64 bottles)", platform.Info{OS: platform.OSRedHat, Arch: platform.ArchARM64}, "true", false},
		{"linux opt-in on x86_64 still bootstraps", platform.Info{OS: platform.OSRedHat, Arch: platform.ArchX86_64}, "true", true},
		{"unknown never bootstraps", platform.Info{OS: platform.OSUnknown}, "true", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Applicable(tt.info, tt.homebrew); got != tt.want {
				t.Errorf("Applicable(%q, %q) = %v, want %v", tt.info.OS, tt.homebrew, got, tt.want)
			}
		})
	}
}

func TestBootstrap_MacOSInstallsWhenMissing(t *testing.T) {
	f := exectest.NewFake()

	bootstrapped, err := Bootstrap(f, platform.Info{OS: platform.OSMacOS, Arch: platform.ArchARM64}, "")
	if err != nil {
		t.Fatalf("Bootstrap() err = %v, want nil", err)
	}
	if !bootstrapped {
		t.Fatal("Bootstrap() = false, want true (brew absent on macOS)")
	}
	if !installerCalled(f) {
		t.Errorf("installer not invoked; calls=%+v", f.CallsSnapshot())
	}
	if !brewVerified(f, "/opt/homebrew/bin/brew") {
		t.Errorf("post-install check did not run /opt/homebrew/bin/brew --version; calls=%+v", f.CallsSnapshot())
	}
}

func TestBootstrap_NoOpWhenPresent(t *testing.T) {
	f := exectest.NewFake()
	f.AddPath("brew", "/opt/homebrew/bin/brew")

	bootstrapped, err := Bootstrap(f, platform.Info{OS: platform.OSMacOS}, "")
	if err != nil || bootstrapped {
		t.Fatalf("Bootstrap() = (%v, %v), want (false, nil) when brew present", bootstrapped, err)
	}
	if installerCalled(f) {
		t.Error("installer must not run when brew is already on PATH")
	}
}

func TestBootstrap_LinuxDefaultNoOp(t *testing.T) {
	f := exectest.NewFake()

	bootstrapped, err := Bootstrap(f, platform.Info{OS: platform.OSArch}, "")
	if err != nil || bootstrapped {
		t.Fatalf("Bootstrap() = (%v, %v), want (false, nil) on Linux without --homebrew=true", bootstrapped, err)
	}
	if installerCalled(f) {
		t.Error("installer must not run on Linux without --homebrew=true")
	}
}

func TestBootstrap_LinuxOptInInstallsLinuxbrew(t *testing.T) {
	f := exectest.NewFake()

	bootstrapped, err := Bootstrap(f, platform.Info{OS: platform.OSDebian}, "true")
	if err != nil {
		t.Fatalf("Bootstrap() err = %v, want nil", err)
	}
	if !bootstrapped {
		t.Fatal("Bootstrap() = false, want true (linuxbrew opt-in)")
	}
	if !installerCalled(f) {
		t.Errorf("installer not invoked for linuxbrew opt-in; calls=%+v", f.CallsSnapshot())
	}
}

func TestBootstrap_InstallerFailurePropagates(t *testing.T) {
	f := exectest.NewFake()
	f.RunErrors[exectest.CommandKey("bash", installArgs(installerURL)...)] = errors.New("boom")

	bootstrapped, err := Bootstrap(f, platform.Info{OS: platform.OSMacOS}, "")
	if err == nil {
		t.Fatal("Bootstrap() err = nil, want the installer failure")
	}
	if bootstrapped {
		t.Error("Bootstrap() = true on installer failure, want false")
	}
}

// An installer that exits 0 without leaving brew at the expected prefix must
// not be reported as a successful bootstrap.
func TestBootstrap_MissingBrewAfterInstallFails(t *testing.T) {
	f := exectest.NewFake()
	f.RunErrors[exectest.CommandKey("/usr/local/bin/brew", "--version")] = errors.New("no such file or directory")

	bootstrapped, err := Bootstrap(f, platform.Info{OS: platform.OSMacOS, Arch: platform.ArchX86_64}, "")
	if err == nil || !strings.Contains(err.Error(), "/usr/local/bin/brew") {
		t.Fatalf("Bootstrap() err = %v, want a missing-brew error naming /usr/local/bin/brew", err)
	}
	if bootstrapped {
		t.Error("Bootstrap() = true with no brew installed, want false")
	}
}

// TestInstallScript runs the real installer script under bash against local
// file:// URLs, proving a failed download fails the script (the curl | bash
// form exited 0 here) and the installer's own exit status propagates.
func TestInstallScript(t *testing.T) {
	for _, tool := range []string{"bash", "curl"} {
		if _, err := osexec.LookPath(tool); err != nil {
			t.Skipf("%s not available", tool)
		}
	}
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("/bin/bash not available")
	}
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return "file://" + p
	}
	marker := filepath.Join(dir, "ran")
	tests := []struct {
		name    string
		url     string
		wantErr bool
		wantRan bool
	}{
		{"download failure fails", "file://" + filepath.Join(dir, "missing.sh"), true, false},
		{"installer success succeeds", write("ok.sh", "[ \"$NONINTERACTIVE\" = 1 ] || exit 9\ntouch '"+marker+"'\n"), false, true},
		{"installer failure fails", write("bad.sh", "exit 3\n"), true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_ = os.Remove(marker)
			err := osexec.Command("bash", installArgs(tt.url)...).Run()
			if (err != nil) != tt.wantErr {
				t.Fatalf("script err = %v, wantErr %v", err, tt.wantErr)
			}
			_, statErr := os.Stat(marker)
			if ran := statErr == nil; ran != tt.wantRan {
				t.Errorf("installer ran = %v, want %v", ran, tt.wantRan)
			}
		})
	}
}

func TestBinDir(t *testing.T) {
	tests := []struct {
		info platform.Info
		want string
	}{
		{platform.Info{OS: platform.OSMacOS, Arch: platform.ArchARM64}, "/opt/homebrew/bin"},
		{platform.Info{OS: platform.OSMacOS, Arch: platform.ArchX86_64}, "/usr/local/bin"},
		{platform.Info{OS: platform.OSDebian}, "/home/linuxbrew/.linuxbrew/bin"},
		{platform.Info{OS: platform.OSArch}, "/home/linuxbrew/.linuxbrew/bin"},
	}
	for _, tt := range tests {
		if got := BinDir(tt.info); got != tt.want {
			t.Errorf("BinDir(%q/%q) = %q, want %q", tt.info.OS, tt.info.Arch, got, tt.want)
		}
	}
}
