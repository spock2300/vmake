package api

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/buildruntime"
)

func testPhaseState(env *runtimeEnv, f BindPhaseFacts) BindPhaseState {
	s := BindPhaseState{
		phase:                   f.Phase,
		pkgName:                 f.Name,
		pkg:                     f.Package,
		dirs:                    f.Dirs,
		srcCodeDir:              f.SrcCodeDir,
		tc:                      f.Toolchain,
		platform:                f.Platform,
		globalCFlags:            f.GlobalFlags[0],
		globalCxxFlags:          f.GlobalFlags[1],
		globalLdFlags:           f.GlobalFlags[2],
		globalLinks:             f.GlobalFlags[3],
		defaultVisibilityHidden: f.VisibilityHidden,
		hostPackage:             f.HostPackage,
		compilerIndependent:     f.CompilerIndependent,
		ensureConfigFn:          f.EnsureConfig,
		buildContext:            f.Context,
	}
	if f.Budget != nil && f.Budget.Jobs >= 1 {
		budget := *f.Budget
		s.buildRuntime = &budget
	}
	if s.pkgName == "" {
		s.pkgName = env.pkgName
	}
	if s.pkg == nil {
		s.pkg = env.pkg
	}
	return s
}

func testBindBuildRuntime(ctx *BuildContext, f BindPhaseFacts) {
	ctx.env.BindPhaseState = testPhaseState(&ctx.env, f)
	ctx.env.cfgVals = ctx.cfgVals
}

func testBindCleanRuntime(ctx *CleanContext, f BindPhaseFacts) {
	ctx.env.BindPhaseState = testPhaseState(&ctx.env, f)
	ctx.env.cfgVals = ctx.cfgVals
}

func testBindDepConfigRuntime(ctx *DepConfigContext, f BindPhaseFacts) {
	ctx.env.BindPhaseState = testPhaseState(&ctx.env, f)
	ctx.env.cfgVals = ctx.cfgVals
}

func testBindBuildRuntimeBudget(ctx *BuildContext, budget *buildruntime.Budget, goCtx context.Context) error {
	if ctx == nil {
		return &BuildScriptError{Op: "Budget", Err: context.Canceled}
	}
	if budget == nil || budget.Jobs < 1 {
		return context.Canceled
	}
	snapshot := *budget
	ctx.env.buildRuntime = &snapshot
	ctx.env.buildContext = goCtx
	return nil
}

func testBindBuildGlobalFlags(ctx *BuildContext, cflags, cxxflags, ldflags, links []string) {
	BindBuildContextSyncFlags(ctx, [4][]string{cflags, cxxflags, ldflags, links})
}

func TestConfigCallbacksUseDeclaringRecipe(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "options.json"), []byte("yes"), 0644); err != nil {
		t.Fatal(err)
	}
	pkg := NewPackage().setName("//sub")
	check := func(ctx *ConfigContext) bool {
		data, err := os.ReadFile("options.json")
		return err == nil && string(data) == "yes" && ctx.RecipeDir() == dir
	}
	inWhen := false
	pkg.OnConfig(func(c *ConfigContext) {
		c.Option("gate").SetDefault(true)
		c.Option("enabled").SetDefault(true).SetShowIf(Enabled("gate"))
		c.When(Enabled("enabled"), func(c *ConfigContext) {
			inWhen = check(c)
			c.AddGlobalCFlags("-DENABLED=1")
		})
		c.RejectIf(All(Enabled("enabled"), Not(Enabled("gate"))), "enabled requires gate")
	})
	res, err := BindEvalConfig(pkg, "//sub", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !inWhen {
		t.Error("When callback did not run in declaring recipeDir")
	}
	flags, err := BindEvalGlobalFlagRules(res.FlagRules, nil, res.Options)
	if err != nil || len(flags.CFlags) != 1 || flags.CFlags[0] != "-DENABLED=1" {
		t.Errorf("FlagRules eval = (%+v, %v), want [-DENABLED=1]", flags, err)
	}
	showCond, showOK := res.Options["enabled"].ShowIf()
	if !showOK {
		t.Fatal("ShowIf should report ok=true")
	}
	if condRes, err := BindCondition(showCond, nil, res.Options); err != nil || !condRes.Matched {
		t.Errorf("ShowIf: matched=%t err=%v", condRes.Matched, err)
	}
	if len(res.RejectRules) != 1 || res.RejectRules[0].Reason != "enabled requires gate" {
		t.Errorf("RejectRules = %+v, want 1 rule", res.RejectRules)
	}
}

func TestBindEvalConfigDoesNotMutatePackage(t *testing.T) {
	pkg := NewPackage().setName("//chip")
	pkg.OnConfig(func(ctx *ConfigContext) {
		ctx.SetChipProfile(ChipProfile{Name: "py32", PreferredToolchain: "arm-none-eabi", TargetOS: "none"})
		ctx.SetDefaultVisibilityHidden()
		ctx.AddGlobalCFlags("-mthumb")
		ctx.Option("mode").SetDefault("fast")
		ctx.RequireUnit("boot")
		ctx.When(Eq("mode", "fast"), func(ctx *ConfigContext) {
			ctx.RequireUnit("dsp")
		})
	})

	res, err := BindEvalConfig(pkg, "//chip", t.TempDir())
	if err != nil {
		t.Fatalf("BindEvalConfig: %v", err)
	}
	if !res.HasChipProfile || res.ChipProfile.Name != "py32" {
		t.Fatalf("ChipProfile = %+v, has=%v", res.ChipProfile, res.HasChipProfile)
	}
	if !res.DefaultVisibilityHidden {
		t.Fatalf("unexpected visibility: %+v", res)
	}
	if len(res.Flags.CFlags) != 1 || res.Flags.CFlags[0] != "-mthumb" {
		t.Fatalf("Flags = %+v", res.Flags)
	}
	if res.Options["mode"] == nil {
		t.Fatal("missing declared option")
	}
	if len(res.UnitRequires) != 2 {
		t.Fatalf("UnitRequires = %+v, want 2 entries", res.UnitRequires)
	}
	if err := BindValidateConfigConditions(res.Options, res.RejectRules, res.UnitRequires...); err != nil {
		t.Fatalf("BindValidateConfigConditions: %v", err)
	}
}

func TestConfigContextWhenForbidsTopLevelDeclarations(t *testing.T) {
	for _, tc := range []struct {
		op   string
		call func(*ConfigContext)
	}{
		{"SetChipProfile", func(ctx *ConfigContext) { ctx.SetChipProfile(ChipProfile{Name: "late"}) }},
		{"SetHostPackage", func(ctx *ConfigContext) { ctx.SetHostPackage(true) }},
		{"SetCompilerIndependent", func(ctx *ConfigContext) { ctx.SetCompilerIndependent(true) }},
		{"KConfig", func(ctx *ConfigContext) { ctx.KConfig("linux") }},
		{"Option", func(ctx *ConfigContext) { ctx.Option("late") }},
		{"GlobalOption", func(ctx *ConfigContext) { ctx.GlobalOption("late") }},
		{"ToolchainOption", func(ctx *ConfigContext) { ctx.ToolchainOption() }},
	} {
		t.Run(tc.op, func(t *testing.T) {
			pkg := NewPackage().setName("//app")
			pkg.OnConfig(func(ctx *ConfigContext) {
				ctx.Option("sel").SetDefault(true)
				ctx.When(Enabled("sel"), tc.call)
			})
			_, err := BindEvalConfig(pkg, "//app", t.TempDir())
			if err == nil || !strings.Contains(err.Error(), "cannot call "+tc.op+" inside When") {
				t.Fatalf("expected When %s error, got %v", tc.op, err)
			}
		})
	}
}

func TestBindEvalBuildPassesCallerTargetToTargetOutput(t *testing.T) {
	pkg := NewPackage().setName("//app")
	pkg.OnBuild(func(ctx *BuildContext) {
		pack := ctx.Target("pack").SetKind(TargetVoid)
		pack.UseTargetOutput("@boot://boot:boot", "bin")
		verify := ctx.Target("verify").SetKind(TargetVoid)
		verify.UseOptionalTargetOutput("@boot://boot:boot", "bin")
	})

	var callers []string
	res, err := BindEvalBuild(BindBuildInput{
		WorkDir: t.TempDir(),
		Facts:   testBuildFacts(pkg, "//app", t.TempDir(), t.TempDir()),
		Callbacks: BindBuildCallbacks{
			TargetOutput: func(_ *BuildContext, caller *Target, ref, name string) (string, error) {
				if caller == nil {
					callers = append(callers, "<nil>")
				} else {
					callers = append(callers, caller.Name())
				}
				return "/out/boot.bin", nil
			},
		},
	})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	if len(callers) != 2 || callers[0] != "pack" || callers[1] != "verify" {
		t.Fatalf("callers = %v, want [pack verify]", callers)
	}
	if res.Targets["pack"] == nil || res.Targets["verify"] == nil {
		t.Fatal("missing snapshotted targets")
	}
}

func TestBuildContextAndTargetsFreezeAfterOnBuild(t *testing.T) {
	pkg := NewPackage().setName("strictpkg")
	var capturedCtx *BuildContext
	var capturedTarget *Target
	pkg.OnBuild(func(ctx *BuildContext) {
		capturedCtx = ctx
		capturedTarget = ctx.Target("app").SetKind(TargetBinary).AddFiles("main.c")
	})

	dir := t.TempDir()
	res, err := BindEvalBuild(BindBuildInput{
		WorkDir: dir,
		Facts:   testBuildFacts(pkg, "strictpkg", dir, dir),
	})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}

	if got := capturedCtx.PackageName(); got != "strictpkg" {
		t.Fatalf("PackageName = %q", got)
	}
	if got := capturedTarget.Name(); got != "app" {
		t.Fatalf("Target.Name = %q", got)
	}

	for _, tc := range []struct {
		op string
		fn func()
	}{
		{"Target", func() { capturedCtx.Target("late") }},
		{"Target", func() { res.Ctx.Target("late") }},
		{"SetDefaultFlags", func() { capturedCtx.SetDefaultFlags([]string{"-O2"}, nil, nil) }},
		{"Warn", func() { capturedCtx.Warn("late warning") }},
		{"SetCMakeBuildDir", func() { capturedCtx.SetCMakeBuildDir("cm") }},
		{"SetStagingDir", func() { capturedCtx.SetStagingDir("stage") }},
		{"SetCMakeBuildType", func() { capturedCtx.SetCMakeBuildType("Release") }},
		{"GenerateConfigHeader", func() { capturedCtx.GenerateConfigHeader("//dep") }},
		{"GenerateConfigDefines", func() { capturedCtx.GenerateConfigDefines("//dep") }},
		{"WriteBuildFile", func() { capturedCtx.WriteBuildFile("late.h", "x") }},
		{"GenerateFile", func() { capturedCtx.GenerateFile("late.c", func() ([]byte, error) { return nil, nil }) }},
		{"AddInstalls", func() { capturedCtx.AddInstalls("a", "bin/a") }},
		{"SetInstallFilter", func() { capturedCtx.SetInstallFilter(nil) }},
		{"SetKind", func() { capturedTarget.SetKind(TargetStatic) }},
		{"Add*", func() { capturedTarget.AddFiles("late.c") }},
		{"Add*", func() { capturedTarget.AddCFlags("-Wall") }},
		{"Remove*", func() { capturedTarget.RemoveCFlags("-Wall") }},
		{"AddDeps", func() { capturedTarget.AddDeps("//dep:lib") }},
		{"SetInstallDir", func() { capturedTarget.SetInstallDir("bin") }},
		{"SetInstall", func() { capturedTarget.SetInstall(false) }},
		{"SetBuildFunc", func() { capturedTarget.SetBuildFunc(func(*ActionContext) error { return nil }) }},
		{"SetMeta", func() { capturedTarget.SetMeta("k", "v") }},
		{"AddActionInput", func() { capturedTarget.AddActionInput("k", "v") }},
		{"AddNamedOutput", func() { capturedTarget.AddNamedOutput("extra", "out.bin") }},
	} {
		t.Run(tc.op, func(t *testing.T) {
			expectBuildScriptError(t, tc.fn, tc.op)
		})
	}
}

func TestAllScriptPhasesPreferRecipeDirAsCWD(t *testing.T) {
	recipeDir := t.TempDir()
	upstreamSrc := t.TempDir()
	buildDir := t.TempDir()

	seen := map[string]string{}
	record := func(phase string) {
		wd, err := os.Getwd()
		if err != nil {
			t.Fatalf("%s Getwd: %v", phase, err)
		}
		seen[phase] = wd
	}

	pkg := BindNewTestPackage("//ext", recipeDir)
	pkg.OnConfig(func(*ConfigContext) { record("config") })
	pkg.OnConfigureDeps(func(*DepConfigContext) { record("configureDeps") })
	pkg.OnBuild(func(*BuildContext) { record("build") })
	pkg.OnClean(func(*CleanContext) { record("clean") })

	if _, err := BindEvalConfig(pkg, "//ext", ""); err != nil {
		t.Fatalf("BindEvalConfig: %v", err)
	}
	if _, err := BindEvalConfigureDeps(BindConfigureDepsInput{
		Facts: BindPhaseFacts{
			Phase:      BindPhaseConfigureDeps,
			Name:       "//ext",
			Package:    pkg,
			Dirs:       PkgDirs{SourceDir: upstreamSrc},
			SrcCodeDir: upstreamSrc,
		},
	}); err != nil {
		t.Fatalf("BindEvalConfigureDeps: %v", err)
	}
	buildFacts := testBuildFacts(pkg, "//ext", upstreamSrc, buildDir)
	buildFacts.SrcCodeDir = upstreamSrc
	if _, err := BindEvalBuild(BindBuildInput{WorkDir: upstreamSrc, Facts: buildFacts}); err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	cleanFacts := buildFacts
	cleanFacts.Phase = BindPhaseClean
	if err := BindEvalClean(BindLifecycleInput{WorkDir: upstreamSrc, Facts: cleanFacts}); err != nil {
		t.Fatalf("BindEvalClean: %v", err)
	}

	wantInfo, err := os.Stat(recipeDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"config", "configureDeps", "build", "clean"} {
		gotInfo, statErr := os.Stat(seen[phase])
		if statErr != nil || !os.SameFile(gotInfo, wantInfo) {
			t.Errorf("%s cwd = %q, want RecipeDir %q", phase, seen[phase], recipeDir)
		}
	}
}

func TestBindEvalConfigureDepsLiveSetDefaultOverlay(t *testing.T) {
	recipeDir := t.TempDir()
	pkg := BindNewTestPackage("//app", recipeDir)

	var beforeFeature, beforeExplicit, afterFeature, afterExplicit bool
	pkg.OnConfigureDeps(func(ctx *DepConfigContext) {
		beforeFeature = ctx.Bool("//dep:feature")
		beforeExplicit = ctx.Bool("//dep:explicit_off")

		ctx.SetDefault("//dep", "feature", true)
		ctx.SetDefault("//dep", "explicit_off", true)

		afterFeature = ctx.Bool("//dep:feature")
		afterExplicit = ctx.Bool("//dep:explicit_off")
	})

	defs, err := BindEvalConfigureDeps(BindConfigureDepsInput{
		Facts: BindPhaseFacts{
			Phase:   BindPhaseConfigureDeps,
			Name:    "//app",
			Package: pkg,
			Dirs:    PkgDirs{SourceDir: recipeDir},
		},
		Lookup: func(depPkg, optName string) (any, *Option, error) {
			if depPkg != "//dep" {
				return nil, nil, nil
			}
			switch optName {
			case "feature", "explicit_off":
				return false, (&Option{name: optName}).SetType(OptionBool).SetDefault(false), nil
			default:
				return nil, nil, nil
			}
		},
		OptionExplicit: func(depPkg, option string) (bool, error) {
			return depPkg == "//dep" && option == "explicit_off", nil
		},
	})
	if err != nil {
		t.Fatalf("BindEvalConfigureDeps: %v", err)
	}
	if len(defs) != 2 {
		t.Fatalf("defs = %+v, want 2 defaults", defs)
	}
	if beforeFeature || beforeExplicit {
		t.Fatalf("before SetDefault = (%v, %v), want (false, false)", beforeFeature, beforeExplicit)
	}
	if !afterFeature {
		t.Fatal("ctx.Bool(//dep:feature) after SetDefault = false, want true when OptionExplicit is false")
	}
	if afterExplicit {
		t.Fatal("ctx.Bool(//dep:explicit_off) after SetDefault = true, want false when OptionExplicit is true")
	}
}
