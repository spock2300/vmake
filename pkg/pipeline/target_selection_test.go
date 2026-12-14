package pipeline

import (
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
)

func makeSelectionGraph(t *testing.T, pkgName string, targets map[string]*api.Target, meta map[string]build.PkgBuildMeta) *build.BuildGraph {
	t.Helper()
	g, err := build.NewBuildGraph(map[string]map[string]*api.Target{pkgName: targets}, meta)
	if err != nil {
		t.Fatalf("NewBuildGraph %s: %v", pkgName, err)
	}
	return g
}

func selectionCrossUnitGraphs(t *testing.T) ([]string, map[string]*build.BuildGraph) {
	t.Helper()
	libCtx := api.NewBuildContext("//lib", nil)
	pub := libCtx.Target("pub_default").SetKind(api.TargetStatic)
	helper := libCtx.Target("helper").SetKind(api.TargetStatic).SetDefault(false)
	sub := libCtx.Target("sub_helper").SetKind(api.TargetObject).SetDefault(false)
	helper.AddObjectInputs("sub_helper")
	testHelper := libCtx.Target("test_helper").SetKind(api.TargetStatic).SetDefault(false)
	unused := libCtx.Target("unused").SetKind(api.TargetStatic).SetDefault(false)
	libGraph := makeSelectionGraph(t, "//lib", map[string]*api.Target{
		"pub_default": pub,
		"helper":      helper,
		"sub_helper":  sub,
		"test_helper": testHelper,
		"unused":      unused,
	}, map[string]build.PkgBuildMeta{"//lib": {}})

	appPkg := api.NewPackage()
	appPkg.OnBuild(func(ctx *api.BuildContext) {
		main := ctx.Target("main").SetKind(api.TargetBinary)
		_ = main.UseTargetOutput("@fw://lib:helper")
		testMain := ctx.Target("test_main").SetKind(api.TargetBinary).SetTest(true)
		_ = testMain.UseTargetOutput("@fw://lib:test_helper")
		dormant := ctx.Target("dormant").SetKind(api.TargetBinary).SetDefault(false)
		_ = dormant.UseTargetOutput("@fw://lib:unused")
	})
	eval, err := api.BindEvalBuild(api.BindBuildInput{
		Facts: api.BindPhaseFacts{
			Phase:    api.BindPhaseBuild,
			Name:     "//app",
			Package:  appPkg,
			Dirs:     api.PkgDirs{SourceDir: t.TempDir()},
			Platform: api.Platform{OS: "linux"},
		},
		Callbacks: api.BindBuildCallbacks{
			TargetOutput: func(_ *api.BuildContext, _ *api.Target, ref, _ string) (string, error) {
				return "$target_output(" + ref + ")", nil
			},
		},
	})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	appGraph := makeSelectionGraph(t, "//app", eval.Targets, map[string]build.PkgBuildMeta{"//app": {}})
	return []string{"fw", "app"}, map[string]*build.BuildGraph{"fw": libGraph, "app": appGraph}
}

func TestSelectUnitClosuresRetainsCrossUnitDependencyAndSkipsUnmatchedUnit(t *testing.T) {
	order, graphs := selectionCrossUnitGraphs(t)
	closures, err := selectUnitClosures(order, graphs, false, build.TargetFilter{Targets: []string{"//app:main"}})
	if err != nil {
		t.Fatal(err)
	}
	app := closures["app"]
	if !app.Build.Has("//app:main") {
		t.Fatalf("app build closure = %v, want //app:main", app.Build.Order)
	}
	fw := closures["fw"]
	if !fw.Build.Has("//lib:helper") || !fw.Build.Has("//lib:sub_helper") {
		t.Fatalf("fw build closure = %v, want helper and its object input", fw.Build.Order)
	}
	if fw.Build.Has("//lib:pub_default") || fw.Build.Has("//lib:test_helper") || fw.Build.Has("//lib:unused") {
		t.Fatalf("fw build closure retained unselected targets: %v", fw.Build.Order)
	}
	if !app.Install.Has("//app:main") || !fw.Install.Has("//lib:helper") {
		t.Fatalf("install closures lost selected target or cross-unit dep: app=%v fw=%v", app.Install.Order, fw.Install.Order)
	}

	// A unit filter that matches only the upstream unit must skip the unrelated
	// downstream unit without failing.
	closures, err = selectUnitClosures(order, graphs, false, build.TargetFilter{Targets: []string{"//lib:helper"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(closures["fw"].Build.Order) == 0 || len(closures["app"].Build.Order) != 0 {
		t.Fatalf("unit selection = fw:%v app:%v, want fw selected and app skipped", closures["fw"].Build.Order, closures["app"].Build.Order)
	}
}

func TestSelectUnitClosuresValidatesEveryEntryAndSeparatesTestInstall(t *testing.T) {
	order, graphs := selectionCrossUnitGraphs(t)
	if _, err := selectUnitClosures(order, graphs, false, build.TargetFilter{Targets: []string{"//app:main", "//lib:unused"}}); err == nil || !strings.Contains(err.Error(), "matched no active targets") {
		t.Fatalf("unmatched entry error = %v", err)
	}
	closures, err := selectUnitClosures(order, graphs, true, build.TargetFilter{Targets: []string{"//app:test_main"}})
	if err != nil {
		t.Fatal(err)
	}
	if !closures["app"].Build.Has("//app:test_main") || !closures["fw"].Build.Has("//lib:test_helper") {
		t.Fatalf("test build closures = app:%v fw:%v", closures["app"].Build.Order, closures["fw"].Build.Order)
	}
	if len(closures["app"].Install.Order) != 0 || len(closures["fw"].Install.Order) != 0 {
		t.Fatalf("test targets leaked into install closures: app:%v fw:%v", closures["app"].Install.Order, closures["fw"].Install.Order)
	}
	if closures["app"].Install.Active == nil || closures["fw"].Install.Active == nil {
		t.Fatal("empty install closures must carry a non-nil active map")
	}
}

func TestSelectUnitClosuresPackageFilterAcrossUnits(t *testing.T) {
	mk := func(name, target string) *build.BuildGraph {
		ctx := api.NewBuildContext("//shared", nil)
		return makeSelectionGraph(t, "//shared", map[string]*api.Target{target: ctx.Target(target).SetKind(api.TargetStatic)}, map[string]build.PkgBuildMeta{"//shared": {}})
	}
	otherCtx := api.NewBuildContext("//other", nil)
	graphs := map[string]*build.BuildGraph{
		"a": mk("a", "a_lib"),
		"b": mk("b", "b_lib"),
		"c": makeSelectionGraph(t, "//other", map[string]*api.Target{"other": otherCtx.Target("other").SetKind(api.TargetStatic)}, map[string]build.PkgBuildMeta{"//other": {}}),
	}
	closures, err := selectUnitClosures([]string{"a", "b", "c"}, graphs, false, build.TargetFilter{Packages: []string{"//shared"}})
	if err != nil {
		t.Fatal(err)
	}
	if !closures["a"].Build.Has("//shared:a_lib") || !closures["b"].Build.Has("//shared:b_lib") {
		t.Fatalf("package filter missed a unit: a=%v b=%v", closures["a"].Build.Order, closures["b"].Build.Order)
	}
	if len(closures["c"].Build.Order) != 0 {
		t.Fatalf("package filter selected unmatched unit c: %v", closures["c"].Build.Order)
	}
}
