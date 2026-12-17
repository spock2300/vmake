package tui

import (
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func newSessionFromWorkbench(wb *config.Workbench) *config.ConfigSession {
	return config.NewSession(wb.SessionInput())
}

func TestWorkbenchSessionInputDerivesChipToolchainAndDefaults(t *testing.T) {
	options := map[string]*api.Option{
		"build_profile":         mkOpt("build_profile", api.OptionChoice, "debug").SetValues("debug", "release"),
		api.ChipOptionName:      mkOpt(api.ChipOptionName, api.OptionChoice, "chip-a").SetValues("chip-a"),
		api.ToolchainOptionName: mkOpt(api.ToolchainOptionName, api.OptionChoice, "tc-a").SetValues("tc-a"),
	}
	state := newSessionFromWorkbench(&config.Workbench{
		Options:       map[string]map[string]*api.Option{"app": options},
		GlobalOptions: options,
		ChipProfiles: map[string]api.ChipProfile{
			"chip-a": {Name: "chip-a", PreferredToolchain: "tc-a", TargetOS: "none", TargetTriple: "arm"},
		},
		Scopes: []config.WorkbenchScope{{
			Name:         config.DefaultUnitName,
			Install:      true,
			GlobalValues: map[string]any{},
		}},
	}).Active()
	if got := state.Get("", api.ToolchainOptionName); got != "tc-a" {
		t.Fatalf("derived toolchain = %v, want tc-a", got)
	}
	if !state.IsDerivedGlobal(api.ToolchainOptionName) ||
		!state.IsDerivedGlobal(api.TargetOSOptionName) ||
		!state.IsDerivedGlobal(api.TargetTripleOptionName) {
		t.Fatalf("derived flags = %v", state.DerivedGlobalsMap())
	}
	if got := state.Get("", "build_profile"); got != "debug" {
		t.Fatalf("build_profile = %v, want debug", got)
	}
}

func TestWorkbenchSessionInputPreservesExplicitToolchainAndInputMaps(t *testing.T) {
	globalOptions := map[string]*api.Option{
		"build_profile":         mkOpt("build_profile", api.OptionChoice, "debug").SetValues("debug", "release"),
		api.ToolchainOptionName: mkOpt(api.ToolchainOptionName, api.OptionChoice, "tc-a").SetValues("tc-a"),
	}
	packageOptions := map[string]map[string]*api.Option{
		"app": {
			api.ToolchainOptionName: mkOpt(api.ToolchainOptionName, api.OptionChoice, "tc-a").SetValues("tc-a").SetGroup(api.GroupGlobal),
			"local":                 mkOpt("local", api.OptionBool, true),
		},
	}
	globalValues := map[string]any{api.ToolchainOptionName: "explicit"}
	values := map[string]map[string]any{"app": {api.ToolchainOptionName: "stale"}}
	state := newSessionFromWorkbench(&config.Workbench{
		Options:       packageOptions,
		GlobalOptions: globalOptions,
		Scopes: []config.WorkbenchScope{{
			Name:         config.DefaultUnitName,
			Install:      true,
			GlobalValues: globalValues,
			Values:       values,
		}},
	}).Active()
	if got := state.Get("", api.ToolchainOptionName); got != "explicit" {
		t.Fatalf("explicit toolchain = %v, want explicit", got)
	}
	if state.IsDerivedGlobal(api.ToolchainOptionName) {
		t.Fatal("explicit toolchain must not be marked derived")
	}
	if got := state.Get("", "build_profile"); got != "debug" {
		t.Fatalf("build_profile = %v, want debug", got)
	}
	if state.IsExplicit("app", api.ToolchainOptionName) {
		t.Fatal("global option value must be removed from package values")
	}
	if got := state.Get("app", "local"); got != true {
		t.Fatalf("local default = %v, want true", got)
	}

	if got := len(globalValues); got != 1 {
		t.Fatalf("SessionInput mutated caller global values: %v", globalValues)
	}
	if got := globalValues[api.ToolchainOptionName]; got != "explicit" {
		t.Fatalf("caller toolchain = %v, want explicit", got)
	}
	if _, ok := values["app"][api.ToolchainOptionName]; !ok {
		t.Fatal("SessionInput mutated caller package values")
	}
	if got := len(values["app"]); got != 1 {
		t.Fatalf("SessionInput mutated caller package values: %v", values["app"])
	}
}
