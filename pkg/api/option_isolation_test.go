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
	script := YaegiSymbols()["BuiltInGlobalOptions"].Interface().(map[string]*Option)
	script[OptimizationOptionName].SetDefault("2")
	other := YaegiSymbols()["BuiltInGlobalOptions"].Interface().(map[string]*Option)
	if got := other[OptimizationOptionName].Default(); got != "0" {
		t.Errorf("next interpreter inherited %q", got)
	}
}

func TestApplyOptionsIsolatedAcrossUnits(t *testing.T) {
	pkg := NewPackage().SetName("//app")
	var seen []string
	pkg.OnConfig(func(c *ConfigContext) {
		c.Option("level").SetDefault("low").SetValues("low", "high").SetOnApply(func(ctx *ConfigContext, val any) {
			seen = append(seen, val.(string))
			ctx.GetOptions()["level"].SetDefault("high").Values()[0] = "other"
			ctx.GetOptions()["board"].SetType(OptionBool)
		})
	})
	cfg, err := BindEvalConfig(pkg, "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	board := NewConfigContext("//").GlobalOption("board").SetDefault("sim")
	for range 2 {
		_, err := BindEvalApply(BindApplyInput{Package: pkg, Options: cfg.Options, VisibleGlobals: map[string]*Option{"board": board}})
		if err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(seen, []string{"low", "low"}) || cfg.Options["level"].Values()[0] != "low" || board.Type() != OptionString {
		t.Fatalf("unit defaults = %v, choices = %v, global type = %v", seen, cfg.Options["level"].Values(), board.Type())
	}
}

func TestBuildCannotChangeCapturedDeclarations(t *testing.T) {
	pkg := NewPackage().SetName("//app")
	dir := t.TempDir()
	var declarations map[string]*Option
	var entry *KConfigEntry
	tree := NewKConfigTree()
	item := tree.AddConfig("LOG").SetDefault("y")
	pkg.OnConfig(func(c *ConfigContext) {
		c.Option("level").SetDefault("low").SetValues("low", "high")
		declarations = c.GetOptions()
		entry = c.KConfig("app").AddPreset("tiny").SetTree(tree).SetKConfigPatches(map[string]string{"LOG": "y"})
	})
	pkg.OnBuild(func(ctx *BuildContext) {
		declarations["level"].SetDefault("high").Values()[0] = "other"
		delete(declarations, "level")
		entry.SelectPreset("full").Presets()[0] = "full"
		entry.Patches()["LOG"] = "n"
		item.SetDefault("n")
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
	k := cfg.KConfigs[0]
	if k.SelectedPreset() != "" || k.Presets()[0] != "tiny" || k.Patches()["LOG"] != "y" || BindKConfigHooks(k).Tree.Root().Children()[0].Default() != "y" {
		t.Errorf("captured KConfig modified shared defaults: %v %v %v", k.SelectedPreset(), k.Presets(), k.Patches())
	}
}

func TestRuntimeAccessorsCannotMutateSharedOptions(t *testing.T) {
	dir := t.TempDir()
	pkg := NewPackage().SetName("//app")
	pkg.OnConfig(func(ctx *ConfigContext) {
		ctx.Option("level").SetDefault("low")
	})
	cfg, err := BindEvalConfig(pkg, "", dir)
	if err != nil {
		t.Fatal(err)
	}
	pkg.OnBuild(func(ctx *BuildContext) {
		view := NewConfigContext("//app")
		view.ConfigAccessor = ctx.ConfigAccessor
		view.GetOptions()["level"].SetDefault("high")
		view.GetOptions()["board"].SetType(OptionBool)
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
		ctx.MergeGlobals(map[string]*Option{"board": board}, nil)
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

func TestShowIfDoesNotMutateInput(t *testing.T) {
	c := NewConfigContext("//app")
	opt := c.Option("mode").SetDefault("fast").SetShowIf(func(ctx *ConfigContext) bool {
		ctx.SetConfigValue("mode", "slow")
		ctx.GetOptions()["mode"].SetDefault("slow")
		delete(ctx.GetOptions(), "mode")
		return ctx.String("mode") == "slow"
	})
	values := map[string]any{"mode": "fast"}
	visible, err := BindEvalShowIf("//app", opt, values, c.GetOptions())
	if err != nil || !visible || values["mode"] != "fast" || opt.Default() != "fast" || c.GetOptions()["mode"] == nil {
		t.Fatalf("visible=%t err=%v values=%v default=%v options=%v", visible, err, values, opt.Default(), c.GetOptions())
	}
}

func TestOptionDeclarationLockedInApplyAndShowIf(t *testing.T) {
	pkg := NewPackage().SetName("//app")
	opt := NewConfigContext("//app").Option("enabled").SetDefault(true)
	opt.SetOnApply(func(ctx *ConfigContext, _ any) {
		ctx.Option("late").SetDefault(true)
	}).SetShowIf(func(ctx *ConfigContext) bool {
		ctx.GlobalOption("late").SetDefault(true)
		return true
	})
	opts := map[string]*Option{"enabled": opt}
	_, applyErr := BindEvalApply(BindApplyInput{Package: pkg, Options: opts})
	_, showErr := BindEvalShowIf("//app", opt, nil, opts)
	for phase, err := range map[string]error{"OnApply": applyErr, "ShowIf": showErr} {
		if err == nil || !strings.Contains(err.Error(), "declare options in OnConfig") {
			t.Errorf("%s accepted late declaration: %v", phase, err)
		}
	}
}
