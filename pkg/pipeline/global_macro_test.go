package pipeline

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

func singleChipGraph(t *testing.T) (*resolver.Resolver, *api.Package) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "chip")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	r := resolver.NewResolver(nil, root)
	r.Graph().Order = []string{"chip"}
	r.Graph().Packages["chip"] = resolver.NewPackageNode("chip", "//", "chip", resolver.SourceKindLocal,
		buildscript.NewSource("chip", filepath.Join(dir, "build.go"), dir, api.SourceLocal),
		api.NewPackage().SetName("chip"))
	return r, r.Graph().Packages["chip"].Pkg
}

func TestGlobalOptionsExportMacros(t *testing.T) {
	r, chip := singleChipGraph(t)
	chip.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("cpu_clock_hz").SetType(api.OptionInt).SetDefault(416000000)
		ctx.GlobalOption("mcu").SetType(api.OptionChoice).
			SetDefault("py32f539").SetValues("py32f539")
		ctx.GlobalOption("variant").SetType(api.OptionChoice).
			SetDefault("M").SetValues("G", "L", "M").
			SetMacroName("PY32F539xx%s")
	})
	cfg := emptyConfig()
	cfg.Global = &config.GlobalConfig{Options: map[string]any{
		"cpu_clock_hz": 208000000,
		"variant":      "L",
	}}
	ctx := &RuntimeContext{Resolver: r, DepGraph: r.Graph(), Config: cfg}
	if err := Configure(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"CONFIG_CPU_CLOCK_HZ=208000000",
		`CONFIG_MCU="py32f539"`,
		"CONFIG_MCU_PY32F539=1",
		"PY32F539xxL=1",
	}
	if !reflect.DeepEqual(ctx.globalMacroDefines, want) {
		t.Fatalf("defines = %v, want %v", ctx.globalMacroDefines, want)
	}

	emptyHash := build.HashGlobalFlags([4][]string{})
	_, effective, hash := aggregateGlobalFlags(ctx, map[string]bool{"chip": true})
	flags := effective[0]
	for _, define := range want {
		if !contains(flags, "-D"+define) {
			t.Errorf("global C flags missing -D%s: %v", define, flags)
		}
	}
	cxxFlags := effective[1]
	for _, define := range want {
		if !contains(cxxFlags, "-D"+define) {
			t.Errorf("global C++ flags missing -D%s: %v", define, cxxFlags)
		}
	}
	if hash == emptyHash {
		t.Error("exported defines must change the global flags hash")
	}
}

func TestGlobalOptionOnApplyUsesConfiguredValue(t *testing.T) {
	r, chip := singleChipGraph(t)
	var got any
	chip.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("clock").SetType(api.OptionInt).SetDefault(100).
			SetOnApply(func(_ *api.ConfigContext, val any) { got = val })
	})
	cfg := emptyConfig()
	cfg.Global = &config.GlobalConfig{Options: map[string]any{"clock": 200}}
	ctx := &RuntimeContext{Resolver: r, DepGraph: r.Graph(), Config: cfg}
	if err := Configure(ctx); err != nil {
		t.Fatal(err)
	}
	if got != 200 {
		t.Errorf("OnApply saw %v, want configured value 200", got)
	}
}

func TestCollectGlobalMacroDefinesConflict(t *testing.T) {
	cfgCtx := api.NewConfigContextWithPackage("chip", api.NewPackage().SetName("chip"))
	cfgCtx.GlobalOption("a").SetType(api.OptionInt).SetMacroName("CONFIG_SHARED")
	cfgCtx.GlobalOption("b").SetType(api.OptionInt).SetMacroName("CONFIG_SHARED")
	if _, err := collectGlobalMacroDefines(cfgCtx.GetOptions(), map[string]any{"a": 1, "b": 2}); err == nil {
		t.Fatal("expected conflicting global macro error")
	}
	defines, err := collectGlobalMacroDefines(cfgCtx.GetOptions(), map[string]any{"a": 1, "b": 1})
	if err != nil || !reflect.DeepEqual(defines, []string{"CONFIG_SHARED=1"}) {
		t.Fatalf("identical defines should dedupe: %v, %v", defines, err)
	}
}

func TestCollectGlobalMacroDefinesOptInExcluded(t *testing.T) {
	cfgCtx := api.NewConfigContextWithPackage("chip", api.NewPackage().SetName("chip"))
	cfgCtx.GlobalOption(api.TargetOSOptionName).SetType(api.OptionString).SetDefault("none")
	cfgCtx.GlobalOption("board").SetType(api.OptionString).SetDefault("evb")
	defines, err := collectGlobalMacroDefines(cfgCtx.GetOptions(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(defines, []string{`CONFIG_BOARD="evb"`}) {
		t.Fatalf("defines = %v, want only CONFIG_BOARD", defines)
	}

	optIn := api.NewConfigContextWithPackage("chip", api.NewPackage().SetName("chip"))
	optIn.GlobalOption(api.TargetOSOptionName).SetType(api.OptionString).SetDefault("none").
		SetMacroName("CONFIG_TARGET_OS")
	defines, err = collectGlobalMacroDefines(optIn.GetOptions(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(defines, []string{`CONFIG_TARGET_OS="none"`}) {
		t.Fatalf("opt-in defines = %v", defines)
	}
}

func TestGlobalOptionDoesNotFeedPackagedOption(t *testing.T) {
	root := t.TempDir()
	r := resolver.NewResolver(nil, root)
	r.Graph().Order = []string{"alpha", "beta"}
	for _, name := range r.Graph().Order {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		r.Graph().Packages[name] = resolver.NewPackageNode(name, "//", name, resolver.SourceKindLocal,
			buildscript.NewSource(name, filepath.Join(dir, "build.go"), dir, api.SourceLocal),
			api.NewPackage().SetName(name))
	}
	r.Graph().Packages["alpha"].Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("perf").SetType(api.OptionInt).SetDefault(7)
	})
	var got any
	r.Graph().Packages["beta"].Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("perf").SetType(api.OptionBool).SetDefault(true).
			SetOnApply(func(_ *api.ConfigContext, val any) { got = val })
	})
	cfg := emptyConfig()
	cfg.Global = &config.GlobalConfig{Options: map[string]any{"perf": 7}}
	ctx := &RuntimeContext{Resolver: r, DepGraph: r.Graph(), Config: cfg}
	if err := Configure(ctx); err != nil {
		t.Fatal(err)
	}
	if got != true {
		t.Errorf("package option OnApply saw %v, want its own default true", got)
	}
}

func TestGlobalMacroUsesGlobalValueDespiteEntryOverride(t *testing.T) {
	r, chip := singleChipGraph(t)
	chip.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("clock").SetType(api.OptionInt).SetDefault(100)
	})
	cfg := emptyConfig()
	cfg.Global = &config.GlobalConfig{Options: map[string]any{"clock": 200}}
	config.SetEntry(cfg, "chip", &config.EntryConfig{Options: map[string]any{"clock": 99}})
	ctx := &RuntimeContext{Resolver: r, DepGraph: r.Graph(), Config: cfg}
	if err := Configure(ctx); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ctx.globalMacroDefines, []string{"CONFIG_CLOCK=200"}) {
		t.Fatalf("defines = %v, want the global value 200", ctx.globalMacroDefines)
	}
	values, err := PackageConfigValues(ctx, "chip", map[string]any{"clock": 200})
	if err != nil {
		t.Fatal(err)
	}
	if values["clock"] != 99 {
		t.Errorf("package view = %v, want the explicit entry override 99", values["clock"])
	}
}

func TestStaleDefaultEntryDoesNotOverrideConfiguredGlobalOption(t *testing.T) {
	r, chip := singleChipGraph(t)
	var applied any
	chip.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("clock").SetDefault(100).
			SetOnApply(func(_ *api.ConfigContext, val any) { applied = val })
	})
	cfg := emptyConfig()
	cfg.Global = &config.GlobalConfig{Options: map[string]any{"clock": 200}}
	config.SetEntry(cfg, "chip", &config.EntryConfig{Options: map[string]any{"clock": float64(100)}})
	ctx := &RuntimeContext{Resolver: r, DepGraph: r.Graph(), Config: cfg}
	if err := Configure(ctx); err != nil {
		t.Fatal(err)
	}
	if applied != 200 {
		t.Fatalf("OnApply saw %v, want global value 200", applied)
	}
	values, err := PackageConfigValues(ctx, "chip", map[string]any{"clock": 200})
	if err != nil {
		t.Fatal(err)
	}
	if values["clock"] != 200 {
		t.Errorf("package view = %v, want global value 200", values["clock"])
	}
}

func contains(slice []string, want string) bool {
	for _, s := range slice {
		if s == want {
			return true
		}
	}
	return false
}

func TestGlobalMacroDefinesEscapeStringValues(t *testing.T) {
	r, chip := singleChipGraph(t)
	chip.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("board").SetType(api.OptionString).SetDefault("evb")
	})
	cfg := emptyConfig()
	cfg.Global = &config.GlobalConfig{Options: map[string]any{
		"board": "a\"b\\c\n#define EVIL 1\x00",
	}}
	ctx := &RuntimeContext{Resolver: r, DepGraph: r.Graph(), Config: cfg}
	if err := Configure(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{`CONFIG_BOARD="a\"b\\c\n#define EVIL 1\000"`}
	if !reflect.DeepEqual(ctx.globalMacroDefines, want) {
		t.Fatalf("defines = %v, want %v", ctx.globalMacroDefines, want)
	}
	for _, define := range ctx.globalMacroDefines {
		if strings.ContainsAny(define, "\n\r\x00") || strings.Contains(define, "#define EVIL\n") {
			t.Fatalf("unsafe define: %q", define)
		}
	}
	_, effective, _ := aggregateGlobalFlags(ctx, map[string]bool{"chip": true})
	for _, flag := range effective[0] {
		if strings.ContainsAny(flag, "\n\r\x00") {
			t.Fatalf("unsafe global C flag: %q", flag)
		}
	}
}

func TestGlobalMacroDefinesRejectUnsafeMacroNames(t *testing.T) {
	cfgCtx := api.NewConfigContextWithPackage("chip", api.NewPackage().SetName("chip"))
	cfgCtx.GlobalOption("board").SetDefault("a b").SetMacroName("PREFIX%s")
	if _, err := collectGlobalMacroDefines(cfgCtx.GetOptions(), nil); err == nil || !strings.Contains(err.Error(), "invalid C macro name") || strings.Contains(err.Error(), "a b") {
		t.Fatalf("unsafe global macro error = %v", err)
	}
	badName := api.NewConfigContextWithPackage("chip", api.NewPackage().SetName("chip"))
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("GlobalOption accepted unsafe option name")
			}
		}()
		badName.GlobalOption("bad name").SetDefault("x")
	}()
}
