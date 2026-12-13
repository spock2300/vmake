package pipeline

import (
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
)

func TestResolveUnitClosuresCrossUnitAndTestSeparation(t *testing.T) {
	fwCtx := api.NewBuildContext("//lib", nil)
	fwPub := fwCtx.Target("pub_default").SetKind(api.TargetStatic)
	fwSub := fwCtx.Target("sub_helper").SetKind(api.TargetObject).SetDefault(false)
	fwHelper := fwCtx.Target("helper").SetKind(api.TargetStatic).SetDefault(false).AddObjectInputs("sub_helper")
	fwTestHelper := fwCtx.Target("test_helper").SetKind(api.TargetStatic).SetDefault(false)
	fwUnused := fwCtx.Target("unused").SetKind(api.TargetStatic).SetDefault(false)

	fwGraph, err := build.NewBuildGraph(map[string]map[string]*api.Target{
		"//lib": {
			"pub_default": fwPub,
			"sub_helper":  fwSub,
			"helper":      fwHelper,
			"test_helper": fwTestHelper,
			"unused":      fwUnused,
		},
	}, map[string]build.PkgBuildMeta{
		"//lib": {},
	})
	if err != nil {
		t.Fatalf("fw graph: %v", err)
	}

	appPkg := api.NewPackage()
	appPkg.OnBuild(func(ctx *api.BuildContext) {
		appMain := ctx.Target("main").SetKind(api.TargetBinary)
		_ = appMain.UseTargetOutput("@fw://lib:helper")
		appTest := ctx.Target("test_main").SetKind(api.TargetBinary).SetTest(true)
		_ = appTest.UseTargetOutput("@fw://lib:test_helper")
		appDormant := ctx.Target("dormant").SetKind(api.TargetBinary).SetDefault(false)
		_ = appDormant.UseTargetOutput("@fw://lib:unused")
	})
	appEval, err := api.BindEvalBuild(api.BindBuildInput{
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
		t.Fatalf("eval app: %v", err)
	}

	appGraph, err := build.NewBuildGraph(map[string]map[string]*api.Target{
		"//app": appEval.Targets,
	}, map[string]build.PkgBuildMeta{
		"//app": {},
	})
	if err != nil {
		t.Fatalf("app graph: %v", err)
	}

	unitOrder := []string{"fw", "app"}
	graphs := map[string]*build.BuildGraph{"fw": fwGraph, "app": appGraph}

	defaultClosures := resolveUnitClosures(unitOrder, graphs, false)
	fwDefault := defaultClosures["fw"]
	if !fwDefault.Has("//lib:pub_default") || !fwDefault.Has("//lib:helper") || !fwDefault.Has("//lib:sub_helper") {
		t.Fatalf("fw default closure missing expected targets: %+v", fwDefault.Order)
	}
	if fwDefault.Activation["//lib:helper"] != build.ActivationCrossUnit {
		t.Fatalf("fw //lib:helper activation = %v, want ActivationCrossUnit", fwDefault.Activation["//lib:helper"])
	}
	if fwDefault.Activation["//lib:sub_helper"] != build.ActivationOnDemand {
		t.Fatalf("fw //lib:sub_helper activation = %v, want ActivationOnDemand", fwDefault.Activation["//lib:sub_helper"])
	}
	if fwDefault.Has("//lib:test_helper") {
		t.Fatalf("fw default/install closure must not activate test-only cross-unit helper")
	}
	if fwDefault.Has("//lib:unused") {
		t.Fatalf("inactive downstream target //app:dormant must not activate //lib:unused")
	}

	testClosures := resolveUnitClosures(unitOrder, graphs, true)
	fwWithTests := testClosures["fw"]
	if !fwWithTests.Has("//lib:test_helper") {
		t.Fatalf("fw test closure should activate //lib:test_helper, got %+v", fwWithTests.Order)
	}
	if fwWithTests.Activation["//lib:test_helper"] != build.ActivationCrossUnit {
		t.Fatalf("fw //lib:test_helper activation = %v, want ActivationCrossUnit", fwWithTests.Activation["//lib:test_helper"])
	}
	if fwWithTests.Has("//lib:unused") {
		t.Fatalf("inactive downstream target //app:dormant must still not activate //lib:unused")
	}
}
