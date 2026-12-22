package toolchain

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeInstallTestRepo(t *testing.T, definitions map[string]string) string {
	t.Helper()
	repo := t.TempDir()
	for rel, data := range definitions {
		path := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func TestToolchainInstallationReportsStaticStateWithoutSideEffects(t *testing.T) {
	host := runtime.GOOS + "/" + runtime.GOARCH
	otherHost := "plan9/386"
	if host == otherHost {
		otherHost = "darwin/arm64"
	}
	repo := writeInstallTestRepo(t, map[string]string{
		"lfsreq/toolchain.json": `{
  "name": "inst-lfs-req",
  "version": "1",
  "tools": {"cc": "lfs-cc", "cxx": "lfs-cxx", "ar": "lfs-ar", "ld": "lfs-ld"},
  "installations": {"` + host + `": {"method": "lfs", "file": "fixture.zip", "root_dir": "."}}
}`,
		"httpinst/toolchain.json": `{
  "name": "inst-http-req",
  "version": "2",
  "tools": {"cc": "http-cc", "cxx": "http-cxx", "ar": "http-ar", "ld": "http-ld"},
  "installations": {"` + host + `": {"method": "http", "file": "fixture.zip", "root_dir": ".", "url": "https://example.invalid/secret-token/archive.zip", "sha256": "` + strings.Repeat("a", 64) + `"}}
}`,
		"mismatch/toolchain.json": `{
  "name": "inst-mismatch",
  "version": "1",
  "tools": {"cc": "cc", "cxx": "c++", "ar": "ar", "ld": "ld"},
  "installations": {"` + otherHost + `": {"method": "lfs", "file": "fixture.zip", "root_dir": "."}}
}`,
		"plain/toolchain.json": `{
  "name": "inst-plain",
  "tools": {"cc": "/bin/cc", "cxx": "/bin/cxx", "ar": "/bin/ar", "ld": "/bin/ld"}
}`,
	})
	toolchainsDir := filepath.Join(t.TempDir(), "toolchains")
	m := &Manager{}
	m.RegisterRepoNamed("instrepo", repo, toolchainsDir)

	req, ok := m.ToolchainInstallation("inst-lfs-req")
	if !ok || req.State != InstallationRequired || req.Method != "lfs" || req.Reason == "" {
		t.Fatalf("lfs required installation = %+v, %v", req, ok)
	}
	httpReq, ok := m.ToolchainInstallation("inst-http-req")
	if !ok || httpReq.State != InstallationRequired || httpReq.Method != "http" || httpReq.Reason == "" {
		t.Fatalf("http required installation = %+v, %v", httpReq, ok)
	}
	for _, text := range []string{req.Method, req.Reason, httpReq.Method, httpReq.Reason} {
		if strings.Contains(text, "secret-token") || strings.Contains(text, "https://") || strings.Contains(text, strings.Repeat("a", 64)) {
			t.Fatalf("installation readiness leaked archive metadata: %q", text)
		}
	}
	if _, ok := m.ToolchainInstallation("inst-plain"); ok {
		t.Fatal("toolchain without installations reported installation state")
	}
	if _, ok := m.ToolchainInstallation("host"); ok {
		t.Fatal("host toolchain reported installation state")
	}
	if _, ok := m.ToolchainInstallation("inst-mismatch"); ok {
		t.Fatal("platform-mismatched toolchain reported installation state")
	}
	if _, err := m.GetToolchain("inst-mismatch"); err == nil {
		t.Fatal("platform-mismatched toolchain registered without error")
	}
	if _, err := os.Stat(toolchainsDir); !os.IsNotExist(err) {
		t.Fatalf("readiness query created toolchains directory: %v", err)
	}

	parent := filepath.Join(toolchainsDir, runtime.GOOS, runtime.GOARCH, "inst-lfs-req")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(toolchainsDir, "_locks", runtime.GOOS, runtime.GOARCH, "inst-lfs-req"), 0o755); err != nil {
		t.Fatal(err)
	}
	m2 := &Manager{}
	m2.RegisterRepoNamed("instrepo", repo, toolchainsDir)
	stillRequired, ok := m2.ToolchainInstallation("inst-lfs-req")
	if !ok || stillRequired.State != InstallationRequired {
		t.Fatalf("parent/lock directory counted as installed: %+v, %v", stillRequired, ok)
	}

	exact := filepath.Join(parent, "1")
	if err := os.MkdirAll(exact, 0o755); err != nil {
		t.Fatal(err)
	}
	m3 := &Manager{}
	m3.RegisterRepoNamed("instrepo", repo, toolchainsDir)
	installed, ok := m3.ToolchainInstallation("inst-lfs-req")
	if !ok || installed.State != InstallationInstalled || installed.Method != "lfs" || installed.Reason != "" {
		t.Fatalf("installed state = %+v, %v", installed, ok)
	}
	tc, err := m3.GetToolchain("inst-lfs-req")
	if err != nil || tc.InstallPath != exact {
		t.Fatalf("installed toolchain = %+v, %v", tc, err)
	}
}

func TestToolchainInstallationDynamicHandlerIsIndeterminate(t *testing.T) {
	m := &Manager{extensions: map[string]*Toolchain{}}
	called := false
	m.SetOnMissing("dynamic-install", func(string) (*Toolchain, error) {
		called = true
		return &Toolchain{Name: "dynamic-install"}, nil
	})
	got, ok := m.ToolchainInstallation("dynamic-install")
	if !ok || got.State != InstallationIndeterminate || got.Method != "" || got.Reason == "" {
		t.Fatalf("dynamic installation = %+v, %v", got, ok)
	}
	if called {
		t.Fatal("installation readiness invoked dynamic handler")
	}
	installed := &Toolchain{Name: "dynamic-installed", InstallPath: t.TempDir()}
	if err := m.RegisterToolchain(installed.Name, installed); err != nil {
		t.Fatal(err)
	}
	m.SetOnMissing(installed.Name, func(string) (*Toolchain, error) {
		called = true
		return installed, nil
	})
	got, ok = m.ToolchainInstallation(installed.Name)
	if !ok || got.State != InstallationInstalled || got.Reason != "" {
		t.Fatalf("dynamic installed path = %+v, %v", got, ok)
	}
	if called {
		t.Fatal("installed dynamic toolchain invoked handler")
	}
}

func TestToolchainInstallationRefreshesExactDirectoryPerCall(t *testing.T) {
	host := runtime.GOOS + "/" + runtime.GOARCH
	repo := writeInstallTestRepo(t, map[string]string{
		"refresh/toolchain.json": `{
  "name": "inst-refresh",
  "version": "7",
  "tools": {"cc": "cc", "cxx": "c++", "ar": "ar", "ld": "ld"},
  "installations": {"` + host + `": {"method": "lfs", "file": "fixture.zip", "root_dir": "."}}
}`,
	})
	toolchainsDir := filepath.Join(t.TempDir(), "toolchains")
	exact := filepath.Join(toolchainsDir, runtime.GOOS, runtime.GOARCH, "inst-refresh", "7")
	handlerCalls := 0
	m := &Manager{}
	m.RegisterRepoNamed("refreshrepo", repo, toolchainsDir)
	// Replace the static installation handler so any accidental call is caught.
	m.SetOnMissing("inst-refresh", func(string) (*Toolchain, error) {
		handlerCalls++
		return nil, os.ErrPermission
	})

	checkView := func(wantState, wantPath string) {
		t.Helper()
		tc, inst, ok := m.ToolchainReadinessView("inst-refresh")
		if !ok || inst.State != wantState {
			t.Fatalf("view installation = %+v, %v; want %s", inst, ok, wantState)
		}
		if tc == nil || tc.InstallPath != wantPath {
			t.Fatalf("view toolchain = %+v, want InstallPath %q", tc, wantPath)
		}
		if got, ok := m.ToolchainInstallation("inst-refresh"); !ok || got.State != wantState {
			t.Fatalf("ToolchainInstallation = %+v, %v; want %s", got, ok, wantState)
		}
		if handlerCalls != 0 {
			t.Fatalf("readiness view invoked installation handler %d time(s)", handlerCalls)
		}
		if _, err := os.Stat(filepath.Join(toolchainsDir, "_locks")); !os.IsNotExist(err) {
			t.Fatalf("readiness view created locks: %v", err)
		}
	}

	// Registered while absent; registry snapshot stays empty while the view
	// observes directory creation and removal.
	checkView(InstallationRequired, "")
	snapshot, err := m.GetToolchain("inst-refresh")
	if err != nil || snapshot.InstallPath != "" {
		t.Fatalf("initial registry snapshot = %+v, %v", snapshot, err)
	}
	if err := os.MkdirAll(exact, 0o755); err != nil {
		t.Fatal(err)
	}
	checkView(InstallationInstalled, exact)
	snapshot, err = m.GetToolchain("inst-refresh")
	if err != nil || snapshot.InstallPath != "" {
		t.Fatalf("registry snapshot mutated after directory appeared: %+v, %v", snapshot, err)
	}
	if err := os.RemoveAll(exact); err != nil {
		t.Fatal(err)
	}
	checkView(InstallationRequired, "")

	// Reverse direction: registered while installed, then directory removed.
	if err := os.MkdirAll(exact, 0o755); err != nil {
		t.Fatal(err)
	}
	m2 := &Manager{}
	m2.RegisterRepoNamed("refreshrepo2", repo, toolchainsDir)
	installedSnapshot, err := m2.GetToolchain("inst-refresh")
	if err != nil || installedSnapshot.InstallPath != exact {
		t.Fatalf("installed registry snapshot = %+v, %v", installedSnapshot, err)
	}
	tc, inst, ok := m2.ToolchainReadinessView("inst-refresh")
	if !ok || inst.State != InstallationInstalled || tc == nil || tc.InstallPath != exact {
		t.Fatalf("initial installed view = %+v, %+v, %v", tc, inst, ok)
	}
	if err := os.RemoveAll(exact); err != nil {
		t.Fatal(err)
	}
	tc, inst, ok = m2.ToolchainReadinessView("inst-refresh")
	if !ok || inst.State != InstallationRequired || tc == nil || tc.InstallPath != "" {
		t.Fatalf("post-removal view = %+v, %+v, %v", tc, inst, ok)
	}
	snapshot, err = m2.GetToolchain("inst-refresh")
	if err != nil || snapshot.InstallPath != exact {
		t.Fatalf("installed registry snapshot mutated after removal: %+v, %v", snapshot, err)
	}
}
