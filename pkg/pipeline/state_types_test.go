package pipeline

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

func TestRequireAppliesResolution(t *testing.T) {
	root := t.TempDir()
	buildGo := `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {}
`
	if err := os.WriteFile(filepath.Join(root, "build.go"), []byte(buildGo), 0644); err != nil {
		t.Fatal(err)
	}
	ctx := &RuntimeContext{
		WorkDir: root,
		Paths: &Paths{
			ProjectDir: root,
			DepsDir:    filepath.Join(root, ".vmake_deps"),
			CacheDir:   filepath.Join(root, "cache"),
			ReposDir:   filepath.Join(root, "repos"),
		},
	}
	if err := Require(ctx); err != nil {
		t.Fatal(err)
	}
	if ctx.Resolver == nil || ctx.DepGraph == nil {
		t.Fatalf("resolution missing: resolver=%v graph=%v", ctx.Resolver, ctx.DepGraph)
	}
}

func TestStaticFactsAreIsolatedFromReaders(t *testing.T) {
	ctx := benchRuntimeContext(t)
	pkg := "//app"
	facts := ctx.facts()
	entry := api.NewConfigContextWithPackage(pkg, ctx.DepGraph.Packages[pkg].Pkg).KConfig("app").AddPreset("tiny")
	facts.kconfigs = map[string][]*api.KConfigEntry{pkg: {entry}}
	ctx.AllOptions()[pkg]["feature_a"].SetDefault("one")
	ctx.PackageOptions(pkg)["feature_b"].SetDefault("two")
	ctx.GlobalOptions()["jobs"].SetDefault(99)
	cloned := ctx.KConfigs()[pkg][0]
	cloned.SetDefaultPreset("full").AddPreset("extra")
	api.BindKConfigSpec(cloned).Presets[0] = "full"
	_, opt, err := ResolveSetPackageOption(ctx, pkg, "level")
	if err != nil {
		t.Fatal(err)
	}
	opt.SetDefault("three")
	for _, name := range []string{"feature_a", "feature_b", "level"} {
		if got := facts.options[pkg][name].Default(); got != "base" {
			t.Errorf("%s was changed to %v through a reader", name, got)
		}
	}
	if got := facts.globalOptions["jobs"].Default(); got != 4 {
		t.Errorf("jobs was changed to %v through a reader", got)
	}
	origSpec := api.BindKConfigSpec(entry)
	if origSpec.DefaultPreset != "" || len(origSpec.Presets) != 1 || origSpec.Presets[0] != "tiny" {
		t.Errorf("shared preset changed to %q, choices=%v", origSpec.DefaultPreset, origSpec.Presets)
	}
}

func TestLoadedWorkspaceRunsOnConfigOnceAndNeverMutatesGraph(t *testing.T) {
	root := t.TempDir()
	r := resolver.NewResolver(nil, filepath.Join(root, ".vmake_deps"))

	appDir := filepath.Join(root, "app")
	featADir := filepath.Join(root, "feat_a")
	featBDir := filepath.Join(root, "feat_b")
	for _, d := range []string{appDir, featADir, featBDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	app := localNode("//app", "//feat_a", "//feat_b")
	app.Source.Dir = appDir
	featA := localNode("//feat_a")
	featA.Source.Dir = featADir
	featB := localNode("//feat_b")
	featB.Source.Dir = featBDir

	onConfigCalls := 0
	seedCalls := 0
	app.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		onConfigCalls++
		ctx.Option("variant").SetType(api.OptionChoice).SetValues("a", "b").SetDefault("a")
		ctx.KConfig("app").AddPreset("tiny").AddPreset("full").SetDefaultPreset("tiny").SetSeed(func() string {
			seedCalls++
			return "CONFIG_SEED=y\n"
		})
	})
	app.Pkg.AddRequiresIf(api.Eq("variant", "a"), "//feat_a")
	app.Pkg.AddRequiresIf(api.Eq("variant", "b"), "//feat_b")

	g := r.Graph()
	g.Packages["//app"] = app
	g.Packages["//feat_a"] = featA
	g.Packages["//feat_b"] = featB
	g.Order = []string{"//feat_a", "//feat_b", "//app"}
	g.Roots = []string{"//app"}

	cfgA := emptyConfig()
	config.SetEntry(cfgA, "//app", &config.EntryConfig{Options: map[string]any{"variant": "a"}, SelectedPreset: "tiny"})
	cfgB := emptyConfig()
	config.SetEntry(cfgB, "//app", &config.EntryConfig{Options: map[string]any{"variant": "b"}, SelectedPreset: "full"})

	unitA := &config.ResolvedUnit{Name: "unit_a", Roots: []string{"//app"}, Install: true, Config: cfgA}
	unitB := &config.ResolvedUnit{Name: "unit_b", Roots: []string{"//app"}, Install: true, Config: cfgB}
	resolved := &config.ResolvedProjectConfig{
		MultiUnit: true,
		Leaf:      emptyConfig(),
		Units:     []*config.ResolvedUnit{unitA, unitB},
		UnitMap:   map[string]*config.ResolvedUnit{"unit_a": unitA, "unit_b": unitB},
		UnitOrder: []string{"unit_a", "unit_b"},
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

	if err := CollectStaticConfig(ctx); err != nil {
		t.Fatalf("CollectStaticConfig: %v", err)
	}
	ws := ctx.Workspace()
	ws.Close()
	if sess := ws.ConfigSession(); sess == nil || len(sess.Scopes()) != 2 || sess.Scope("unit_a") == nil || sess.Scope("unit_b") == nil {
		t.Fatalf("ConfigSession scopes = %v, want 2 (unit_a, unit_b)", sess)
	}

	plan, err := BuildMultiUnitPlan(ctx, BuildOptions{
		Overrides: []EphemeralOverride{{Unit: "unit_b", Pkg: "//app", Opt: "variant", Raw: "b"}},
	})
	if err != nil {
		t.Fatalf("BuildMultiUnitPlan: %v", err)
	}

	if onConfigCalls != 1 {
		t.Fatalf("OnConfig called %d times, want exactly 1 across workspace + multi-unit plan + overrides", onConfigCalls)
	}
	if seedCalls != 1 {
		t.Fatalf("KConfig SetSeed called %d times, want 1 (ADR-0003)", seedCalls)
	}
	if !slices.Equal(app.Deps, []string{"//feat_a", "//feat_b"}) {
		t.Fatalf("shared DepGraph app.Deps was mutated: %v", app.Deps)
	}
	if !plan.Units["unit_a"].Conf.needed["//feat_a"] || plan.Units["unit_a"].Conf.needed["//feat_b"] {
		t.Fatalf("unit_a needed = %v, want //feat_a only", plan.Units["unit_a"].Conf.needed)
	}
	if !plan.Units["unit_b"].Conf.needed["//feat_b"] || plan.Units["unit_b"].Conf.needed["//feat_a"] {
		t.Fatalf("unit_b needed = %v, want //feat_b only", plan.Units["unit_b"].Conf.needed)
	}
	if gotA := plan.Units["unit_a"].Ctx.kconfigPresetFor("//app"); gotA != "tiny" {
		t.Fatalf("unit_a preset = %q, want tiny", gotA)
	}
	if gotB := plan.Units["unit_b"].Ctx.kconfigPresetFor("//app"); gotB != "full" {
		t.Fatalf("unit_b preset = %q, want full", gotB)
	}
	if sharedPreset := api.BindKConfigSpec(ws.staticFacts.kconfigs["//app"][0]).DefaultPreset; sharedPreset != "tiny" {
		t.Fatalf("shared KConfigEntry.DefaultPreset was mutated to %q, want tiny", sharedPreset)
	}
}

func TestFilteredActiveNeededPreservesChipPlatformInMultiChipWorkspace(t *testing.T) {
	root := t.TempDir()
	r := resolver.NewResolver(nil, filepath.Join(root, ".vmake_deps"))

	appDir := filepath.Join(root, "app")
	chipADir := filepath.Join(root, "chip_a")
	chipBDir := filepath.Join(root, "chip_b")
	for _, d := range []string{appDir, chipADir, chipBDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	app := localNode("//app", "//chip_a", "//chip_b")
	app.Source.Dir = appDir
	chipA := localNode("//chip_a")
	chipA.Source.Dir = chipADir
	chipB := localNode("//chip_b")
	chipB.Source.Dir = chipBDir

	chipA.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetChipProfile(api.ChipProfile{
			Name:               "chip_a",
			PreferredToolchain: "host",
			TargetOS:           "none",
			TargetTriple:       "arm-none-eabi",
		})
	})
	chipB.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetChipProfile(api.ChipProfile{
			Name:               "chip_b",
			PreferredToolchain: "host",
			TargetOS:           "none",
			TargetTriple:       "riscv32-unknown-elf",
		})
	})
	app.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("board").SetType(api.OptionChoice).SetValues("a", "b").SetDefault("a")
	})
	app.Pkg.AddRequiresIf(api.Eq("board", "a"), "//chip_a")
	app.Pkg.AddRequiresIf(api.Eq("board", "b"), "//chip_b")

	g := r.Graph()
	g.Packages["//app"] = app
	g.Packages["//chip_a"] = chipA
	g.Packages["//chip_b"] = chipB
	g.Order = []string{"//chip_a", "//chip_b", "//app"}
	g.Roots = []string{"//app"}

	ctx := &RuntimeContext{
		WorkDir:  root,
		Config:   emptyConfig(),
		Resolver: r,
		DepGraph: g,
		Paths: &Paths{
			ProjectDir: root,
			DepsDir:    filepath.Join(root, ".vmake_deps"),
			CacheDir:   filepath.Join(root, "cache"),
		},
	}
	if err := ApplyConfigured(ctx); err != nil {
		t.Fatalf("ApplyConfigured: %v", err)
	}
	if _, err := prepareBuildUnit(ctx, false, buildTools, false); err != nil {
		t.Fatalf("prepareBuildUnit: %v", err)
	}
	plat, err := PackagePlatform(ctx, "//app")
	if err != nil {
		t.Fatalf("PackagePlatform: %v", err)
	}
	if plat.OS != "none" || plat.Triple != "arm-none-eabi" {
		t.Fatalf("PackagePlatform(//app) = %+v, want {OS:none Triple:arm-none-eabi}", plat)
	}
}
