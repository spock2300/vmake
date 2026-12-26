package api

import (
	"slices"
	"strings"
	"testing"
)

func TestBuiltInOptionsIsolatedAcrossMergesAndScripts(t *testing.T) {
	original := BuiltInGlobalOptions
	defer func() { BuiltInGlobalOptions = original }()
	BuiltInGlobalOptions = BindCloneOptions(original)
	BuiltInGlobalOptions[OptimizationOptionName].SetDefault("3")
	delete(BuiltInGlobalOptions, DebugInfoOptionName)
	tools := []string{"host", "arm"}
	globals, err := MergeGlobalOptions(nil, tools)
	if err != nil {
		t.Fatal(err)
	}
	if globals[OptimizationOptionName].Default() != "0" || globals[DebugInfoOptionName] == nil {
		t.Errorf("merge used modified export: optimization=%v debug_info=%v", globals[OptimizationOptionName].Default(), globals[DebugInfoOptionName])
	}
	globals[AssertionsOptionName].Values()[0] = "invalid"
	globals[ToolchainOptionName].Values()[0] = "invalid"
	next, err := MergeGlobalOptions(nil, tools)
	if err != nil {
		t.Fatal(err)
	}
	if got := next[AssertionsOptionName].Values()[0]; got != "on" {
		t.Errorf("next merge inherited %q", got)
	}
	if got := next[ToolchainOptionName].Default(); got != "host" {
		t.Errorf("next merge inherited toolchain %q", got)
	}
	if _, exposed := YaegiSymbols()["BuiltInGlobalOptions"]; exposed {
		t.Fatal("BuiltInGlobalOptions must not be exposed in YaegiSymbols()")
	}
	clone1 := BindCloneOptions(builtInGlobalOptions)
	clone1[OptimizationOptionName].SetDefault("2")
	clone2 := BindCloneOptions(builtInGlobalOptions)
	if got := clone2[OptimizationOptionName].Default(); got != "0" {
		t.Errorf("next clone inherited %q", got)
	}
}

func TestConfigRulesIsolatedAcrossUnits(t *testing.T) {
	pkg := NewPackage().setName("//app")
	pkg.OnConfig(func(c *ConfigContext) {
		c.Option("level").SetDefault("low").SetValues("low", "high")
		c.When(Eq("level", "low"), func(ctx *ConfigContext) {
			ctx.AddGlobalCFlags("-DLOW")
		})
		c.When(Eq("level", "high"), func(ctx *ConfigContext) {
			ctx.AddGlobalCFlags("-DHIGH")
			ctx.SetDefaultVisibilityHidden()
		})
	})
	cfg, err := BindEvalConfig(pkg, "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	unitLowFlags, err := BindEvalGlobalFlagRules(cfg.FlagRules, nil, cfg.Options)
	if err != nil {
		t.Fatal(err)
	}
	unitLowVis, err := BindEvalVisibilityRules(cfg.VisibilityRules, nil, cfg.Options)
	if err != nil {
		t.Fatal(err)
	}
	unitLowFlags.CFlags[0] = "-DMUTATED"

	unitHighFlags, err := BindEvalGlobalFlagRules(cfg.FlagRules, map[string]any{"level": "high"}, cfg.Options)
	if err != nil {
		t.Fatal(err)
	}
	unitHighVis, err := BindEvalVisibilityRules(cfg.VisibilityRules, map[string]any{"level": "high"}, cfg.Options)
	if err != nil {
		t.Fatal(err)
	}

	againLowFlags, err := BindEvalGlobalFlagRules(cfg.FlagRules, nil, cfg.Options)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(againLowFlags.CFlags, []string{"-DLOW"}) || unitLowVis {
		t.Fatalf("low unit = flags %v vis %v, want [-DLOW] false", againLowFlags.CFlags, unitLowVis)
	}
	if !slices.Equal(unitHighFlags.CFlags, []string{"-DHIGH"}) || !unitHighVis {
		t.Fatalf("high unit = flags %v vis %v, want [-DHIGH] true", unitHighFlags.CFlags, unitHighVis)
	}
}

func TestBuildCannotChangeCapturedDeclarations(t *testing.T) {
	pkg := NewPackage().setName("//app")
	dir := t.TempDir()
	var levelOpt *Option
	var entry *KConfigEntry
	patches := map[string]string{"LOG": "y"}
	pkg.OnConfig(func(c *ConfigContext) {
		levelOpt = c.Option("level").SetDefault("low").SetValues("low", "high")
		entry = c.KConfig("app").AddPreset("tiny").SetKConfigPatches(patches)
	})
	pkg.OnBuild(func(ctx *BuildContext) {
		levelOpt.SetDefault("high").Values()[0] = "other"
		entry.SetDefaultPreset("full")
		patches["LOG"] = "n"
	})
	cfg, err := BindEvalConfig(pkg, "", dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = BindEvalBuild(BindBuildInput{Facts: testBuildFacts(pkg, "//app", dir, t.TempDir()), Options: cfg.Options})
	if err != nil {
		t.Fatal(err)
	}
	if opt := cfg.Options["level"]; opt == nil || opt.Default() != "low" || opt.Values()[0] != "low" {
		t.Errorf("captured declaration changed shared option: %v", opt)
	}
	spec := BindKConfigSpec(cfg.KConfigs[0])
	if spec.DefaultPreset != "" || len(spec.Presets) != 1 || spec.Presets[0] != "tiny" || spec.Patches["LOG"] != "y" {
		t.Errorf("captured KConfig modified shared defaults: %+v", spec)
	}
}

func TestRuntimeAccessorsCannotMutateSharedOptions(t *testing.T) {
	dir := t.TempDir()
	pkg := NewPackage().setName("//app")
	pkg.OnConfig(func(ctx *ConfigContext) {
		ctx.Option("level").SetDefault("low")
	})
	cfg, err := BindEvalConfig(pkg, "", dir)
	if err != nil {
		t.Fatal(err)
	}
	pkg.OnBuild(func(ctx *BuildContext) {
		opts, _ := BindBuildContextConfig(ctx)
		opts["level"].SetDefault("high")
		opts["board"].SetType(OptionBool)
	})
	board := NewConfigContext("//").GlobalOption("board").SetDefault("sim")
	_, err = BindEvalBuild(BindBuildInput{
		Facts:          testBuildFacts(pkg, "//app", dir, t.TempDir()),
		Options:        cfg.Options,
		VisibleGlobals: map[string]*Option{"board": board},
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Options["level"].Default() != "low" || board.Type() != OptionString {
		t.Errorf("OnBuild changed shared level=%v board=%v", cfg.Options["level"].Default(), board.Type())
	}
	pkg.OnConfigureDeps(func(ctx *DepConfigContext) {
		ctx.mergeGlobals(map[string]*Option{"board": board}, nil)
	})
	_, err = BindEvalConfigureDeps(BindConfigureDepsInput{
		Facts:   BindPhaseFacts{Phase: BindPhaseConfigureDeps, Package: pkg, Dirs: PkgDirs{SourceDir: dir}, Platform: Platform{OS: "none"}},
		Options: cfg.Options,
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Options["board"] != nil {
		t.Error("OnConfigureDeps added a global to the shared declarations")
	}
}

func TestShowIfConditionIsolation(t *testing.T) {
	c := NewConfigContext("//app")
	c.Option("gate").SetDefault(true)
	opt := c.Option("mode").SetDefault("fast").SetShowIf(Enabled("gate"))
	cloned := BindCloneOption(opt)
	values := map[string]any{"gate": false}
	cond, ok := cloned.ShowIf()
	if !ok {
		t.Fatal("ShowIf should report ok=true")
	}
	res, err := BindCondition(cond, values, BindConfigOptions(c))
	if err != nil || res.Matched || opt.Default() != "fast" {
		t.Fatalf("matched=%t err=%v default=%v", res.Matched, err, opt.Default())
	}
}

func TestOptionDeclarationLockedInWhen(t *testing.T) {
	pkg := NewPackage().setName("//app")
	pkg.OnConfig(func(ctx *ConfigContext) {
		ctx.Option("enabled").SetDefault(true)
		ctx.When(Enabled("enabled"), func(ctx *ConfigContext) {
			ctx.Option("late").SetDefault(true)
		})
	})
	_, cfgErr := BindEvalConfig(pkg, "//app", t.TempDir())
	if cfgErr == nil || !strings.Contains(cfgErr.Error(), "cannot call Option inside When") {
		t.Errorf("When accepted late declaration: %v", cfgErr)
	}
}
