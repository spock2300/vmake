package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func readinessV2Extension(t *testing.T, project, state, repoName, healthyName, missingName string) (string, string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	missingObjcopy := filepath.Join(t.TempDir(), "absent-objcopy")
	if _, err := os.Stat(missingObjcopy); !os.IsNotExist(err) {
		t.Fatalf("missing objcopy path unexpectedly exists: %v", err)
	}
	writeReadinessExtension(t, state, repoName, map[string]toolchain.ToolchainDef{
		"healthy/toolchain.json": {Name: healthyName, Tools: toolchain.Tools{CC: exe, CXX: exe, AR: exe, LD: exe}},
		"missing/toolchain.json": {Name: missingName, Tools: toolchain.Tools{CC: exe, CXX: exe, AR: exe, LD: exe, OBJCOPY: missingObjcopy}},
	}, false)
	initReadinessExtensionGit(t, project, state, repoName)
	return healthyName, missingName, missingObjcopy
}

func readinessCheckNamed(t *testing.T, readiness *pipeline.ToolchainReadiness, unit string) pipeline.ReadinessCheck {
	t.Helper()
	if readiness == nil {
		t.Fatal("toolchainReadiness missing")
	}
	for _, check := range readiness.PreSelection.Checks {
		if check.Unit == unit {
			return check
		}
	}
	t.Fatalf("preSelection check for unit %q missing: %+v", unit, readiness.PreSelection.Checks)
	return pipeline.ReadinessCheck{}
}

func readinessToolNamed(t *testing.T, tools []pipeline.ReadinessTool, name string) pipeline.ReadinessTool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("readiness tool %q missing: %+v", name, tools)
	return pipeline.ReadinessTool{}
}

func TestInspectReadinessDefaultBindingScenarios(t *testing.T) {
	root := canonicalTempDir(t)
	state := filepath.Join(root, "state")
	baseProject := filepath.Join(root, "trustproj")
	writeExtensionFile(t, filepath.Join(baseProject, "vmake.json"), `{"roots":["//chip"]}`)
	writeExtensionFile(t, filepath.Join(baseProject, "chip", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`)
	healthy, missing, missingObjcopy := readinessV2Extension(t, baseProject, state, "v2binding", "v2-healthy", "v2-missing")
	_, marker := setupReadinessFakeHostTools(t)
	env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}

	chipSource := `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.ToolchainOption() })
}
`
	plainChipSource := `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`
	writeProject := func(name, config, source string, extra func(string)) string {
		project := filepath.Join(root, name)
		writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//chip"]}`)
		writeExtensionFile(t, filepath.Join(project, "chip", "build.go"), source)
		writeExtensionFile(t, filepath.Join(project, "configs", "default.json"), config)
		if extra != nil {
			extra(project)
		}
		return project
	}

	t.Run("1a package override still exposes missing default binding and build fails", func(t *testing.T) {
		project := writeProject("p1a", `{"version":"1","global":{"toolchain":"`+missing+`"}}`, chipSource, nil)
		before := inspectTree(t, root)
		stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness", "-s", "//chip:toolchain="+healthy)
		if code != 0 {
			t.Fatalf("inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		doc := decodeInspectEnvelope(t, stdout)
		if doc.Status != "ok" || doc.Data == nil || doc.Data.ToolchainReadiness == nil {
			t.Fatalf("readiness envelope = %+v", doc)
		}
		readiness := doc.Data.ToolchainReadiness
		if readiness.PreSelection.Status != "missing" || !strings.Contains(readiness.PreSelection.Reason, missingObjcopy) {
			t.Fatalf("preSelection = %+v", readiness.PreSelection)
		}
		check := readinessCheckNamed(t, readiness, "default")
		if !check.Selected || check.Toolchain.Name != missing || check.Demand.Kind != "executables" || check.Status != "missing" ||
			!strings.Contains(check.Reason, "OBJCOPY") || !slices.Contains(check.Demand.RequiredTools, "OBJCOPY") {
			t.Fatalf("default check = %+v", check)
		}
		objcopy := readinessToolNamed(t, check.Tools, "OBJCOPY")
		if objcopy.State != "missing" || objcopy.Program != missingObjcopy || objcopy.ProgramPath != "" {
			t.Fatalf("OBJCOPY check = %+v", objcopy)
		}
		unit := readinessUnitNamed(t, readiness, "default")
		if unit.Status != "missing" || !strings.Contains(unit.Reason, "OBJCOPY") || !strings.Contains(unit.Reason, missingObjcopy) {
			t.Fatalf("unit = %+v", unit)
		}
		pkg := readinessPackageNamed(t, unit, "//chip")
		if pkg.Toolchain.Name != healthy || pkg.Status != "available" || pkg.Demand.Kind != "executables" || len(pkg.Tools) != 4 {
			t.Fatalf("//chip package = %+v", pkg)
		}
		if after := inspectTree(t, root); !reflect.DeepEqual(before, after) {
			t.Fatalf("readiness inspect changed tree:\nbefore=%v\nafter=%v", before, after)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("readiness executed fake host tool: %v", err)
		}
		stdout, stderr, code = runSubprocess(t, project, state, env, "build", "-i", "-s", "//chip:toolchain="+healthy)
		if code != 1 || !strings.Contains(stderr+stdout, "objcopy") || !strings.Contains(stderr+stdout, missingObjcopy) {
			t.Fatalf("build override default binding: exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
	})

	t.Run("1b direct default missing reports package unit and preSelection", func(t *testing.T) {
		project := writeProject("p1b", `{"version":"1","global":{"toolchain":"`+missing+`"}}`, plainChipSource, nil)
		stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
		if code != 0 {
			t.Fatalf("inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		doc := decodeInspectEnvelope(t, stdout)
		readiness := doc.Data.ToolchainReadiness
		if readiness.PreSelection.Status != "missing" || len(readiness.Units) != 1 || readiness.Units[0].Status != "missing" {
			t.Fatalf("readiness = %+v", readiness)
		}
		check := readinessCheckNamed(t, readiness, "default")
		if !check.Selected || check.Toolchain.Name != missing || check.Status != "missing" || !strings.Contains(check.Reason, "OBJCOPY") {
			t.Fatalf("check = %+v", check)
		}
		pkg := readinessPackageNamed(t, readiness.Units[0], "//chip")
		if pkg.Toolchain.Name != missing || pkg.Status != "missing" || !strings.Contains(pkg.Reason, "OBJCOPY") {
			t.Fatalf("package = %+v", pkg)
		}
		stdout, stderr, code = runSubprocess(t, project, state, env, "build", "-i")
		if code != 1 || !strings.Contains(stderr+stdout, "objcopy") || !strings.Contains(stderr+stdout, missingObjcopy) {
			t.Fatalf("build direct default: exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
	})

	t.Run("1c host package override still exposes missing default binding", func(t *testing.T) {
		project := writeProject("p1c", `{"version":"1","global":{"toolchain":"`+missing+`"}}`, chipSource, nil)
		stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness", "-s", "//chip:toolchain=host")
		if code != 0 {
			t.Fatalf("inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		doc := decodeInspectEnvelope(t, stdout)
		readiness := doc.Data.ToolchainReadiness
		check := readinessCheckNamed(t, readiness, "default")
		if check.Toolchain.Name != missing || check.Status != "missing" || !strings.Contains(check.Reason, "OBJCOPY") {
			t.Fatalf("check = %+v", check)
		}
		unit := readinessUnitNamed(t, readiness, "default")
		if unit.Status != "missing" || !strings.Contains(unit.Reason, "OBJCOPY") {
			t.Fatalf("unit = %+v", unit)
		}
		pkg := readinessPackageNamed(t, unit, "//chip")
		if pkg.Toolchain.Name != "host" || pkg.Status != "available" {
			t.Fatalf("host override package = %+v", pkg)
		}
		stdout, stderr, code = runSubprocess(t, project, state, env, "build", "-i", "-s", "//chip:toolchain=host")
		if code != 1 || !strings.Contains(stderr+stdout, "objcopy") {
			t.Fatalf("build host override: exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
	})

	t.Run("1d compiler independent root makes default binding definition only", func(t *testing.T) {
		project := writeProject("p1d", `{"version":"1","global":{"toolchain":"`+missing+`"}}`, chipSource, func(dir string) {
			writeExtensionFile(t, filepath.Join(dir, "vmake.json"), `{"roots":["//chip","//image"]}`)
			writeExtensionFile(t, filepath.Join(dir, "image", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetCompilerIndependent(true) })
}
`)
		})
		stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness", "-s", "//chip:toolchain=host")
		if code != 0 {
			t.Fatalf("inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		doc := decodeInspectEnvelope(t, stdout)
		readiness := doc.Data.ToolchainReadiness
		check := readinessCheckNamed(t, readiness, "default")
		if check.Demand.Kind != "definition" || len(check.Demand.RequiredTools) != 0 || len(check.Tools) != 0 || check.Status != "available" {
			t.Fatalf("compiler-independent default check = %+v", check)
		}
		if readiness.PreSelection.Status != "available" || readiness.Units[0].Status != "available" {
			t.Fatalf("readiness status = %+v", readiness)
		}
		unit := readinessUnitNamed(t, readiness, "default")
		image := readinessPackageNamed(t, unit, "//image")
		if image.Demand.Kind != "definition" || image.Status != "available" {
			t.Fatalf("//image package = %+v", image)
		}
		stdout, stderr, code = runSubprocess(t, project, state, env, "build", "-i", "-s", "//chip:toolchain=host")
		if code != 0 {
			t.Fatalf("compiler-independent build failed exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
	})

	t.Run("empty needed and batch single consistency", func(t *testing.T) {
		project := writeProject("p1e", `{"version":"1","global":{"toolchain":"`+healthy+`"}}`, plainChipSource, nil)
		singleOut, singleErr, singleCode := runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
		if singleCode != 0 {
			t.Fatalf("single exit=%d stderr=%q", singleCode, singleErr)
		}
		single := decodeInspectEnvelope(t, singleOut)
		stdout, stderr, code := runSubprocessWithStdin(t, project, state, env, `{"id":"ready","noTargets":true,"toolchainReadiness":true}`+"\n", "inspect", "--batch", "-")
		if code != 0 {
			t.Fatalf("batch exit=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		lines := decodeInspectBatchLines(t, stdout)
		if len(lines) != 1 || lines[0].Data == nil || lines[0].Data.ToolchainReadiness == nil {
			t.Fatalf("batch readiness = %+v", lines)
		}
		if !reflect.DeepEqual(single.Data.ToolchainReadiness, lines[0].Data.ToolchainReadiness) {
			t.Fatalf("single/batch mismatch:\nsingle=%+v\nbatch=%+v", single.Data.ToolchainReadiness, lines[0].Data.ToolchainReadiness)
		}
	})
}

func runSubprocessWithStdin(t *testing.T, workDir, vmakeDir string, env []string, stdin string, args ...string) (string, string, int) {
	t.Helper()
	cmd := newSubprocess(t, "TestExtensionBootstrapChild", workDir, append([]string{"VMAKE_TEST_EXT_DIR=" + vmakeDir}, env...), args...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run %v: %v stderr=%q", args, err, stderr.String())
		}
		code = exitErr.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}

func TestInspectReadinessMultiUnitPreSelection(t *testing.T) {
	root := canonicalTempDir(t)
	state := filepath.Join(root, "state")
	project := filepath.Join(root, "multi")
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//chip","//app"]}`)
	writeExtensionFile(t, filepath.Join(project, "chip", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`)
	writeExtensionFile(t, filepath.Join(project, "app", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`)
	healthy, missing, missingObjcopy := readinessV2Extension(t, project, state, "v2multi", "v2m-healthy", "v2m-missing")
	setupReadinessFakeHostTools(t)
	env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
	writeConfig := func(appToolchain string) {
		writeExtensionFile(t, filepath.Join(project, "configs", "default.json"), `{"version":"1","units":{
			"boot":{"roots":["//chip"],"global":{"toolchain":"host"}},
			"app":{"roots":["//app"],"global":{"toolchain":"`+appToolchain+`"}}
		}}`)
	}
	writeConfig(missing)

	before := inspectTree(t, root)
	stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness", "--unit", "boot")
	if code != 0 {
		t.Fatalf("inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc := decodeInspectEnvelope(t, stdout)
	readiness := doc.Data.ToolchainReadiness
	if len(readiness.Units) != 1 || readiness.Units[0].Name != "boot" || readiness.Units[0].Status != "available" {
		t.Fatalf("units = %+v", readiness.Units)
	}
	if readiness.PreSelection.Status != "missing" || !strings.Contains(readiness.PreSelection.Reason, `unit "app"`) || !strings.Contains(readiness.PreSelection.Reason, missingObjcopy) {
		t.Fatalf("preSelection = %+v", readiness.PreSelection)
	}
	if len(readiness.PreSelection.Checks) != 2 {
		t.Fatalf("checks = %+v", readiness.PreSelection.Checks)
	}
	bootCheck := readinessCheckNamed(t, readiness, "boot")
	if !bootCheck.Selected || bootCheck.Status != "available" || bootCheck.Toolchain.Name != "host" {
		t.Fatalf("boot check = %+v", bootCheck)
	}
	appCheck := readinessCheckNamed(t, readiness, "app")
	if appCheck.Selected || appCheck.Status != "missing" || appCheck.Toolchain.Name != missing ||
		!strings.Contains(appCheck.Reason, "OBJCOPY") || !strings.Contains(appCheck.Reason, missingObjcopy) {
		t.Fatalf("app check = %+v", appCheck)
	}
	if after := inspectTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatalf("multi-unit readiness changed tree:\nbefore=%v\nafter=%v", before, after)
	}

	writeConfig(healthy)
	stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness", "--unit", "boot")
	if code != 0 {
		t.Fatalf("healthy inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc = decodeInspectEnvelope(t, stdout)
	readiness = doc.Data.ToolchainReadiness
	if readiness.PreSelection.Status != "available" || readiness.PreSelection.Reason != "" {
		t.Fatalf("healthy preSelection = %+v", readiness.PreSelection)
	}
	if len(readiness.PreSelection.Checks) != 2 || len(readiness.Units) != 1 {
		t.Fatalf("healthy checks/units = %+v / %+v", readiness.PreSelection.Checks, readiness.Units)
	}
	appCheck = readinessCheckNamed(t, readiness, "app")
	if appCheck.Selected || appCheck.Status != "available" || appCheck.Toolchain.Name != healthy {
		t.Fatalf("healthy app check = %+v", appCheck)
	}
}

func TestInspectReadinessFixture15Counterexample(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "fixture15")
	if err := os.CopyFS(project, os.DirFS(filepath.Join("..", "..", "test_data", "15_multi_unit_build"))); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(project, "configs", "default.json")
	writeExtensionFile(t, configPath, `{
  "version": "1",
  "units": {
    "boot": {
      "roots": ["//boot"],
      "install": false,
      "global": {"options": {"assertions": "off", "debug_info": "on", "optimization": "s"}},
      "entries": {"//sdk": {"options": {"mode": "boot"}}}
    },
    "app": {
      "roots": ["//app"],
      "install": true,
      "global": {"options": {"assertions": "off", "debug_info": "on", "optimization": "2"}},
      "entries": {"//sdk": {"options": {"mode": "app", "old_setting": "1"}}}
    }
  }
}`)
	state := canonicalTempDir(t)
	env := []string{"VMAKE_CACHE=" + filepath.Join(root, "cache")}

	stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness", "--unit", "boot")
	if code != 0 {
		t.Fatalf("single boot inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc := decodeInspectEnvelope(t, stdout)
	if doc.Status != "ok" || doc.Data == nil || doc.Data.ToolchainReadiness == nil {
		t.Fatalf("boot readiness envelope = %+v", doc)
	}
	if len(doc.Data.ToolchainReadiness.Units) != 1 || doc.Data.ToolchainReadiness.Units[0].Name != "boot" {
		t.Fatalf("boot units = %+v", doc.Data.ToolchainReadiness.Units)
	}
	if doc.Data.ToolchainReadiness.PreSelection.Status != "available" {
		t.Fatalf("boot preSelection = %+v", doc.Data.ToolchainReadiness.PreSelection)
	}
	appCheck := readinessCheckNamed(t, doc.Data.ToolchainReadiness, "app")
	if appCheck.Selected || appCheck.Status != "available" {
		t.Fatalf("boot mode app check = %+v", appCheck)
	}

	stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	if code != 1 || !strings.Contains(stderr, "old_setting") || !strings.Contains(stderr, "unknown option") {
		t.Fatalf("full inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness", "--unit", "app")
	if code != 1 || !strings.Contains(stderr, "old_setting") || !strings.Contains(stderr, "unknown option") {
		t.Fatalf("selected app inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	stdout, stderr, code = runSubprocess(t, project, state, env, "build", "--unit", "boot", "-j", "1")
	if code != 0 {
		t.Fatalf("single boot build exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	stdout, stderr, code = runSubprocess(t, project, state, env, "build", "-j", "1")
	if code != 1 || !strings.Contains(stderr+stdout, "old_setting") || !strings.Contains(stderr+stdout, "unknown option") {
		t.Fatalf("full build exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	stdout, stderr, code = runSubprocess(t, project, state, env, "build", "--unit", "app", "-j", "1")
	if code != 1 || !strings.Contains(stderr+stdout, "old_setting") || !strings.Contains(stderr+stdout, "unknown option") {
		t.Fatalf("selected app build exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
}

func readFileText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestInspectReadinessInstallationStatesCLI(t *testing.T) {
	root := canonicalTempDir(t)
	state := filepath.Join(root, "state")
	project := filepath.Join(root, "installproj")
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//"]}`)
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`)
	writeExtensionFile(t, filepath.Join(project, "configs", "default.json"), `{"version":"1","global":{"toolchain":"v2-install-demo"}}`)
	writeReadinessExtension(t, state, "v2install", map[string]toolchain.ToolchainDef{
		"install-demo/toolchain.json": {
			Name: "v2-install-demo", Version: "1",
			Tools: toolchain.Tools{CC: "cc", CXX: "c++", AR: "ar", LD: "ld"},
			Installations: map[string]toolchain.InstallConfig{
				runtimeGOOSArch(): {Method: "lfs", File: "fixture.zip", RootDir: "."},
			},
		},
	}, false)
	archive := filepath.Join(state, "extensions", "v2install", "assets", "toolchains", "fixture.zip")
	writeExtensionFile(t, archive, "placeholder\n")
	initReadinessExtensionGit(t, project, state, "v2install")
	_, marker := setupReadinessFakeHostTools(t)
	env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
	archiveBefore := readFileText(t, archive)

	before := inspectTree(t, root)
	stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc := decodeInspectEnvelope(t, stdout)
	readiness := doc.Data.ToolchainReadiness
	if strings.Contains(stdout, "fixture.zip") || strings.Contains(stdout, "v2install/assets") {
		t.Fatalf("readiness output leaked archive metadata: %s", stdout)
	}
	unit := readinessUnitNamed(t, readiness, "default")
	pkg := readinessPackageNamed(t, unit, "//")
	if pkg.Status != "indeterminate" || pkg.Demand.Kind != "executables" ||
		!strings.Contains(pkg.Reason, "requires installation") || !strings.Contains(pkg.Reason, "static readiness does not run installation") {
		t.Fatalf("install-required package = %+v", pkg)
	}
	if pkg.Toolchain.Installation == nil || pkg.Toolchain.Installation.State != "required" || pkg.Toolchain.Installation.Method != "lfs" {
		t.Fatalf("installation = %+v", pkg.Toolchain.Installation)
	}
	if len(pkg.Tools) != 4 {
		t.Fatalf("install-required tools = %+v", pkg.Tools)
	}
	for _, tool := range pkg.Tools {
		if tool.State != "indeterminate" || tool.Source != "install" || tool.ProgramPath != "" || tool.Reason != "installation required" {
			t.Fatalf("install-required tool = %+v", tool)
		}
	}
	if unit.Status != "indeterminate" || readiness.PreSelection.Status != "indeterminate" {
		t.Fatalf("unit/preSelection = %+v / %+v", unit, readiness.PreSelection)
	}
	check := readinessCheckNamed(t, readiness, "default")
	if check.Status != "indeterminate" || check.Toolchain.Installation == nil || check.Toolchain.Installation.State != "required" {
		t.Fatalf("install-required check = %+v", check)
	}
	if after := inspectTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatalf("installation readiness changed tree:\nbefore=%v\nafter=%v", before, after)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("installation readiness ran PATH tool: %v", err)
	}
	if readFileText(t, archive) != archiveBefore {
		t.Fatal("installation readiness changed archive")
	}
	if _, err := os.Stat(filepath.Join(state, "toolchains")); !os.IsNotExist(err) {
		t.Fatalf("installation readiness created toolchains directory: %v", err)
	}

	batchOut, batchErr, batchCode := runSubprocessWithStdin(t, project, state, env, `{"id":"inst","noTargets":true,"toolchainReadiness":true}`+"\n", "inspect", "--batch", "-")
	if batchCode != 0 {
		t.Fatalf("batch exit=%d stderr=%q stdout=%q", batchCode, batchErr, batchOut)
	}
	lines := decodeInspectBatchLines(t, batchOut)
	if len(lines) != 1 || lines[0].Data == nil || !reflect.DeepEqual(lines[0].Data.ToolchainReadiness, readiness) {
		t.Fatalf("batch/single installation readiness mismatch:\nsingle=%+v\nbatch=%+v", readiness, lines)
	}

	definitionProject := filepath.Join(root, "defproj")
	writeExtensionFile(t, filepath.Join(definitionProject, "vmake.json"), `{"roots":["//"]}`)
	writeExtensionFile(t, filepath.Join(definitionProject, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetCompilerIndependent(true) })
}
`)
	writeExtensionFile(t, filepath.Join(definitionProject, "configs", "default.json"), `{"version":"1","global":{"toolchain":"v2-install-demo"}}`)
	stdout, stderr, code = runSubprocess(t, definitionProject, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("definition inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc = decodeInspectEnvelope(t, stdout)
	unit = readinessUnitNamed(t, doc.Data.ToolchainReadiness, "default")
	pkg = readinessPackageNamed(t, unit, "//")
	if pkg.Demand.Kind != "definition" || pkg.Status != "available" || pkg.Toolchain.Installation == nil || pkg.Toolchain.Installation.State != "required" {
		t.Fatalf("definition package = %+v", pkg)
	}
	if unit.Status != "available" || doc.Data.ToolchainReadiness.PreSelection.Status != "available" {
		t.Fatalf("definition unit/preSelection = %+v / %+v", unit, doc.Data.ToolchainReadiness.PreSelection)
	}

	stdout, stderr, code = runSubprocess(t, project, state, env, "build", "-i")
	if code != 1 || !strings.Contains(stderr+stdout, "Installing") || !strings.Contains(stderr+stdout, "v2-install-demo") {
		t.Fatalf("install build exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if readFileText(t, archive) != archiveBefore {
		t.Fatal("failed install build changed archive")
	}
	exactInstall := filepath.Join(state, "toolchains", runtimeGOOSArch(), "v2-install-demo", "1")
	if _, err := os.Stat(exactInstall); !os.IsNotExist(err) {
		t.Fatalf("failed install build published exact installation dir: %v", err)
	}
	beforeRetry := inspectTree(t, root)
	stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("post-failure inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc = decodeInspectEnvelope(t, stdout)
	unit = readinessUnitNamed(t, doc.Data.ToolchainReadiness, "default")
	pkg = readinessPackageNamed(t, unit, "//")
	if pkg.Status != "indeterminate" || pkg.Toolchain.Installation == nil || pkg.Toolchain.Installation.State != "required" {
		t.Fatalf("post-failure package = %+v", pkg)
	}
	if after := inspectTree(t, root); !reflect.DeepEqual(beforeRetry, after) {
		t.Fatalf("post-failure inspect changed tree")
	}

	if err := os.MkdirAll(exactInstall, 0o755); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("empty installed inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc = decodeInspectEnvelope(t, stdout)
	unit = readinessUnitNamed(t, doc.Data.ToolchainReadiness, "default")
	pkg = readinessPackageNamed(t, unit, "//")
	if pkg.Status != "missing" || pkg.Toolchain.Installation == nil || pkg.Toolchain.Installation.State != "installed" {
		t.Fatalf("empty installed package = %+v", pkg)
	}
	for _, tool := range pkg.Tools {
		if tool.Source != "install" || tool.State != "missing" || tool.ProgramPath != "" {
			t.Fatalf("empty installed tool = %+v", tool)
		}
	}

	bin := filepath.Join(exactInstall, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"cc", "c++", "ar", "ld"} {
		if err := os.WriteFile(filepath.Join(bin, tool), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("complete installed inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc = decodeInspectEnvelope(t, stdout)
	unit = readinessUnitNamed(t, doc.Data.ToolchainReadiness, "default")
	pkg = readinessPackageNamed(t, unit, "//")
	if pkg.Status != "available" || len(pkg.Tools) != 4 || pkg.Toolchain.Installation == nil || pkg.Toolchain.Installation.State != "installed" {
		t.Fatalf("complete installed package = %+v", pkg)
	}
	for _, tool := range pkg.Tools {
		if tool.Source != "install" || tool.State != "available" || !strings.HasPrefix(tool.ProgramPath, bin) {
			t.Fatalf("complete installed tool = %+v", tool)
		}
	}
}

func TestInspectReadinessInstallationHTTPOffline(t *testing.T) {
	root := canonicalTempDir(t)
	state := filepath.Join(root, "state")
	project := filepath.Join(root, "httpproj")
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//"]}`)
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`)
	writeExtensionFile(t, filepath.Join(project, "configs", "default.json"), `{"version":"1","global":{"toolchain":"v2-http-demo"}}`)
	writeReadinessExtension(t, state, "v2http", map[string]toolchain.ToolchainDef{
		"http-demo/toolchain.json": {
			Name: "v2-http-demo", Version: "1",
			Tools: toolchain.Tools{CC: "cc", CXX: "c++", AR: "ar", LD: "ld"},
			Installations: map[string]toolchain.InstallConfig{
				runtimeGOOSArch(): {
					Method: "http", File: "fixture.zip", RootDir: ".",
					URL: "https://example.invalid/secret-token/archive.zip", Sha256: strings.Repeat("a", 64),
				},
			},
		},
	}, false)
	initReadinessExtensionGit(t, project, state, "v2http")
	setupReadinessFakeHostTools(t)
	env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
	before := inspectTree(t, root)
	stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("http inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if strings.Contains(stdout, "example.invalid") || strings.Contains(stdout, "secret-token") || strings.Contains(stdout, strings.Repeat("a", 64)) || strings.Contains(stdout, "fixture.zip") {
		t.Fatalf("http readiness leaked URL/sha/archive: %s", stdout)
	}
	doc := decodeInspectEnvelope(t, stdout)
	unit := readinessUnitNamed(t, doc.Data.ToolchainReadiness, "default")
	pkg := readinessPackageNamed(t, unit, "//")
	if pkg.Status != "indeterminate" || pkg.Toolchain.Installation == nil || pkg.Toolchain.Installation.State != "required" || pkg.Toolchain.Installation.Method != "http" {
		t.Fatalf("http package = %+v", pkg)
	}
	if after := inspectTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatalf("http readiness changed tree")
	}
}

func TestInspectReadinessHostConditionalCLI(t *testing.T) {
	root := canonicalTempDir(t)
	state := filepath.Join(root, "state")
	hostProject := filepath.Join(root, "hostproj")
	writeExtensionFile(t, filepath.Join(hostProject, "vmake.json"), `{"roots":["//"]}`)
	writeExtensionFile(t, filepath.Join(hostProject, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true) })
	p.OnBuild(func(c *api.BuildContext) { c.Target("noop").SetKind(api.TargetVoid) })
}
`)
	healthy, missing, missingObjcopy := readinessV2Extension(t, hostProject, state, "v2host", "v2h-healthy", "v2h-missing")
	setupReadinessFakeHostTools(t)
	env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}
	writeConfig := func(toolchainName string) {
		writeExtensionFile(t, filepath.Join(hostProject, "configs", "default.json"), `{"version":"1","entries":{"//":{"options":{"toolchain":"`+toolchainName+`"}}}}`)
	}

	writeConfig(healthy)
	before := inspectTree(t, root)
	stdout, stderr, code := runSubprocess(t, hostProject, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("host healthy inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc := decodeInspectEnvelope(t, stdout)
	readiness := doc.Data.ToolchainReadiness
	unit := readinessUnitNamed(t, readiness, "default")
	pkg := readinessPackageNamed(t, unit, "//")
	if pkg.Demand.Kind != "indeterminate" || pkg.Status != "indeterminate" || len(pkg.Tools) != 0 || len(pkg.Demand.RequiredTools) != 0 ||
		!strings.Contains(pkg.Reason, "--no-targets") {
		t.Fatalf("host healthy primary = %+v", pkg)
	}
	if pkg.IfCompilerRequired == nil || pkg.IfCompilerRequired.Status != "available" || pkg.IfCompilerRequired.Demand.Kind != "executables" ||
		len(pkg.IfCompilerRequired.Tools) != 4 || !slices.Contains(pkg.IfCompilerRequired.Demand.RequiredTools, "LD") {
		t.Fatalf("host healthy ifCompilerRequired = %+v", pkg.IfCompilerRequired)
	}
	if unit.Status != "indeterminate" || readiness.PreSelection.Status != "indeterminate" ||
		!strings.Contains(readiness.PreSelection.Reason, "--no-targets") {
		t.Fatalf("host healthy aggregate = %+v / %+v", unit, readiness.PreSelection)
	}
	if after := inspectTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatalf("host readiness changed tree:\nbefore=%v\nafter=%v", before, after)
	}

	writeConfig(missing)
	stdout, stderr, code = runSubprocess(t, hostProject, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("host missing inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc = decodeInspectEnvelope(t, stdout)
	readiness = doc.Data.ToolchainReadiness
	unit = readinessUnitNamed(t, readiness, "default")
	pkg = readinessPackageNamed(t, unit, "//")
	if pkg.Demand.Kind != "indeterminate" || pkg.Status != "indeterminate" || len(pkg.Tools) != 0 {
		t.Fatalf("host missing primary = %+v", pkg)
	}
	if pkg.IfCompilerRequired == nil || pkg.IfCompilerRequired.Status != "missing" ||
		!strings.Contains(pkg.IfCompilerRequired.Reason, "OBJCOPY") || !strings.Contains(pkg.IfCompilerRequired.Reason, missingObjcopy) {
		t.Fatalf("host missing ifCompilerRequired = %+v", pkg.IfCompilerRequired)
	}
	objcopy := readinessToolNamed(t, pkg.IfCompilerRequired.Tools, "OBJCOPY")
	if objcopy.State != "missing" || objcopy.Program != missingObjcopy {
		t.Fatalf("host missing conditional OBJCOPY = %+v", objcopy)
	}
	if unit.Status != "indeterminate" || readiness.PreSelection.Status != "indeterminate" ||
		!strings.Contains(readiness.PreSelection.Reason, "--no-targets") {
		t.Fatalf("host missing aggregate = %+v / %+v", unit, readiness.PreSelection)
	}

	batchOut, batchErr, batchCode := runSubprocessWithStdin(t, hostProject, state, env, `{"id":"host","noTargets":true,"toolchainReadiness":true}`+"\n", "inspect", "--batch", "-")
	if batchCode != 0 {
		t.Fatalf("host batch exit=%d stderr=%q", batchCode, batchErr)
	}
	lines := decodeInspectBatchLines(t, batchOut)
	if len(lines) != 1 || lines[0].Data == nil || !reflect.DeepEqual(lines[0].Data.ToolchainReadiness, readiness) {
		t.Fatalf("host batch/single mismatch:\nsingle=%+v\nbatch=%+v", readiness, lines)
	}

	stdout, stderr, code = runSubprocess(t, hostProject, state, env, "inspect", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("host void target inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc = decodeInspectEnvelope(t, stdout)
	unit = readinessUnitNamed(t, doc.Data.ToolchainReadiness, "default")
	pkg = readinessPackageNamed(t, unit, "//")
	if pkg.Demand.Kind != "definition" || pkg.Status != "available" || pkg.IfCompilerRequired != nil {
		t.Fatalf("host void target package = %+v", pkg)
	}

	writeExtensionFile(t, filepath.Join(hostProject, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true) })
	p.OnBuild(func(c *api.BuildContext) { c.Target("app").SetKind(api.TargetBinary) })
}
`)
	writeConfig(missing)
	stdout, stderr, code = runSubprocess(t, hostProject, state, env, "inspect", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("host binary target inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc = decodeInspectEnvelope(t, stdout)
	unit = readinessUnitNamed(t, doc.Data.ToolchainReadiness, "default")
	pkg = readinessPackageNamed(t, unit, "//")
	if pkg.Demand.Kind != "executables" || pkg.Status != "missing" || pkg.IfCompilerRequired != nil {
		t.Fatalf("host binary target package = %+v", pkg)
	}

	writeExtensionFile(t, filepath.Join(hostProject, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true) })
	p.OnBuild(func(c *api.BuildContext) { panic("host declaration failed") })
}
`)
	writeConfig(healthy)
	stdout, stderr, code = runSubprocess(t, hostProject, state, env, "inspect", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("host declaration failure inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc = decodeInspectEnvelope(t, stdout)
	unit = readinessUnitNamed(t, doc.Data.ToolchainReadiness, "default")
	pkg = readinessPackageNamed(t, unit, "//")
	if pkg.Demand.Kind != "indeterminate" || pkg.Status != "indeterminate" || !strings.Contains(pkg.Reason, "target declaration") {
		t.Fatalf("host declaration failure package = %+v", pkg)
	}
	if pkg.IfCompilerRequired == nil || pkg.IfCompilerRequired.Status != "available" || len(pkg.IfCompilerRequired.Tools) != 4 {
		t.Fatalf("host declaration failure conditional = %+v", pkg.IfCompilerRequired)
	}
	if !slices.ContainsFunc(doc.Diagnostics, func(d inspectDiagnostic) bool { return d.Code == "VMAKE_W_TARGET_DECLARE" }) {
		t.Fatalf("missing declaration warning: %+v", doc.Diagnostics)
	}

	otherProject := filepath.Join(root, "normal")
	writeExtensionFile(t, filepath.Join(otherProject, "vmake.json"), `{"roots":["//chip"]}`)
	writeExtensionFile(t, filepath.Join(otherProject, "chip", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`)
	writeExtensionFile(t, filepath.Join(otherProject, "configs", "default.json"), `{"version":"1","global":{"toolchain":"`+missing+`"}}`)
	stdout, stderr, code = runSubprocess(t, otherProject, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("non-host inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc = decodeInspectEnvelope(t, stdout)
	unit = readinessUnitNamed(t, doc.Data.ToolchainReadiness, "default")
	pkg = readinessPackageNamed(t, unit, "//chip")
	if pkg.IfCompilerRequired != nil || pkg.Demand.Kind != "executables" {
		t.Fatalf("non-host package = %+v", pkg)
	}
}

func TestToolchainOverrideContractParityCLI(t *testing.T) {
	root := canonicalTempDir(t)
	state := filepath.Join(root, "state")
	project := filepath.Join(root, "parity")
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//chip"]}`)
	writeExtensionFile(t, filepath.Join(project, "chip", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.ToolchainOption() })
}
`)
	healthy, missing, missingObjcopy := readinessV2Extension(t, project, state, "v2parity", "v2p-healthy", "v2p-missing")
	writeExtensionFile(t, filepath.Join(project, "configs", "default.json"), `{"version":"1","global":{"toolchain":"`+healthy+`"}}`)
	env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}

	out, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness", "--toolchain=host")
	if code != 2 || !strings.Contains(stderr, "unknown flag: --toolchain") {
		t.Fatalf("inspect --toolchain: exit=%d stdout=%q stderr=%q", code, out, stderr)
	}

	if out, stderr, code := runSubprocess(t, project, state, env, "build", "-i"); code != 0 {
		t.Fatalf("build default healthy failed: exit=%d stdout=%q stderr=%q", code, out, stderr)
	}
	if out, stderr, code := runSubprocess(t, project, state, env, "build", "-i", "--toolchain="+healthy, "-s", "toolchain="+missing); code != 0 {
		t.Fatalf("build --toolchain should beat -s global: exit=%d stdout=%q stderr=%q", code, out, stderr)
	}
	stdout, stderr, code := runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness", "-s", "toolchain="+healthy)
	if code != 0 {
		t.Fatalf("inspect translated -s healthy exit=%d stderr=%q", code, stderr)
	}
	doc := decodeInspectEnvelope(t, stdout)
	if doc.Data.ToolchainReadiness.PreSelection.Status != "available" || readinessCheckNamed(t, doc.Data.ToolchainReadiness, "default").Toolchain.Name != healthy {
		t.Fatalf("inspect translated healthy = %+v", doc.Data.ToolchainReadiness)
	}

	out, stderr, code = runSubprocess(t, project, state, env, "build", "-i", "--toolchain="+healthy, "-s", "//chip:toolchain="+missing)
	if code != 1 || !strings.Contains(stderr+out, "objcopy") || !strings.Contains(stderr+out, missingObjcopy) {
		t.Fatalf("build package override beat --toolchain: exit=%d stdout=%q stderr=%q", code, out, stderr)
	}
	stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness", "-s", "toolchain="+healthy, "-s", "//chip:toolchain="+missing)
	if code != 0 {
		t.Fatalf("inspect package override exit=%d stderr=%q", code, stderr)
	}
	doc = decodeInspectEnvelope(t, stdout)
	readiness := doc.Data.ToolchainReadiness
	unit := readinessUnitNamed(t, readiness, "default")
	pkg := readinessPackageNamed(t, unit, "//chip")
	if pkg.Toolchain.Name != missing || pkg.Status != "missing" || !strings.Contains(pkg.Reason, "OBJCOPY") {
		t.Fatalf("inspect package override package = %+v", pkg)
	}
	if readinessCheckNamed(t, readiness, "default").Toolchain.Name != healthy || readinessCheckNamed(t, readiness, "default").Status != "available" {
		t.Fatalf("inspect package override default check = %+v", readiness.PreSelection)
	}
	if unit.Status != "missing" {
		t.Fatalf("inspect package override unit = %+v", unit)
	}

	out, stderr, code = runSubprocess(t, project, state, env, "build", "-i", "--toolchain="+missing, "-s", "//chip:toolchain="+healthy)
	if code != 1 || !strings.Contains(stderr+out, "objcopy") {
		t.Fatalf("build default missing with healthy package override: exit=%d stdout=%q stderr=%q", code, out, stderr)
	}
	stdout, stderr, code = runSubprocess(t, project, state, env, "inspect", "--no-targets", "--toolchain-readiness", "-s", "toolchain="+missing, "-s", "//chip:toolchain="+healthy)
	if code != 0 {
		t.Fatalf("inspect default missing with healthy package override exit=%d stderr=%q", code, stderr)
	}
	doc = decodeInspectEnvelope(t, stdout)
	readiness = doc.Data.ToolchainReadiness
	unit = readinessUnitNamed(t, readiness, "default")
	pkg = readinessPackageNamed(t, unit, "//chip")
	if pkg.Toolchain.Name != healthy || pkg.Status != "available" {
		t.Fatalf("inspect healthy package override package = %+v", pkg)
	}
	check := readinessCheckNamed(t, readiness, "default")
	if check.Toolchain.Name != missing || check.Status != "missing" || !strings.Contains(check.Reason, "OBJCOPY") {
		t.Fatalf("inspect healthy package override default check = %+v", check)
	}
	if readiness.PreSelection.Status != "missing" || unit.Status != "missing" {
		t.Fatalf("inspect healthy package override aggregate = %+v / %+v", readiness.PreSelection, unit)
	}
}

func TestInspectBatchReadinessDocumentedStdinExample(t *testing.T) {
	root := canonicalTempDir(t)
	project := writeInspectProject(t, root)
	state := canonicalTempDir(t)
	env := []string{"VMAKE_CACHE=" + filepath.Join(root, "cache")}
	request := `{"id":"firmware","noTargets":true}` + "\n"
	stdout, stderr, code := runCLIWithStdin(t, project, state, env, request, "inspect", "--batch", "-", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("documented stdin batch example exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	lines := decodeInspectBatchLines(t, stdout)
	if len(lines) != 1 || lines[0].ID != "firmware" || lines[0].Data == nil || lines[0].Data.ToolchainReadiness == nil {
		t.Fatalf("documented stdin batch result = %+v", lines)
	}
	requestsPath := filepath.Join(root, "requests.jsonl")
	writeExtensionFile(t, requestsPath, request)
	stdout, stderr, code = runCLI(t, project, state, env, "inspect", "--batch", requestsPath, "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("file batch example exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	lines = decodeInspectBatchLines(t, stdout)
	if len(lines) != 1 || lines[0].ID != "firmware" || lines[0].Data == nil || lines[0].Data.ToolchainReadiness == nil {
		t.Fatalf("file batch result = %+v", lines)
	}
	_, stderr, code = runCLIWithStdin(t, project, state, env, request, "inspect", "--batch", "--toolchain-readiness")
	if code != 2 || !strings.Contains(stderr, "--toolchain-readiness") {
		t.Fatalf("wrong batch ordering exit=%d stderr=%q", code, stderr)
	}
}

func runtimeGOOSArch() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}

func TestInspectReadinessPluginOnlyBoundary(t *testing.T) {
	root := canonicalTempDir(t)
	state := filepath.Join(root, "state")
	neededProject := filepath.Join(root, "needed")
	writeExtensionFile(t, filepath.Join(neededProject, "vmake.json"), `{"roots":["//"]}`)
	writeExtensionFile(t, filepath.Join(neededProject, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`)
	writeExtensionFile(t, filepath.Join(neededProject, "configs", "default.json"), `{"version":"1","global":{"toolchain":"plugin-only-tc"}}`)
	writeReadinessExtension(t, state, "v2pluginonly", map[string]toolchain.ToolchainDef{}, true)
	initReadinessExtensionGit(t, neededProject, state, "v2pluginonly")
	setupReadinessFakeHostTools(t)
	env := []string{"VMAKE_TRUST_ALL=0", "VMAKE_CACHE=" + filepath.Join(root, "cache")}

	stdout, stderr, code := runSubprocess(t, neededProject, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	if code != 1 || !strings.Contains(stdout+stderr, "plugin-only-tc") {
		t.Fatalf("plugin-only needed inspect exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(state, "plugin-executed")); !os.IsNotExist(err) {
		t.Fatalf("static readiness executed plugin code: %v", err)
	}

	unneededProject := filepath.Join(root, "unneeded")
	writeExtensionFile(t, filepath.Join(unneededProject, "vmake.json"), `{"roots":["//app"]}`)
	writeExtensionFile(t, filepath.Join(unneededProject, "app", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.Option("opt").SetType(api.OptionBool).SetDefault(false) })
	p.AddRequiresIf(api.Enabled("opt"), "//opt")
}
`)
	writeExtensionFile(t, filepath.Join(unneededProject, "opt", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`)
	writeExtensionFile(t, filepath.Join(unneededProject, "configs", "default.json"), `{"version":"1","entries":{"//opt":{"options":{"toolchain":"plugin-only-tc"}}}}`)
	stdout, stderr, code = runSubprocess(t, unneededProject, state, env, "inspect", "--no-targets", "--toolchain-readiness")
	if code != 0 {
		t.Fatalf("plugin-only unneeded inspect exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	doc := decodeInspectEnvelope(t, stdout)
	readiness := doc.Data.ToolchainReadiness
	if readiness.PreSelection.Status != "available" || len(readiness.PreSelection.Checks) != 1 {
		t.Fatalf("plugin-only preSelection = %+v", readiness.PreSelection)
	}
	unit := readinessUnitNamed(t, readiness, "default")
	opt := readinessPackageNamed(t, unit, "//opt")
	if opt.Needed || opt.Status != "indeterminate" || opt.Demand.Kind != "definition" || !strings.Contains(opt.Reason, "plugin-registered") || len(opt.Tools) != 0 {
		t.Fatalf("plugin-only unneeded package = %+v", opt)
	}
	if unit.Status != "available" {
		t.Fatalf("plugin-only unneeded unit = %+v", unit)
	}
	if _, err := os.Stat(filepath.Join(state, "plugin-executed")); !os.IsNotExist(err) {
		t.Fatalf("unneeded static readiness executed plugin code: %v", err)
	}
}
