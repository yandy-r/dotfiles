package backend

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec"
	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/manifest"
)

// TestRepackWinBoat performs an unprivileged real rebuild and metadata/payload
// gate when explicitly supplied a checksum-verified vendor artifact.
func TestRepackWinBoat(t *testing.T) {
	path := os.Getenv("DOTF_TEST_WINBOAT_RPM")
	if path == "" {
		t.Skip("set DOTF_TEST_WINBOAT_RPM to verified vendor RPM")
	}
	out, err := repackStripBuildID(exec.New(), manifest.Package{PkgName: "winboat"}, path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatal(err)
	}
}

// rpmHeaderFixture models an RPM header and evaluates `rpm -qp --qf` queries
// with rpm's scalar ("(none)" when absent) and `[%{TAG}]` array iterator
// (empty when absent, all elements concatenated when present) semantics.
type rpmHeaderFixture struct {
	scalars map[string]string
	arrays  map[string][]string
	reqs    []string
	provs   []string
	dump    []string
}

func baseRPMFixture() *rpmHeaderFixture {
	return &rpmHeaderFixture{
		scalars: map[string]string{
			"NAME":           "sample-app",
			"EPOCHNUM":       "0",
			"VERSION":        "1.2.3",
			"RELEASE":        "1",
			"ARCH":           "x86_64",
			"LICENSE":        "MIT",
			"SUMMARY":        "Sample app",
			"URL":            "https://example.com",
			"DESCRIPTION":    "Sample app description",
			"POSTIN":         "echo installed",
			"FILEDIGESTALGO": "8",
		},
		arrays: map[string][]string{
			"POSTINPROG": {"/bin/sh"},
		},
		reqs:  []string{"/bin/sh"},
		provs: []string{"sample-app = 1.2.3-1"},
		dump: []string{
			"/usr/bin/sample-app 1234 1700000000 deadbeef 0100755 root root 0 0 0 X",
			"/usr/lib/.build-id/aa/bbcc 0 1700000000 00000000 0120777 root root 0 0 0 ../../../../usr/bin/sample-app",
		},
	}
}

func (f *rpmHeaderFixture) evalQF(t *testing.T, qf string) string {
	t.Helper()
	var b strings.Builder
	for i := 0; i < len(qf); {
		if qf[i] == '[' {
			closeBracket := strings.IndexByte(qf[i:], ']')
			if closeBracket != -1 && strings.HasPrefix(qf[i+1:], "%{") {
				body := qf[i+1 : i+closeBracket]
				tagEnd := strings.IndexByte(body, '}')
				if tagEnd != -1 {
					tag := body[2:tagEnd]
					suffix := body[tagEnd+1:]
					if _, isScalar := f.scalars[tag]; isScalar {
						t.Fatalf("rpm queryformat used scalar tag %q inside array iterator", tag)
					}
					for _, v := range f.arrays[tag] {
						b.WriteString(v)
						b.WriteString(suffix)
					}
					i += closeBracket + 1
					continue
				}
			}
		}
		if strings.HasPrefix(qf[i:], "%{") {
			end := strings.IndexByte(qf[i:], '}')
			if end != -1 {
				tag := qf[i+2 : i+end]
				if v, ok := f.scalars[tag]; ok {
					b.WriteString(v)
				} else if vals, ok := f.arrays[tag]; ok && len(vals) > 0 {
					b.WriteString(vals[0])
				} else {
					b.WriteString("(none)")
				}
				i += end + 1
				continue
			}
		}
		b.WriteByte(qf[i])
		i++
	}
	return b.String()
}

type rpmFixtureRunner struct {
	*exectest.Fake
	t           *testing.T
	hdr         *rpmHeaderFixture
	outputCalls []exectest.FakeCall
}

func (r *rpmFixtureRunner) Output(name string, args ...string) ([]byte, error) {
	r.outputCalls = append(r.outputCalls, exectest.FakeCall{Name: name, Args: append([]string(nil), args...)})
	if name == "rpm" {
		for i, a := range args {
			if a == "--qf" && i+1 < len(args) {
				return []byte(r.hdr.evalQF(r.t, args[i+1])), nil
			}
			if a == "-R" {
				return []byte(strings.Join(r.hdr.reqs, "\n") + "\n"), nil
			}
			if a == "--provides" {
				return []byte(strings.Join(r.hdr.provs, "\n") + "\n"), nil
			}
			if a == "--dump" {
				return []byte(strings.Join(r.hdr.dump, "\n") + "\n"), nil
			}
		}
	}
	return nil, errors.New("unexpected command: " + name + " " + strings.Join(args, " "))
}

func (r *rpmFixtureRunner) allCalls() []exectest.FakeCall {
	out := append([]exectest.FakeCall(nil), r.outputCalls...)
	return append(out, r.CallsSnapshot()...)
}

func TestRepackAbortsOnUnsupportedScriptlets(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*rpmHeaderFixture)
		wantErr string
	}{
		{
			name: "pretrans body",
			mutate: func(f *rpmHeaderFixture) {
				f.scalars["PRETRANS"] = "echo pretrans"
				f.arrays["PRETRANSPROG"] = []string{"/bin/sh"}
			},
			wantErr: "pretrans scriptlet",
		},
		{
			name: "pretrans program only",
			mutate: func(f *rpmHeaderFixture) {
				f.arrays["PRETRANSPROG"] = []string{"/sbin/ldconfig"}
			},
			wantErr: "pretrans scriptlet",
		},
		{
			name: "posttrans body",
			mutate: func(f *rpmHeaderFixture) {
				f.scalars["POSTTRANS"] = "update-desktop-database /usr/share/applications"
				f.arrays["POSTTRANSPROG"] = []string{"/bin/sh"}
			},
			wantErr: "posttrans scriptlet",
		},
		{
			name: "posttrans program only",
			mutate: func(f *rpmHeaderFixture) {
				f.arrays["POSTTRANSPROG"] = []string{"/sbin/ldconfig"}
			},
			wantErr: "posttrans scriptlet",
		},
		{
			name: "verifyscript body",
			mutate: func(f *rpmHeaderFixture) {
				f.scalars["VERIFYSCRIPT"] = "test -f /usr/bin/sample-app"
				f.arrays["VERIFYSCRIPTPROG"] = []string{"/bin/sh"}
			},
			wantErr: "verifyscript scriptlet",
		},
		{
			name: "verifyscript program only",
			mutate: func(f *rpmHeaderFixture) {
				f.arrays["VERIFYSCRIPTPROG"] = []string{"/usr/bin/verify-helper"}
			},
			wantErr: "verifyscript scriptlet",
		},
		{
			name: "trigger scriptlet",
			mutate: func(f *rpmHeaderFixture) {
				f.arrays["TRIGGERSCRIPTS"] = []string{"", "echo triggered"}
				f.arrays["TRIGGERSCRIPTPROG"] = []string{"/sbin/ldconfig", "/bin/sh"}
			},
			wantErr: "trigger scriptlets",
		},
		{
			name: "trigger program only",
			mutate: func(f *rpmHeaderFixture) {
				f.arrays["TRIGGERSCRIPTS"] = []string{""}
				f.arrays["TRIGGERSCRIPTPROG"] = []string{"/sbin/ldconfig"}
			},
			wantErr: "trigger scriptlets",
		},
		{
			name: "file-trigger scriptlet",
			mutate: func(f *rpmHeaderFixture) {
				f.arrays["FILETRIGGERSCRIPTS"] = []string{"update-desktop-database"}
				f.arrays["FILETRIGGERSCRIPTPROG"] = []string{"/bin/sh"}
			},
			wantErr: "file-trigger scriptlets",
		},
		{
			name: "file-trigger program only",
			mutate: func(f *rpmHeaderFixture) {
				f.arrays["FILETRIGGERSCRIPTS"] = []string{""}
				f.arrays["FILETRIGGERSCRIPTPROG"] = []string{"/usr/bin/update-desktop-database"}
			},
			wantErr: "file-trigger scriptlets",
		},
		{
			name: "transaction file-trigger scriptlet",
			mutate: func(f *rpmHeaderFixture) {
				f.arrays["TRANSFILETRIGGERSCRIPTS"] = []string{"glib-compile-schemas /usr/share/glib-2.0/schemas"}
				f.arrays["TRANSFILETRIGGERSCRIPTPROG"] = []string{"/bin/sh"}
			},
			wantErr: "transaction file-trigger scriptlets",
		},
		{
			name: "transaction file-trigger program only",
			mutate: func(f *rpmHeaderFixture) {
				f.arrays["TRANSFILETRIGGERSCRIPTS"] = []string{""}
				f.arrays["TRANSFILETRIGGERSCRIPTPROG"] = []string{"/sbin/ldconfig"}
			},
			wantErr: "transaction file-trigger scriptlets",
		},
		{
			name: "file capabilities on non-first file",
			mutate: func(f *rpmHeaderFixture) {
				f.arrays["FILECAPS"] = []string{"", "cap_net_bind_service+ep"}
			},
			wantErr: "file capabilities",
		},
		{
			name: "non-sh interpreter on supported scriptlet",
			mutate: func(f *rpmHeaderFixture) {
				f.arrays["POSTINPROG"] = []string{"/usr/bin/lua"}
			},
			wantErr: "only /bin/sh is preserved",
		},
		{
			name: "multi-arg sh interpreter on supported scriptlet",
			mutate: func(f *rpmHeaderFixture) {
				f.arrays["POSTINPROG"] = []string{"/bin/sh", "-e"}
			},
			wantErr: `interpreter "/bin/sh -e"`,
		},
		{
			name: "program-only supported scriptlet",
			mutate: func(f *rpmHeaderFixture) {
				delete(f.scalars, "POSTIN")
				f.arrays["POSTINPROG"] = []string{"/sbin/ldconfig"}
			},
			wantErr: "only /bin/sh is preserved",
		},
		{
			name: "program-only multi-arg sh scriptlet",
			mutate: func(f *rpmHeaderFixture) {
				delete(f.scalars, "POSTIN")
				f.arrays["POSTINPROG"] = []string{"/bin/sh", "-c", "echo hi"}
			},
			wantErr: `interpreter "/bin/sh -c echo hi"`,
		},
		{
			name: "program-only sh scriptlet",
			mutate: func(f *rpmHeaderFixture) {
				delete(f.scalars, "POSTIN")
				f.arrays["POSTINPROG"] = []string{"/bin/sh"}
			},
			wantErr: "program-only",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hdr := baseRPMFixture()
			tc.mutate(hdr)
			r := &rpmFixtureRunner{Fake: exectest.NewFake(), t: t, hdr: hdr}
			_, err := repackStripBuildID(r, manifest.Package{PkgName: "sample-app"}, "/fake/sample.rpm", t.TempDir())
			if err == nil {
				t.Fatalf("repackStripBuildID() = nil, want error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("repackStripBuildID() error = %q, want substring %q", err.Error(), tc.wantErr)
			}
			for _, c := range r.allCalls() {
				if c.Name == "rpm2cpio" || c.Name == "cpio" || c.Name == "env" || c.Name == "rpmbuild" {
					t.Errorf("repack ran %q after unsupported scriptlet should have aborted", c.Name)
				}
			}
		})
	}
}

func TestQueryRPMMetaCleanPackagePassesGuard(t *testing.T) {
	r := &rpmFixtureRunner{Fake: exectest.NewFake(), t: t, hdr: baseRPMFixture()}
	m, err := queryRPMMeta(r, "/fake/sample.rpm")
	if err != nil {
		t.Fatalf("queryRPMMeta() error = %v", err)
	}
	if m.scripts["post"] != "echo installed" {
		t.Errorf("post script = %q, want %q", m.scripts["post"], "echo installed")
	}
	if err := repackUnsupported(m); err != nil {
		t.Fatalf("repackUnsupported() = %v, want nil", err)
	}
}

func TestGateRepackedRejectsDroppedUnsupportedMetadata(t *testing.T) {
	makeMeta := func() *rpmMeta {
		return &rpmMeta{
			name: "sample-app", epoch: "0", version: "1.2.3", release: "1",
			arch: "x86_64", license: "MIT", summary: "Sample", description: "Sample",
			requires: []string{"/bin/sh"}, provides: []string{"sample-app = 1.2.3-1"},
			digestAlgo: "8",
			dump: []rpmDumpEntry{
				{raw: "/usr/bin/sample-app 1234 1700000000 deadbeef 0100755 root root 0 0 0 X", path: "/usr/bin/sample-app"},
			},
			scripts:     map[string]string{"post": "echo installed"},
			scriptProgs: map[string]string{"post": "/bin/sh"},
		}
	}
	makeRebuilt := func() *rpmMeta {
		m := makeMeta()
		m.release = "1.dotf1.fc42"
		m.provides = []string{"sample-app = 1.2.3-1.dotf1.fc42"}
		return m
	}

	// Baseline clean vendor vs rebuilt passes, including legacy RPMs that omit
	// POSTINPROG (defaulting to /bin/sh when POSTIN is non-empty).
	baseVendor, baseRebuilt := makeMeta(), makeRebuilt()
	if err := gateRepacked(baseVendor, baseRebuilt, baseVendor.dump); err != nil {
		t.Fatalf("baseline gateRepacked() = %v, want nil", err)
	}
	legacyVendor := makeMeta()
	legacyVendor.scriptProgs["post"] = ""
	if err := gateRepacked(legacyVendor, makeRebuilt(), legacyVendor.dump); err != nil {
		t.Fatalf("legacy empty scriptProg gateRepacked() = %v, want nil", err)
	}

	cases := []struct {
		name    string
		mutate  func(*rpmMeta)
		wantErr string
	}{
		{"supported scriptlet interpreter", func(m *rpmMeta) { m.scriptProgs["post"] = "/bin/sh\x1e-e" }, "post scriptlet interpreter"},
		{"pretrans body", func(m *rpmMeta) { m.scripts["pretrans"] = "echo pre" }, "pretrans"},
		{"posttrans body", func(m *rpmMeta) { m.scripts["posttrans"] = "update-desktop-database" }, "posttrans"},
		{"posttrans prog", func(m *rpmMeta) { m.scriptProgs["posttrans"] = "/sbin/ldconfig" }, "posttrans"},
		{"verifyscript body", func(m *rpmMeta) { m.scripts["verifyscript"] = "test -x /usr/bin/sample-app" }, "verifyscript"},
		{"triggers", func(m *rpmMeta) { m.triggers = "echo trig" }, "trigger"},
		{"file triggers", func(m *rpmMeta) { m.fileTriggers = "echo ft" }, "file-trigger"},
		{"trans file triggers", func(m *rpmMeta) { m.transFileTriggers = "echo tft" }, "transaction file-trigger"},
		{"filecaps", func(m *rpmMeta) { m.filecaps = "cap_net_raw=ep" }, "file capabilities"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vendor, rebuilt := makeMeta(), makeRebuilt()
			tc.mutate(vendor)
			err := gateRepacked(vendor, rebuilt, vendor.dump)
			if err == nil {
				t.Fatalf("gateRepacked() = nil, want error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("gateRepacked() error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestQueryRPMMetaShortScriptletReply(t *testing.T) {
	f := exectest.NewFake()
	f.AddCommand("rpm", []string{"-qp", "--nosignature", "--qf", rpmMetaQF, "/fake/bad.rpm"},
		[]byte("sample\n0\n1.0\n1\nx86_64\nMIT\nSum\n(none)\nDesc\n"), nil)
	f.AddCommand("rpm", []string{"-qp", "--nosignature", "--qf", rpmScriptsQF, "/fake/bad.rpm"},
		[]byte("only\x1ftwo"), nil)
	_, err := queryRPMMeta(f, "/fake/bad.rpm")
	if err == nil || !strings.Contains(err.Error(), "unexpected scriptlet reply") {
		t.Fatalf("queryRPMMeta() error = %v, want unexpected scriptlet reply", err)
	}
}
