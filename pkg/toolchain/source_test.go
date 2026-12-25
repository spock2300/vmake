package toolchain

import (
	"os"
	"path/filepath"
	"testing"
)

func TestToolchainSourceMetadata(t *testing.T) {
	mgr := &Manager{
		builtin:    GetBuiltinHost(),
		extensions: make(map[string]*Toolchain),
	}
	if got := BindToolchainSource(mgr, "host"); got != (ToolchainSource{Kind: "builtin"}) {
		t.Fatalf("host source = %+v", got)
	}
	if got := BindToolchainSource(mgr, "missing"); got != (ToolchainSource{Kind: "unknown"}) {
		t.Fatalf("unknown source = %+v", got)
	}
	plugin := &Toolchain{Name: "plugin-tc", Tools: Tools{CC: "cc", CXX: "cc", AR: "cc", LD: "cc"}}
	if err := mgr.RegisterToolchain(plugin.Name, plugin); err != nil {
		t.Fatal(err)
	}
	if got := BindToolchainSource(mgr, plugin.Name); got != (ToolchainSource{Kind: "plugin"}) {
		t.Fatalf("plugin source = %+v", got)
	}

	repo := t.TempDir()
	dir := filepath.Join(repo, "arm-gcc")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "toolchain.json"), []byte(`{"name":"static-arm","tools":{"cc":"arm-gcc","cxx":"arm-g++","ar":"arm-ar","ld":"arm-ld"}}`), 0644); err != nil {
		t.Fatal(err)
	}
	BindRegisterRepoNamed(mgr, "acme-tools", repo, t.TempDir())
	if got := BindToolchainSource(mgr, "static-arm"); got != (ToolchainSource{Kind: "extension", Repo: "acme-tools", Path: "arm-gcc/toolchain.json"}) {
		t.Fatalf("extension source = %+v", got)
	}
	if _, err := mgr.GetToolchain("static-arm"); err != nil {
		t.Fatalf("static toolchain missing: %v", err)
	}

	repo2 := t.TempDir()
	dir2 := filepath.Join(repo2, "base")
	if err := os.MkdirAll(dir2, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir2, "toolchain.json"), []byte(`{"name":"static-base","tools":{"cc":"cc","cxx":"cxx","ar":"ar","ld":"ld"}}`), 0644); err != nil {
		t.Fatal(err)
	}
	mgr.RegisterRepo(repo2, t.TempDir())
	if got := BindToolchainSource(mgr, "static-base"); got.Kind != "extension" || got.Repo != filepath.Base(repo2) || got.Path != "base/toolchain.json" {
		t.Fatalf("RegisterRepo source = %+v", got)
	}
}
