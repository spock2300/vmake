package config

import (
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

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
			"//app":        {Name: "//app", Local: true, Deps: []string{"sdk/mod/leaf", "//tool"}, Options: appCfg.GetOptions()},
			"sdk/mod/leaf": {Name: "sdk/mod/leaf", Local: false, Options: leafCfg.GetOptions()},
			"//tool":       {Name: "//tool", Local: true, Host: true, Options: hostCfg.GetOptions()},
		},
		GlobalOptions:      globalOpts,
		Roots:              []string{"//app"},
		Order:              []string{"sdk/mod/leaf", "//tool", "//app"},
		PreferredToolchain: "arm-gcc",
		DefaultToolchain:   "host",
		ChipProfile:        api.ChipProfile{Name: "chip1", TargetOS: "none", TargetTriple: "arm-none-eabi"},
		ToolchainTargetDefaults: func(tc string) (string, string) {
			if tc == "arm-gcc" {
				return "none", "arm-none-eabi"
			}
			return "", ""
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
	if got, ok := ec.GlobalOption("board"); !ok || got.Value != "custom" || got.Provenance != ProvenanceConfig || !got.Explicit {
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
	if got, ok := ec.PackageOption("//app", "label"); !ok || got.Value != "from-cfg" || got.Provenance != ProvenanceConfig || !got.Explicit {
		t.Fatalf("//app:label = %+v, ok=%v", got, ok)
	}
	if got, ok := ec.PackageOption("sdk/mod/leaf", "bt"); !ok || got.Value != true || got.Provenance != ProvenanceDerived || got.Owner != "//app" || got.Explicit {
		t.Fatalf("sdk/mod/leaf:bt = %+v, ok=%v", got, ok)
	}
	// Explicit config beats OnConfigureDeps derived default
	if got, ok := ec.PackageOption("sdk/mod/leaf", "mode"); !ok || got.Value != "device" || got.Provenance != ProvenanceConfig || !got.Explicit {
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
		ToolchainTargetDefaults: func(tc string) (string, string) {
			if tc == "arm-gcc" {
				return "none", "arm-none-eabi"
			}
			return "", ""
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
	tcDefaults := func(tc string) (string, string) {
		if tc == "arm-none-eabi" {
			return "none", "arm-none-eabi"
		}
		return "", ""
	}

	ec, err := NewConfigEngine().Eval(EvalInput{
		GlobalOptions:           globalOpts,
		PreferredToolchain:      "arm-none-eabi",
		DefaultToolchain:        "host",
		ChipProfile:             api.ChipProfile{Name: "py32f539", PreferredToolchain: "arm-none-eabi", TargetOS: "none", TargetTriple: "arm-none-eabi"},
		ChipOwner:               "hl/hl-soc-sdk/chip/py32f539",
		ToolchainTargetDefaults: tcDefaults,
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
		GlobalOptions:           globalOpts,
		DefaultToolchain:        "host",
		ToolchainTargetDefaults: tcDefaults,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := tcEC.GlobalOption(api.TargetTripleOptionName); !ok || got.Value != "arm-none-eabi" || got.Provenance != ProvenanceToolchain || got.Owner != "arm-none-eabi" {
		t.Fatalf("toolchain target_triple = %+v, ok=%v", got, ok)
	}

	conflictMsg := `active chip profile conflict: //chip-a declares "a", //chip-b declares "b"`
	conflictEC, err := NewConfigEngine().Eval(EvalInput{
		GlobalOptions:           globalOpts,
		DefaultToolchain:        "host",
		ChipConflict:            conflictMsg,
		ToolchainTargetDefaults: tcDefaults,
	})
	if err != nil {
		t.Fatal(err)
	}
	if conflictEC.Toolchain != "" {
		t.Fatalf("conflict Toolchain = %q, want empty (must not fall back to host)", conflictEC.Toolchain)
	}
	if conflictEC.ChipConflict() != conflictMsg {
		t.Fatalf("ChipConflict() = %q, want %q", conflictEC.ChipConflict(), conflictMsg)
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
		GlobalOptions:           globalOpts,
		DefaultToolchain:        "host",
		ChipConflict:            conflictMsg,
		ToolchainTargetDefaults: tcDefaults,
	})
	if err != nil {
		t.Fatal(err)
	}
	if overrideEC.Toolchain != "arm-none-eabi" || overrideEC.ChipConflict() != "" {
		t.Fatalf("explicit toolchain over conflict = (%q, conflict=%q)", overrideEC.Toolchain, overrideEC.ChipConflict())
	}
}
