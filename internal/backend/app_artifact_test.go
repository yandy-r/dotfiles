package backend

import (
	"bytes"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yandy-r/dotfiles/internal/exec/exectest"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// fakeHTTPGet stubs httpGet, serving body by URL path suffix.
func fakeHTTPGet(t *testing.T, files map[string][]byte) {
	t.Helper()
	orig := httpGet
	httpGet = func(url string) (*http.Response, error) {
		for suffix, body := range files {
			if strings.HasSuffix(url, suffix) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, nil
			}
		}
		return nil, os.ErrNotExist
	}
	t.Cleanup(func() { httpGet = orig })
}

// TestAppArtifactLifecycle covers Install → Installed → Update(checksum
// mismatch leaves old file + desktop untouched) → Remove.
func TestAppArtifactLifecycle(t *testing.T) {
	dataHome := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)
	elf := make([]byte, 20)
	copy(elf, "\x7fELF\x02\x01")
	elf[18] = 62
	png := []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("i", 8))
	fakeHTTPGet(t, map[string][]byte{"test.AppImage": elf, "icon.png": png})

	pkg := manifest.Package{
		Name:    "test-app",
		Backend: manifest.BackendAppArtifact,
		URL:     "https://vendor.example/test.AppImage",
		App:     &manifest.AppInstall{Icon: "https://vendor.example/icon.png"},
	}
	info := platform.Info{OS: platform.OSRedHat, Arch: platform.ArchX86_64, Desktop: true}
	b := newAppArtifactBackend(exectest.NewFake())
	if err := b.Install(pkg, platform.Info{OS: platform.OSRedHat, Arch: platform.ArchARM64, Desktop: true}); err == nil {
		t.Fatal("Install accepted x86_64 ELF on arm64")
	}

	if err := b.Install(pkg, info); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	ok, err := b.Installed(pkg, info)
	if err != nil || !ok {
		t.Fatalf("Installed() = %v, %v; want true, nil", ok, err)
	}
	appDir := filepath.Join(dataHome, "dotf", "apps", "test-app")
	got, _ := os.ReadFile(filepath.Join(appDir, "test-app.AppImage"))
	desktop := filepath.Join(dataHome, "applications", "dotf-test-app.desktop")
	entry, _ := os.ReadFile(desktop)
	if !bytes.Equal(got, elf) {
		t.Errorf("installed binary = %q, want ELF payload", got)
	}
	if !bytes.Contains(entry, []byte(`Exec="`+filepath.Join(appDir, "test-app.AppImage")+`"`)) {
		t.Errorf("desktop entry missing quoted Exec path:\n%s", entry)
	}

	// Update with a wrong checksum must fail and change nothing.
	pkg.SHA256 = hex.EncodeToString(bytes.Repeat([]byte{0}, 32))
	if err := b.Update(pkg, info); err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
		t.Fatalf("Update() error = %v; want SHA256 mismatch", err)
	}
	got2, _ := os.ReadFile(filepath.Join(appDir, "test-app.AppImage"))
	entry2, _ := os.ReadFile(desktop)
	if !bytes.Equal(got2, elf) || !bytes.Equal(entry2, entry) {
		t.Error("failed Update modified the installed binary or desktop entry")
	}
	if ok, _ := b.Installed(pkg, info); !ok {
		t.Error("Installed() = false after failed Update, want true")
	}

	if err := b.Remove(pkg, info); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if ok, err := b.Installed(pkg, info); err != nil || ok {
		t.Fatalf("Installed() after Remove = %v, %v; want false, nil", ok, err)
	}
}

// TestAppArtifactStableAppImageName: a bare AppImage is stored under a
// version-free name derived from the package, so an in-app self-updater
// (electron-updater overwrites in place only when the filename carries no
// x.y.z version) cannot strand the dotf launcher on a deleted versioned file.
func TestAppArtifactStableAppImageName(t *testing.T) {
	dataHome := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)
	elf := make([]byte, 20)
	copy(elf, "\x7fELF\x02\x01")
	elf[18] = 62
	fakeHTTPGet(t, map[string][]byte{"T3-Code-0.1.7-x86_64.AppImage": elf})

	pkg := manifest.Package{
		Name:    "t3-code-client",
		Backend: manifest.BackendAppArtifact,
		URL:     "https://vendor.example/v0.1.7/T3-Code-0.1.7-x86_64.AppImage",
	}
	info := platform.Info{OS: platform.OSRedHat, Arch: platform.ArchX86_64, Desktop: true}
	b := newAppArtifactBackend(exectest.NewFake())
	if err := b.Install(pkg, info); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	appDir := filepath.Join(dataHome, "dotf", "apps", "t3-code-client")
	want := filepath.Join(appDir, "t3-code-client.AppImage")
	if fi, err := os.Lstat(want); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("stable AppImage %s missing: %v", want, err)
	}
	if _, err := os.Lstat(filepath.Join(appDir, "T3-Code-0.1.7-x86_64.AppImage")); err == nil {
		t.Error("versioned upstream filename still present; want only the stable name")
	}
	entry, _ := os.ReadFile(filepath.Join(dataHome, "applications", "dotf-t3-code-client.desktop"))
	if !bytes.Contains(entry, []byte(`Exec="`+want+`"`)) {
		t.Errorf("desktop entry Exec not the stable path:\n%s", entry)
	}

	// Simulate the app self-updating in place (same stable path, new bytes):
	// dotf must still consider it installed.
	upd := append([]byte(nil), elf...)
	upd[19] = 0
	if err := os.WriteFile(want, append(upd, 'x'), 0o755); err != nil {
		t.Fatal(err)
	}
	if ok, err := b.Installed(pkg, info); err != nil || !ok {
		t.Fatalf("Installed() after in-place self-update = %v, %v; want true", ok, err)
	}
}

// TestDesktopEntryManifestLauncherFields: manifest app metadata (exec_args,
// startup_wm_class, mime_type, categories) is emitted into the generated entry
// and overrides same-named vendor keys, while Exec and Icon stay dotf-owned.
func TestDesktopEntryManifestLauncherFields(t *testing.T) {
	pkg := manifest.Package{Name: "t3", App: &manifest.AppInstall{
		DesktopName:    "T3 Code",
		Categories:     "Development;",
		ExecArgs:       "%U",
		StartupWMClass: "t3code",
		MimeType:       "x-scheme-handler/t3code;x-scheme-handler/t3code-dev;",
	}}
	vendor := map[string]string{
		"StartupWMClass": "vendor-class",
		"MimeType":       "text/plain;",
		"Exec":           "/evil %f", // not in vendorKeys in practice, must never win
		"Comment":        "Vendor comment",
	}
	e, err := desktopEntry(pkg, "/opt/t3/T3.AppImage", "/opt/t3/icon.png", vendor, "")
	if err != nil {
		t.Fatalf("desktopEntry() error = %v", err)
	}
	for _, want := range []string{
		"Name=T3 Code\n",
		"Categories=Development;\n",
		"StartupWMClass=t3code\n",
		"MimeType=x-scheme-handler/t3code;x-scheme-handler/t3code-dev;\n",
		`Exec="/opt/t3/T3.AppImage" %U` + "\n",
		"Icon=/opt/t3/icon.png\n",
		"Comment=Vendor comment\n",
	} {
		if !bytes.Contains(e, []byte(want)) {
			t.Errorf("desktop entry missing %q:\n%s", want, e)
		}
	}
	for _, bad := range []string{"vendor-class", "text/plain", "/evil"} {
		if bytes.Contains(e, []byte(bad)) {
			t.Errorf("desktop entry leaked %q:\n%s", bad, e)
		}
	}

	// Without manifest fields, vendor StartupWMClass/MimeType are still copied.
	plain, err := desktopEntry(manifest.Package{Name: "x"}, "/run", "", map[string]string{"StartupWMClass": "v", "MimeType": "a/b;"}, "")
	if err != nil {
		t.Fatalf("desktopEntry() error = %v", err)
	}
	if !bytes.Contains(plain, []byte("StartupWMClass=v\n")) || !bytes.Contains(plain, []byte("MimeType=a/b;\n")) {
		t.Errorf("vendor keys not preserved without manifest override:\n%s", plain)
	}

	// A newline in a manifest-supplied value is rejected like any other key.
	bad := manifest.Package{Name: "x", App: &manifest.AppInstall{MimeType: "a/b;\nExec=evil"}}
	if _, err := desktopEntry(bad, "/run", "", nil, ""); err == nil {
		t.Error("newline in manifest mime_type: want error")
	}
}

func TestDesktopEntryQuotesAndRejectsNewline(t *testing.T) {
	e, err := desktopEntry(manifest.Package{Name: "x"}, "/opt/my app/run", "", nil, "")
	if err != nil {
		t.Fatalf("desktopEntry() error = %v", err)
	}
	if !bytes.Contains(e, []byte(`Exec="/opt/my app/run"`)) {
		t.Errorf("Exec not space-quoted: %s", e)
	}
	if _, err := desktopEntry(manifest.Package{Name: "x"}, "/a\nc", "", nil, ""); err == nil {
		t.Error("newline in exec path: want error")
	}
	if _, err := desktopEntry(manifest.Package{Name: "x"}, "/run", "", map[string]string{"Comment": "a\nb"}, ""); err == nil {
		t.Error("newline in vendor value: want error")
	}
}

// TestDesktopEntryExecFieldCode: Exec always carries the file/URL field code
// launchers need (GIO reports supports_uris only with %u/%U), outside the
// quoted path. Manifest exec_args win, then the vendor's code, then a default
// derived from MimeType.
func TestDesktopEntryExecFieldCode(t *testing.T) {
	const path = "/opt/zed/bin/zed"
	quoted := `Exec="` + path + `"`
	cases := []struct {
		name      string
		app       *manifest.AppInstall
		vendor    map[string]string
		fieldCode string
		want      string
	}{
		{"scheme handler defaults to %U", nil,
			map[string]string{"MimeType": "text/plain;application/x-zerosize;x-scheme-handler/zed;"}, "", quoted + " %U\n"},
		{"file mime defaults to %F", nil,
			map[string]string{"MimeType": "text/plain;"}, "", quoted + " %F\n"},
		{"no mime gets no field code", nil, nil, "", quoted + "\n"},
		{"blank mime gets no field code", nil, map[string]string{"MimeType": " ; "}, "", quoted + "\n"},
		{"vendor code preserved over default", nil,
			map[string]string{"MimeType": "text/plain;"}, "%u", quoted + " %u\n"},
		{"vendor code preserved without mime", nil, nil, "%f", quoted + " %f\n"},
		{"vendor url code preserved for scheme handler", nil,
			map[string]string{"MimeType": "x-scheme-handler/zed;"}, "%u", quoted + " %u\n"},
		{"vendor file code upgraded for scheme handler", &manifest.AppInstall{MimeType: "text/plain;x-scheme-handler/app;"},
			nil, "%F", quoted + " %U\n"},
		{"manifest mime drives default", &manifest.AppInstall{MimeType: "x-scheme-handler/app;"},
			nil, "", quoted + " %U\n"},
		{"exec_args field code not doubled", &manifest.AppInstall{ExecArgs: "--new-window %F", MimeType: "x-scheme-handler/app;"},
			nil, "%U", quoted + " --new-window %F\n"},
		{"embedded exec_args code not doubled", &manifest.AppInstall{ExecArgs: "--url=%u", MimeType: "x-scheme-handler/app;"},
			nil, "", quoted + " --url=%u\n"},
		{"escaped percent is not a code", &manifest.AppInstall{ExecArgs: "--fmt=%%u", MimeType: "x-scheme-handler/app;"},
			nil, "", quoted + " --fmt=%%u %U\n"},
		{"exec_args without code still get one", &manifest.AppInstall{ExecArgs: "--ozone-platform=wayland"},
			map[string]string{"MimeType": "x-scheme-handler/app;"}, "", quoted + " --ozone-platform=wayland %U\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, err := desktopEntry(manifest.Package{Name: "zed", App: tc.app}, path, "", tc.vendor, tc.fieldCode)
			if err != nil {
				t.Fatalf("desktopEntry() error = %v", err)
			}
			if !bytes.Contains(e, []byte("\n"+tc.want)) {
				t.Errorf("want line %q in:\n%s", tc.want, e)
			}
		})
	}
}

func TestHasFieldCode(t *testing.T) {
	for in, want := range map[string]bool{
		`"/opt/app" %U`:         true,
		`"/opt/app" --url=%u`:   true,
		`"/opt/app" --x=%f.txt`: true,
		`"/opt/app" %%u`:        false,
		`"/opt/app" %%%F`:       true,
		`"/opt/app" %i %c`:      false,
		`"/opt/app" 100%`:       false,
	} {
		if got := hasFieldCode(in); got != want {
			t.Errorf("hasFieldCode(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestExecFieldCode(t *testing.T) {
	for in, want := range map[string]string{
		"zed %U":                     "%U",
		"/usr/bin/app --flag %f":     "%f",
		"app %u %F":                  "%u",
		"app":                        "",
		"app --name=%U":              "", // embedded, not a standalone argument
		"app %i %c %k":               "",
		`"/opt/my app/run" %F --foo`: "%F",
	} {
		if got := execFieldCode(in); got != want {
			t.Errorf("execFieldCode(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestAppArtifactPreservesVendorFieldCode: a tarball app whose vendor .desktop
// declares `Exec=zed %u` (distinct from the %U MIME default) gets that code on dotf's Exec, and an Update rewrites a
// stale pre-fix entry (no field code) and refreshes the desktop database.
func TestAppArtifactPreservesVendorFieldCode(t *testing.T) {
	dataHome := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)
	elf := make([]byte, 20)
	copy(elf, "\x7fELF\x02\x01")
	elf[18] = 62
	vendorDesktop := "[Desktop Entry]\nName=Zed\nExec=zed %u\n" +
		"MimeType=text/plain;application/x-zerosize;x-scheme-handler/zed;\n" +
		"[Desktop Action NewWorkspace]\nExec=zed --new %F\n"
	archive := buildTarGz(t, map[string]tarEntry{
		"zed.app/bin/zed": {data: elf, mode: 0o755},
		"zed.app/share/applications/dev.zed.Zed.desktop": {data: []byte(vendorDesktop), mode: 0o644},
	})
	fakeHTTPGet(t, map[string][]byte{"zed-linux-x86_64.tar.gz": archive})

	pkg := manifest.Package{
		Name:    "zed-test",
		Backend: manifest.BackendAppArtifact,
		URL:     "https://vendor.example/zed-linux-x86_64.tar.gz",
		Binary:  "zed.app/bin/zed",
		App:     &manifest.AppInstall{Desktop: "zed.app/share/applications/dev.zed.Zed.desktop"},
	}
	info := platform.Info{OS: platform.OSRedHat, Arch: platform.ArchX86_64, Desktop: true}
	fake := exectest.NewFake()
	fake.AddPath("update-desktop-database", "/usr/bin/update-desktop-database")
	b := newAppArtifactBackend(fake)
	if err := b.Install(pkg, info); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	appDir := filepath.Join(dataHome, "dotf", "apps", "zed-test")
	desktop := filepath.Join(dataHome, "applications", "dotf-zed-test.desktop")
	wantExec := `Exec="` + filepath.Join(appDir, "zed.app", "bin", "zed") + `" %u` + "\n"
	entry, _ := os.ReadFile(desktop)
	if !bytes.Contains(entry, []byte(wantExec)) {
		t.Fatalf("desktop entry missing %q:\n%s", wantExec, entry)
	}
	if bytes.Contains(entry, []byte("--new")) {
		t.Errorf("action Exec leaked into the main entry:\n%s", entry)
	}

	// A pre-fix entry (no field code) is rewritten by Update.
	stale := bytes.Replace(entry, []byte(" %u\n"), []byte("\n"), 1)
	if err := os.WriteFile(desktop, stale, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.Update(pkg, info); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if got, _ := os.ReadFile(desktop); !bytes.Contains(got, []byte(wantExec)) {
		t.Errorf("Update did not rewrite stale entry:\n%s", got)
	}
	refreshes := 0
	for _, c := range fake.CallsSnapshot() {
		if c.Name == "update-desktop-database" {
			refreshes++
		}
	}
	if refreshes != 2 {
		t.Errorf("update-desktop-database ran %d times, want 2 (install + update)", refreshes)
	}
}

func TestAppPaths_IgnoresRelativeXDG(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "relative/data")

	appDir, desktop, err := appPaths("demo")
	if err != nil {
		t.Fatalf("appPaths() with relative XDG_DATA_HOME error = %v", err)
	}
	wantApp := filepath.Join(home, ".local", "share", "dotf", "apps", "demo")
	wantDesktop := filepath.Join(home, ".local", "share", "applications", "dotf-demo.desktop")
	if appDir != wantApp || desktop != wantDesktop {
		t.Errorf("appPaths() = (%q, %q), want (%q, %q)", appDir, desktop, wantApp, wantDesktop)
	}
}
