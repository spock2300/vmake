package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/build"
)

func TestSharedPackageBuildConfigIdentity(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json": `{"roots":["//"]}`,
		"configs/default.json": `{"version":"1","units":{
			"alpha":{"roots":["//"],"entries":{"//":{"kconfig":"CONFIG_MODE=\"a\"\n"}}},
			"beta":{"roots":["//"],"entries":{"//":{"kconfig":"CONFIG_MODE=\"b\"\n"}}},
			"gamma":{"roots":["//"],"entries":{"//":{"kconfig":"CONFIG_MODE=\"a\"\n"}}}
		}}`,
		"Kconfig": "config MODE\n    string \"Mode\"\n",
		"build.go": `package main
import ("os"; "fmt"; "github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package) {
 p.OnConfig(func(c *api.ConfigContext){c.KConfig("cfg").SetRoot(".").SetBuildConfigPath("kconfig/.config")})
 p.OnBuild(func(ctx *api.BuildContext){
  ctx.Target("report").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext) error {
   result,_:=act.KConfigResult("cfg")
   data,err:=os.ReadFile(act.BuildPath("kconfig/.config")); if err!=nil{return err}
   if string(data)!=fmt.Sprintf("CONFIG_MODE=%q\n",result.Values["MODE"]) {return fmt.Errorf("config mismatch: %s",data)}
   return os.WriteFile(act.BuildPath("report"),[]byte(result.Values["MODE"]),0644)
  })
 })
}`,
	})
	inspection, stderr, code := runCLI(t, root, state, nil, "inspect")
	if code != 0 {
		t.Fatalf("inspect: %s %s", inspection, stderr)
	}
	out, stderr, code := runCLI(t, root, state, nil, "build", "-j2")
	if code != 0 {
		t.Fatalf("build: %s %s", out, stderr)
	}
	paths, err := filepath.Glob(filepath.Join(root, "build", "*", "report"))
	if err != nil || len(paths) != 2 {
		t.Fatalf("reports=%v err=%v", paths, err)
	}
	seen := map[string]bool{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		seen[string(data)] = true
		if !strings.Contains(inspection, filepath.Base(filepath.Dir(path))) {
			t.Errorf("inspect missing build key for %s", path)
		}
	}
	if !seen["a"] || !seen["b"] {
		t.Fatalf("reports=%v", seen)
	}
}

func TestKConfigDependencySeparatesConsumers(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json": `{"roots":["//"]}`,
		"configs/default.json": `{"version":"1","units":{
			"alpha":{"roots":["//"],"entries":{"//lib":{"kconfig":"CONFIG_MODE=1\n"}}},
			"beta":{"roots":["//"],"entries":{"//lib":{"kconfig":"CONFIG_MODE=2\n"}}},
			"gamma":{"roots":["//"],"entries":{"//lib":{"kconfig":"CONFIG_MODE=1\n"}}}
		}}`,
		"lib/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
 p.OnConfig(func(c *api.ConfigContext){ c.KConfig("cfg").SetBuildConfigPath(".config") })
 p.OnBuild(func(c *api.BuildContext){
  c.Target("gen").SetKind(api.TargetVoid).AddInputs(c.BuildPath(".config")).AddOutputs(c.BuildPath("mode")).SetBuildFunc(func(act *api.ActionContext)error{
   return api.CopyFile(act.BuildPath(".config"),act.BuildPath("mode"))
  })
 })
}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
 p.AddRequires("//lib")
 p.OnBuild(func(c *api.BuildContext){
  t:=c.Target("app").SetKind(api.TargetVoid)
  input:=t.UseTargetOutput("//lib:gen")
  t.AddOutputs(c.BuildPath("report")).SetBuildFunc(func(act *api.ActionContext)error{ return api.CopyFile(input,act.BuildPath("report")) })
 })
}`,
	})
	inspection, stderr, code := runCLI(t, root, state, nil, "inspect")
	if code != 0 {
		t.Fatal(stderr)
	}
	if out, stderr, code := runCLI(t, root, state, nil, "build"); code != 0 {
		t.Fatal(out, stderr)
	}
	paths, err := filepath.Glob(filepath.Join(root, "build", "*", "report"))
	if err != nil || len(paths) != 2 {
		t.Fatalf("consumer reports=%v err=%v", paths, err)
	}
	seen := map[string]bool{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		seen[string(data)] = true
		if !strings.Contains(inspection, filepath.Base(filepath.Dir(path))) {
			t.Errorf("inspect missing consumer key for %s", path)
		}
	}
	if !seen["CONFIG_MODE=1\n"] || !seen["CONFIG_MODE=2\n"] {
		t.Fatalf("reports=%v", seen)
	}
}

func TestArtifactSeedUsesRecipeNotResidualFile(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":      `{"roots":["//lib"]}`,
		"seed.config":     "CONFIG_MODE=\"root\"\n",
		"lib/seed.config": "CONFIG_MODE=\"recipe\"\n",
		"lib/Kconfig":     "config MODE\n    string \"Mode\"\n",
		"lib/build.go": `package main
import("os";"github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package) {
 p.OnConfig(func(c *api.ConfigContext){ c.KConfig("cfg").SetRoot(".").SetBuildConfigPath(".config").SetSeed(func()string{ data,err:=os.ReadFile("seed.config");if err!=nil{panic(err)};return string(data) }) })
 p.OnBuild(func(c *api.BuildContext){
  c.Target("show").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext)error{
   r,_:=act.KConfigResult("cfg")
   return os.WriteFile(act.BuildPath("report"),[]byte(r.Values["MODE"]),0644)
  })
 })
}`,
	})
	for i := 0; i < 2; i++ {
		if out, stderr, code := runCLI(t, root, state, nil, "build"); code != 0 {
			t.Fatal(out, stderr)
		}
		libBase := build.LocalBuildBase(root, "//lib")
		reports, err := filepath.Glob(filepath.Join(libBase, "*", "report"))
		if err != nil || len(reports) != 1 {
			t.Fatal(reports, err)
		}
		got, err := os.ReadFile(reports[0])
		if err != nil || string(got) != "recipe" {
			t.Errorf("build %d mode=%q err=%v", i, got, err)
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(reports[0]), ".config"), []byte("CONFIG_MODE=\"stale\"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBuildConfigPathRejectsEscapes(t *testing.T) {
	root := canonicalTempDir(t)
	state := canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":           `{"roots":["//"]}`,
		"configs/default.json": `{"version":"1","entries":{}}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.KConfig("cfg").SetRoot(".").SetBuildConfigPath("../outside.config")
	})
}
`,
	})
	out, stderr, code := runCLI(t, root, state, nil, "build")
	if code == 0 || !strings.Contains(out+stderr, "BuildDir()") {
		t.Fatalf("escaping build config path accepted: code=%d stdout=%s stderr=%s", code, out, stderr)
	}
}
