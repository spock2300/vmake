package pipeline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func testToolchain() *toolchain.Toolchain {
	return &toolchain.Toolchain{
		Name: "test",
		Tools: toolchain.Tools{
			CC:  "cc",
			CXX: "c++",
			AR:  "ar",
			LD:  "cc",
		},
	}
}

func TestDeclarePackageTargetsDeclarativeWiring(t *testing.T) {
	node := localNode("pkg")
	var sawBuildDir string
	var sawCC string
	var depOutput = "sentinel"
	var depSrcDir = "sentinel"
	node.Pkg.OnBuild(func(ctx *api.BuildContext) {
		sawBuildDir = ctx.BuildDir()
		sawCC = ctx.CC()
		depOutput = ctx.DepOutput("other:tgt")
		depSrcDir = ctx.DepSrcDir("other")
		ctx.Target("app").SetKind(api.TargetBinary)
	})

	ctx := &RuntimeContext{
		Config:   &config.ConfigFile{},
		DepGraph: &resolver.Graph{Packages: map[string]*resolver.PackageNode{"pkg": node}},
	}
	srcDir := t.TempDir()
	dirs := &api.PkgDirs{SourceDir: srcDir, BuildDir: filepath.Join(srcDir, "build", "key1")}

	buildCtx, err := DeclareTargets(ctx, "pkg", dirs, testToolchain(), map[string]any{api.OptimizationOptionName: "2"})
	if err != nil {
		t.Fatal(err)
	}

	if sawBuildDir != dirs.BuildDir {
		t.Errorf("BuildDir during declaration = %q, want %q", sawBuildDir, dirs.BuildDir)
	}
	if sawCC != "cc" {
		t.Errorf("CC during declaration = %q, want toolchain wired", sawCC)
	}
	if depOutput != "" {
		t.Errorf("DepOutput in dry-run = %q, want empty stub", depOutput)
	}
	if depSrcDir != "" {
		t.Errorf("DepSrcDir in dry-run = %q, want empty stub", depSrcDir)
	}
	if _, ok := buildCtx.GetTargets()["app"]; !ok {
		t.Error("declared target app missing from returned BuildContext")
	}
}

func TestDeclarePackageTargetsSkipsConfigDefines(t *testing.T) {
	node := localNode("pkg")
	node.Pkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.GenerateConfigDefines()
		ctx.ImportConfig("dep")
		ctx.Target("app").SetKind(api.TargetBinary)
	})

	ctx := &RuntimeContext{
		Config: &config.ConfigFile{},
		DepGraph: &resolver.Graph{Packages: map[string]*resolver.PackageNode{
			"pkg": node,
		}},
	}

	srcDir := t.TempDir()
	dirs := &api.PkgDirs{SourceDir: srcDir, BuildDir: filepath.Join(srcDir, "build", "key1")}
	buildCtx, err := DeclareTargets(ctx, "pkg", dirs, testToolchain(), map[string]any{api.OptimizationOptionName: "2"})
	if err != nil {
		t.Fatal(err)
	}

	target := buildCtx.GetTargets()["app"]
	if target == nil {
		t.Fatal("target app missing")
	}
	if len(target.Defines()) != 0 {
		t.Errorf("dry-run declaration must not inject config defines, got %v", target.Defines())
	}
}

func TestDeclareTargetsDryRunTargetOutputTokens(t *testing.T) {
	depNode := localNode("//dep")
	depNode.Pkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("fw").SetKind(api.TargetBinary).AddPostLinkBin()
	})
	appNode := localNode("//app")
	appNode.Deps = []string{"//dep"}

	var gotSameUnnamed, gotSameNamed, gotCrossUnnamed, gotCrossNamed string
	appNode.Pkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddPostLinkBin()
		pack := ctx.Target("pack").SetKind(api.TargetVoid)
		gotSameUnnamed = pack.UseTargetOutput(":app")
		gotSameNamed = pack.UseTargetOutput(":app", "bin")
		gotCrossUnnamed = pack.UseTargetOutput("//dep:fw")
		gotCrossNamed = pack.UseTargetOutput("//dep:fw", "bin")
	})

	ctx := &RuntimeContext{
		Config: &config.ConfigFile{},
		DepGraph: &resolver.Graph{Packages: map[string]*resolver.PackageNode{
			"//dep": depNode,
			"//app": appNode,
		}},
	}
	srcDir := t.TempDir()
	dirs := &api.PkgDirs{SourceDir: srcDir, BuildDir: filepath.Join(srcDir, "build", "key1")}
	buildCtx, err := DeclareTargets(ctx, "//app", dirs, testToolchain(), map[string]any{api.OptimizationOptionName: "2"})
	if err != nil {
		t.Fatal(err)
	}
	if gotSameUnnamed != "$target_output(//app:app)" {
		t.Errorf("same unnamed = %q", gotSameUnnamed)
	}
	if gotSameNamed != "$target_output(//app:app#bin)" {
		t.Errorf("same named = %q", gotSameNamed)
	}
	if gotCrossUnnamed != "$target_output(//dep:fw)" {
		t.Errorf("cross unnamed = %q", gotCrossUnnamed)
	}
	if gotCrossNamed != "$target_output(//dep:fw#bin)" {
		t.Errorf("cross named = %q", gotCrossNamed)
	}
	pack := buildCtx.GetTargets()["pack"]
	if pack == nil {
		t.Fatal("pack target missing")
	}
	if len(pack.Inputs()) != 4 {
		t.Errorf("pack inputs = %v, want 4 tokens", pack.Inputs())
	}
	dirs.BuildDir = ""
	if _, err := DeclareTargets(ctx, "//app", dirs, nil, nil); err != nil {
		t.Fatalf("declaration before layout: %v", err)
	}
	if gotSameNamed != "$target_output(//app:app#bin)" {
		t.Errorf("named output before layout = %q", gotSameNamed)
	}
}

func TestInspectProjectDeclaresEachUnitOnce(t *testing.T) {
	root := t.TempDir()
	r := resolver.NewResolver(nil, filepath.Join(root, ".vmake_deps"))
	bootDir := filepath.Join(root, "boot")
	appDir := filepath.Join(root, "app")
	if err := os.MkdirAll(bootDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bootDir, "build.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "build.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	boot := localNode("//boot")
	boot.Source.Dir = bootDir
	app := localNode("//app")
	app.Source.Dir = appDir

	bootCalls := 0
	appCalls := 0
	boot.Pkg.OnBuild(func(ctx *api.BuildContext) {
		bootCalls++
		ctx.Target("boot").SetKind(api.TargetVoid).AddOutputs(ctx.BuildPath("boot.bin"))
	})
	app.Pkg.OnBuild(func(ctx *api.BuildContext) {
		appCalls++
		ctx.Target("app").SetKind(api.TargetVoid).UseTargetOutput("@boot://boot:boot")
	})

	g := r.Graph()
	g.Packages["//boot"] = boot
	g.Packages["//app"] = app
	g.Order = []string{"//boot", "//app"}
	g.Roots = []string{"//boot", "//app"}

	bootUnit := &config.ResolvedUnit{Name: "boot", Roots: []string{"//boot"}, Install: true, Config: emptyConfig()}
	appUnit := &config.ResolvedUnit{Name: "app", Roots: []string{"//app"}, Install: true, Config: emptyConfig()}
	resolved := &config.ResolvedProjectConfig{
		MultiUnit: true,
		Units:     []*config.ResolvedUnit{bootUnit, appUnit},
		UnitMap:   map[string]*config.ResolvedUnit{"boot": bootUnit, "app": appUnit},
		UnitOrder: []string{"app", "boot"},
	}
	ctx := &RuntimeContext{
		WorkDir:        root,
		Config:         emptyConfig(),
		ResolvedConfig: resolved,
		Resolver:       r,
		DepGraph:       g,
		Paths: &Paths{
			ProjectDir: root,
			DepsDir:    filepath.Join(root, ".vmake_deps"),
			CacheDir:   filepath.Join(root, "cache"),
		},
	}

	proj, err := InspectProject(ctx, ProjectInspectOptions{
		Units:          []string{"app"},
		Inspect:        InspectOptions{FilterDeps: true, Facts: true},
		IncludeTargets: true,
	})
	if err != nil {
		t.Fatalf("InspectProject: %v", err)
	}
	if len(proj.Units) != 2 {
		t.Fatalf("active units = %d, want 2 (boot + app closure)", len(proj.Units))
	}
	if bootCalls != 1 || appCalls != 1 {
		t.Fatalf("OnBuild calls = (boot=%d, app=%d), want (1, 1)", bootCalls, appCalls)
	}
}
