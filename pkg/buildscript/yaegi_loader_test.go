package buildscript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestLoadBuildScript_Simple(t *testing.T) {
	dir, _ := filepath.Abs("../../test_data/01_simple_c")
	src := Source{
		Name:   "01_simple_c",
		Path:   filepath.Join(dir, "build.go"),
		Dir:    dir,
		Remote: false,
	}

	pkg, err := LoadBuildScript(src)
	if err != nil {
		t.Fatalf("LoadBuildScript failed: %v", err)
	}
	if pkg == nil {
		t.Fatal("LoadBuildScript returned nil package")
	}

	info := api.BindPackageInfo(pkg)
	t.Logf("package name: %s", info.Name)
	t.Logf("hasRequires: %v", info.HasRequires)

	res, err := api.BindEvalBuild(api.BindBuildInput{
		WorkDir: dir,
		Facts:   testBuildFacts(t, pkg, "01_simple_c", dir),
	})
	if err != nil {
		t.Fatalf("BindEvalBuild failed: %v", err)
	}

	targets := res.Targets
	t.Logf("targets after exec: %d", len(targets))

	if len(targets) != 1 {
		t.Fatalf("expected 1 target, got %d", len(targets))
	}
	tgt, ok := targets["hello"]
	if !ok {
		t.Fatalf("expected target named 'hello', got keys: %v", targetKeys(targets))
	}
	if tgt.Kind() != api.TargetBinary {
		t.Errorf("expected target kind TargetBinary, got %v", tgt.Kind())
	}
}

func TestLoadBuildScriptChipProfile(t *testing.T) {
	dir := t.TempDir()
	script := `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
    p.OnConfig(func(ctx *api.ConfigContext) {
        ctx.SetChipProfile(api.ChipProfile{
            Name: "chip-a",
            PreferredToolchain: "tc-a",
            TargetOS: "none",
            TargetTriple: "triple-a",
        })
    })
}
`
	path := filepath.Join(dir, "build.go")
	if err := os.WriteFile(path, []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	src := Source{Name: "chip", Path: path, Dir: dir, Remote: false}
	pkg, err := LoadBuildScript(src)
	if err != nil {
		t.Fatal(err)
	}
	cfgRes, err := api.BindEvalConfig(pkg, "chip", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !cfgRes.HasChipProfile {
		t.Fatal("chip profile not recorded")
	}
	profile := cfgRes.ChipProfile
	if profile.Name != "chip-a" || profile.PreferredToolchain != "tc-a" ||
		profile.TargetOS != "none" || profile.TargetTriple != "triple-a" {
		t.Fatalf("chip profile = %+v", profile)
	}
}

func TestRuntimeFilesystemUsesPackageWorkspace(t *testing.T) {
	seed, workspace := t.TempDir(), t.TempDir()
	script := `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		if err := os.WriteFile("generated.txt", []byte("workspace"), 0644); err != nil { panic(err) }
	})
}
`
	path := filepath.Join(seed, "build.go")
	if err := os.WriteFile(path, []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	src := NewSource("native/sample", path, seed, true)
	src.Repo = "native/sample"
	src.URL = "https://example.invalid/sample.git"
	src.Commit = strings.Repeat("0", 40)
	pkg, err := LoadBuildScriptWithTrust(*src, func(Source) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	api.BindSetPackageIdentity(pkg, "native", "sample", workspace)
	if _, err := api.BindEvalBuild(api.BindBuildInput{WorkDir: workspace, Facts: testBuildFacts(t, pkg, "native/sample", workspace)}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(seed, "generated.txt")); !os.IsNotExist(err) {
		t.Fatalf("runtime write reached source seed: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(workspace, "generated.txt")); err != nil || string(data) != "workspace" {
		t.Fatalf("runtime write missed workspace: %q, %v", data, err)
	}
}

func targetKeys(m map[string]*api.Target) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func TestLoadBuildScript_MultiFile(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "src"), 0755)
	os.WriteFile(filepath.Join(dir, "build.go"), []byte(`package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c").
			AddCFlags(getFlags()...)
	})
}
`), 0644)
	os.WriteFile(filepath.Join(dir, "helpers.go"), []byte(`package main

func getFlags() []string {
	return []string{"-Wall", "-O2"}
}
`), 0644)
	os.WriteFile(filepath.Join(dir, "src", "main.c"), []byte("int main(void){return 0;}\n"), 0644)

	src := Source{
		Name:   "multifile_test",
		Path:   filepath.Join(dir, "build.go"),
		Dir:    dir,
		Remote: false,
	}

	pkg, err := LoadBuildScript(src)
	if err != nil {
		t.Fatalf("LoadBuildScript failed: %v", err)
	}

	res, err := api.BindEvalBuild(api.BindBuildInput{
		WorkDir: dir,
		Facts:   testBuildFacts(t, pkg, "multifile_test", dir),
	})
	if err != nil {
		t.Fatalf("BindEvalBuild failed: %v", err)
	}

	targets := res.Targets
	if len(targets) != 1 {
		t.Fatalf("expected 1 target, got %d: %v", len(targets), targetKeys(targets))
	}
	tgt := targets["app"]
	if tgt == nil {
		t.Fatal("expected target 'app'")
	}
	cflags := tgt.CFlags()
	found := false
	for _, f := range cflags {
		if f == "-Wall" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected -Wall in cflags from helpers.go, got: %v", cflags)
	}
}

func TestLoadBuildScript_CompleteAPI(t *testing.T) {
	dir, _ := filepath.Abs("../../test_data/06_complete_api")
	src := Source{
		Name:   "06_complete_api",
		Path:   filepath.Join(dir, "build.go"),
		Dir:    dir,
		Remote: false,
	}

	pkg, err := LoadBuildScript(src)
	if err != nil {
		t.Fatalf("LoadBuildScript failed: %v", err)
	}

	cfgRes, err := api.BindEvalConfig(pkg, "06_complete_api", dir)
	if err != nil {
		t.Fatalf("BindEvalConfig failed: %v", err)
	}

	opts := cfgRes.Options
	if len(opts) != 11 {
		t.Errorf("expected 11 options, got %d", len(opts))
	}

	buildRes, err := api.BindEvalBuild(api.BindBuildInput{
		WorkDir: dir,
		Facts:   testBuildFacts(t, pkg, "06_complete_api", dir),
		Options: opts,
	})
	if err != nil {
		t.Fatalf("BindEvalBuild failed: %v", err)
	}

	targets := buildRes.Targets
	if len(targets) < 4 {
		t.Errorf("expected at least 4 targets, got %d: %v", len(targets), targetKeys(targets))
	}
}

func TestRemoteBuildScriptRequiresRepositoryAndTrust(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "build.go")
	script := `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`
	if err := os.WriteFile(path, []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	src := NewSource("remote", path, dir, true)
	if _, err := LoadBuildScript(*src); err == nil {
		t.Fatal("remote script without repository identity was loaded")
	}
	src.Repo = "native/remote"
	if _, err := LoadBuildScript(*src); err == nil {
		t.Fatal("remote script without trust checker was loaded")
	}
	if _, err := LoadBuildScriptWithTrust(*src, func(Source) error { return nil }); err != nil {
		t.Fatalf("trusted remote script failed: %v", err)
	}
}
