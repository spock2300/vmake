package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/toolchain"
)

// setupV3FakeHostTools provides static, harmless executables for every host
// builtin tool name. They record any execution and emulate minimal compiler
// output files so build differential tests never invoke real compilers.
func setupV3FakeHostTools(t *testing.T) (string, string) {
	t.Helper()
	root := canonicalTempDir(t)
	bin := filepath.Join(root, "bin")
	marker := filepath.Join(root, "tool-executed")
	script := `#!/bin/sh
printf x >> "{{MARKER}}"
if [ "$1" = "--version" ]; then echo "fake-tool 1.0"; exit 0; fi
out=""
mf=""
prev=""
for arg in "$@"; do
  case "$prev" in
    -o) out="$arg"; mkdir -p "$(dirname "$arg")" 2>/dev/null || true; : > "$arg" ;;
    -MF) mf="$arg"; mkdir -p "$(dirname "$arg")" 2>/dev/null || true ;;
  esac
  prev="$arg"
done
if [ -n "$mf" ]; then printf '%%s: main.c\n' "${out:-$mf}" > "$mf"; fi
exit 0
`
	script = strings.ReplaceAll(script, "{{MARKER}}", marker)
	for _, name := range []string{"gcc", "g++", "ar", "ld", "strip", "ranlib", "objcopy", "size", "objdump", "nm", "cc", "c++"} {
		path := filepath.Join(bin, fakeToolName(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return bin, marker
}

func v3ReadinessDefs(missingObjcopy string) map[string]toolchain.ToolchainDef {
	return map[string]toolchain.ToolchainDef{
		"missing/toolchain.json": {Name: "missing-demo", Tools: toolchain.Tools{
			CC: "cc", CXX: "c++", AR: "ar", LD: "ld", OBJCOPY: missingObjcopy,
		}},
		"incomplete/toolchain.json": {Name: "incomplete-demo", Tools: toolchain.Tools{
			CC: "cc", CXX: "c++", AR: "ar",
		}},
		"healthy/toolchain.json": {Name: "healthy-demo", Tools: toolchain.Tools{
			CC: "cc", CXX: "c++", AR: "ar", LD: "ld",
		}},
	}
}

func v3SetupExtension(t *testing.T, project, state, repo string, defs map[string]toolchain.ToolchainDef) {
	t.Helper()
	writeReadinessExtension(t, state, repo, defs, false)
	initReadinessExtensionGit(t, project, state, repo)
}

func v3WriteProject(t *testing.T, project string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		writeExtensionFile(t, filepath.Join(project, filepath.FromSlash(rel)), content)
	}
}

func v3DecodeInspect(t *testing.T, stdout, stderr string, code, wantCode int) *inspectEnvelope {
	t.Helper()
	if code != wantCode {
		t.Fatalf("inspect exit=%d want %d stderr=%q stdout=%q", code, wantCode, stderr, stdout)
	}
	doc := decodeInspectEnvelope(t, stdout)
	if doc.Data == nil || doc.Data.ToolchainReadiness == nil {
		t.Fatalf("readiness missing from inspect envelope: %+v", doc)
	}
	return doc
}

func v3CheckTool(t *testing.T, tools []pipeline.ReadinessTool, name string) pipeline.ReadinessTool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("tool %q missing from %+v", name, tools)
	return pipeline.ReadinessTool{}
}

func TestInspectReadinessV3HostContractMatrix(t *testing.T) {
	baseFiles := func(config, buildGo string, extra map[string]string) map[string]string {
		files := map[string]string{
			"vmake.json":           `{"roots":["//"]}`,
			"configs/default.json": config,
			"build.go":             buildGo,
		}
		for k, v := range extra {
			files[k] = v
		}
		return files
	}
	hostBinary := `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true) })
	p.OnBuild(func(c *api.BuildContext) { c.Target("h").SetKind(api.TargetBinary).AddFiles("main.c") })
}
`
	hostVoid := `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true) })
	p.OnBuild(func(c *api.BuildContext) { c.Target("idle").SetKind(api.TargetVoid) })
}
`
	mainC := "int main(void) { return 0; }\n"

	t.Run("host binary default missing OBJCOPY", func(t *testing.T) {
		root := canonicalTempDir(t)
		state := filepath.Join(root, "state")
		project := filepath.Join(root, "project")
		absent := filepath.Join(root, "absent-objcopy")
		v3WriteProject(t, project, baseFiles(`{"version":"1","global":{"toolchain":"missing-demo"}}`, hostBinary, map[string]string{"main.c": mainC}))
		v3SetupExtension(t, project, state, "v3host1", v3ReadinessDefs(absent))
		_, marker := setupV3FakeHostTools(t)
		env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
		before := inspectTree(t, root)

		stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--toolchain-readiness")
		doc := v3DecodeInspect(t, stdout, stderr, code, 0)
		readiness := doc.Data.ToolchainReadiness
		if readiness.PreSelection.Status != "missing" || !strings.Contains(readiness.PreSelection.Reason, "OBJCOPY") || !strings.Contains(readiness.PreSelection.Reason, absent) {
			t.Fatalf("preSelection = %+v", readiness.PreSelection)
		}
		check := readinessCheckNamed(t, readiness, "default")
		if check.Toolchain.Name != "missing-demo" || check.Demand.Kind != "executables" ||
			!slices.Contains(check.Demand.RequiredTools, "OBJCOPY") || !slices.Contains(check.Demand.RequiredTools, "CC") ||
			check.Status != "missing" || !strings.Contains(check.Reason, "OBJCOPY") {
			t.Fatalf("default check = %+v", check)
		}
		objcopy := v3CheckTool(t, check.Tools, "OBJCOPY")
		if objcopy.State != "missing" || objcopy.Program != absent {
			t.Fatalf("OBJCOPY tool = %+v", objcopy)
		}
		unit := readinessUnitNamed(t, readiness, "default")
		if unit.Status != "missing" || !strings.Contains(unit.Reason, "OBJCOPY") {
			t.Fatalf("unit = %+v", unit)
		}
		pkg := readinessPackageNamed(t, unit, "//")
		if pkg.Toolchain.Name != "host" || pkg.Demand.Kind != "executables" || pkg.Status != "available" || pkg.IfCompilerRequired != nil {
			t.Fatalf("host package = %+v", pkg)
		}
		for _, tool := range pkg.Tools {
			if tool.State != "available" {
				t.Fatalf("host package tool not available: %+v", tool)
			}
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("preflight executed a PATH tool: %v", err)
		}
		if after := inspectTree(t, root); !reflect.DeepEqual(before, after) {
			t.Fatalf("preflight changed tree:\nbefore=%v\nafter=%v", before, after)
		}

		stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
		doc = v3DecodeInspect(t, stdout, stderr, code, 0)
		readiness = doc.Data.ToolchainReadiness
		if readiness.PreSelection.Status != "indeterminate" || !strings.Contains(readiness.PreSelection.Reason, "--no-targets") {
			t.Fatalf("no-targets preSelection = %+v", readiness.PreSelection)
		}
		check = readinessCheckNamed(t, readiness, "default")
		if check.Status != "indeterminate" || check.Demand.Kind != "indeterminate" || check.Demand.Reason == "" || len(check.Tools) != 0 {
			t.Fatalf("no-targets check = %+v", check)
		}
		unit = readinessUnitNamed(t, readiness, "default")
		if unit.Status != "indeterminate" {
			t.Fatalf("no-targets unit = %+v", unit)
		}
		pkg = readinessPackageNamed(t, unit, "//")
		if pkg.Demand.Kind != "indeterminate" || pkg.Status != "indeterminate" || len(pkg.Tools) != 0 ||
			pkg.IfCompilerRequired == nil || pkg.IfCompilerRequired.Status != "available" ||
			pkg.IfCompilerRequired.Demand.Kind != "executables" ||
			!slices.Contains(pkg.IfCompilerRequired.Demand.RequiredTools, "LD") ||
			!slices.Contains(pkg.IfCompilerRequired.Demand.RequiredTools, "OBJCOPY") {
			t.Fatalf("no-targets host package = %+v", pkg)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("no-targets preflight executed a PATH tool: %v", err)
		}
		if after := inspectTree(t, root); !reflect.DeepEqual(before, after) {
			t.Fatalf("no-targets preflight changed tree:\nbefore=%v\nafter=%v", before, after)
		}

		stdout, stderr, code = runSubprocess(t, project, state, env, "build", "-i")
		if code != 1 || !strings.Contains(stdout+stderr, "OBJCOPY") || !strings.Contains(stdout+stderr, absent) {
			t.Fatalf("build exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("host void with package override host and missing default ld", func(t *testing.T) {
		root := canonicalTempDir(t)
		state := filepath.Join(root, "state")
		project := filepath.Join(root, "project")
		config := `{"version":"1","global":{"toolchain":"incomplete-demo"},"entries":{"//":{"options":{"toolchain":"host"}}}}`
		v3WriteProject(t, project, baseFiles(config, hostVoid, nil))
		v3SetupExtension(t, project, state, "v3host2", v3ReadinessDefs(filepath.Join(root, "absent-objcopy")))
		_, marker := setupV3FakeHostTools(t)
		env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
		before := inspectTree(t, root)

		stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--toolchain-readiness")
		doc := v3DecodeInspect(t, stdout, stderr, code, 0)
		readiness := doc.Data.ToolchainReadiness
		if readiness.PreSelection.Status != "available" {
			t.Fatalf("preSelection = %+v", readiness.PreSelection)
		}
		check := readinessCheckNamed(t, readiness, "default")
		if check.Toolchain.Name != "incomplete-demo" || check.Demand.Kind != "definition" || check.Status != "available" || len(check.Tools) != 0 {
			t.Fatalf("default check = %+v", check)
		}
		unit := readinessUnitNamed(t, readiness, "default")
		pkg := readinessPackageNamed(t, unit, "//")
		if unit.Status != "available" || pkg.Toolchain.Name != "host" || pkg.Demand.Kind != "definition" || pkg.Status != "available" {
			t.Fatalf("unit/package = %+v / %+v", unit, pkg)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("preflight executed a PATH tool: %v", err)
		}

		stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
		doc = v3DecodeInspect(t, stdout, stderr, code, 0)
		readiness = doc.Data.ToolchainReadiness
		if readiness.PreSelection.Status != "indeterminate" {
			t.Fatalf("no-targets preSelection = %+v", readiness.PreSelection)
		}
		unit = readinessUnitNamed(t, readiness, "default")
		pkg = readinessPackageNamed(t, unit, "//")
		if unit.Status != "indeterminate" || pkg.Status != "indeterminate" || pkg.IfCompilerRequired == nil ||
			pkg.IfCompilerRequired.Status != "available" || pkg.IfCompilerRequired.Demand.Kind != "executables" {
			t.Fatalf("no-targets unit/package = %+v / %+v", unit, pkg)
		}
		if after := inspectTree(t, root); !reflect.DeepEqual(before, after) {
			t.Fatalf("preflight changed tree:\nbefore=%v\nafter=%v", before, after)
		}

		stdout, stderr, code = runSubprocess(t, project, state, env, "build", "-i")
		if code != 0 || !strings.Contains(stdout+stderr, "Build succeeded") {
			t.Fatalf("build exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("host binary with package override host and missing default ld", func(t *testing.T) {
		root := canonicalTempDir(t)
		state := filepath.Join(root, "state")
		project := filepath.Join(root, "project")
		config := `{"version":"1","global":{"toolchain":"incomplete-demo"},"entries":{"//":{"options":{"toolchain":"host"}}}}`
		v3WriteProject(t, project, baseFiles(config, hostBinary, map[string]string{"main.c": mainC}))
		v3SetupExtension(t, project, state, "v3host3", v3ReadinessDefs(filepath.Join(root, "absent-objcopy")))
		_, marker := setupV3FakeHostTools(t)
		env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
		before := inspectTree(t, root)

		stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--toolchain-readiness")
		doc := v3DecodeInspect(t, stdout, stderr, code, 0)
		readiness := doc.Data.ToolchainReadiness
		if readiness.PreSelection.Status != "available" {
			t.Fatalf("preSelection = %+v", readiness.PreSelection)
		}
		check := readinessCheckNamed(t, readiness, "default")
		if check.Toolchain.Name != "incomplete-demo" || check.Demand.Kind != "executables" ||
			!slices.Equal(check.Demand.RequiredTools, []string{"CC", "CXX", "AR"}) || check.Status != "available" || len(check.Tools) != 3 {
			t.Fatalf("default check = %+v", check)
		}
		unit := readinessUnitNamed(t, readiness, "default")
		pkg := readinessPackageNamed(t, unit, "//")
		if unit.Status != "available" || pkg.Toolchain.Name != "host" || pkg.Demand.Kind != "executables" || pkg.Status != "available" || pkg.IfCompilerRequired != nil {
			t.Fatalf("unit/package = %+v / %+v", unit, pkg)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("preflight executed a PATH tool: %v", err)
		}
		if after := inspectTree(t, root); !reflect.DeepEqual(before, after) {
			t.Fatalf("preflight changed tree:\nbefore=%v\nafter=%v", before, after)
		}

		stdout, stderr, code = runSubprocess(t, project, state, env, "build", "-i")
		if code != 0 || !strings.Contains(stdout+stderr, "Build succeeded") {
			t.Fatalf("build exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("build did not execute fake host tools: %v", err)
		}
	})

	t.Run("host binary package override healthy keeps default missing binding visible", func(t *testing.T) {
		root := canonicalTempDir(t)
		state := filepath.Join(root, "state")
		project := filepath.Join(root, "project")
		absent := filepath.Join(root, "absent-objcopy")
		files := map[string]string{
			"vmake.json":           `{"roots":["//chip"]}`,
			"configs/default.json": `{"version":"1","global":{"toolchain":"missing-demo"}}`,
			"chip/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.ToolchainOption() })
}
`,
		}
		v3WriteProject(t, project, files)
		v3SetupExtension(t, project, state, "v3host4", v3ReadinessDefs(absent))
		_, marker := setupV3FakeHostTools(t)
		env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
		before := inspectTree(t, root)

		stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness", "-s", "//chip:toolchain=healthy-demo")
		doc := v3DecodeInspect(t, stdout, stderr, code, 0)
		readiness := doc.Data.ToolchainReadiness
		if readiness.PreSelection.Status != "missing" || !strings.Contains(readiness.PreSelection.Reason, "OBJCOPY") {
			t.Fatalf("preSelection = %+v", readiness.PreSelection)
		}
		check := readinessCheckNamed(t, readiness, "default")
		if check.Toolchain.Name != "missing-demo" || check.Status != "missing" || !strings.Contains(check.Reason, absent) {
			t.Fatalf("default check = %+v", check)
		}
		unit := readinessUnitNamed(t, readiness, "default")
		pkg := readinessPackageNamed(t, unit, "//chip")
		if unit.Status != "missing" || pkg.Toolchain.Name != "healthy-demo" || pkg.Status != "available" || len(pkg.Tools) != 4 {
			t.Fatalf("unit/package = %+v / %+v", unit, pkg)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("preflight executed a PATH tool: %v", err)
		}
		if after := inspectTree(t, root); !reflect.DeepEqual(before, after) {
			t.Fatalf("preflight changed tree:\nbefore=%v\nafter=%v", before, after)
		}

		stdout, stderr, code = runSubprocess(t, project, state, env, "build", "-i", "-s", "//chip:toolchain=healthy-demo")
		if code != 1 || !strings.Contains(strings.ToLower(stdout+stderr), "objcopy") || !strings.Contains(stdout+stderr, absent) {
			t.Fatalf("build exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("ordinary CompilerTools missing ld", func(t *testing.T) {
		root := canonicalTempDir(t)
		state := filepath.Join(root, "state")
		project := filepath.Join(root, "project")
		v3WriteProject(t, project, map[string]string{
			"vmake.json":           `{"roots":["//chip"]}`,
			"configs/default.json": `{"version":"1","global":{"toolchain":"incomplete-demo"}}`,
			"chip/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`,
		})
		v3SetupExtension(t, project, state, "v3host5", v3ReadinessDefs(filepath.Join(root, "absent-objcopy")))
		_, _ = setupV3FakeHostTools(t)
		env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
		for _, args := range [][]string{
			{"inspect", "--toolchain-readiness"},
			{"inspect", "--no-targets", "--toolchain-readiness"},
		} {
			stdout, stderr, code := runSubprocess(t, project, state, env, args...)
			doc := v3DecodeInspect(t, stdout, stderr, code, 0)
			readiness := doc.Data.ToolchainReadiness
			if readiness.PreSelection.Status != "missing" || !strings.Contains(readiness.PreSelection.Reason, "ld is not configured") {
				t.Fatalf("%v preSelection = %+v", args, readiness.PreSelection)
			}
			check := readinessCheckNamed(t, readiness, "default")
			if check.Status != "missing" || check.Demand.Kind != "executables" || !strings.Contains(check.Reason, "ld is not configured") {
				t.Fatalf("%v check = %+v", args, check)
			}
			unit := readinessUnitNamed(t, readiness, "default")
			pkg := readinessPackageNamed(t, unit, "//chip")
			if unit.Status != "missing" || pkg.Status != "missing" || !strings.Contains(pkg.Reason, "ld is not configured") {
				t.Fatalf("%v unit/package = %+v / %+v", args, unit, pkg)
			}
		}
		stdout, stderr, code := runSubprocess(t, project, state, env, "build", "-i")
		if code != 1 || !strings.Contains(stdout+stderr, "ld is not configured") {
			t.Fatalf("build exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("compiler independent missing ld", func(t *testing.T) {
		root := canonicalTempDir(t)
		state := filepath.Join(root, "state")
		project := filepath.Join(root, "project")
		v3WriteProject(t, project, baseFiles(`{"version":"1","global":{"toolchain":"incomplete-demo"}}`, `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetCompilerIndependent(true) })
	p.OnBuild(func(c *api.BuildContext) { c.Target("img").SetKind(api.TargetVoid) })
}
`, nil))
		v3SetupExtension(t, project, state, "v3host6", v3ReadinessDefs(filepath.Join(root, "absent-objcopy")))
		_, _ = setupV3FakeHostTools(t)
		env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
		for _, args := range [][]string{
			{"inspect", "--toolchain-readiness"},
			{"inspect", "--no-targets", "--toolchain-readiness"},
		} {
			stdout, stderr, code := runSubprocess(t, project, state, env, args...)
			doc := v3DecodeInspect(t, stdout, stderr, code, 0)
			readiness := doc.Data.ToolchainReadiness
			if readiness.PreSelection.Status != "missing" || !strings.Contains(readiness.PreSelection.Reason, "ld is not configured") {
				t.Fatalf("%v preSelection = %+v", args, readiness.PreSelection)
			}
			check := readinessCheckNamed(t, readiness, "default")
			if check.Status != "missing" || check.Demand.Kind != "definition" || !strings.Contains(check.Reason, "ld is not configured") {
				t.Fatalf("%v check = %+v", args, check)
			}
			unit := readinessUnitNamed(t, readiness, "default")
			pkg := readinessPackageNamed(t, unit, "//")
			if unit.Status != "missing" || pkg.Status != "missing" || pkg.Demand.Kind != "definition" || !strings.Contains(pkg.Reason, "ld is not configured") {
				t.Fatalf("%v unit/package = %+v / %+v", args, unit, pkg)
			}
		}
		// Plain --no-targets keeps the existing fail-closed definition error envelope.
		stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets")
		if code != 1 {
			t.Fatalf("plain --no-targets exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		plain := decodeInspectEnvelope(t, stdout)
		if plain.Status != "error" || len(plain.Diagnostics) == 0 || plain.Diagnostics[0].Code != "VMAKE_E_INSPECT" {
			t.Fatalf("plain --no-targets envelope = %+v", plain)
		}
		stdout, stderr, code = runSubprocess(t, project, state, env, "build", "-i")
		if code != 1 || !strings.Contains(stdout+stderr, "ld is not configured") {
			t.Fatalf("build exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("host binary effective toolchain missing ld validates package gate", func(t *testing.T) {
		root := canonicalTempDir(t)
		state := filepath.Join(root, "state")
		project := filepath.Join(root, "project")
		config := `{"version":"1","global":{"toolchain":"incomplete-demo"},"entries":{"//":{"options":{"toolchain":"incomplete-demo"}}}}`
		v3WriteProject(t, project, baseFiles(config, hostBinary, map[string]string{"main.c": mainC}))
		v3SetupExtension(t, project, state, "v3host7", v3ReadinessDefs(filepath.Join(root, "absent-objcopy")))
		_, _ = setupV3FakeHostTools(t)
		env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}

		stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--toolchain-readiness")
		doc := v3DecodeInspect(t, stdout, stderr, code, 0)
		readiness := doc.Data.ToolchainReadiness
		if readiness.PreSelection.Status != "available" {
			t.Fatalf("preSelection default ResolveTools gate = %+v", readiness.PreSelection)
		}
		unit := readinessUnitNamed(t, readiness, "default")
		pkg := readinessPackageNamed(t, unit, "//")
		if unit.Status != "missing" || pkg.Status != "missing" || !strings.Contains(pkg.Reason, "ld is not configured") {
			t.Fatalf("unit/package = %+v / %+v", unit, pkg)
		}
		stdout, stderr, code = runSubprocess(t, project, state, env, "build", "-i")
		if code != 1 || !strings.Contains(stdout+stderr, "ld is not configured") {
			t.Fatalf("build exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("host binary healthy control", func(t *testing.T) {
		root := canonicalTempDir(t)
		state := filepath.Join(root, "state")
		project := filepath.Join(root, "project")
		v3WriteProject(t, project, baseFiles(`{"version":"1","global":{"toolchain":"healthy-demo"}}`, hostBinary, map[string]string{"main.c": mainC}))
		v3SetupExtension(t, project, state, "v3host8", v3ReadinessDefs(filepath.Join(root, "absent-objcopy")))
		_, marker := setupV3FakeHostTools(t)
		env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
		before := inspectTree(t, root)
		stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--toolchain-readiness")
		doc := v3DecodeInspect(t, stdout, stderr, code, 0)
		readiness := doc.Data.ToolchainReadiness
		if readiness.PreSelection.Status != "available" {
			t.Fatalf("preSelection = %+v", readiness.PreSelection)
		}
		check := readinessCheckNamed(t, readiness, "default")
		if check.Toolchain.Name != "healthy-demo" || check.Demand.Kind != "executables" ||
			!slices.Equal(check.Demand.RequiredTools, []string{"CC", "CXX", "AR"}) || check.Status != "available" {
			t.Fatalf("default check = %+v", check)
		}
		unit := readinessUnitNamed(t, readiness, "default")
		if unit.Status != "available" || readinessPackageNamed(t, unit, "//").Status != "available" {
			t.Fatalf("unit = %+v", unit)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("preflight executed a PATH tool: %v", err)
		}
		if after := inspectTree(t, root); !reflect.DeepEqual(before, after) {
			t.Fatalf("preflight changed tree")
		}
		stdout, stderr, code = runSubprocess(t, project, state, env, "build", "-i")
		if code != 0 || !strings.Contains(stdout+stderr, "Build succeeded") {
			t.Fatalf("build exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}

func TestInspectReadinessV3UnselectedUnitSkipsOnBuild(t *testing.T) {
	root := canonicalTempDir(t)
	state := filepath.Join(root, "state")
	project := filepath.Join(root, "project")
	files := map[string]string{
		"vmake.json": `{"roots":["//boot","//app"]}`,
		"configs/default.json": `{"version":"1","units":{
  "boot":{"roots":["//boot"],"global":{"toolchain":"host"},"entries":{}},
  "app":{"roots":["//app"],"global":{"toolchain":"incomplete-demo"},"entries":{"//app":{"options":{"old_setting":"1"}}}}
}}`,
		"boot/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`,
		"app/build.go": `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		_ = os.WriteFile("app-onbuild-ran", []byte("yes"), 0644)
		c.Target("app").SetKind(api.TargetVoid)
	})
}
`,
	}
	v3WriteProject(t, project, files)
	v3SetupExtension(t, project, state, "v3multi", v3ReadinessDefs(filepath.Join(root, "absent-objcopy")))
	_, marker := setupV3FakeHostTools(t)
	env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
	before := inspectTree(t, root)

	args := []string{"inspect", "--no-targets", "--toolchain-readiness", "--unit", "boot"}
	stdout, stderr, code := runSubprocess(t, project, state, env, args...)
	doc := v3DecodeInspect(t, stdout, stderr, code, 0)
	readiness := doc.Data.ToolchainReadiness
	if readiness.PreSelection.Status != "missing" || !strings.Contains(readiness.PreSelection.Reason, `unit "app"`) ||
		!strings.Contains(readiness.PreSelection.Reason, "ld is not configured") {
		t.Fatalf("%v preSelection = %+v", args, readiness.PreSelection)
	}
	if len(readiness.PreSelection.Checks) != 2 {
		t.Fatalf("%v checks = %+v", args, readiness.PreSelection.Checks)
	}
	bootCheck := readinessCheckNamed(t, readiness, "boot")
	appCheck := readinessCheckNamed(t, readiness, "app")
	if !bootCheck.Selected || bootCheck.Status != "available" || bootCheck.Demand.Kind != "executables" ||
		appCheck.Selected || appCheck.Status != "missing" || !strings.Contains(appCheck.Reason, "ld is not configured") {
		t.Fatalf("%v boot/app checks = %+v / %+v", args, bootCheck, appCheck)
	}
	if len(readiness.Units) != 1 || readiness.Units[0].Name != "boot" || readiness.Units[0].Status != "available" {
		t.Fatalf("%v units = %+v", args, readiness.Units)
	}
	if _, err := os.Stat(filepath.Join(project, "app", "app-onbuild-ran")); !os.IsNotExist(err) {
		t.Fatalf("%v executed unselected app OnBuild: %v", args, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("%v executed a PATH tool: %v", args, err)
	}
	if after := inspectTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatalf("%v changed tree:\nbefore=%v\nafter=%v", args, before, after)
	}
}

type v3BatchProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	reader *bufio.Reader
	stderr *bytes.Buffer
	done   chan error
	closed bool
}

func startV3InspectBatch(t *testing.T, project, state string, env []string) *v3BatchProc {
	t.Helper()
	cmd := newSubprocess(t, "TestExtensionBootstrapChild", project, append([]string{"VMAKE_TEST_EXT_DIR=" + state}, env...), "inspect", "--batch", "-", "--toolchain-readiness")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &v3BatchProc{cmd: cmd, stdin: stdin, reader: bufio.NewReader(stdout), stderr: &errBuf, done: make(chan error, 1)}
	go func() { p.done <- cmd.Wait() }()
	t.Cleanup(func() { p.close(t) })
	return p
}

func (p *v3BatchProc) request(t *testing.T, id string) *inspectEnvelope {
	t.Helper()
	if _, err := io.WriteString(p.stdin, fmt.Sprintf(`{"id":%q,"noTargets":true}`+"\n", id)); err != nil {
		t.Fatalf("write batch request %s: %v", id, err)
	}
	type readResult struct {
		line string
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		line, err := p.reader.ReadString('\n')
		ch <- readResult{line: line, err: err}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("read batch response %s: %v stderr=%q", id, res.err, p.stderr.String())
		}
		docs := decodeInspectBatchLines(t, res.line)
		if len(docs) != 1 || docs[0].ID != id || docs[0].Data == nil || docs[0].Data.ToolchainReadiness == nil {
			t.Fatalf("batch response %s = %+v", id, docs)
		}
		return docs[0]
	case <-time.After(15 * time.Second):
		p.close(t)
		t.Fatalf("timeout waiting for batch response %s stderr=%q", id, p.stderr.String())
		return nil
	}
}

func (p *v3BatchProc) close(t *testing.T) {
	t.Helper()
	if p == nil || p.closed {
		return
	}
	p.closed = true
	_ = p.stdin.Close()
	select {
	case err := <-p.done:
		if err != nil {
			t.Fatalf("batch process exit: %v stderr=%q", err, p.stderr.String())
		}
	case <-time.After(15 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
		t.Fatalf("batch process did not exit; stderr=%q", p.stderr.String())
	}
}

func TestInspectReadinessV3InstallationPerRequestRefresh(t *testing.T) {
	root := canonicalTempDir(t)
	state := filepath.Join(root, "state")
	project := filepath.Join(root, "project")
	v3WriteProject(t, project, map[string]string{
		"vmake.json":           `{"roots":["//"]}`,
		"configs/default.json": `{"version":"1","global":{"toolchain":"v3-install-demo"}}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`,
	})
	host := runtime.GOOS + "/" + runtime.GOARCH
	otherHost := "plan9/386"
	if host == otherHost {
		otherHost = "darwin/arm64"
	}
	defs := map[string]toolchain.ToolchainDef{
		"install-demo/toolchain.json": {
			Name: "v3-install-demo", Version: "1",
			Tools: toolchain.Tools{CC: "cc", CXX: "c++", AR: "ar", LD: "ld"},
			Installations: map[string]toolchain.InstallConfig{
				host: {Method: "lfs", File: "fixture.zip", RootDir: "."},
			},
		},
	}
	writeReadinessExtension(t, state, "v3install", defs, false)
	archive := filepath.Join(state, "extensions", "v3install", "assets", "toolchains", "fixture.zip")
	writeExtensionFile(t, archive, "placeholder\n")
	initReadinessExtensionGit(t, project, state, "v3install")
	_, marker := setupV3FakeHostTools(t)
	env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
	exact := filepath.Join(state, "toolchains", runtime.GOOS, runtime.GOARCH, "v3-install-demo", "1")
	installBin := filepath.Join(exact, "bin")
	archiveBefore := readFileText(t, archive)

	createInstalledTools := func() {
		t.Helper()
		if err := os.MkdirAll(installBin, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, tool := range []string{"cc", "c++", "ar", "ld"} {
			if err := os.WriteFile(filepath.Join(installBin, tool), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	readinessOf := func(doc *inspectEnvelope) *pipeline.ToolchainReadiness {
		t.Helper()
		if doc.Data == nil || doc.Data.ToolchainReadiness == nil {
			t.Fatalf("readiness missing: %+v", doc)
		}
		return doc.Data.ToolchainReadiness
	}
	installationOf := func(readiness *pipeline.ToolchainReadiness) (*pipeline.ReadinessUnit, *pipeline.ReadinessPackage, string) {
		t.Helper()
		unit := readinessUnitNamed(t, readiness, "default")
		pkg := readinessPackageNamed(t, unit, "//")
		state := ""
		if pkg.Toolchain.Installation != nil {
			state = pkg.Toolchain.Installation.State
		}
		return &unit, &pkg, state
	}

	if err := os.RemoveAll(exact); err != nil {
		t.Fatal(err)
	}
	before := inspectTree(t, root)
	stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	doc := v3DecodeInspect(t, stdout, stderr, code, 0)
	readiness := readinessOf(doc)
	unit, pkg, instState := installationOf(readiness)
	if instState != "required" || unit.Status != "indeterminate" || pkg.Status != "indeterminate" ||
		!strings.Contains(pkg.Reason, "static readiness does not run installation") {
		t.Fatalf("required readiness = %+v / %+v / %q", unit, pkg, instState)
	}
	if len(pkg.Tools) != 4 {
		t.Fatalf("required tools = %+v", pkg.Tools)
	}
	for _, tool := range pkg.Tools {
		if tool.State != "indeterminate" || tool.Source != "install" || tool.ProgramPath != "" || tool.Reason != "installation required" {
			t.Fatalf("required tool = %+v", tool)
		}
	}
	if strings.Contains(stdout, "fixture.zip") || strings.Contains(stdout, "placeholder") || strings.Contains(stdout, state) {
		t.Fatalf("output leaked archive/state metadata: %s", stdout)
	}
	if after := inspectTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatalf("required readiness changed tree:\nbefore=%v\nafter=%v", before, after)
	}
	if readFileText(t, archive) != archiveBefore {
		t.Fatal("required readiness changed archive")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("required readiness executed a PATH tool: %v", err)
	}
	if _, err := os.Stat(exact); !os.IsNotExist(err) {
		t.Fatalf("required readiness created installation dir: %v", err)
	}

	// Batch add: second request in the same process observes the created exact directory.
	batchAdd := startV3InspectBatch(t, project, state, env)
	first := batchAdd.request(t, "one")
	unit, pkg, instState = installationOf(readinessOf(first))
	if instState != "required" || unit.Status != "indeterminate" || pkg.Status != "indeterminate" {
		t.Fatalf("batch add first = %+v / %+v / %q", unit, pkg, instState)
	}
	createInstalledTools()
	second := batchAdd.request(t, "two")
	unit, pkg, instState = installationOf(readinessOf(second))
	if instState != "installed" || unit.Status != "available" || pkg.Status != "available" || len(pkg.Tools) != 4 {
		t.Fatalf("batch add second = %+v / %+v / %q", unit, pkg, instState)
	}
	for _, tool := range pkg.Tools {
		if tool.State != "available" || tool.Source != "install" || !strings.HasPrefix(tool.ProgramPath, installBin) {
			t.Fatalf("installed tool = %+v", tool)
		}
	}
	batchAdd.close(t)
	stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	fresh := readinessOf(v3DecodeInspect(t, stdout, stderr, code, 0))
	if !reflect.DeepEqual(fresh, readinessOf(second)) {
		t.Fatalf("batch add second != fresh single:\nbatch=%+v\nsingle=%+v", readinessOf(second), fresh)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("installed readiness executed a tool: %v", err)
	}

	// Batch remove: second request in the same process observes the removed directory.
	batchRemove := startV3InspectBatch(t, project, state, env)
	first = batchRemove.request(t, "one")
	unit, pkg, instState = installationOf(readinessOf(first))
	if instState != "installed" || unit.Status != "available" || pkg.Status != "available" {
		t.Fatalf("batch remove first = %+v / %+v / %q", unit, pkg, instState)
	}
	if err := os.RemoveAll(exact); err != nil {
		t.Fatal(err)
	}
	second = batchRemove.request(t, "two")
	unit, pkg, instState = installationOf(readinessOf(second))
	if instState != "required" || unit.Status != "indeterminate" || pkg.Status != "indeterminate" {
		t.Fatalf("batch remove second = %+v / %+v / %q", unit, pkg, instState)
	}
	for _, tool := range pkg.Tools {
		if tool.State != "indeterminate" || tool.Source != "install" || tool.ProgramPath != "" {
			t.Fatalf("removed tool = %+v", tool)
		}
	}
	batchRemove.close(t)
	stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	fresh = readinessOf(v3DecodeInspect(t, stdout, stderr, code, 0))
	if !reflect.DeepEqual(fresh, readinessOf(second)) {
		t.Fatalf("batch remove second != fresh single:\nbatch=%+v\nsingle=%+v", readinessOf(second), fresh)
	}

	// Empty exact directory stays installed with missing tools.
	if err := os.MkdirAll(exact, 0o755); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	readiness = readinessOf(v3DecodeInspect(t, stdout, stderr, code, 0))
	unit, pkg, instState = installationOf(readiness)
	if instState != "installed" || unit.Status != "missing" || pkg.Status != "missing" {
		t.Fatalf("empty installed = %+v / %+v / %q", unit, pkg, instState)
	}
	for _, tool := range pkg.Tools {
		if tool.State != "missing" || tool.Source != "install" || tool.ProgramPath != "" {
			t.Fatalf("empty installed tool = %+v", tool)
		}
	}
	if readFileText(t, archive) != archiveBefore {
		t.Fatal("readiness changed archive")
	}
}

func TestInspectReadinessV3InstallationPlatformMismatchEnvelope(t *testing.T) {
	root := canonicalTempDir(t)
	state := filepath.Join(root, "state")
	project := filepath.Join(root, "project")
	host := runtime.GOOS + "/" + runtime.GOARCH
	otherHost := "plan9/386"
	if host == otherHost {
		otherHost = "darwin/arm64"
	}
	v3WriteProject(t, project, map[string]string{
		"vmake.json":           `{"roots":["//"]}`,
		"configs/default.json": `{"version":"1","global":{"toolchain":"v3-mismatch-demo"}}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`,
	})
	writeReadinessExtension(t, state, "v3mismatch", map[string]toolchain.ToolchainDef{
		"mismatch/toolchain.json": {
			Name: "v3-mismatch-demo", Version: "1",
			Tools: toolchain.Tools{CC: "cc", CXX: "c++", AR: "ar", LD: "ld"},
			Installations: map[string]toolchain.InstallConfig{
				otherHost: {Method: "lfs", File: "fixture.zip", RootDir: "."},
			},
		},
	}, false)
	initReadinessExtensionGit(t, project, state, "v3mismatch")
	_, marker := setupV3FakeHostTools(t)
	env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
	before := inspectTree(t, root)
	stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	if code != 1 {
		t.Fatalf("platform mismatch exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	doc := decodeInspectEnvelope(t, stdout)
	if doc.Status != "error" || doc.Data != nil || len(doc.Diagnostics) == 0 ||
		doc.Diagnostics[0].Code != "VMAKE_E_INSPECT" || !strings.Contains(doc.Diagnostics[0].Message, "v3-mismatch-demo") {
		t.Fatalf("platform mismatch envelope = %+v", doc)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("platform mismatch executed a tool: %v", err)
	}
	if after := inspectTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatalf("platform mismatch changed tree")
	}
}

func TestInspectReadinessV3DefaultOutputUnchanged(t *testing.T) {
	// Default inspect and batch without readiness must not include readiness and
	// must remain byte-identical to the pre-change golden data.
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	if err := os.CopyFS(project, os.DirFS("testdata/inspect-readiness/project")); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "state")
	writeExtensionFile(t, filepath.Join(state, "extensions", "v3goldenext", "golden", "toolchain.json"), `{
  "name": "golden",
  "tools": {"cc": "golden-cc", "cxx": "golden-cxx", "ar": "golden-ar", "ld": "golden-ld"}
}`)
	env := []string{"VMAKE_TRUST_ALL=1", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
	stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets")
	if code != 0 || strings.Contains(stdout, "toolchainReadiness") {
		t.Fatalf("default inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc := decodeInspectEnvelope(t, stdout)
	raw, err := json.Marshal(doc.Data)
	if err != nil {
		t.Fatal(err)
	}
	quotedRoot, _ := json.Marshal(project)
	normalized := strings.ReplaceAll(string(raw), strings.Trim(string(quotedRoot), `"`), "{{ROOT}}")
	golden, err := os.ReadFile(filepath.Join("testdata", "inspect-readiness", "default-notargets.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	if normalized != strings.TrimSpace(string(golden)) {
		t.Fatalf("default inspect drifted from golden:\n got: %s\nwant: %s", normalized, strings.TrimSpace(string(golden)))
	}
	batchOut, batchErr, batchCode := runSubprocessWithStdin(t, project, state, env, `{"id":"default","noTargets":true}`+"\n", "inspect", "--batch", "-")
	if batchCode != 0 || strings.Contains(batchOut, "toolchainReadiness") {
		t.Fatalf("default batch exit=%d stderr=%q stdout=%q", batchCode, batchErr, batchOut)
	}
	batchDoc := decodeInspectBatchLines(t, batchOut)
	if len(batchDoc) != 1 || batchDoc[0].Data == nil {
		t.Fatalf("default batch envelope = %+v", batchDoc)
	}
	raw, err = json.Marshal(batchDoc[0].Data)
	if err != nil {
		t.Fatal(err)
	}
	normalized = strings.ReplaceAll(string(raw), strings.Trim(string(quotedRoot), `"`), "{{ROOT}}")
	if normalized != strings.TrimSpace(string(golden)) {
		t.Fatalf("default batch drifted from golden")
	}
}
