package pipeline

import (
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

func TestBuildConfigEffectiveAxesAndToolchain(t *testing.T) {
	for _, test := range []struct {
		name           string
		configuredAxes map[string]any
		configuredTC   string
		toolchainName  string
		wantAxes       api.BuildAxes
		declareGlobals bool
	}{
		{name: "defaults", toolchainName: "host", wantAxes: api.BuildAxes{Optimization: "0", DebugInfo: true, Assertions: true}},
		{
			name:           "configured axes",
			configuredAxes: map[string]any{api.OptimizationOptionName: "2", api.DebugInfoOptionName: "off", api.AssertionsOptionName: "off"},
			configuredTC:   "configured",
			toolchainName:  "configured",
			wantAxes:       api.BuildAxes{Optimization: "2"},
		},
		{name: "declared global defaults", toolchainName: "host", wantAxes: api.BuildAxes{Optimization: "0", DebugInfo: true, Assertions: true}, declareGlobals: true},
		{
			name:           "declared globals with configured axes",
			configuredAxes: map[string]any{api.OptimizationOptionName: "s"},
			configuredTC:   "configured",
			toolchainName:  "configured",
			wantAxes:       api.BuildAxes{Optimization: "s", DebugInfo: true, Assertions: true},
			declareGlobals: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			node := localNode("app")
			options := api.NewConfigContext("app")
			if test.declareGlobals {
				options.GlobalOption(api.ToolchainOptionName).SetType(api.OptionChoice).SetDefault("first").SetValues("first", "host", "configured", "selected")
			}
			ctx := &RuntimeContext{Config: emptyConfig(), DepGraph: &resolver.Graph{Packages: map[string]*resolver.PackageNode{"app": node}}, staticFacts: &staticPackageFacts{options: map[string]map[string]*api.Option{"app": api.BindConfigOptions(options)}}}
			for name, value := range test.configuredAxes {
				ctx.Config.Global.Options[name] = value
			}
			ctx.Config.Global.Toolchain = test.configuredTC
			var err error
			ctx.facts().globalOptions, err = api.MergeGlobalOptions(ctx.facts().options, []string{"first", "host", "configured", "selected"})
			if err != nil {
				t.Fatal(err)
			}
			tc := testToolchain()
			tc.Name = test.toolchainName
			cfg := makeBuildConfig(evaluateForPackages(ctx, nil), tc, tc.Name)
			if cfg.Axes != test.wantAxes {
				t.Errorf("build axes = %+v, want %+v", cfg.Axes, test.wantAxes)
			}
			node.Pkg.OnBuild(func(buildCtx *api.BuildContext) {
				for name, want := range map[string]string{api.OptimizationOptionName: test.wantAxes.Optimization, api.ToolchainOptionName: test.toolchainName} {
					if got := buildCtx.String(name); got != want {
						t.Errorf("BuildContext %s = %q, want %q", name, got, want)
					}
				}
			})
			dir := t.TempDir()
			if _, err := DeclareTargets(ctx, "app", &api.PkgDirs{SourceDir: dir, BuildDir: filepath.Join(dir, "build")}, tc, cfg.GlobalValues); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestProjectGlobalValuesPreserveExplicitValues(t *testing.T) {
	options := api.NewConfigContext("app")
	options.GlobalOption("text").SetType(api.OptionString).SetDefault("default")
	options.GlobalOption("enabled").SetType(api.OptionBool).SetDefault(true)
	options.GlobalOption("count").SetType(api.OptionInt).SetDefault(7)
	options.GlobalOption("unset").SetType(api.OptionString).SetDefault("default")
	ctx := &RuntimeContext{Config: emptyConfig(), staticFacts: &staticPackageFacts{globalOptions: api.BindConfigOptions(options)}}
	ctx.Config.Global.Options = map[string]any{"text": "", "enabled": false, "count": 0, "unset": nil}
	want := map[string]any{"text": "", "enabled": false, "count": 0, "unset": "default"}
	if got := ProjectGlobalValues(ctx); !reflect.DeepEqual(got, want) {
		t.Fatalf("global values = %#v, want %#v", got, want)
	}
}

func TestProjectPlatformDefaultsAndOverrides(t *testing.T) {
	for _, test := range []struct {
		name       string
		values     map[string]any
		wantOS     string
		wantTriple string
	}{
		{name: "defaults", wantOS: "none", wantTriple: "arm-none-eabi"},
		{name: "explicit empty keeps defaults", values: map[string]any{api.TargetOSOptionName: "", api.TargetTripleOptionName: ""}, wantOS: "none", wantTriple: "arm-none-eabi"},
		{name: "explicit host keeps triple", values: map[string]any{api.TargetOSOptionName: "host", api.TargetTripleOptionName: ""}, wantOS: runtime.GOOS, wantTriple: "arm-none-eabi"},
		{name: "nil keeps defaults", values: map[string]any{api.TargetOSOptionName: nil, api.TargetTripleOptionName: nil}, wantOS: "none", wantTriple: "arm-none-eabi"},
	} {
		t.Run(test.name, func(t *testing.T) {
			node := localNode("app")
			options := api.NewConfigContext("app")
			options.GlobalOption(api.TargetOSOptionName).SetType(api.OptionString).SetDefault("none")
			options.GlobalOption(api.TargetTripleOptionName).SetType(api.OptionString).SetDefault("arm-none-eabi")
			ctx := &RuntimeContext{Config: emptyConfig(), DepGraph: &resolver.Graph{Packages: map[string]*resolver.PackageNode{"app": node}}, staticFacts: &staticPackageFacts{options: map[string]map[string]*api.Option{"app": api.BindConfigOptions(options)}, globalOptions: api.BindConfigOptions(options)}}
			ctx.Config.Global.Options = test.values
			platform, err := ProjectPlatform(ctx)
			if err != nil {
				t.Fatal(err)
			}
			want := api.Platform{OS: test.wantOS, Triple: test.wantTriple}
			if platform != want {
				t.Errorf("project platform = %+v, want %+v", platform, want)
			}
			tc := testToolchain()
			cfg := makeBuildConfig(evaluateForPackages(ctx, nil), tc, tc.Name)
			node.Pkg.OnBuild(func(buildCtx *api.BuildContext) {
				if got := buildCtx.TargetOS(); got != test.wantOS {
					t.Errorf("BuildContext.TargetOS = %q, want %q", got, test.wantOS)
				}
				if got := buildCtx.TargetTriple(); got != test.wantTriple {
					t.Errorf("BuildContext.TargetTriple = %q, want %q", got, test.wantTriple)
				}
				if got := buildCtx.String(api.TargetTripleOptionName); got != test.wantTriple {
					t.Errorf("BuildContext target triple = %q, want %q", got, test.wantTriple)
				}
			})
			dir := t.TempDir()
			if _, err := DeclareTargets(ctx, "app", &api.PkgDirs{SourceDir: dir, BuildDir: filepath.Join(dir, "build")}, tc, cfg.GlobalValues); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestResolvedGlobalValuesPreservePackageOverrides(t *testing.T) {
	node := localNode("app")
	options := api.NewConfigContext("app")
	options.GlobalOption("global").SetType(api.OptionString).SetDefault("default")
	options.Option("local").SetType(api.OptionString).SetDefault("local default")
	ctx := &RuntimeContext{Config: emptyConfig(), DepGraph: &resolver.Graph{Packages: map[string]*resolver.PackageNode{"app": node}}, staticFacts: &staticPackageFacts{options: map[string]map[string]*api.Option{"app": api.BindConfigOptions(options)}}}
	config.SetEntry(ctx.Config, "app", &config.EntryConfig{Options: map[string]any{"global": "package override"}})
	values, err := PackageConfigValues(ctx, "app", map[string]any{"global": "resolved", "local": "global default"})
	if err != nil {
		t.Fatal(err)
	}
	if got := values["global"]; got != "package override" {
		t.Errorf("explicit package value = %v, want package override", got)
	}
	if got := values["local"]; got != "local default" {
		t.Errorf("local value = %v, want local default", got)
	}
}
