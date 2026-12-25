package toolchain

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func writeGateExec(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := name
	if runtime.GOOS == "windows" && filepath.Ext(file) == "" {
		file += ".exe"
	}
	full := filepath.Join(dir, file)
	if err := os.WriteFile(full, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return full
}

func TestBindDemandGatesAndIsolatedManager(t *testing.T) {
	binDir := filepath.Join(t.TempDir(), "bin")
	cc := writeGateExec(t, binDir, "gate-cc")
	cxx := writeGateExec(t, binDir, "gate-cxx")
	ar := writeGateExec(t, binDir, "gate-ar")
	objcopy := writeGateExec(t, binDir, "gate-objcopy")

	isolated := BindNewManager()
	tc := &Toolchain{
		Name: "compiler-only-tc",
		Tools: Tools{
			CC:      cc,
			CXX:     cxx,
			AR:      ar,
			LD:      "",
			OBJCOPY: objcopy,
		},
	}
	if err := isolated.RegisterToolchain(tc.Name, tc); err != nil {
		t.Fatal(err)
	}
	if _, err := GetManager().GetToolchain(tc.Name); err == nil {
		t.Fatalf("toolchain %q leaked from BindNewManager into defaultManager", tc.Name)
	}

	if err := BindValidateDemandGate(tc, BindGateLoadable); err != nil {
		t.Fatalf("BindGateLoadable = %v, want nil", err)
	}
	if err := BindValidateDemandGate(tc, BindGateDefinition); err == nil {
		t.Fatal("BindGateDefinition succeeded with missing LD")
	}
	if err := BindValidateDemandGate(tc, BindGateToolchain); err == nil {
		t.Fatal("BindGateToolchain succeeded with missing LD")
	}
	if err := BindValidateDemandGate(tc, BindGateCompilerTools); err != nil {
		t.Fatalf("BindGateCompilerTools = %v, want nil when CC/CXX/AR/OBJCOPY exist", err)
	}

	tcReport := BindCheckDemandGate(isolated, tc.Name, tc, nil, BindGateToolchain)
	if tcReport.Status != "missing" {
		t.Fatalf("BindGateToolchain status = %q, want missing", tcReport.Status)
	}
	compReport := BindCheckDemandGate(isolated, tc.Name, tc, nil, BindGateCompilerTools)
	if compReport.Status != "available" || len(compReport.RequiredTools) != 4 {
		t.Fatalf("BindGateCompilerTools report = %+v, want available with 4 tools", compReport)
	}
	indet := BindCheckDemandGate(isolated, "unregistered-plugin-tc", nil, nil, BindGateLoadable)
	if indet.Status != "indeterminate" || indet.DemandKind != "indeterminate" {
		t.Fatalf("unregistered loadable report = %+v, want indeterminate", indet)
	}
}
