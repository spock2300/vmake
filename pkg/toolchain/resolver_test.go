package toolchain

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeTool(t *testing.T, dir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("tool"), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestResolveToolPathKeepsInstalledToolsIsolated(t *testing.T) {
	root := t.TempDir()
	pathDir := filepath.Join(root, "path")
	writeTool(t, pathDir, "cross-gcc")
	t.Setenv("PATH", pathDir)
	install := filepath.Join(root, "install")
	if _, err := ResolveToolPath("cross-gcc", install); err == nil {
		t.Fatal("missing installed tool resolved from PATH")
	}
	want := writeTool(t, filepath.Join(install, "bin"), "cross-gcc")
	got, err := ResolveToolPath("cross-gcc", install)
	if err != nil || got != want {
		t.Fatalf("ResolveToolPath = %q, %v; want %q", got, err, want)
	}
	if _, err := ResolveToolPath(filepath.Join(root, "missing"), ""); err == nil {
		t.Fatal("missing absolute tool was accepted")
	}
}

func TestSelectToolchainValidatesConfiguredTools(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tc := &Toolchain{Name: "custom", Tools: Tools{CC: exe, CXX: exe, AR: exe, LD: exe, OBJCOPY: filepath.Join(t.TempDir(), "missing")}}
	mgr := &Manager{extensions: map[string]*Toolchain{"custom": tc}}
	if _, err := mgr.SelectToolchain("custom"); err == nil || !strings.Contains(err.Error(), "objcopy") {
		t.Fatalf("selection error = %v", err)
	}
	tc.Tools.OBJCOPY = exe
	if got, err := mgr.SelectToolchain("custom"); err != nil || got != tc {
		t.Fatalf("selection = %v, %v", got, err)
	}
}

func TestBuiltinHostDoesNotRequireDefaultMake(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"gcc", "g++", "ar", "ld", "strip", "ranlib", "objcopy", "size", "objdump", "nm"} {
		writeTool(t, dir, name)
	}
	t.Setenv("PATH", dir)
	tc := builtinHostFor("linux")
	mgr := &Manager{builtin: tc}
	if _, err := mgr.SelectToolchain("host"); err != nil {
		t.Fatalf("host without make: %v", err)
	}
	if tc.Tools.MAKE != "" || tc.MakeTool() != "make" {
		t.Fatalf("make configuration = %q, default = %q", tc.Tools.MAKE, tc.MakeTool())
	}
	tc.Tools.MAKE = "make"
	if _, err := mgr.SelectToolchain("host"); err == nil || !strings.Contains(err.Error(), "make") {
		t.Fatalf("missing explicit make accepted: %v", err)
	}
}

func TestManagerIsolatesDefinitionErrors(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	healthy := &Toolchain{Name: "healthy", Tools: Tools{CC: exe, CXX: exe, AR: exe, LD: exe}}
	handlerCalled := false
	mgr := &Manager{
		builtin:    healthy,
		extensions: map[string]*Toolchain{"healthy": healthy, "broken": healthy},
		onMissing: map[string]OnMissingToolchain{"broken": func(string) (*Toolchain, error) {
			handlerCalled = true
			return healthy, nil
		}},
	}
	root := t.TempDir()
	badPath := filepath.Join(root, "a-broken", "toolchain.json")
	unknownPath := filepath.Join(root, "z-unknown", "toolchain.json")
	cause := errors.New("unsupported field install")
	BindRegisterToolchainError(mgr, "broken", badPath, cause)
	BindRegisterToolchainError(mgr, "", unknownPath, errors.New("invalid JSON"))
	BindRegisterToolchainError(mgr, "broken", badPath, cause)
	for _, lookup := range []func(string) (*Toolchain, error){mgr.GetToolchain, mgr.SelectToolchain} {
		for _, name := range []string{"", "host", "healthy"} {
			if got, err := lookup(name); err != nil || got != healthy {
				t.Fatalf("healthy selection %q: %v, %v", name, got, err)
			}
		}
		if got, err := lookup("broken"); got != nil || !errors.Is(err, cause) || !strings.Contains(err.Error(), badPath) {
			t.Fatalf("broken selection = %v, %v", got, err)
		}
		if got, err := lookup("unknown"); got != nil || err == nil || !strings.Contains(err.Error(), "not found") || !strings.Contains(err.Error(), unknownPath) || strings.Contains(err.Error(), badPath) {
			t.Fatalf("unidentified selection = %v, %v", got, err)
		}
	}
	if handlerCalled {
		t.Fatal("broken definition invoked installation handler")
	}
	listed, err := mgr.ListToolchains()
	if err != nil || len(listed) != 2 || listed["healthy"] == nil || listed["broken"] != nil {
		t.Fatalf("list = %v, %v", listed, err)
	}
	errs := mgr.ToolchainErrors()
	if len(errs) != 2 || errs[0].Path() != badPath || errs[1].Path() != unknownPath {
		t.Fatalf("diagnostics = %v", errs)
	}
	errs[0] = nil
	if mgr.ToolchainErrors()[0] == nil {
		t.Fatal("diagnostics snapshot changed manager state")
	}
}

func TestResolveToolPathRejectsRelativeInstallPath(t *testing.T) {
	root := t.TempDir()
	pathDir := filepath.Join(root, "path")
	writeTool(t, pathDir, "cross-gcc")
	t.Setenv("PATH", pathDir)
	for _, rel := range []string{"toolchain", "./tc", "../tc", "C:rel"} {
		if got, err := ResolveToolPath("cross-gcc", rel); err == nil || !strings.Contains(err.Error(), "absolute") || got != "" {
			t.Errorf("ResolveToolPath(%q) = %q, %v; want absolute error", rel, got, err)
		}
	}
	for _, bad := range []string{"tc\x00", "tc\n", "tc\x7f"} {
		if _, err := ResolveToolPath("cross-gcc", bad); err == nil {
			t.Errorf("ResolveToolPath accepted control install path %q", bad)
		}
	}
	// Even if cwd contains a fake bin/cross-gcc, a relative install path must
	// never resolve to it or fall back to PATH.
	fakeRoot := filepath.Join(root, "fake")
	writeTool(t, filepath.Join(fakeRoot, "bin"), "cross-gcc")
	t.Chdir(fakeRoot)
	if got, err := ResolveToolPath("cross-gcc", "."); err == nil || got != "" || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("relative install path resolved fake tool: %q, %v", got, err)
	}
	if got, err := ResolveToolPath("cross-gcc", "fake"); err == nil || got != "" {
		t.Fatalf("relative install path resolved fake tool: %q, %v", got, err)
	}
}

func TestValidateAndInspectRejectRelativeInstallPath(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tc := &Toolchain{
		Name: "custom", InstallPath: "relative/tc",
		Tools: Tools{CC: exe, CXX: exe, AR: exe, LD: exe},
	}
	if err := ValidateToolchainDefinition(tc); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("ValidateToolchainDefinition = %v, want absolute error", err)
	}
	paths, errs := InspectToolPaths(tc)
	if len(paths) != 0 || len(errs) == 0 {
		t.Fatalf("InspectToolPaths = %v, %v; want path error", paths, errs)
	}
	found := false
	for _, err := range errs {
		if strings.Contains(err.Error(), "absolute") {
			found = true
		}
	}
	if !found {
		t.Fatalf("InspectToolPaths errors %v missing absolute requirement", errs)
	}
	if _, err := (&Manager{}).ResolveToolPath(tc, "cross-gcc"); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("Manager.ResolveToolPath = %v, want absolute error", err)
	}
	valid := &Toolchain{Name: "custom", InstallPath: t.TempDir(), Tools: Tools{CC: exe, CXX: exe, AR: exe, LD: exe}}
	if err := ValidateToolchainDefinition(valid); err != nil {
		t.Fatalf("valid absolute InstallPath rejected: %v", err)
	}
	empty := &Toolchain{Name: "custom", Tools: Tools{CC: exe, CXX: exe, AR: exe, LD: exe}}
	if err := ValidateToolchainDefinition(empty); err != nil {
		t.Fatalf("empty InstallPath rejected: %v", err)
	}
}
