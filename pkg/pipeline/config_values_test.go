package pipeline

import (
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

func TestDisplayPackageValuesProjection(t *testing.T) {
	node := localNode("app")
	options := api.NewConfigContext("app")
	options.GlobalOption("board").SetType(api.OptionChoice).SetDefault("evb").SetValues("evb", "custom")
	options.Option("count").SetType(api.OptionInt).SetDefault(3)
	options.Option("label").SetType(api.OptionString).SetDefault("default")
	allOptions := map[string]map[string]*api.Option{"app": api.BindConfigOptions(options)}

	cfg := emptyConfig()
	cfg.Global.Options = map[string]any{"board": "custom"}
	config.SetEntry(cfg, "app", &config.EntryConfig{Options: map[string]any{
		"label": "explicit",
		"board": "evb",
	}})
	ctx := &RuntimeContext{Config: cfg, DepGraph: &resolver.Graph{Packages: map[string]*resolver.PackageNode{"app": node}}, staticFacts: &staticPackageFacts{options: allOptions}}
	globalOptions, err := api.MergeGlobalOptions(allOptions, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx.facts().globalOptions = globalOptions
	ctx.derivedOptions = map[string]map[string]any{"app": {"derived": "yes"}}

	values := ctx.Values().Export("app", ProjectGlobalValues(ctx))
	for name, want := range map[string]any{
		"count": 3,
		"label": "explicit",
		"board": "custom",
	} {
		if got := values[name]; got != want {
			t.Errorf("%s = %#v, want %#v", name, got, want)
		}
	}
	for _, name := range []string{api.TargetOSOptionName, api.TargetTripleOptionName, "derived", api.OptimizationOptionName, api.DebugInfoOptionName, api.AssertionsOptionName} {
		if _, exists := values[name]; exists {
			t.Errorf("display projection included non-declared %s", name)
		}
	}
}

func TestApplyGlobalValuesUsesChipTargetDefaults(t *testing.T) {
	ctx := &RuntimeContext{Config: emptyConfig(), staticFacts: &staticPackageFacts{pkgChipProfiles: map[string]api.ChipProfile{"//chip": {Name: "chip", TargetOS: "none", TargetTriple: "arm-none-eabi"}}}}
	values := evaluateForPackages(ctx, nil).ApplyGlobalValues()
	if got := values[api.TargetOSOptionName]; got != "none" {
		t.Errorf("target_os = %v, want none", got)
	}
	if got := values[api.TargetTripleOptionName]; got != "arm-none-eabi" {
		t.Errorf("target_triple = %v, want arm-none-eabi", got)
	}
}

func TestWhenSeesResolvedValues(t *testing.T) {
	root := t.TempDir()
	r := resolver.NewResolver(nil, root)
	r.Graph().Order = []string{"//app"}
	node := resolver.NewPackageNode("//app", "//", "app", resolver.SourceKindLocal,
		buildscript.NewSource("//app", filepath.Join(root, "build.go"), root, false),
		api.BindNewTestPackage("//app", ""))
	r.Graph().Packages["//app"] = node

	cfg := emptyConfig()
	wantTC := ResolveToolchainName(cfg, "", "")
	node.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetChipProfile(api.ChipProfile{Name: "chip", TargetOS: "none", TargetTriple: "arm-none-eabi"})
		ctx.GlobalOption(api.TargetOSOptionName).SetType(api.OptionString)
		ctx.GlobalOption(api.TargetTripleOptionName).SetType(api.OptionString)
		ctx.When(api.Eq(api.OptimizationOptionName, "0"), func(ctx *api.ConfigContext) {
			ctx.AddGlobalCFlags("-DSEEN_OPT=0")
		})
		ctx.When(api.Eq(api.ToolchainOptionName, wantTC), func(ctx *api.ConfigContext) {
			ctx.AddGlobalCFlags("-DSEEN_TC=1")
		})
		ctx.When(api.Eq(api.TargetOSOptionName, "none"), func(ctx *api.ConfigContext) {
			ctx.AddGlobalCFlags("-DSEEN_OS=none")
		})
		ctx.When(api.Eq(api.TargetTripleOptionName, "arm-none-eabi"), func(ctx *api.ConfigContext) {
			ctx.AddGlobalCFlags("-DSEEN_TRIPLE=arm-none-eabi")
		})
	})

	ctx := &RuntimeContext{
		Resolver: r,
		DepGraph: r.Graph(),
		Config:   cfg,
	}
	if err := ApplyConfigured(ctx); err != nil {
		t.Fatal(err)
	}
	gotFlags := ctx.ruleGlobalFlags["//app"].CFlags
	for _, want := range []string{"-DSEEN_OPT=0", "-DSEEN_TC=1", "-DSEEN_OS=none", "-DSEEN_TRIPLE=arm-none-eabi"} {
		if !contains(gotFlags, want) {
			t.Errorf("When rule global CFlags = %v, missing %q", gotFlags, want)
		}
	}
}
