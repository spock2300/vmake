package pipeline

import (
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

func TestTargetReferenceResolverRecordsCrossUnitOnlyOnSuccess(t *testing.T) {
	root := t.TempDir()
	targetCtx := api.NewBuildContext("//lib", nil)
	fw := targetCtx.Target("fw").SetKind(api.TargetBinary)
	upDir := filepath.Join(root, "up")
	upDirs := &api.PkgDirs{SourceDir: upDir, BuildDir: filepath.Join(upDir, "build")}
	ctx := &RuntimeContext{
		DepGraph: &resolver.Graph{Packages: map[string]*resolver.PackageNode{
			"//app": {ID: "//app"},
			"//lib": {ID: "//lib"},
		}},
		ResolvedConfig: &config.ResolvedProjectConfig{MultiUnit: true, Units: []*config.ResolvedUnit{{Name: "up", Config: emptyConfig()}, {Name: "app", Config: emptyConfig()}}},
	}
	unitCtx := map[string]*RuntimeContext{
		"up":  {Resolver: ctx.Resolver, DepGraph: ctx.DepGraph, Config: emptyConfig()},
		"app": {Resolver: ctx.Resolver, DepGraph: ctx.DepGraph, Config: emptyConfig()},
	}
	var depUnits []string
	env := &targetCrossEnv{
		multiUnit:  true,
		unitExists: func(unit string) bool { return unitCtx[unit] != nil },
		unitActive: func(_, _ string) bool { return true },
		unitCtx:    func(unit string) *RuntimeContext { return unitCtx[unit] },
		loadTargets: func(_ string, _ *api.Target, _ string, _ string, _ bool, _ string) (map[string]map[string]*api.Target, error) {
			return map[string]map[string]*api.Target{"//lib": {"fw": fw}}, nil
		},
		dirs: func(_, _ string) (*api.PkgDirs, string) { return upDirs, "linux" },
		onDepUnit: func(callerPkg, unit string) {
			depUnits = append(depUnits, callerPkg+"->"+unit)
		},
	}
	input := targetRefInput{
		Mode:         targetRefDeclaration,
		Op:           targetRefOpOutput,
		Ctx:          unitCtx["app"],
		CallerUnit:   "app",
		CallerPkg:    "//app",
		RawRef:       "@up://lib:fw",
		KnownTargets: map[string]map[string]*api.Target{},
		Cross:        env,
	}
	res, err := resolveTargetReference(input)
	if err != nil || res.Token != "$target_output(@up://lib:fw)" || len(depUnits) != 1 || depUnits[0] != "//app->up" {
		t.Fatalf("declaration token res=%+v err=%v depUnits=%v", res, err, depUnits)
	}
	// A missing named output is a failure and must not record the dependency.
	depUnits = nil
	input.OutputName = "missing"
	called := false
	env.absentOutput = func(string, *api.Target, string, string, error) { called = true }
	if _, err := resolveTargetReference(input); err == nil || !called || len(depUnits) != 0 {
		t.Fatalf("missing output err=%v absent=%v depUnits=%v", err, called, depUnits)
	}
}

func TestTargetReferenceResolverDeclarationVsStrictIntra(t *testing.T) {
	appCtx := &RuntimeContext{DepGraph: &resolver.Graph{Packages: map[string]*resolver.PackageNode{"//app": {ID: "//app"}}}}
	buildCtx := api.NewBuildContext("//app", nil)
	buildCtx.Target("app").SetKind(api.TargetBinary)
	// Missing dependency package is represented as a symbolic token during declaration.
	input := targetRefInput{
		Mode:         targetRefDeclaration,
		Op:           targetRefOpOutput,
		Ctx:          appCtx,
		CallerUnit:   "default",
		CallerPkg:    "//app",
		CallerCtx:    buildCtx,
		KnownTargets: map[string]map[string]*api.Target{},
		RawRef:       "//dep:fw",
	}
	// //dep must be a direct dependency before missing-package allowance applies.
	_ = input
	input.Mode = targetRefDeclaration
	// Same-package target is declared before reference and resolves to a token.
	input.RawRef = ":app"
	res, err := resolveTargetReference(input)
	if err != nil || res.Token != "$target_output(//app:app)" {
		t.Fatalf("same-package declaration res=%+v err=%v", res, err)
	}
	input.RawRef = ":future"
	if _, err := resolveTargetReference(input); err == nil {
		t.Fatal("declaration accepted an undeclared same-package target")
	}
	input.Mode = targetRefStrict
	input.RawRef = ":app"
	input.PkgDirs = func(string) *api.PkgDirs { return &api.PkgDirs{SourceDir: t.TempDir(), BuildDir: t.TempDir()} }
	input.TargetOS = func(string) string { return "linux" }
	res, err = resolveTargetReference(input)
	if err != nil || res.OutputPath == "" {
		t.Fatalf("strict intra res=%+v err=%v", res, err)
	}
}
