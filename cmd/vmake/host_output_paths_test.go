package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelectedHostUnitIgnoresUnrelatedCompilerDemand(t *testing.T) {
	project, state := canonicalTempDir(t), t.TempDir()
	t.Setenv("PATH", t.TempDir())
	const script = `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
 p.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true) })
 p.OnBuild(func(c *api.BuildContext) { %s })
}`
	writeCLIFiles(t, project, map[string]string{
		"vmake.json":           `{}`,
		"configs/default.json": `{"units":{"a":{"roots":["//a"]},"b":{"roots":["//b"]},"c":{"roots":["//c"]}}}`,
		"a/build.go":           fmt.Sprintf(script, `c.Target("only").SetKind(api.TargetVoid)`),
		"b/build.go":           fmt.Sprintf(script, `c.Target("compiled").SetKind(api.TargetBinary)`),
		"c/build.go":           fmt.Sprintf(script, `c.Target("consumer").SetKind(api.TargetVoid).UseTargetOutput("@b://b:compiled")`),
	})
	if out, err, code := runCLI(t, project, state, nil, "inspect", "--unit", "a"); code != 0 {
		t.Fatalf("pure unit: %s\n%s", out, err)
	}
	if out, err, code := runCLI(t, project, state, nil, "inspect", "--unit", "c"); code == 0 || !strings.Contains(out+err, "//b") {
		t.Fatalf("missing upstream compiler: exit %d: %s\n%s", code, out, err)
	}
}

func TestHostRedeclarationKeepsOnlyFinalUnitEdges(t *testing.T) {
	project := canonicalTempDir(t)
	const producer = `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
 p.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true) })
 p.OnBuild(func(c *api.BuildContext) { c.Target("pack").SetKind(api.TargetVoid).AddOutputs(c.BuildPath("image")) })
}`
	writeCLIFiles(t, project, map[string]string{
		"configs/default.json": `{"units":{"consumer":{"roots":["//"]},"old":{"roots":["//old"]},"final":{"roots":["//final"]}}}`,
		"old/build.go":         producer, "final/build.go": producer,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
 p.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true) })
 var firstDir string
 p.OnBuild(func(c *api.BuildContext) {
  if firstDir == "" { firstDir = c.BuildPath() }
  unit := "final"
  if c.BuildPath() == firstDir { unit = "old" }
  c.Target("pack").SetKind(api.TargetVoid).UseTargetOutput("@"+unit+"://"+unit+":pack")
  c.Target("compiled").SetKind(api.TargetStatic)
 })
}`,
	})
	out, err, code := runCLI(t, project, t.TempDir(), nil, "inspect", "--unit", "consumer")
	if code != 0 {
		t.Fatalf("inspect: %s\n%s", out, err)
	}
	units := decodeInspectEnvelope(t, out).Data.Units
	if len(units) != 2 || units[0].Name != "final" || units[1].Name != "consumer" || len(units[1].DependsOn) != 1 || units[1].DependsOn[0] != "final" {
		t.Fatalf("unexpected unit closure: %+v", units)
	}
}

func TestHostNamedOutputConsumedAtInspectedPath(t *testing.T) {
	for _, tc := range []struct {
		name                                       string
		missing, mixed, external, multi, crossUnit bool
	}{
		{name: "pure"}, {name: "pure-without-compiler", missing: true}, {name: "external-pure", external: true},
		{name: "external-mixed", external: true, mixed: true}, {name: "multi-pure", external: true, multi: true},
		{name: "multi-mixed", external: true, mixed: true, multi: true}, {name: "missing-required", missing: true, mixed: true},
		{name: "multi-missing-required", missing: true, mixed: true, multi: true},
		{name: "cross-unit-mixed", external: true, mixed: true, multi: true, crossUnit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project, state := canonicalTempDir(t), t.TempDir()
			if tc.missing {
				t.Setenv("PATH", t.TempDir())
			}
			requireProducer := `p.AddRequires("//producer")`
			producerRef, localDep := "//producer:pack", `.AddDeps("//producer:pack")`
			if tc.crossUnit {
				producerRef, localDep, requireProducer = "@tools://producer:pack", "", ""
			}
			files := map[string]string{"producer/part.c": "int part(void);\nint part(void) { return 1; }\n",
				"producer/build.go": fmt.Sprintf(`package main
import (
 "os"
 "path/filepath"

 "github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
 calls := 0
 p.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true) })
 p.OnBuild(func(c *api.BuildContext) {
  calls++
  out := c.BuildPath("payload.txt")
  if %t { out = filepath.Join(c.RecipeDir(), filepath.Base(c.BuildPath())+".txt") }
  if %t { c.Target("native").SetKind(api.TargetStatic).AddFiles("part.c") }
  c.Target("pack").SetKind(api.TargetVoid).AddInputs("build.go").AddNamedOutput("payload",out).
   AddActionInput("declarations",calls).SetBuildFunc(func(_ *api.ActionContext) error {
    return os.WriteFile(out, []byte("payload:"+out), 0644)
   })
 })
}`, tc.external, tc.mixed),
				"build.go": fmt.Sprintf(`package main
import (
 "os"

 "github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
 %s
 p.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true) })
 p.OnBuild(func(c *api.BuildContext) {
  out := c.BuildPath("consumed.txt")
  consumer := c.Target("consumer").SetKind(api.TargetVoid)%s.AddOutputs(out).SetInstall(true)
  in := consumer.UseTargetOutput(%q, "payload")
  consumer.SetBuildFunc(func(_ *api.ActionContext) error {
    data, err := os.ReadFile(in)
    if err != nil { return err }
    return os.WriteFile(out, append([]byte(in+"\n"),data...),0644)
   })
 })
}`, requireProducer, localDep, producerRef)}
			unitArgs := []string{}
			if tc.crossUnit {
				files["configs/default.json"] = `{"units":{"tools":{"roots":["//producer"]},"product":{"roots":["//"]}}}`
				unitArgs = []string{"--unit", "product"}
			} else if tc.multi {
				files["configs/default.json"] = `{"units":{"product":{"roots":["//"]}}}`
			}
			writeCLIFiles(t, project, files)
			stdout, stderr, code := runCLI(t, project, state, nil, append([]string{"inspect"}, unitArgs...)...)
			if tc.missing && tc.mixed {
				if code == 0 || !strings.Contains(stdout+stderr, "//producer") {
					t.Fatalf("missing compiler: exit %d\n%s\n%s", code, stdout, stderr)
				}
				return
			}
			if code != 0 {
				t.Fatalf("inspect: %s\n%s", stdout, stderr)
			}
			data := decodeInspectEnvelope(t, stdout).Data
			if tc.multi {
				wantUnits := 1
				if tc.crossUnit {
					wantUnits = 2
				}
				if len(data.Units) != wantUnits || (tc.crossUnit && data.Units[0].Name != "tools") {
					t.Fatalf("units: %+v", data.Units)
				}
				data = &inspectData{Packages: data.Units[0].Packages}
			}
			pkg := inspectPackageNamed(t, data, "//producer")
			target := inspectTargetNamed(t, pkg, "pack")
			out := target.NamedOutputs["payload"]
			wantCalls := 1.
			if tc.mixed {
				wantCalls = 2
			}
			if got := target.ActionInputs["declarations"]; got != wantCalls {
				t.Fatalf("OnBuild declarations = %v, want %v", got, wantCalls)
			}
			if !filepath.IsAbs(out) || len(target.Outputs) != 1 || target.Outputs[0] != out {
				t.Fatalf("inspect outputs %v / %q", target.Outputs, out)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatalf("unexpected inspect output: %v", err)
			}
			stdout, stderr, code = runCLI(t, project, state, nil, append([]string{"build", "--install"}, unitArgs...)...)
			if code != 0 {
				t.Fatalf("build: %s\n%s", stdout, stderr)
			}
			if got := string(demandFile(t, filepath.Join(project, "install", "consumed.txt"))); got != out+"\npayload:"+out {
				t.Fatalf("reported %q, consumed %q", out, got)
			}
		})
	}
}
