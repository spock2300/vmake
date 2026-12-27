package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func writeReadinessExtension(t *testing.T, state, repoName string, defs map[string]toolchain.ToolchainDef, plugin bool) string {
	t.Helper()
	repo := filepath.Join(state, "extensions", repoName)
	for rel, def := range defs {
		data, err := json.Marshal(def)
		if err != nil {
			t.Fatal(err)
		}
		writeExtensionFile(t, filepath.Join(repo, filepath.FromSlash(rel)), string(data))
	}
	if plugin {
		writeExtensionFile(t, filepath.Join(repo, "loader", "plugin.json"), `{"name":"readiness-loader","entry":"main.go","enabled":true}`)
		writeExtensionFile(t, filepath.Join(repo, "loader", "main.go"), `package main

import (
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/plugin"
)

func Main(ctx *plugin.Context) {
	_ = os.WriteFile(filepath.Join(ctx.VMakeDir, "plugin-executed"), []byte("yes"), 0644)
}
`)
	}
	return repo
}

func initReadinessExtensionGit(t *testing.T, project, state, repoName string) {
	t.Helper()
	repo := filepath.Join(state, "extensions", repoName)
	runGitLine(t, repo, "init", "-q", "-b", "main")
	runGitLine(t, repo, "remote", "add", "origin", "https://example.invalid/"+repoName+".git")
	stdout, stderr, code := runCLI(t, project, state, []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(filepath.Dir(state), "cache")}, "ext", "trust", repoName)
	if code != 0 {
		t.Fatalf("trust extension %s: exit=%d stdout=%q stderr=%q", repoName, code, stdout, stderr)
	}
}

func setupReadinessFakeHostTools(t *testing.T) (bin, marker string) {
	t.Helper()
	root := canonicalTempDir(t)
	bin = filepath.Join(root, "bin")
	marker = filepath.Join(root, "tool-executed")
	for _, name := range []string{"gcc", "g++", "ar", "ld", "strip", "ranlib", "objcopy", "size", "objdump", "nm", "cc", "c++"} {
		path := filepath.Join(bin, fakeToolName(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		script := fmt.Sprintf("#!/bin/sh\nprintf x >> %q\nif [ \"$1\" = --version ]; then echo probe; exit 0; fi\nexit 0\n", marker)
		if err := os.WriteFile(path, []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return bin, marker
}

func expectedReadinessToolNames(tc *toolchain.Toolchain) []string {
	names := make([]string, 0, 4)
	for _, entry := range tc.Tools.Entries() {
		if entry.Required || *entry.Value != "" {
			names = append(names, entry.Name)
		}
	}
	return names
}

func readinessPackageNamed(t *testing.T, unit pipeline.ReadinessUnit, name string) pipeline.ReadinessPackage {
	t.Helper()
	for _, pkg := range unit.Packages {
		if pkg.Name == name {
			return pkg
		}
	}
	t.Fatalf("package %q missing from readiness unit %q: %+v", name, unit.Name, unit.Packages)
	return pipeline.ReadinessPackage{}
}

func readinessUnitNamed(t *testing.T, readiness *pipeline.ToolchainReadiness, name string) pipeline.ReadinessUnit {
	t.Helper()
	if readiness == nil {
		t.Fatal("toolchainReadiness missing")
	}
	for _, unit := range readiness.Units {
		if unit.Name == name {
			return unit
		}
	}
	t.Fatalf("unit %q missing from readiness: %+v", name, readiness.Units)
	return pipeline.ReadinessUnit{}
}

func TestInspectToolchainReadinessSingleUnitStatic(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	state := filepath.Join(root, "state")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{
  "roots": ["//app", "//assets"],
  "modules": {}
}`)
	writeExtensionFile(t, filepath.Join(project, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("with_dep").SetType(api.OptionBool).SetDefault(false)
	})
	p.AddRequires("//missing", "//def")
	p.AddRequiresIf(api.Enabled("with_dep"), "//opt")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetStatic).AddFiles("lib.c")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "app", "lib.c"), "int lib(void) { return 1; }\n")
	writeExtensionFile(t, filepath.Join(project, "assets", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.SetHostPackage(true)
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "def", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.ToolchainOption()
		c.SetCompilerIndependent(true)
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "missing", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.ToolchainOption()
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "opt", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.ToolchainOption()
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "configs", "default.json"), `{
  "version": "1",
  "global": {"toolchain": "host"},
  "entries": {
    "//def": {"options": {"toolchain": "ready-defonly"}},
    "//missing": {"options": {"toolchain": "ready-missing"}},
    "//opt": {"options": {"toolchain": "ready-missing"}}
  }
}`)
	writeReadinessExtension(t, state, "readyext", map[string]toolchain.ToolchainDef{
		"defonly/toolchain.json": {Name: "ready-defonly", Tools: toolchain.Tools{
			CC: "never-used-cc", CXX: "never-used-cxx", AR: "never-used-ar", LD: "never-used-ld",
		}},
		"missing/toolchain.json": {
			Name: "ready-missing", TargetOS: "none", TargetTriple: "arm-none-eabi",
			Tools: toolchain.Tools{CC: "missing-cc-tool", CXX: exe, AR: exe, LD: exe, OBJCOPY: "missing-objcopy"},
		},
	}, true)
	initReadinessExtensionGit(t, project, state, "readyext")
	_, marker := setupReadinessFakeHostTools(t)
	before := inspectTree(t, root)

	stdout, stderr, code := runSubprocess(t, project, state, []string{
		"VMAKE_TRUST_ALL=0",
		"VMAKE_CACHE=" + filepath.Join(root, "cache"),
	}, "inspect", "--no-targets", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("inspect readiness exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if strings.Contains(stdout, "PLUGIN_EXECUTED") || strings.Contains(stdout+stderr, "read-only inspection") {
		t.Fatalf("unexpected plugin/read-only output: stdout=%q stderr=%q", stdout, stderr)
	}
	doc := decodeInspectEnvelope(t, stdout)
	if doc.Status != "ok" || doc.Data == nil || doc.Data.ToolchainReadiness == nil {
		t.Fatalf("readiness envelope = %+v", doc)
	}
	readiness := doc.Data.ToolchainReadiness
	if readiness.SchemaVersion != 1 || readiness.Mode != "static" || readiness.Config != "configs/default.json" {
		t.Fatalf("readiness header = %+v", readiness)
	}
	if len(readiness.Units) != 1 || readiness.Units[0].Name != "default" {
		t.Fatalf("readiness units = %+v", readiness.Units)
	}
	unit := readiness.Units[0]
	host := toolchain.GetBuiltinHost()
	hostTools := expectedReadinessToolNames(host)
	if unit.Toolchain.Name != "host" || unit.Toolchain.Source.Kind != "builtin" || unit.Toolchain.TargetOS == "" || unit.Toolchain.TargetTriple != "" {
		t.Fatalf("unit toolchain = %+v", unit.Toolchain)
	}
	if unit.Demand.Kind != "executables" || !slices.Equal(unit.Demand.RequiredTools, hostTools) {
		t.Fatalf("unit demand = %+v, want tools %v", unit.Demand, hostTools)
	}
	if unit.Status != "missing" || !strings.Contains(unit.Reason, "required executable not found: CC missing-cc-tool") {
		t.Fatalf("unit status = %+v", unit)
	}

	app := readinessPackageNamed(t, unit, "//app")
	if !app.Needed || app.Demand.Kind != "executables" || app.Status != "available" || app.Toolchain.Source.Kind != "builtin" {
		t.Fatalf("//app readiness = %+v", app)
	}
	if !slices.Equal(app.Demand.RequiredTools, hostTools) || len(app.Tools) != len(hostTools) {
		t.Fatalf("//app tools = %+v, want %v", app.Tools, hostTools)
	}
	for _, tool := range app.Tools {
		if tool.State != "available" || tool.Source != "PATH" || tool.ProgramPath == "" || tool.Reason != "" {
			t.Fatalf("//app tool = %+v", tool)
		}
	}

	assets := readinessPackageNamed(t, unit, "//assets")
	if !assets.Needed || assets.Demand.Kind != "indeterminate" || assets.Status != "indeterminate" ||
		!strings.Contains(assets.Reason, "--no-targets") || !strings.Contains(assets.Demand.Reason, "--no-targets") ||
		assets.Toolchain.Name != "host" || len(assets.Tools) != 0 {
		t.Fatalf("//assets readiness = %+v", assets)
	}

	def := readinessPackageNamed(t, unit, "//def")
	if !def.Needed || def.Demand.Kind != "definition" || def.Status != "available" || len(def.Tools) != 0 || len(def.Demand.RequiredTools) != 0 {
		t.Fatalf("//def readiness = %+v", def)
	}
	if def.Toolchain.Name != "ready-defonly" || def.Toolchain.Source.Kind != "extension" ||
		def.Toolchain.Source.Repo != "readyext" || def.Toolchain.Source.Path != "defonly/toolchain.json" {
		t.Fatalf("//def toolchain = %+v", def.Toolchain)
	}

	missing := readinessPackageNamed(t, unit, "//missing")
	if !missing.Needed || missing.Demand.Kind != "executables" || missing.Status != "missing" {
		t.Fatalf("//missing readiness = %+v", missing)
	}
	if missing.Reason != "required executable not found: CC missing-cc-tool" {
		t.Fatalf("//missing reason = %q", missing.Reason)
	}
	if missing.Toolchain.Name != "ready-missing" || missing.Toolchain.Source.Kind != "extension" ||
		missing.Toolchain.Source.Repo != "readyext" || missing.Toolchain.Source.Path != "missing/toolchain.json" ||
		missing.Toolchain.TargetOS != "none" || missing.Toolchain.TargetTriple != "arm-none-eabi" {
		t.Fatalf("//missing toolchain = %+v", missing.Toolchain)
	}
	if !slices.Equal(missing.Demand.RequiredTools, []string{"CC", "CXX", "AR", "LD", "OBJCOPY"}) {
		t.Fatalf("//missing requiredTools = %v", missing.Demand.RequiredTools)
	}
	if len(missing.Tools) != 5 {
		t.Fatalf("//missing tools = %+v", missing.Tools)
	}
	for _, tool := range missing.Tools {
		switch tool.Name {
		case "CC":
			if tool.Program != "missing-cc-tool" || tool.State != "missing" || tool.Source != "PATH" || tool.ProgramPath != "" || tool.Reason != "not found" {
				t.Fatalf("CC tool = %+v", tool)
			}
		case "OBJCOPY":
			if tool.Program != "missing-objcopy" || tool.State != "missing" || tool.Reason != "not found" {
				t.Fatalf("OBJCOPY tool = %+v", tool)
			}
		case "CXX", "AR", "LD":
			if tool.Program != exe || tool.State != "available" || tool.Source != "absolute" || tool.ProgramPath != exe || tool.Reason != "" {
				t.Fatalf("%s tool = %+v", tool.Name, tool)
			}
		default:
			t.Fatalf("unexpected demanded tool %+v", tool)
		}
	}

	opt := readinessPackageNamed(t, unit, "//opt")
	if opt.Needed || opt.Demand.Kind != "definition" || opt.Status != "available" || len(opt.Tools) != 0 {
		t.Fatalf("//opt readiness = %+v", opt)
	}
	if opt.Toolchain.Source.Kind != "extension" || opt.Toolchain.Source.Repo != "readyext" ||
		opt.Toolchain.Source.Path != "missing/toolchain.json" || opt.Toolchain.TargetOS != "none" || opt.Toolchain.TargetTriple != "arm-none-eabi" {
		t.Fatalf("//opt toolchain = %+v", opt.Toolchain)
	}

	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("readiness executed a fake host tool: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state, "plugin-executed")); !os.IsNotExist(err) {
		t.Fatalf("readiness executed extension plugin code: %v", err)
	}
	if after := inspectTree(t, root); !maps.Equal(before, after) {
		t.Fatalf("readiness changed project/state tree:\nbefore=%v\nafter=%v", before, after)
	}
}

func TestInspectToolchainReadinessHostOptionalTargetMode(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "void-host")
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//"],"modules":{}}`)
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true) })
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("tool").SetKind(api.TargetVoid)
	})
}
`)
	_, marker := setupReadinessFakeHostTools(t)
	stdout, stderr, code := runCLI(t, project, canonicalTempDir(t), nil, "inspect", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("target-mode readiness exit=%d stderr=%q", code, stderr)
	}
	doc := decodeInspectEnvelope(t, stdout)
	if doc.Data == nil || doc.Data.ToolchainReadiness == nil {
		t.Fatalf("target-mode readiness missing: %+v", doc)
	}
	unit := readinessUnitNamed(t, doc.Data.ToolchainReadiness, "default")
	pkg := readinessPackageNamed(t, unit, "//")
	if pkg.Needed != true || pkg.Demand.Kind != "definition" || pkg.Status != "available" || unit.Status != "available" {
		t.Fatalf("host void readiness = %+v", unit)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("host void readiness executed a fake tool: %v", err)
	}

	failing := filepath.Join(root, "failing-host")
	writeExtensionFile(t, filepath.Join(failing, "vmake.json"), `{"roots":["//"],"modules":{}}`)
	writeExtensionFile(t, filepath.Join(failing, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true) })
	p.OnBuild(func(c *api.BuildContext) { panic("host declaration failed") })
}
`)
	stdout, stderr, code = runCLI(t, failing, canonicalTempDir(t), nil, "inspect", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("failing target-mode readiness exit=%d stderr=%q", code, stderr)
	}
	doc = decodeInspectEnvelope(t, stdout)
	if doc.Data == nil || doc.Data.ToolchainReadiness == nil {
		t.Fatalf("failing target-mode readiness missing: %+v", doc)
	}
	if !slices.ContainsFunc(doc.Diagnostics, func(d inspectDiagnostic) bool { return d.Code == "VMAKE_W_TARGET_DECLARE" }) {
		t.Fatalf("failing target declaration warning missing: %+v", doc.Diagnostics)
	}
	if doc.Data.ToolchainReadiness.PreSelection.Status != "indeterminate" ||
		!strings.Contains(doc.Data.ToolchainReadiness.PreSelection.Reason, "target declaration") {
		t.Fatalf("failing host preSelection = %+v", doc.Data.ToolchainReadiness.PreSelection)
	}
	unit = readinessUnitNamed(t, doc.Data.ToolchainReadiness, "default")
	pkg = readinessPackageNamed(t, unit, "//")
	if pkg.Demand.Kind != "indeterminate" || pkg.Status != "indeterminate" || pkg.Reason == "" ||
		!strings.Contains(pkg.Reason, "target declaration") || unit.Demand.Kind != "indeterminate" ||
		unit.Status != "indeterminate" || unit.Reason == "" {
		t.Fatalf("failing host readiness = %+v", unit)
	}
}

func TestInspectToolchainReadinessMultiUnitOverride(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	state := filepath.Join(root, "state")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{
  "roots": ["//app", "//assets"],
  "modules": {}
}`)
	writeExtensionFile(t, filepath.Join(project, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {}
`)
	writeExtensionFile(t, filepath.Join(project, "assets", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.SetCompilerIndependent(true)
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "configs", "multi.json"), `{
  "version": "1",
  "units": {
    "app": {"roots": ["//app"], "global": {"toolchain": "host"}, "entries": {}},
    "assets": {"roots": ["//assets"], "global": {"toolchain": "host"}, "entries": {}}
  }
}`)
	writeReadinessExtension(t, state, "readyext2", map[string]toolchain.ToolchainDef{
		"good2/toolchain.json": {Name: "ready-multi-good", Tools: toolchain.Tools{CC: exe, CXX: exe, AR: exe, LD: exe}},
	}, false)
	_, marker := setupReadinessFakeHostTools(t)
	before := inspectTree(t, root)
	env := []string{"VMAKE_TRUST_ALL=1", "VMAKE_CACHE=" + filepath.Join(root, "cache")}

	stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "-c", "multi", "--no-targets", "--toolchain-readiness", "-s", "@assets:toolchain=ready-multi-good")
	if code != 0 {
		t.Fatalf("multi readiness exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc := decodeInspectEnvelope(t, stdout)
	if doc.Data == nil || doc.Data.ToolchainReadiness == nil {
		t.Fatalf("multi readiness missing: %+v", doc)
	}
	appUnit := readinessUnitNamed(t, doc.Data.ToolchainReadiness, "app")
	if appUnit.Toolchain.Name != "host" || appUnit.Toolchain.Source.Kind != "builtin" ||
		appUnit.Demand.Kind != "executables" || appUnit.Status != "available" {
		t.Fatalf("app unit readiness = %+v", appUnit)
	}
	appPkg := readinessPackageNamed(t, appUnit, "//app")
	if !appPkg.Needed || appPkg.Demand.Kind != "executables" || appPkg.Status != "available" {
		t.Fatalf("//app readiness = %+v", appPkg)
	}
	assetsUnit := readinessUnitNamed(t, doc.Data.ToolchainReadiness, "assets")
	if assetsUnit.Toolchain.Name != "ready-multi-good" || assetsUnit.Toolchain.Source.Kind != "extension" ||
		assetsUnit.Toolchain.Source.Repo != "readyext2" || assetsUnit.Toolchain.Source.Path != "good2/toolchain.json" ||
		assetsUnit.Demand.Kind != "definition" || assetsUnit.Status != "available" {
		t.Fatalf("assets unit readiness = %+v", assetsUnit)
	}
	assetsPkg := readinessPackageNamed(t, assetsUnit, "//assets")
	if !assetsPkg.Needed || assetsPkg.Demand.Kind != "definition" || assetsPkg.Status != "available" ||
		assetsPkg.Toolchain.Source.Kind != "extension" || assetsPkg.Toolchain.Source.Path != "good2/toolchain.json" || len(assetsPkg.Tools) != 0 {
		t.Fatalf("//assets readiness = %+v", assetsPkg)
	}

	stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "-c", "multi", "--no-targets", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("multi default readiness exit=%d stderr=%q", code, stderr)
	}
	doc = decodeInspectEnvelope(t, stdout)
	assetsUnit = readinessUnitNamed(t, doc.Data.ToolchainReadiness, "assets")
	if assetsUnit.Toolchain.Name != "host" || assetsUnit.Toolchain.Source.Kind != "builtin" {
		t.Fatalf("assets unit without override = %+v", assetsUnit.Toolchain)
	}

	stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "-c", "multi", "--toolchain-readiness", "--unit", "app")
	if code != 0 {
		t.Fatalf("multi target-mode readiness exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc = decodeInspectEnvelope(t, stdout)
	if doc.Status != "ok" || doc.Data == nil || doc.Data.ToolchainReadiness == nil || len(doc.Data.ToolchainReadiness.Units) != 1 {
		t.Fatalf("multi target-mode readiness envelope = %+v", doc)
	}
	targetUnit := readinessUnitNamed(t, doc.Data.ToolchainReadiness, "app")
	if targetUnit.Toolchain.Name != "host" || targetUnit.Status != "available" {
		t.Fatalf("multi target-mode app unit = %+v", targetUnit)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("multi-unit readiness executed a fake tool: %v", err)
	}
	if after := inspectTree(t, root); !maps.Equal(before, after) {
		t.Fatalf("multi-unit readiness changed tree:\nbefore=%v\nafter=%v", before, after)
	}
}

func TestInspectToolchainReadinessBatch(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	state := filepath.Join(root, "state")
	if err := os.MkdirAll(state, 0755); err != nil {
		t.Fatal(err)
	}
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//app"],"modules":{}}`)
	writeExtensionFile(t, filepath.Join(project, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("with_dep").SetType(api.OptionBool).SetDefault(false)
	})
	p.AddRequiresIf(api.Enabled("with_dep"), "//dep")
}
`)
	writeExtensionFile(t, filepath.Join(project, "dep", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {}
`)
	_, marker := setupReadinessFakeHostTools(t)
	before := inspectTree(t, root)
	env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
	input := strings.Join([]string{
		`{"id":"plain","noTargets":true}`,
		`{"id":"ready","noTargets":true,"toolchainReadiness":true}`,
		`{"id":"bad","noTargets":true,"toolchainReadiness":true,"set":["//app:unknown_opt=1"]}`,
		`{"id":"after","noTargets":true}`,
	}, "\n") + "\n"
	stdout, stderr, code := runCLIWithStdin(t, project, state, env, input, "inspect", "--batch", "-")
	if code != 1 {
		t.Fatalf("batch exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	rawLines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(rawLines) != 4 {
		t.Fatalf("batch produced %d lines, want 4: %q", len(rawLines), stdout)
	}
	if strings.Contains(rawLines[0], "toolchainReadiness") || strings.Contains(rawLines[3], "toolchainReadiness") {
		t.Fatalf("default batch response included readiness: %q / %q", rawLines[0], rawLines[3])
	}
	lines := decodeInspectBatchLines(t, stdout)
	if lines[0].ID != "plain" || lines[0].Status != "ok" || lines[0].Data.ToolchainReadiness != nil {
		t.Fatalf("plain batch response = %+v", lines[0])
	}
	if lines[1].ID != "ready" || lines[1].Status != "ok" || lines[1].Data.ToolchainReadiness == nil {
		t.Fatalf("ready batch response = %+v", lines[1])
	}
	unit := readinessUnitNamed(t, lines[1].Data.ToolchainReadiness, "default")
	app := readinessPackageNamed(t, unit, "//app")
	dep := readinessPackageNamed(t, unit, "//dep")
	if app.Demand.Kind != "executables" || !app.Needed || dep.Demand.Kind != "definition" || dep.Needed {
		t.Fatalf("batch readiness packages = %+v", unit.Packages)
	}
	if lines[2].ID != "bad" || lines[2].Status != "error" || lines[2].Data != nil {
		t.Fatalf("bad batch response = %+v", lines[2])
	}
	if lines[3].ID != "after" || lines[3].Status != "ok" || lines[3].Data.ToolchainReadiness != nil {
		t.Fatalf("after batch response = %+v", lines[3])
	}

	singleOut, singleErr, singleCode := runCLI(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	if singleCode != 0 {
		t.Fatalf("single readiness exit=%d stderr=%q", singleCode, singleErr)
	}
	single := decodeInspectEnvelope(t, singleOut)
	if single.Data == nil || single.Data.ToolchainReadiness == nil || !reflect.DeepEqual(single.Data.ToolchainReadiness, lines[1].Data.ToolchainReadiness) {
		t.Fatalf("single/batch readiness mismatch:\nsingle=%+v\nbatch=%+v", single.Data, lines[1].Data)
	}

	flagOut, flagErr, flagCode := runCLIWithStdin(t, project, state, env, `{"id":"plain","noTargets":true}`+"\n", "inspect", "--batch", "-", "--toolchain-readiness")
	if flagCode != 0 {
		t.Fatalf("batch flag readiness exit=%d stderr=%q", flagCode, flagErr)
	}
	flagDocs := decodeInspectBatchLines(t, flagOut)
	if len(flagDocs) != 1 || flagDocs[0].Data.ToolchainReadiness == nil {
		t.Fatalf("batch --toolchain-readiness response = %+v", flagDocs)
	}

	for _, bad := range []string{
		`{"id":"x","noTargets":true,"toolchainReadiness":"true"}` + "\n",
		`{"id":"x","noTargets":true,"toolchainReadiness":null}` + "\n",
		`{"id":"x","noTargets":true,"toolchainReadiness":1}` + "\n",
		`{"id":"x","noTargets":true,"unknownField":true}` + "\n",
	} {
		out, _, exit := runCLIWithStdin(t, project, state, env, bad, "inspect", "--batch", "-")
		if exit != 2 || out != "" {
			t.Fatalf("bad batch request %q: exit=%d stdout=%q", bad, exit, out)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("batch readiness executed a fake tool: %v", err)
	}
	if after := inspectTree(t, root); !maps.Equal(before, after) {
		t.Fatalf("batch readiness changed tree:\nbefore=%v\nafter=%v", before, after)
	}
}

func TestInspectDefaultOutputMatchesPreChangeGolden(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	if err := os.CopyFS(project, os.DirFS("testdata/inspect-readiness/project")); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "state")
	writeExtensionFile(t, filepath.Join(state, "extensions", "goldenext", "golden", "toolchain.json"), `{
  "name": "golden",
  "tools": {"cc": "golden-cc", "cxx": "golden-cxx", "ar": "golden-ar", "ld": "golden-ld"}
}`)
	env := []string{"VMAKE_TRUST_ALL=1", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
	stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets")
	if code != 0 {
		t.Fatalf("default inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if strings.Contains(stdout, "toolchainReadiness") {
		t.Fatalf("default inspect output contains toolchainReadiness:\n%s", stdout)
	}
	doc := decodeInspectEnvelope(t, stdout)
	if doc.Status != "ok" || doc.Data == nil || doc.Data.ToolchainReadiness != nil {
		t.Fatalf("default inspect envelope = %+v", doc)
	}
	raw, err := json.Marshal(doc.Data)
	if err != nil {
		t.Fatal(err)
	}
	quotedRoot, err := json.Marshal(project)
	if err != nil {
		t.Fatal(err)
	}
	normalized := strings.ReplaceAll(string(raw), strings.Trim(string(quotedRoot), `"`), "{{ROOT}}")
	golden, err := os.ReadFile(filepath.Join("testdata", "inspect-readiness", "default-notargets.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	if normalized != strings.TrimSpace(string(golden)) {
		t.Fatalf("default inspect data drifted from pre-change golden:\n got: %s\nwant: %s", normalized, strings.TrimSpace(string(golden)))
	}

	batchCmd := newSubprocess(t, "TestExtensionBootstrapChild", project, append([]string{"VMAKE_TEST_EXT_DIR=" + state}, env...), "inspect", "--batch", "-")
	batchCmd.Stdin = strings.NewReader(`{"id":"default","noTargets":true}` + "\n")
	var batchOutBuf, batchErrBuf bytes.Buffer
	batchCmd.Stdout = &batchOutBuf
	batchCmd.Stderr = &batchErrBuf
	if err := batchCmd.Run(); err != nil {
		t.Fatalf("default batch run: %v stderr=%q", err, batchErrBuf.String())
	}
	batchOut := batchOutBuf.String()
	if strings.Contains(batchOut, "toolchainReadiness") {
		t.Fatalf("default batch output contains toolchainReadiness: %s", batchOut)
	}
	batchDoc := decodeInspectBatchLines(t, batchOut)
	if len(batchDoc) != 1 || batchDoc[0].Data == nil || batchDoc[0].Data.ToolchainReadiness != nil {
		t.Fatalf("default batch envelope = %+v", batchDoc)
	}
	raw, err = json.Marshal(batchDoc[0].Data)
	if err != nil {
		t.Fatal(err)
	}
	normalized = strings.ReplaceAll(string(raw), strings.Trim(string(quotedRoot), `"`), "{{ROOT}}")
	if normalized != strings.TrimSpace(string(golden)) {
		t.Fatalf("default batch data drifted from pre-change golden:\n got: %s\nwant: %s", normalized, strings.TrimSpace(string(golden)))
	}
}

func TestInspectToolchainReadinessTargetModeStaticReadOnly(t *testing.T) {
	t.Run("targets rendered without plugin or tool execution", func(t *testing.T) {
		root := canonicalTempDir(t)
		project := filepath.Join(root, "project")
		state := filepath.Join(root, "state")
		writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//app"],"modules":{}}`)
		writeExtensionFile(t, filepath.Join(project, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetStatic).AddFiles("lib.c")
	})
}
`)
		writeExtensionFile(t, filepath.Join(project, "app", "lib.c"), "int app(void) { return 1; }\n")
		if err := os.MkdirAll(filepath.Join(project, ".git"), 0755); err != nil {
			t.Fatal(err)
		}
		writeReadinessExtension(t, state, "readyplugin", map[string]toolchain.ToolchainDef{
			"native/toolchain.json": {Name: "ready-plugin-static", Tools: toolchain.Tools{CC: "cc", CXX: "c++", AR: "ar", LD: "ld"}},
		}, true)
		initReadinessExtensionGit(t, project, state, "readyplugin")
		_, marker := setupReadinessFakeHostTools(t)
		before := inspectTree(t, root)
		stdout, stderr, code := runSubprocess(t, project, state, []string{
			"VMAKE_TRUST_ALL=0",
			"VMAKE_CACHE=" + filepath.Join(root, "cache"),
		}, "inspect", "--toolchain-readiness")
		if code != 0 {
			t.Fatalf("target-mode readiness exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		doc := decodeInspectEnvelope(t, stdout)
		if doc.Status != "ok" || doc.Data == nil || doc.Data.ToolchainReadiness == nil {
			t.Fatalf("target-mode readiness envelope = %+v", doc)
		}
		var appPkg *inspectPackage
		for i := range doc.Data.Packages {
			if doc.Data.Packages[i].Name == "//app" {
				appPkg = &doc.Data.Packages[i]
			}
		}
		if appPkg == nil || len(appPkg.Targets) != 1 || appPkg.Targets[0].Name != "app" {
			t.Fatalf("target-mode packages = %+v", doc.Data.Packages)
		}
		unit := readinessUnitNamed(t, doc.Data.ToolchainReadiness, "default")
		app := readinessPackageNamed(t, unit, "//app")
		if !app.Needed || app.Demand.Kind != "executables" || app.Status != "available" || unit.Status != "available" {
			t.Fatalf("target-mode readiness = %+v", unit)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("target-mode readiness executed a fake host tool: %v", err)
		}
		if _, err := os.Stat(filepath.Join(state, "plugin-executed")); !os.IsNotExist(err) {
			t.Fatalf("target-mode readiness executed extension plugin code: %v", err)
		}
		if _, err := os.Stat(filepath.Join(project, ".vmake")); !os.IsNotExist(err) {
			t.Fatalf("target-mode readiness created .vmake: %v", err)
		}
		if _, err := os.Stat(filepath.Join(project, ".gitignore")); !os.IsNotExist(err) {
			t.Fatalf("target-mode readiness created .gitignore: %v", err)
		}
		if after := inspectTree(t, root); !maps.Equal(before, after) {
			t.Fatalf("target-mode readiness changed tree:\nbefore=%v\nafter=%v", before, after)
		}
	})

	t.Run("missing executable reports missing instead of inspect error", func(t *testing.T) {
		root := canonicalTempDir(t)
		project := filepath.Join(root, "project")
		state := filepath.Join(root, "state")
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//app"],"modules":{}}`)
		writeExtensionFile(t, filepath.Join(project, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetStatic).AddFiles("lib.c")
	})
}
`)
		writeExtensionFile(t, filepath.Join(project, "app", "lib.c"), "int app(void) { return 1; }\n")
		writeExtensionFile(t, filepath.Join(project, "configs", "default.json"), `{
  "version": "1",
  "global": {"toolchain": "ready-target-missing"},
  "entries": {}
}`)
		writeReadinessExtension(t, state, "readymissing", map[string]toolchain.ToolchainDef{
			"arm/toolchain.json": {
				Name: "ready-target-missing",
				Tools: toolchain.Tools{
					CC: "missing-target-cc", CXX: exe, AR: exe, LD: exe,
				},
			},
		}, false)
		initReadinessExtensionGit(t, project, state, "readymissing")
		_, marker := setupReadinessFakeHostTools(t)
		before := inspectTree(t, root)
		stdout, stderr, code := runSubprocess(t, project, state, []string{
			"VMAKE_TRUST_ALL=0",
			"VMAKE_CACHE=" + filepath.Join(root, "cache"),
		}, "inspect", "--toolchain-readiness")
		if code != 0 {
			t.Fatalf("missing-target readiness exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		doc := decodeInspectEnvelope(t, stdout)
		if doc.Status != "ok" || doc.Data == nil || doc.Data.ToolchainReadiness == nil {
			t.Fatalf("missing-target readiness envelope = %+v", doc)
		}
		var appPkg *inspectPackage
		for i := range doc.Data.Packages {
			if doc.Data.Packages[i].Name == "//app" {
				appPkg = &doc.Data.Packages[i]
			}
		}
		if appPkg == nil || len(appPkg.Targets) != 1 || appPkg.Targets[0].Name != "app" {
			t.Fatalf("missing-target packages = %+v", doc.Data.Packages)
		}
		unit := readinessUnitNamed(t, doc.Data.ToolchainReadiness, "default")
		app := readinessPackageNamed(t, unit, "//app")
		if !app.Needed || app.Demand.Kind != "executables" || app.Status != "missing" || unit.Status != "missing" {
			t.Fatalf("missing-target readiness = %+v", unit)
		}
		if app.Reason != "required executable not found: CC missing-target-cc" {
			t.Fatalf("missing-target reason = %q", app.Reason)
		}
		if app.Toolchain.Name != "ready-target-missing" || app.Toolchain.Source.Kind != "extension" ||
			app.Toolchain.Source.Repo != "readymissing" || app.Toolchain.Source.Path != "arm/toolchain.json" {
			t.Fatalf("missing-target toolchain = %+v", app.Toolchain)
		}
		if len(app.Tools) != 4 || app.Tools[0].Name != "CC" || app.Tools[0].State != "missing" || app.Tools[0].Reason != "not found" {
			t.Fatalf("missing-target tools = %+v", app.Tools)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("missing-target readiness executed a fake host tool: %v", err)
		}
		if after := inspectTree(t, root); !maps.Equal(before, after) {
			t.Fatalf("missing-target readiness changed tree:\nbefore=%v\nafter=%v", before, after)
		}
	})
}
