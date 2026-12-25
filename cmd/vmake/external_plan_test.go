package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestExternalBuildPlanLeafImport(t *testing.T) {
	root := canonicalTempDir(t)
	state := canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":           `{"roots":["//"]}`,
		"configs/default.json": `{"version":"1","entries":{}}`,
		"main.c":               "#include <stdio.h>\nint main(void){puts(\"PLAN_OK\");return 0;}\n",
		"plan.json": `{
			"schemaVersion": 1,
			"producer": {"id": "fixture-gn", "version": "1", "digest": "abc123"},
			"targets": [{"name": "hello", "kind": "binary", "sources": ["main.c"], "provenance": {"source": "gn", "label": "//:hello"}}]
		}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) { ctx.ImportExternalBuildPlan("plan.json") })
}
`,
	})

	out, stderr, code := runCLI(t, root, state, nil, "inspect")
	if code != 0 {
		t.Fatalf("inspect failed code=%d stderr=%s stdout=%s", code, stderr, out)
	}
	if !strings.Contains(out, `"hello"`) || !strings.Contains(out, "fixture-gn") {
		t.Fatalf("inspect JSON missing imported target/provenance:\n%s", out)
	}

	out, stderr, code = runCLI(t, root, state, nil, "build")
	if code != 0 {
		t.Fatalf("build failed code=%d stderr=%s stdout=%s", code, stderr, out)
	}
	binary := "hello"
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	matches, err := filepath.Glob(filepath.Join(root, "build", "*", binary))
	if err != nil || len(matches) != 1 {
		t.Fatalf("built plan artifact matches=%v err=%v", matches, err)
	}
	runOut, err := exec.Command(matches[0]).CombinedOutput()
	if err != nil || !strings.Contains(string(runOut), "PLAN_OK") {
		t.Fatalf("built artifact output=%q err=%v", runOut, err)
	}
	compileDB, err := os.ReadFile(filepath.Join(root, "build", "compile_commands.json"))
	if err != nil || !strings.Contains(string(compileDB), "main.c") {
		t.Fatalf("compile_commands missing plan source: %v\n%s", err, compileDB)
	}
}

func TestExternalBuildPlanOpaqueActionCachesAndInstalls(t *testing.T) {
	root := canonicalTempDir(t)
	state := canonicalTempDir(t)
	counter := filepath.Join(state, "runs.log")
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":           `{"roots":["//"]}`,
		"configs/default.json": `{"version":"1","entries":{}}`,
		"input.txt":            "first\n",
		"build.sh": `#!/bin/sh
set -eu
counter="$1"
input="$2"
output="$3"
echo run >> "$counter"
mkdir -p "$(dirname "$output")"
cp "$input" "$output"
`,
	})
	plan := fmt.Sprintf(`{
		"schemaVersion": 1,
		"producer": {"id": "fixture-opaque", "version": "7", "digest": "def456"},
		"targets": [{
			"name": "artifact",
			"kind": "void",
			"opaque": true,
			"install": true,
			"actions": [{
				"name": "copy",
				"command": ["sh", "{source}/build.sh", %q, "{source}/input.txt", "{output}"],
				"inputs": ["input.txt"],
				"outputs": ["artifact.txt"]
			}]
		}]
	}`, counter)
	writeCLIFiles(t, root, map[string]string{
		"plan.json": plan,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) { ctx.ImportExternalBuildPlan("plan.json") })
}
`,
	})

	if out, stderr, code := runCLI(t, root, state, nil, "build", "-i"); code != 0 {
		t.Fatalf("first build failed code=%d stdout=%s stderr=%s", code, out, stderr)
	}
	if data, err := os.ReadFile(counter); err != nil || len(strings.Fields(string(data))) != 1 {
		t.Fatalf("first run count=%q err=%v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "install", "artifact.txt")); err != nil || string(data) != "first\n" {
		t.Fatalf("installed artifact=%q err=%v", data, err)
	}

	if out, stderr, code := runCLI(t, root, state, nil, "build", "-i"); code != 0 {
		t.Fatalf("cached build failed code=%d stdout=%s stderr=%s", code, out, stderr)
	}
	if data, err := os.ReadFile(counter); err != nil || len(strings.Fields(string(data))) != 1 {
		t.Fatalf("cached run count=%q err=%v", data, err)
	}

	if err := os.WriteFile(filepath.Join(root, "input.txt"), []byte("second\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, stderr, code := runCLI(t, root, state, nil, "build", "-i"); code != 0 {
		t.Fatalf("changed-input build failed code=%d stdout=%s stderr=%s", code, out, stderr)
	}
	if data, err := os.ReadFile(counter); err != nil || len(strings.Fields(string(data))) != 2 {
		t.Fatalf("changed-input run count=%q err=%v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "install", "artifact.txt")); err != nil || string(data) != "second\n" {
		t.Fatalf("reinstalled artifact=%q err=%v", data, err)
	}
}

func TestExternalPlanPostLinkRecreatesMissingProduct(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires GNU objcopy")
	}
	if _, err := exec.LookPath("objcopy"); err != nil {
		t.Skip(err)
	}
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json": `{"roots":["//"]}`,
		"payload":    "test input",
		"plan.json":  `{"schemaVersion":1,"producer":{"id":"fixture"},"targets":[{"name":"copy","kind":"void","opaque":true,"actions":[{"name":"write","command":["sh","-c","echo run >> calls && cp \"$1\" \"$2\"","sh","{input:0}","{output}"],"inputs":["payload"],"outputs":["copy"]}]}]}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.OnBuild(func(c *api.BuildContext) {
 c.ImportExternalBuildPlan("plan.json")
 c.GetTargets()["copy"].AddPostLink("objcopy", "-I", "binary", "-O", "binary", "{output}", "{output}.bin").AddPostLinkOutputs("{output}.bin")
}) }`,
	})
	for i := 0; i < 3; i++ {
		if out, stderr, code := runCLI(t, root, state, nil, "build"); code != 0 {
			t.Fatal(out, stderr)
		}
		files, err := filepath.Glob(filepath.Join(root, "build", "*", "copy.bin"))
		if err != nil || len(files) != 1 {
			t.Fatal(files, err)
		}
		if data, err := os.ReadFile(files[0]); err != nil || string(data) != "test input" {
			t.Fatalf("post-link output = %q: %v", data, err)
		}
		if data, err := os.ReadFile(filepath.Join(filepath.Dir(files[0]), "calls")); err != nil || string(data) != "run\n" {
			t.Fatalf("action count = %q: %v", data, err)
		}
		if i == 1 {
			if err := os.Remove(files[0]); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestExternalPlanTargetContract(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json": `{"roots":["//"]}`,
		"extra":      "one",
		"plan.json":  `{"schemaVersion":1,"producer":{"id":"fixture"},"targets":[{"name":"copy","kind":"void","opaque":true,"actions":[{"name":"write","workDir":"source","command":["sh","-c","cp extra \"$1\"","sh","{output}"],"inputs":["build.go"],"outputs":["out"]}]}]}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package){ p.OnBuild(func(c *api.BuildContext){
 c.ImportExternalBuildPlan("plan.json")
 t:=c.GetTargets()["copy"]
 t.AddInputs("extra")
}) }`,
	})
	for _, value := range []string{"one", "two"} {
		writeCLIFiles(t, root, map[string]string{"extra": value})
		if out, stderr, code := runCLI(t, root, state, nil, "build"); code != 0 {
			t.Fatal(out, stderr)
		}
		paths, err := filepath.Glob(filepath.Join(root, "build", "*", "out"))
		if err != nil || len(paths) != 1 {
			t.Fatal(paths, err)
		}
		for _, path := range paths {
			data, err := os.ReadFile(path)
			if err != nil || string(data) != value {
				t.Errorf("%s=%q err=%v", path, data, err)
			}
		}
	}
	script, err := os.ReadFile(filepath.Join(root, "build.go"))
	if err != nil {
		t.Fatal(err)
	}
	writeCLIFiles(t, root, map[string]string{"build.go": strings.Replace(string(script), `t.AddInputs("extra")`, `t.AddOutputs(c.BuildPath("missing.bin")).AddInputs("extra")`, 1)})
	if out, stderr, code := runCLI(t, root, state, nil, "build"); code == 0 || !strings.Contains(out+stderr, "missing.bin") {
		t.Fatalf("missing target output: code=%d %s%s", code, out, stderr)
	}
	writeCLIFiles(t, root, map[string]string{"build.go": strings.Replace(string(script), `t.AddInputs("extra")`, `t.AddPostLink("invalid-tool")`, 1)})
	if out, stderr, code := runCLI(t, root, state, nil, "build"); code == 0 || !strings.Contains(out+stderr, "invalid-tool") {
		t.Fatalf("post-link validation: code=%d %s%s", code, out, stderr)
	}
}

func TestExternalBuildPlanRejectsInvalidPlan(t *testing.T) {
	root := canonicalTempDir(t)
	state := canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":           `{"roots":["//"]}`,
		"configs/default.json": `{"version":"1","entries":{}}`,
		"plan.json":            `{"schemaVersion":2,"producer":{"id":"x"},"targets":[{"name":"t","kind":"void"}]}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) { ctx.ImportExternalBuildPlan("plan.json") })
}
`,
	})
	out, stderr, code := runCLI(t, root, state, nil, "build")
	if code == 0 || !strings.Contains(out+stderr, "unsupported schemaVersion") {
		t.Fatalf("invalid plan accepted: code=%d stdout=%s stderr=%s", code, out, stderr)
	}
}

func TestTestCommandRejectsBuildOnlyFlags(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{"vmake.json": `{"roots":["//"]}`, "build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}`})
	for _, flag := range []string{"--install", "--prefix", "--tests"} {
		out, stderr, code := runCLI(t, root, state, nil, "test", flag, "val")
		if code == 0 || !strings.Contains(out+stderr, "unknown flag: "+flag) {
			t.Fatalf("%s: %d %s%s", flag, code, out, stderr)
		}
	}
	for _, flag := range []string{"--package", "--target"} {
		out, stderr, code := runCLI(t, root, state, nil, "test", flag, "//app:one")
		if code == 0 || !strings.Contains(out+stderr, "matched no active targets") {
			t.Fatalf("%s: %d %s%s", flag, code, out, stderr)
		}
	}
}

func TestBuildFilterFlagsSelectPackageAndTarget(t *testing.T) {
	root := canonicalTempDir(t)
	state := canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":           `{"roots":["//a","//b"]}`,
		"configs/default.json": `{"version":"1","entries":{}}`,
		"a/build.go": `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("one").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error { return os.WriteFile(` + fmt.Sprintf("%q", filepath.Join(root, "a-ran")) + `, []byte("1"), 0644) })
		ctx.Target("two").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error { return os.WriteFile(` + fmt.Sprintf("%q", filepath.Join(root, "a-two-ran")) + `, []byte("1"), 0644) })
	})
}
`,
		"b/build.go": `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("other").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error { return os.WriteFile(` + fmt.Sprintf("%q", filepath.Join(root, "b-ran")) + `, []byte("1"), 0644) })
	})
}
`,
	})

	if out, stderr, code := runCLI(t, root, state, nil, "build", "--target", "//a:one"); code != 0 {
		t.Fatalf("filtered build failed code=%d stdout=%s stderr=%s", code, out, stderr)
	}
	for _, name := range []string{"a-ran", "a-two-ran", "b-ran"} {
		_, err := os.Stat(filepath.Join(root, name))
		if name == "a-ran" {
			if err != nil {
				t.Fatalf("selected target did not run: %v", err)
			}
		} else if !os.IsNotExist(err) {
			t.Fatalf("unselected %s ran or stat failed: %v", name, err)
		}
	}
	var report struct {
		Targets []struct {
			Package string `json:"package"`
			Target  string `json:"target"`
		} `json:"targets"`
	}
	data, err := os.ReadFile(filepath.Join(root, "build", "vmake-build.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Targets) != 1 || report.Targets[0].Package != "//a" || report.Targets[0].Target != "one" {
		t.Fatalf("filtered build report targets = %+v", report.Targets)
	}

	if out, stderr, code := runCLI(t, root, state, nil, []string{}...); code != 0 {
		t.Fatalf("default build failed code=%d stdout=%s stderr=%s", code, out, stderr)
	}
	for _, name := range []string{"a-two-ran", "b-ran"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatalf("default build missed %s after filtered build: %v", name, err)
		}
	}

	out, stderr, code := runCLI(t, root, state, nil, "build", "--target", "//a:missing")
	if code == 0 || !strings.Contains(out+stderr, "matched no active targets") {
		t.Fatalf("unknown filter accepted: code=%d stdout=%s stderr=%s", code, out, stderr)
	}
}
