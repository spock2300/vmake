package api

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/pkg/toolchain"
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

func testBindInstallRuntime(ctx *InstallContext, f BindPhaseFacts) {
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

func testBindBuildToolchain(ctx *BuildContext, tc *toolchain.Toolchain) {
	ctx.env.tc = tc
}

func testBindBuildDirs(ctx *BuildContext, dirs PkgDirs, srcCodeDir string) {
	ctx.env.dirs = dirs
	if srcCodeDir != "" {
		ctx.env.srcCodeDir = srcCodeDir
	}
}

func TestOptionCallbacksUseDeclaringRecipe(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "options.json"), []byte("yes"), 0644); err != nil {
		t.Fatal(err)
	}
	pkg := NewPackage().SetName("//sub")
	check := func(ctx *ConfigContext) bool {
		data, err := os.ReadFile("options.json")
		return err == nil && string(data) == "yes" && ctx.RecipeDir() == dir
	}
	applied := false
	pkg.OnConfig(func(c *ConfigContext) {
		c.Option("enabled").SetDefault(true).SetShowIf(check).SetOnApply(func(c *ConfigContext, _ any) { applied = check(c) })
	})
	res, err := BindEvalConfig(pkg, "//sub", dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := BindEvalApply(BindApplyInput{Package: pkg, Options: res.Options}); err != nil || !applied {
		t.Errorf("OnApply: applied=%t err=%v", applied, err)
	}
	if visible, err := BindEvalShowIf("//sub", res.Options["enabled"], nil, res.Options); err != nil || !visible {
		t.Errorf("ShowIf: visible=%t err=%v", visible, err)
	}
}

func TestBindEvalConfigDoesNotMutatePackage(t *testing.T) {
	pkg := NewPackage().SetName("//chip")
	pkg.OnConfig(func(ctx *ConfigContext) {
		ctx.SetChipProfile(ChipProfile{Name: "py32", PreferredToolchain: "arm-none-eabi", TargetOS: "none"})
		ctx.SetDefaultVisibilityHidden()
		ctx.SetProvidedLinkerScript("flash.ld")
		ctx.AddGlobalCFlags("-mthumb")
		ctx.Option("mode").SetDefault("fast")
	})

	res, err := BindEvalConfig(pkg, "//chip", t.TempDir())
	if err != nil {
		t.Fatalf("BindEvalConfig: %v", err)
	}
	if !res.HasChipProfile || res.ChipProfile.Name != "py32" {
		t.Fatalf("ChipProfile = %+v, has=%v", res.ChipProfile, res.HasChipProfile)
	}
	if !res.DefaultVisibilityHidden || res.ProvidedLinkerScript != "flash.ld" {
		t.Fatalf("unexpected visibility/linker: %+v", res)
	}
	if len(res.Flags.CFlags) != 1 || res.Flags.CFlags[0] != "-mthumb" {
		t.Fatalf("Flags = %+v", res.Flags)
	}
	if res.Options["mode"] == nil {
		t.Fatal("missing declared option")
	}
}

func TestBindEvalApplyForbidsChipAndHostMutation(t *testing.T) {
	t.Run("SetChipProfile rejected in OnApply", func(t *testing.T) {
		pkg := NewPackage().SetName("//app")
		opt := NewConfigContext("//app").Option("sel").SetDefault(true)
		opt.SetOnApply(func(ctx *ConfigContext, _ any) {
			ctx.SetChipProfile(ChipProfile{Name: "late"})
		})
		_, err := BindEvalApply(BindApplyInput{
			Package: pkg,
			Name:    "//app",
			Options: map[string]*Option{"sel": opt},
			Values:  map[string]any{"sel": true},
		})
		if err == nil || !strings.Contains(err.Error(), "cannot call SetChipProfile inside OnApply") {
			t.Fatalf("expected OnApply SetChipProfile error, got %v", err)
		}
	})

	t.Run("SetHostPackage rejected in OnApply", func(t *testing.T) {
		pkg := NewPackage().SetName("//tool")
		opt := NewConfigContext("//tool").Option("sel").SetDefault(true)
		opt.SetOnApply(func(ctx *ConfigContext, _ any) {
			ctx.SetHostPackage(true)
		})
		_, err := BindEvalApply(BindApplyInput{
			Package: pkg,
			Name:    "//tool",
			Options: map[string]*Option{"sel": opt},
			Values:  map[string]any{"sel": true},
		})
		if err == nil || !strings.Contains(err.Error(), "cannot call SetHostPackage inside OnApply") {
			t.Fatalf("expected OnApply SetHostPackage error, got %v", err)
		}
	})
}

func TestBindEvalBuildPassesCallerTargetToTargetOutput(t *testing.T) {
	pkg := NewPackage().SetName("//app")
	pkg.OnBuild(func(ctx *BuildContext) {
		pack := ctx.Target("pack").SetKind(TargetVoid)
		pack.UseTargetOutput("@boot://boot:boot", "bin")
		_ = ctx.TargetOutput("@boot://boot:boot", "bin")
	})

	var callers []string
	res, err := BindEvalBuild(BindBuildInput{
		WorkDir: t.TempDir(),
		Facts:   testBuildFacts(pkg, "//app", t.TempDir(), t.TempDir()),
		Callbacks: BindBuildCallbacks{
			DepOutput:   func(*BuildContext, string) string { return "" },
			DepBuildDir: func(*BuildContext, string) string { return "" },
			DepSrcDir:   func(string) string { return "" },
			TargetOutput: func(_ *BuildContext, caller *Target, ref, name string) (string, error) {
				if caller == nil {
					callers = append(callers, "<ctx>")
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
	if len(callers) != 2 || callers[0] != "pack" || callers[1] != "<ctx>" {
		t.Fatalf("callers = %v, want [pack <ctx>]", callers)
	}
	if res.Targets["pack"] == nil {
		t.Fatal("missing snapshotted pack target")
	}
}

func TestBindEvalShowIfRecoversPanicAsError(t *testing.T) {
	opt := NewConfigContext("//app").Option("flag").SetDefault(false)
	opt.SetShowIf(func(ctx *ConfigContext) bool {
		panic("boom")
	})
	visible, err := BindEvalShowIf("//app", opt, nil, map[string]*Option{"flag": opt})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("BindEvalShowIf panic = (%v, %v), want error containing boom", visible, err)
	}
	opt.SetShowIf(func(ctx *ConfigContext) bool { return ctx.Bool("flag") })
	visible, err = BindEvalShowIf("//app", opt, map[string]any{"flag": true}, map[string]*Option{"flag": opt})
	if err != nil || !visible {
		t.Fatalf("BindEvalShowIf(true) = (%v, %v), want (true, nil)", visible, err)
	}
}
