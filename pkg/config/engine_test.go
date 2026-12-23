package config

import (
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestEffectiveConfigDetachesInputs(t *testing.T) {
	app := api.NewConfigContext("//app")
	level := app.Option("level").SetDefault(1)
	app.Option("debug").SetDefault(false)
	options := app.GetOptions()
	overrides := map[string]map[string]any{"//app": {"debug": true}}
	ec, err := NewConfigEngine().Eval(EvalInput{
		Packages:         map[string]PackageSchema{"//app": {Options: options}},
		PackageOverrides: overrides,
	})
	if err != nil {
		t.Fatal(err)
	}
	level.SetDefault(2)
	delete(options, "debug")
	overrides["//app"]["debug"] = false
	if got := ec.Export("//app", nil); got["level"] != 1 || got["debug"] != true {
		t.Fatalf("settled export changed after evaluation: %v", got)
	}
}

func TestEffectiveConfigDetachesCallbackViews(t *testing.T) {
	app := api.NewConfigContext("//app")
	app.Option("level").SetDefault(1)
	var filtered map[string]*api.Option
	var active map[string]bool
	ec, err := NewConfigEngine().Eval(EvalInput{
		Packages: map[string]PackageSchema{"//app": {Options: app.GetOptions()}},
		FilterDeps: func(_ string, _ map[string]any, opts map[string]*api.Option) ([]string, error) {
			filtered = opts
			return nil, nil
		},
		ConfigureDeps: func(_ string, _ *EffectiveConfig, reachable map[string]bool) ([]DerivedWrite, error) {
			active = reachable
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	filtered["level"].SetDefault(2)
	delete(active, "//app")
	if got := ec.Export("//app", nil); got["level"] != 1 || !ec.ActivePackages()["//app"] {
		t.Fatalf("callback mutated settled config: values=%v active=%v", got, ec.ActivePackages())
	}
}

func TestConfigEngineEvalProvenanceAndViews(t *testing.T) {
	appCfg := api.NewConfigContext("//app")
	appCfg.GlobalOption("board").SetType(api.OptionChoice).SetDefault("evb").SetValues("evb", "custom")
	appCfg.GlobalOption("secret").SetType(api.OptionString).SetDefault("s1").SetExportDefine(false)
	appCfg.Option("count").SetType(api.OptionInt).SetDefault(3)
	appCfg.Option("label").SetType(api.OptionString).SetDefault("def")

	leafCfg := api.NewConfigContext("sdk/mod/leaf")
	leafCfg.Option("bt").SetType(api.OptionBool).SetDefault(false)
	leafCfg.Option("mode").SetType(api.OptionString).SetDefault("off")

	hostCfg := api.NewConfigContext("//tool")
	hostCfg.Option("tool_flag").SetType(api.OptionString).SetDefault("v1")

	allOpts := map[string]map[string]*api.Option{
		"//app":        appCfg.GetOptions(),
		"sdk/mod/leaf": leafCfg.GetOptions(),
		"//tool":       hostCfg.GetOptions(),
	}
	globalOpts, err := api.MergeGlobalOptions(allOpts, []string{"host", "arm-gcc"})
	if err != nil {
		t.Fatal(err)
	}

	cfg := &ConfigFile{
		Version: ConfigVersion,
		Global: &GlobalConfig{
			Options: map[string]any{"board": "custom"},
		},
		Entries: map[string]*EntryConfig{
			"//app":        {Options: map[string]any{"label": "from-cfg", "board": "evb"}},
			"sdk/mod/leaf": {Options: map[string]any{"mode": "device"}},
		},
	}

	engine := NewConfigEngine()
	ec, err := engine.Eval(EvalInput{
		Config:           cfg,
		GlobalOverrides:  map[string]any{"secret": "override-s"},
		PackageOverrides: map[string]map[string]any{"//app": {"count": 9}},
		Packages: map[string]PackageSchema{
			"//app":        {Name: "//app", Local: true, Deps: []string{"sdk/mod/leaf", "//tool"}, Options: appCfg.GetOptions(), ChipProfile: api.ChipProfile{Name: "chip1", PreferredToolchain: "arm-gcc", TargetOS: "none", TargetTriple: "arm-none-eabi"}},
			"sdk/mod/leaf": {Name: "sdk/mod/leaf", Local: false, Options: leafCfg.GetOptions()},
			"//tool":       {Name: "//tool", Local: true, Host: true, Options: hostCfg.GetOptions()},
		},
		GlobalOptions:    globalOpts,
		Roots:            []string{"//app"},
		Order:            []string{"sdk/mod/leaf", "//tool", "//app"},
		DefaultToolchain: "host",
		LookupToolchain: func(tc string) ToolchainInfo {
			if tc == "arm-gcc" {
				return ToolchainInfo{Available: true, TargetOS: "none", TargetTriple: "arm-none-eabi"}
			}
			return ToolchainInfo{Available: true}
		},
		ConfigureDeps: func(pkg string, ec *EffectiveConfig, active map[string]bool) ([]DerivedWrite, error) {
			if pkg == "//app" {
				return []DerivedWrite{
					{TargetPkg: "sdk/mod/leaf", Option: "bt", Value: true},
					{TargetPkg: "sdk/mod/leaf", Option: "mode", Value: "host"},
				}, nil
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Global provenance checks
	if got, ok := ec.GlobalOption("board"); !ok || got.Value != "custom" || got.Provenance != ProvenanceUnit || !got.Explicit {
		t.Fatalf("global board = %+v, ok=%v", got, ok)
	}
	if got, ok := ec.GlobalOption("secret"); !ok || got.Value != "override-s" || got.Provenance != ProvenanceOverride || !got.Explicit {
		t.Fatalf("global secret = %+v, ok=%v", got, ok)
	}
	if got, ok := ec.GlobalOption(api.ToolchainOptionName); !ok || got.Value != "arm-gcc" || got.Provenance != ProvenanceChip || got.Explicit {
		t.Fatalf("global toolchain = %+v, ok=%v", got, ok)
	}
	if got, ok := ec.GlobalOption(api.TargetOSOptionName); !ok || got.Value != "none" || got.Provenance != ProvenanceChip {
		t.Fatalf("global target_os = %+v, ok=%v", got, ok)
	}

	// Package option provenance checks
	if got, ok := ec.PackageOption("//app", "count"); !ok || got.Value != 9 || got.Provenance != ProvenanceOverride || !got.Explicit {
		t.Fatalf("//app:count = %+v, ok=%v", got, ok)
	}
	if got, ok := ec.PackageOption("//app", "label"); !ok || got.Value != "from-cfg" || got.Provenance != ProvenanceUnit || !got.Explicit {
		t.Fatalf("//app:label = %+v, ok=%v", got, ok)
	}
	if got, ok := ec.PackageOption("sdk/mod/leaf", "bt"); !ok || got.Value != true || got.Provenance != ProvenanceDerived || got.Owner != "//app" || got.Explicit {
		t.Fatalf("sdk/mod/leaf:bt = %+v, ok=%v", got, ok)
	}
	// Explicit config beats OnConfigureDeps derived default
	if got, ok := ec.PackageOption("sdk/mod/leaf", "mode"); !ok || got.Value != "device" || got.Provenance != ProvenanceUnit || !got.Explicit {
		t.Fatalf("sdk/mod/leaf:mode = %+v, ok=%v", got, ok)
	}

	// Display view ignores stale default entry for global option and hides non-declared globals
	disp := ec.DisplayPackageValues("//app")
	if disp["board"] != "custom" || disp["label"] != "from-cfg" || disp["count"] != 9 {
		t.Fatalf("display //app = %v", disp)
	}
	if _, exists := disp[api.TargetOSOptionName]; exists {
		t.Fatalf("display //app leaked target_os: %v", disp)
	}

	// Host package does not inherit project globals
	toolVals, err := ec.PackageValues("//tool")
	if err != nil {
		t.Fatal(err)
	}
	if _, leaked := toolVals["board"]; leaked {
		t.Fatalf("host package leaked board: %v", toolVals)
	}
	if toolVals["tool_flag"] != "v1" {
		t.Fatalf("host package tool_flag = %v, want v1", toolVals["tool_flag"])
	}

	// BuildKeyOptions includes derived non-default values and non-exported globals for local pkgs only
	keyOpts := ec.BuildKeyOptions(ec.ActivePackages())
	if keyOpts["sdk/mod/leaf"]["bt"] != true {
		t.Fatalf("BuildKeyOptions missing derived bt=true: %v", keyOpts["sdk/mod/leaf"])
	}
	if _, leaked := keyOpts["sdk/mod/leaf"]["secret"]; leaked {
		t.Fatalf("BuildKeyOptions leaked non-export global into remote package: %v", keyOpts["sdk/mod/leaf"])
	}
	if _, leaked := keyOpts["//tool"]["secret"]; leaked {
		t.Fatalf("BuildKeyOptions leaked global into host package: %v", keyOpts["//tool"])
	}
	if keyOpts["//app"]["secret"] != "s1" {
		t.Fatalf("BuildKeyOptions //app secret = %v, want s1", keyOpts["//app"]["secret"])
	}
}

func TestExportRespectsHostGlobalIsolation(t *testing.T) {
	defs := api.NewConfigContext("//tool")
	defs.Option("board").SetType(api.OptionString)
	ec, err := NewConfigEngine().Eval(EvalInput{Packages: map[string]PackageSchema{"//tool": {Name: "//tool", Host: true, Options: defs.GetOptions()}}})
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := ec.Export("//tool", map[string]any{"board": "evb"})["board"]; ok {
		t.Fatalf("host inherited board: %v", v)
	}
}

func TestPlatformFactsDoNotBecomeDeclaredOptionValues(t *testing.T) {
	defs := api.NewConfigContext("//app")
	defs.Option("target_os").SetType(api.OptionString)
	defs.Option("target_triple").SetType(api.OptionString)
	ec, err := NewConfigEngine().Eval(EvalInput{
		Config: &ConfigFile{Global: &GlobalConfig{Options: map[string]any{"target_os": "linux"}}, Entries: map[string]*EntryConfig{
			"//app": {Options: map[string]any{"target_os": ""}},
		}},
		Packages:        map[string]PackageSchema{"//app": {Name: "//app", Local: true, Options: defs.GetOptions()}},
		Order:           []string{"//app"},
		LookupToolchain: func(string) ToolchainInfo { return ToolchainInfo{Available: true, TargetTriple: "arm-none-eabi"} },
	})
	if err != nil {
		t.Fatal(err)
	}
	display := ec.Export("//app", map[string]any{"target_os": "linux"})
	if got := display["target_os"]; got != "" {
		t.Errorf("display target_os = %#v, want explicit empty string", got)
	}
	if _, ok := display["target_triple"]; ok {
		t.Errorf("synthesized target_triple in display: %v", display)
	}
	if got := ec.BuildKeyOptions(nil)["//app"]["target_os"]; got != "" {
		t.Errorf("build key target_os = %#v, want explicit empty string", got)
	}
	if got := ec.Value(Ref{Pkg: "//app", Option: "target_os"}).Value; got != "linux" {
		t.Errorf("runtime target_os = %#v, want linux", got)
	}
}

func TestConfigEngineSinglePassTopologicalFilterAndConfigureDeps(t *testing.T) {
	fwCfg := api.NewConfigContext("//firmware")
	fwCfg.Option("enable_radio").SetDefault(false)

	boardCfg := api.NewConfigContext("//board")
	boardCfg.Option("radio").SetDefault(false)

	cfg := &ConfigFile{
		Version: ConfigVersion,
		Global:  &GlobalConfig{Options: map[string]any{}},
		Entries: map[string]*EntryConfig{
			"//firmware": {Options: map[string]any{"enable_radio": true}},
		},
	}

	var visited []string
	ec, err := NewConfigEngine().Eval(EvalInput{
		Config: cfg,
		Packages: map[string]PackageSchema{
			"//firmware":    {Name: "//firmware", Local: true, Deps: []string{"//board"}, Options: fwCfg.GetOptions()},
			"//board":       {Name: "//board", Local: true, Deps: []string{"sdk/mod/radio"}, Options: boardCfg.GetOptions()},
			"sdk/mod/radio": {Name: "sdk/mod/radio", Local: false},
		},
		Roots: []string{"//firmware"},
		FilterDeps: func(pkg string, values map[string]any, opts map[string]*api.Option) ([]string, error) {
			visited = append(visited, pkg)
			if pkg == "//board" {
				if values["radio"] == true {
					return []string{"sdk/mod/radio"}, nil
				}
				return nil, nil
			}
			if pkg == "//firmware" {
				return []string{"//board"}, nil
			}
			return nil, nil
		},
		ConfigureDeps: func(pkg string, ec *EffectiveConfig, active map[string]bool) ([]DerivedWrite, error) {
			if pkg == "//firmware" {
				vals, err := ec.PackageValues(pkg)
				if err != nil {
					return nil, err
				}
				return []DerivedWrite{{TargetPkg: "//board", Option: "radio", Value: vals["enable_radio"]}}, nil
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Single topological pass: //firmware -> //board -> sdk/mod/radio
	wantOrder := []string{"//firmware", "//board", "sdk/mod/radio"}
	if !slices.Equal(visited, wantOrder) {
		t.Fatalf("visited order = %v, want %v", visited, wantOrder)
	}
	active := ec.ActivePackages()
	if !active["//firmware"] || !active["//board"] || !active["sdk/mod/radio"] {
		t.Fatalf("active = %v, want all three active", active)
	}
}

func TestConfigEngineMultiOwnerDerivedConflict(t *testing.T) {
	leafCfg := api.NewConfigContext("//leaf")
	leafCfg.Option("bt").SetDefault(false)

	_, err := NewConfigEngine().Eval(EvalInput{
		Config: &ConfigFile{Version: ConfigVersion, Entries: map[string]*EntryConfig{}},
		Packages: map[string]PackageSchema{
			"//app":  {Name: "//app", Local: true, Deps: []string{"//mid", "//leaf"}},
			"//mid":  {Name: "//mid", Local: true, Deps: []string{"//leaf"}},
			"//leaf": {Name: "//leaf", Local: true, Options: leafCfg.GetOptions()},
		},
		Roots: []string{"//app"},
		ConfigureDeps: func(pkg string, ec *EffectiveConfig, active map[string]bool) ([]DerivedWrite, error) {
			switch pkg {
			case "//app":
				return []DerivedWrite{{TargetPkg: "//leaf", Option: "bt", Value: true}}, nil
			case "//mid":
				return []DerivedWrite{{TargetPkg: "//leaf", Option: "bt", Value: false}}, nil
			}
			return nil, nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "conflicting OnConfigureDeps default for //leaf:bt") {
		t.Fatalf("expected conflict error, got %v", err)
	}
}

func TestConfigEngineMultiOwnerSameValueAllowed(t *testing.T) {
	leafCfg := api.NewConfigContext("//leaf")
	leafCfg.Option("bt").SetDefault(false)

	ec, err := NewConfigEngine().Eval(EvalInput{
		Config: &ConfigFile{Version: ConfigVersion, Entries: map[string]*EntryConfig{}},
		Packages: map[string]PackageSchema{
			"//app":  {Name: "//app", Local: true, Deps: []string{"//mid", "//leaf"}},
			"//mid":  {Name: "//mid", Local: true, Deps: []string{"//leaf"}},
			"//leaf": {Name: "//leaf", Local: true, Options: leafCfg.GetOptions()},
		},
		Roots: []string{"//app"},
		ConfigureDeps: func(pkg string, ec *EffectiveConfig, active map[string]bool) ([]DerivedWrite, error) {
			if pkg == "//app" || pkg == "//mid" {
				return []DerivedWrite{{TargetPkg: "//leaf", Option: "bt", Value: true}}, nil
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatalf("same derived value from two owners should succeed, got %v", err)
	}
	if got, ok := ec.PackageOption("//leaf", "bt"); !ok || got.Value != true || got.Provenance != ProvenanceDerived {
		t.Fatalf("//leaf:bt = %+v, ok=%v", got, ok)
	}
}

func TestConfigEngineToolchainTargetDefaultsProvenance(t *testing.T) {
	ec, err := NewConfigEngine().Eval(EvalInput{
		Config: &ConfigFile{
			Version: ConfigVersion,
			Global:  &GlobalConfig{Toolchain: "arm-gcc", Options: map[string]any{}},
			Entries: map[string]*EntryConfig{},
		},
		DefaultToolchain: "host",
		LookupToolchain: func(tc string) ToolchainInfo {
			if tc == "arm-gcc" {
				return ToolchainInfo{Available: true, TargetOS: "none", TargetTriple: "arm-none-eabi"}
			}
			return ToolchainInfo{Available: true}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := ec.GlobalOption(api.TargetOSOptionName); !ok || got.Value != "none" || got.Provenance != ProvenanceToolchain {
		t.Fatalf("target_os = %+v, ok=%v", got, ok)
	}
	if got, ok := ec.GlobalOption(api.TargetTripleOptionName); !ok || got.Value != "arm-none-eabi" || got.Provenance != ProvenanceToolchain {
		t.Fatalf("target_triple = %+v, ok=%v", got, ok)
	}
	plat, err := ec.ProjectPlatform()
	if err != nil {
		t.Fatal(err)
	}
	if plat != (api.Platform{OS: "none", Triple: "arm-none-eabi"}) {
		t.Fatalf("ProjectPlatform = %+v", plat)
	}
}

func TestConfigEngineChipOwnerAndConflict(t *testing.T) {
	globalOpts, err := api.MergeGlobalOptions(nil, []string{"host", "arm-none-eabi"})
	if err != nil {
		t.Fatal(err)
	}
	lookupTC := func(tc string) ToolchainInfo {
		if tc == "arm-none-eabi" {
			return ToolchainInfo{Available: true, TargetOS: "none", TargetTriple: "arm-none-eabi"}
		}
		return ToolchainInfo{Available: true}
	}

	ec, err := NewConfigEngine().Eval(EvalInput{
		GlobalOptions:    globalOpts,
		DefaultToolchain: "host",
		Packages: map[string]PackageSchema{
			"hl/hl-soc-sdk/chip/py32f539": {
				Name:        "hl/hl-soc-sdk/chip/py32f539",
				ChipProfile: api.ChipProfile{Name: "py32f539", PreferredToolchain: "arm-none-eabi", TargetOS: "none", TargetTriple: "arm-none-eabi"},
			},
		},
		Active:          map[string]bool{"hl/hl-soc-sdk/chip/py32f539": true},
		LookupToolchain: lookupTC,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ec.ActiveChipProfile().Name != "py32f539" || ec.ActiveChipOwner() != "hl/hl-soc-sdk/chip/py32f539" || ec.ChipConflict() != "" {
		t.Fatalf("chip state = (%+v, owner=%q, conflict=%q)", ec.ActiveChipProfile(), ec.ActiveChipOwner(), ec.ChipConflict())
	}
	if got, ok := ec.GlobalOption(api.ToolchainOptionName); !ok || got.Value != "arm-none-eabi" || got.Provenance != ProvenanceChip || got.Owner != "hl/hl-soc-sdk/chip/py32f539" || got.Explicit {
		t.Fatalf("toolchain = %+v, ok=%v", got, ok)
	}
	if got, ok := ec.GlobalOption(api.TargetOSOptionName); !ok || got.Value != "none" || got.Provenance != ProvenanceChip || got.Owner != "hl/hl-soc-sdk/chip/py32f539" {
		t.Fatalf("target_os = %+v, ok=%v", got, ok)
	}

	tcEC, err := NewConfigEngine().Eval(EvalInput{
		Config: &ConfigFile{
			Version: ConfigVersion,
			Global:  &GlobalConfig{Toolchain: "arm-none-eabi", Options: map[string]any{}},
			Entries: map[string]*EntryConfig{},
		},
		GlobalOptions:    globalOpts,
		DefaultToolchain: "host",
		LookupToolchain:  lookupTC,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := tcEC.GlobalOption(api.TargetTripleOptionName); !ok || got.Value != "arm-none-eabi" || got.Provenance != ProvenanceToolchain || got.Owner != "arm-none-eabi" {
		t.Fatalf("toolchain target_triple = %+v, ok=%v", got, ok)
	}

	conflictPkgs := map[string]PackageSchema{
		"//chip-a": {Name: "//chip-a", Local: true, ChipProfile: api.ChipProfile{Name: "a", PreferredToolchain: "tc-a"}},
		"//chip-b": {Name: "//chip-b", Local: true, ChipProfile: api.ChipProfile{Name: "b", PreferredToolchain: "tc-b"}},
	}
	conflictEC, err := NewConfigEngine().Eval(EvalInput{
		GlobalOptions:    globalOpts,
		DefaultToolchain: "host",
		Packages:         conflictPkgs,
		Active:           map[string]bool{"//chip-a": true, "//chip-b": true},
		Order:            []string{"//chip-a", "//chip-b"},
		LookupToolchain:  lookupTC,
	})
	if err != nil {
		t.Fatal(err)
	}
	wantConflict := `active chip profile conflict: //chip-a declares "a", //chip-b declares "b"`
	if conflictEC.Toolchain() != "" {
		t.Fatalf("conflict Toolchain = %q, want empty (must not fall back to host)", conflictEC.Toolchain())
	}
	if conflictEC.ChipConflict() != wantConflict {
		t.Fatalf("ChipConflict() = %q, want %q", conflictEC.ChipConflict(), wantConflict)
	}
	if conflictEC.BlockingError() == nil || conflictEC.BlockingError().Error() != wantConflict {
		t.Fatalf("conflict BlockingError() = %v, want %q", conflictEC.BlockingError(), wantConflict)
	}
	if got, ok := conflictEC.GlobalOption(api.ToolchainOptionName); !ok || got.Value != "" || got.Explicit {
		t.Fatalf("conflict global toolchain = %+v, ok=%v, want empty non-explicit", got, ok)
	}

	overrideEC, err := NewConfigEngine().Eval(EvalInput{
		Config: &ConfigFile{
			Version: ConfigVersion,
			Global:  &GlobalConfig{Toolchain: "arm-none-eabi", Options: map[string]any{}},
			Entries: map[string]*EntryConfig{},
		},
		GlobalOptions:    globalOpts,
		DefaultToolchain: "host",
		Packages:         conflictPkgs,
		Active:           map[string]bool{"//chip-a": true, "//chip-b": true},
		Order:            []string{"//chip-a", "//chip-b"},
		LookupToolchain:  lookupTC,
	})
	if err != nil {
		t.Fatal(err)
	}
	if overrideEC.Toolchain() != "arm-none-eabi" || overrideEC.ChipConflict() != "" || overrideEC.BlockingError() != nil {
		t.Fatalf("explicit toolchain over conflict = (%q, conflict=%q, err=%v)", overrideEC.Toolchain(), overrideEC.ChipConflict(), overrideEC.BlockingError())
	}
}

func TestConfigEngineTiersAndChipDiagnostics(t *testing.T) {
	globalOpts, err := api.MergeGlobalOptions(nil, []string{"host", "arm-none-eabi"})
	if err != nil {
		t.Fatal(err)
	}
	appCfg := api.NewConfigContext("//app")
	appCfg.Option("shared_opt").SetDefault("def")
	appCfg.Option("ext_opt").SetDefault("def")
	appCfg.Option("unit_opt").SetDefault("def")
	appCfg.Option("cleared_opt").SetDefault("def")

	tiers := []ConfigTier{
		{
			Source: ProvenanceShared,
			Config: &ConfigFile{
				Global: &GlobalConfig{Options: map[string]any{"optimization": "2"}},
				Entries: map[string]*EntryConfig{
					"//app": {Options: map[string]any{"shared_opt": "s", "ext_opt": "s", "cleared_opt": "s"}},
				},
			},
		},
		{
			Source: ProvenanceExtends,
			Config: &ConfigFile{
				Entries: map[string]*EntryConfig{
					"//app": {Options: map[string]any{"ext_opt": "e", "unit_opt": "e"}},
				},
			},
		},
		{
			Source: ProvenanceUnit,
			Config: &ConfigFile{
				Entries: map[string]*EntryConfig{
					"//app": {Options: map[string]any{"unit_opt": "u", "cleared_opt": nil}},
				},
			},
		},
	}

	ec, err := NewConfigEngine().Eval(EvalInput{
		Tiers:            tiers,
		GlobalOptions:    globalOpts,
		DefaultToolchain: "host",
		Packages: map[string]PackageSchema{
			"//app": {Name: "//app", Local: true, Options: appCfg.GetOptions()},
		},
		Active: map[string]bool{"//app": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := ec.GlobalOption("optimization"); got.Value != "2" || got.Provenance != ProvenanceShared || !got.Explicit {
		t.Fatalf("global optimization = %+v", got)
	}
	if got, _ := ec.PackageOption("//app", "shared_opt"); got.Value != "s" || got.Provenance != ProvenanceShared || !got.Explicit {
		t.Fatalf("shared_opt = %+v", got)
	}
	if got, _ := ec.PackageOption("//app", "ext_opt"); got.Value != "e" || got.Provenance != ProvenanceExtends || !got.Explicit {
		t.Fatalf("ext_opt = %+v", got)
	}
	if got, _ := ec.PackageOption("//app", "unit_opt"); got.Value != "u" || got.Provenance != ProvenanceUnit || !got.Explicit {
		t.Fatalf("unit_opt = %+v", got)
	}
	if got, _ := ec.PackageOption("//app", "cleared_opt"); got.Value != "def" || got.Provenance != ProvenanceDefault || got.Explicit {
		t.Fatalf("cleared_opt = %+v, want fallback to default", got)
	}
	if ec.tierProv.entryOpt["//app"]["cleared_opt"] != ProvenanceCleared {
		t.Fatalf("tier provenance cleared_opt = %q, want cleared", ec.tierProv.entryOpt["//app"]["cleared_opt"])
	}

	// Table-driven chip diagnostics (pure & non-fatal Eval)
	chipPkgs := map[string]PackageSchema{
		"//app":    {Name: "//app", Local: true, Deps: []string{"//chip-a", "//chip-b"}},
		"//chip-a": {Name: "//chip-a", Local: true, ChipProfile: api.ChipProfile{Name: "chip-a", PreferredToolchain: "missing-tc", TargetOS: "none", TargetTriple: "arm-none-eabi"}},
		"//chip-b": {Name: "//chip-b", Local: true, ChipProfile: api.ChipProfile{Name: "chip-b", PreferredToolchain: "arm-none-eabi", TargetOS: "none", TargetTriple: "arm-none-eabi"}},
		"//tool":   {Name: "//tool", Local: true, Host: true},
	}
	lookup := func(name string) ToolchainInfo {
		if name == "arm-none-eabi" {
			return ToolchainInfo{Available: true, TargetOS: "none", TargetTriple: "arm-none-eabi"}
		}
		return ToolchainInfo{Available: false}
	}

	for _, tc := range []struct {
		name         string
		active       map[string]bool
		cfgChip      string
		tcOverride   string
		wantKind     DiagnosticKind
		wantBlocking bool
		wantTC       string
	}{
		{
			name:         "missing preferred toolchain blocks",
			active:       map[string]bool{"//app": true, "//chip-a": true},
			wantKind:     DiagToolchainMissing,
			wantBlocking: true,
			wantTC:       "missing-tc",
		},
		{
			name:         "configured chip mismatch blocks without explicit toolchain",
			active:       map[string]bool{"//app": true, "//chip-b": true},
			cfgChip:      "chip-a",
			wantKind:     DiagChipMismatch,
			wantBlocking: true,
			wantTC:       "arm-none-eabi",
		},
		{
			name:         "configured chip mismatch non-blocking with explicit toolchain",
			active:       map[string]bool{"//app": true, "//chip-b": true},
			cfgChip:      "chip-a",
			tcOverride:   "arm-none-eabi",
			wantKind:     DiagChipMismatch,
			wantBlocking: false,
			wantTC:       "arm-none-eabi",
		},
		{
			name:         "inactive known chip blocks",
			active:       map[string]bool{"//app": true, "//tool": true},
			cfgChip:      "chip-b",
			wantKind:     DiagChipInactive,
			wantBlocking: true,
			wantTC:       "host",
		},
		{
			name:         "unknown chip blocks",
			active:       map[string]bool{"//app": true},
			cfgChip:      "chip-unknown",
			wantKind:     DiagChipUnknown,
			wantBlocking: true,
			wantTC:       "host",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newConfigFile()
			if tc.cfgChip != "" {
				cfg.Global.Options[api.ChipOptionName] = tc.cfgChip
			}
			got, err := NewConfigEngine().Eval(EvalInput{
				Config:            cfg,
				Packages:          chipPkgs,
				Active:            tc.active,
				Order:             []string{"//chip-a", "//chip-b", "//tool", "//app"},
				ToolchainOverride: tc.tcOverride,
				DefaultToolchain:  "host",
				LookupToolchain:   lookup,
			})
			if err != nil {
				t.Fatalf("Eval must be non-fatal, got err=%v", err)
			}
			if got.Toolchain() != tc.wantTC {
				t.Errorf("Toolchain = %q, want %q", got.Toolchain(), tc.wantTC)
			}
			diags := got.Diagnostics()
			if len(diags) == 0 || diags[0].Kind != tc.wantKind || diags[0].Blocking != tc.wantBlocking {
				t.Fatalf("diagnostics = %+v, want kind=%v blocking=%v", diags, tc.wantKind, tc.wantBlocking)
			}
			if (got.BlockingError() != nil) != tc.wantBlocking {
				t.Fatalf("BlockingError() = %v, want blocking=%v", got.BlockingError(), tc.wantBlocking)
			}
		})
	}
}

func TestConfigEngineRejectRulesHonorActivePackages(t *testing.T) {
	fatfs := api.NewConfigContext("//fs/fatfs")
	fatfs.Option("lfn").SetDefault(true)
	fatfs.Option("exfat").SetDefault(true).SetShowIf(api.Enabled("lfn"))
	rules := []api.BindRejectRule{{
		Condition: api.All(api.Enabled("exfat"), api.Not(api.Enabled("lfn"))),
		Reason:    "exfat requires lfn=true",
	}}

	cfg := &ConfigFile{
		Version: ConfigVersion,
		Entries: map[string]*EntryConfig{
			"//fs/fatfs": {Options: map[string]any{"lfn": false, "exfat": true}},
		},
	}

	inactiveEC, err := NewConfigEngine().Eval(EvalInput{
		Config: cfg,
		Roots:  []string{"//app"},
		Packages: map[string]PackageSchema{
			"//app":      {Name: "//app", Local: true},
			"//fs/fatfs": {Name: "//fs/fatfs", Options: fatfs.GetOptions(), RejectRules: rules},
		},
	})
	if err != nil {
		t.Fatalf("Eval(inactive): %v", err)
	}
	if inactiveEC.BlockingError() != nil {
		t.Fatalf("inactive package RejectRule should not block, got %v", inactiveEC.BlockingError())
	}

	activeEC, err := NewConfigEngine().Eval(EvalInput{
		Config: cfg,
		Roots:  []string{"//app"},
		Packages: map[string]PackageSchema{
			"//app":      {Name: "//app", Local: true, Deps: []string{"//fs/fatfs"}},
			"//fs/fatfs": {Name: "//fs/fatfs", Options: fatfs.GetOptions(), RejectRules: rules},
		},
	})
	if err != nil {
		t.Fatalf("Eval(active): %v", err)
	}
	if got := activeEC.BlockingError(); got == nil || got.Error() != "//fs/fatfs: exfat requires lfn=true" {
		t.Fatalf("active RejectRule BlockingError() = %v, want //fs/fatfs: exfat requires lfn=true", got)
	}
}
