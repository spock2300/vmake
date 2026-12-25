package tui

import (
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func chipTestModel() Model {
	return chipTestModelWithValues(nil)
}

func chipTestModelWithValues(globalValues map[string]any) Model {
	globalOptions := map[string]*api.Option{
		api.ChipOptionName:         mkOpt(api.ChipOptionName, api.OptionChoice, "chip-a").SetValues("chip-a", "chip-b"),
		api.ToolchainOptionName:    mkOpt(api.ToolchainOptionName, api.OptionChoice, "tc-a").SetValues("tc-a", "tc-b"),
		api.TargetOSOptionName:     mkOpt(api.TargetOSOptionName, api.OptionString, ""),
		api.TargetTripleOptionName: mkOpt(api.TargetTripleOptionName, api.OptionString, ""),
	}
	profiles := map[string]api.ChipProfile{
		"chip-a": {Name: "chip-a", PreferredToolchain: "tc-a", TargetOS: "none", TargetTriple: "triple-a"},
		"chip-b": {Name: "chip-b", PreferredToolchain: "tc-b", TargetOS: "none", TargetTriple: "triple-b"},
	}
	if globalValues == nil {
		globalValues = map[string]any{}
	}
	m := NewModel(Input{Session: config.NewSession(config.SessionSpec{
		Catalog: &config.Catalog{
			Packages:      mkSources("app"),
			GlobalOptions: globalOptions,
			ChipProfiles:  profiles,
		},
		Scopes: []config.ScopeSpec{{
			Name:             config.DefaultUnitName,
			Install:          true,
			Values:           map[string]map[string]any{},
			CurrentToolchain: "tc-a",
			GlobalValues:     globalValues,
		}},
	})})
	m.selectedPkg = GlobalPkgName
	return m
}

func TestChipSwitchUpdatesToolchainAndTargets(t *testing.T) {
	m := chipTestModel()
	if got := m.getValue(api.ToolchainOptionName); got != "tc-a" {
		t.Fatalf("initial toolchain = %v, want tc-a", got)
	}
	if !m.ed().IsDerivedGlobal(api.ToolchainOptionName) {
		t.Fatal("initial toolchain should be derived")
	}
	if got := m.displayFallback(api.TargetTripleOptionName); got != "triple-a" {
		t.Fatalf("initial triple = %v, want triple-a", got)
	}

	m.setValue(api.ChipOptionName, "chip-b")
	if got := m.getValue(api.ToolchainOptionName); got != "tc-b" {
		t.Fatalf("switched toolchain = %v, want tc-b", got)
	}
	if !m.ed().IsDerivedGlobal(api.ToolchainOptionName) {
		t.Fatal("switched toolchain should be derived")
	}
	if got := m.displayFallback(api.TargetTripleOptionName); got != "triple-b" {
		t.Fatalf("switched triple = %v, want triple-b", got)
	}
}

func TestChipSwitchPreservesExplicitTarget(t *testing.T) {
	m := chipTestModel()
	m.setValue(api.TargetTripleOptionName, "custom-triple")
	if m.ed().IsDerivedGlobal(api.TargetTripleOptionName) {
		t.Fatal("explicit target should not be derived")
	}
	m.setValue(api.ChipOptionName, "chip-b")
	if got := m.getValue(api.TargetTripleOptionName); got != "custom-triple" {
		t.Fatalf("explicit triple = %v, want custom-triple", got)
	}
}

func TestManualToolchainIsExplicit(t *testing.T) {
	m := chipTestModel()
	m.setValue(api.ToolchainOptionName, "tc-b")
	if m.ed().IsDerivedGlobal(api.ToolchainOptionName) {
		t.Fatal("manual toolchain should be explicit")
	}
	if got := m.result().Session.Active().SelectedToolchain(); got != "tc-b" {
		t.Fatalf("result toolchain = %q, want tc-b", got)
	}
	if m.result().Session.Active().DerivedGlobalsMap()[api.ToolchainOptionName] {
		t.Fatal("manual toolchain should not be derived in the result")
	}
}

func TestResetToolchainUsesChipProfile(t *testing.T) {
	m := chipTestModel()
	m.setValue(api.ChipOptionName, "chip-b")
	m.setValue(api.ToolchainOptionName, "tc-a")
	if m.ed().IsDerivedGlobal(api.ToolchainOptionName) {
		t.Fatal("manual toolchain should be explicit")
	}
	m.resetOptionToDefault(api.ToolchainOptionName)
	if got := m.getValue(api.ToolchainOptionName); got != "tc-b" {
		t.Fatalf("reset toolchain = %v, want tc-b", got)
	}
	if !m.ed().IsDerivedGlobal(api.ToolchainOptionName) {
		t.Fatal("reset toolchain should be derived")
	}
}

func TestExplicitToolchainSurvivesChipSwitch(t *testing.T) {
	m := chipTestModelWithValues(map[string]any{
		api.ToolchainOptionName: "tc-custom",
	})
	if m.ed().IsDerivedGlobal(api.ToolchainOptionName) {
		t.Fatal("configured toolchain should be explicit")
	}
	m.setValue(api.ChipOptionName, "chip-b")
	if got := m.getValue(api.ToolchainOptionName); got != "tc-custom" {
		t.Fatalf("explicit toolchain = %v, want tc-custom", got)
	}
	if m.ed().IsDerivedGlobal(api.ToolchainOptionName) {
		t.Fatal("explicit toolchain became derived")
	}
}

func TestConfiguredTargetsStayExplicit(t *testing.T) {
	m := chipTestModelWithValues(map[string]any{
		api.TargetOSOptionName:     "none",
		api.TargetTripleOptionName: "triple-a",
	})
	if m.ed().IsDerivedGlobal(api.TargetTripleOptionName) {
		t.Fatal("configured target triple should stay explicit")
	}
	m.setValue(api.ChipOptionName, "chip-b")
	if got := m.getValue(api.TargetTripleOptionName); got != "triple-a" {
		t.Fatalf("explicit triple = %v, want triple-a", got)
	}
}

func TestResetDerivedTargetAfterChipSwitch(t *testing.T) {
	m := chipTestModel()
	m.setValue(api.ChipOptionName, "chip-b")
	m.resetOption(api.TargetTripleOptionName)
	if m.ed().IsExplicit("", api.TargetTripleOptionName) {
		t.Fatal("derived target triple was stored")
	}
	if got := m.displayFallback(api.TargetTripleOptionName); got != "triple-b" {
		t.Fatalf("displayed triple = %v, want triple-b", got)
	}
}

func TestChipTargetDefaultsFollowToolchainTarget(t *testing.T) {
	m := chipTestModelWithValues(map[string]any{
		api.ToolchainOptionName: "tc-other",
	})
	m.sess().SetPorts(config.Ports{
		LookupToolchain: func(name string) config.ToolchainInfo {
			if name != "tc-other" {
				return config.ToolchainInfo{}
			}
			return config.ToolchainInfo{TargetTriple: "other-triple"}
		},
	})
	if got := m.declaredDefault(api.TargetTripleOptionName); got != "" {
		t.Fatalf("chip target default = %v, want the option default", got)
	}
	if got := m.displayFallback(api.TargetTripleOptionName); got != "other-triple" {
		t.Fatalf("displayed triple = %v, want other-triple", got)
	}
}

func TestTUIActiveChipPreviewProvenanceBadgesAndConflict(t *testing.T) {
	globalOptions := map[string]*api.Option{
		api.ToolchainOptionName:    mkOpt(api.ToolchainOptionName, api.OptionChoice, "arm-none-eabi").SetValues("arm-none-eabi", "host", "riscv-gcc"),
		api.TargetOSOptionName:     mkOpt(api.TargetOSOptionName, api.OptionString, ""),
		api.TargetTripleOptionName: mkOpt(api.TargetTripleOptionName, api.OptionString, ""),
	}
	pkgOptions := map[string]map[string]*api.Option{
		"//app": {
			"board": mkOpt("board", api.OptionChoice, "f539").SetValues("f539", "rv", "conflict"),
		},
	}
	py32 := api.ChipProfile{Name: "py32f539", PreferredToolchain: "arm-none-eabi", TargetOS: "none", TargetTriple: "arm-none-eabi"}
	rv := api.ChipProfile{Name: "rv32", PreferredToolchain: "riscv-gcc", TargetOS: "none", TargetTriple: "riscv32-unknown-elf"}
	conflictMsg := `active chip profile conflict: //chip/a declares "py32f539", //chip/b declares "rv32"`

	previewFn := func(cfg *config.ConfigFile) (config.Preview, bool) {
		board := "f539"
		if cfg != nil && cfg.Entries["//app"] != nil {
			if b, ok := cfg.Entries["//app"].Options["board"].(string); ok && b != "" {
				board = b
			}
		}
		switch board {
		case "rv":
			return config.Preview{
				ActivePackages: map[string]bool{"//app": true, "//chip/rv32": true},
				ActiveChip:     config.ActiveChipState{Known: true, Profile: rv, Owner: "//chip/rv32"},
			}, true
		case "conflict":
			return config.Preview{
				ActivePackages: map[string]bool{"//app": true, "//chip/a": true, "//chip/b": true},
				ActiveChip:     config.ActiveChipState{Known: true, Conflict: conflictMsg},
			}, true
		default:
			return config.Preview{
				ActivePackages: map[string]bool{"//app": true, "hl/hl-soc-sdk/chip/py32f539": true},
				ActiveChip:     config.ActiveChipState{Known: true, Profile: py32, Owner: "hl/hl-soc-sdk/chip/py32f539"},
			}, true
		}
	}

	initPrev, _ := previewFn(nil)
	m := NewModel(Input{Session: config.NewSession(config.SessionSpec{
		Catalog: &config.Catalog{
			Packages:      mkSources("//app"),
			Options:       pkgOptions,
			GlobalOptions: globalOptions,
		},
		Ports: config.Ports{
			LookupToolchain: func(name string) config.ToolchainInfo {
				if name == "arm-none-eabi" {
					return config.ToolchainInfo{TargetOS: "none", TargetTriple: "arm-none-eabi"}
				}
				return config.ToolchainInfo{}
			},
			EvaluateDraft: func(next *config.ResolvedProjectConfig, _ bool) (config.DraftSnapshot, error) {
				var cfg *config.ConfigFile
				if next != nil && len(next.Units) > 0 {
					cfg = next.Units[0].Config
				}
				prev, ok := previewFn(cfg)
				return config.DraftSnapshot{
					Units: map[string]config.UnitSnapshot{
						config.DefaultUnitName: {Preview: prev, HasPreview: ok},
					},
				}, nil
			},
		},
		Scopes: []config.ScopeSpec{{
			Name:             config.DefaultUnitName,
			Install:          true,
			Values:           map[string]map[string]any{"//app": {}},
			FocusActive:      true,
			InitialPreview:   initPrev,
			CurrentToolchain: "arm-none-eabi",
			GlobalValues:     map[string]any{},
		}},
	})})
	m.language = languageEnglish
	m.width = 120
	m.height = 36
	m.selectedPkg = GlobalPkgName
	m.buildOptionItems()

	if got := m.getValue(api.ToolchainOptionName); got != "arm-none-eabi" {
		t.Fatalf("initial toolchain = %v, want arm-none-eabi", got)
	}
	if dc := m.pkgDerivedCount(GlobalPkgName); dc != 3 {
		t.Fatalf("global derived count = %d, want 3 (toolchain, target_os, target_triple)", dc)
	}
	view := m.View()
	if !strings.Contains(view, "[← chip:py32f539]") {
		t.Fatalf("expected [← chip:py32f539] tag in view:\n%s", view)
	}
	if !strings.Contains(view, "← 3 derived") {
		t.Fatalf("expected '← 3 derived' header badge in view:\n%s", view)
	}

	m.choiceOpt = api.ToolchainOptionName
	detail := m.detailDialogContent()
	if !strings.Contains(detail, "chip profile py32f539 (hl/hl-soc-sdk/chip/py32f539)") {
		t.Fatalf("detail dialog missing chip source:\n%s", detail)
	}

	m.selectedPkg = "//app"
	m.buildOptionItems()
	m.setValue("board", "rv")
	m.selectedPkg = GlobalPkgName
	m.buildOptionItems()
	if got := m.getValue(api.ToolchainOptionName); got != "riscv-gcc" {
		t.Fatalf("after board=rv, toolchain = %v, want riscv-gcc", got)
	}
	if m.isOptionModified(api.ToolchainOptionName) || m.isOptionModified(api.TargetTripleOptionName) {
		t.Fatalf("cascaded chip globals must stay derived rather than modified (tc=%v, triple=%v)",
			m.isOptionModified(api.ToolchainOptionName), m.isOptionModified(api.TargetTripleOptionName))
	}
	if got := m.modifiedCount(); got != 1 {
		t.Fatalf("modifiedCount after board=rv = %d, want 1", got)
	}
	rvView := m.View()
	if !strings.Contains(rvView, "[← chip:rv32]") {
		t.Fatalf("expected [← chip:rv32] after board switch:\n%s", rvView)
	}

	m.selectedPkg = "//app"
	m.buildOptionItems()
	m.setValue("board", "conflict")
	m.selectedPkg = GlobalPkgName
	m.buildOptionItems()
	if m.isOptionModified(api.TargetOSOptionName) || m.isOptionModified(api.TargetTripleOptionName) {
		t.Fatalf("empty globals under conflict must not be marked modified")
	}
	conflictView := m.View()
	if !strings.Contains(conflictView, "<conflict>") {
		t.Fatalf("expected <conflict> in view:\n%s", conflictView)
	}
	if diag := m.toolchainDiagnostics(); !strings.Contains(diag, conflictMsg) {
		t.Fatalf("toolchainDiagnostics = %q, want conflict message", diag)
	}

	m.setValue(api.ToolchainOptionName, "arm-none-eabi")
	if diag := m.toolchainDiagnostics(); strings.Contains(diag, conflictMsg) {
		t.Fatalf("explicit toolchain should bypass chip conflict diagnostic: %q", diag)
	}
	if m.isOptionModified(api.TargetTripleOptionName) {
		t.Fatal("toolchain-derived target_triple must stay derived rather than modified")
	}
	tcView := m.View()
	if !strings.Contains(tcView, "[← tc:arm-none-eabi]") {
		t.Fatalf("expected [← tc:arm-none-eabi] for toolchain-derived targets:\n%s", tcView)
	}
}

func TestTUIMultiUnitChipScopeSwitchingAndChineseDetail(t *testing.T) {
	globalOptions := map[string]*api.Option{
		api.ToolchainOptionName:    mkOpt(api.ToolchainOptionName, api.OptionChoice, "arm-none-eabi").SetValues("arm-none-eabi", "host"),
		api.TargetOSOptionName:     mkOpt(api.TargetOSOptionName, api.OptionString, ""),
		api.TargetTripleOptionName: mkOpt(api.TargetTripleOptionName, api.OptionString, ""),
	}
	py32 := api.ChipProfile{Name: "py32f539", PreferredToolchain: "arm-none-eabi", TargetOS: "none", TargetTriple: "arm-none-eabi"}

	m := NewModel(Input{Session: config.NewSession(config.SessionSpec{
		MultiUnit: true,
		Catalog: &config.Catalog{
			Packages:      mkSources("//app", "//firmware"),
			Options:       map[string]map[string]*api.Option{"//app": {}, "//firmware": {}},
			GlobalOptions: globalOptions,
		},
		Scopes: []config.ScopeSpec{
			{
				Name:             "app",
				Install:          true,
				FocusActive:      true,
				InitialPreview:   config.Preview{ActivePackages: map[string]bool{"//app": true}, ActiveChip: config.ActiveChipState{Known: true, Profile: py32, Owner: "hl/hl-soc-sdk/chip/py32f539"}},
				CurrentToolchain: "arm-none-eabi",
			},
			{
				Name:             "firmware",
				Install:          true,
				FocusActive:      true,
				InitialPreview:   config.Preview{ActivePackages: map[string]bool{"//firmware": true}, ActiveChip: config.ActiveChipState{Known: true}},
				CurrentToolchain: "host",
			},
		},
	})})
	m.language = languageChinese
	m.width = 120
	m.height = 36

	if m.ActiveScopeName() != "app" {
		t.Fatalf("active scope = %q, want app", m.ActiveScopeName())
	}
	m.selectedPkg = GlobalPkgName
	m.buildOptionItems()
	if got := m.getValue(api.ToolchainOptionName); got != "arm-none-eabi" {
		t.Fatalf("app toolchain = %v, want arm-none-eabi", got)
	}
	m.choiceOpt = api.ToolchainOptionName
	detail := m.detailDialogContent()
	if !strings.Contains(detail, "芯片画像 py32f539 (hl/hl-soc-sdk/chip/py32f539)") {
		t.Fatalf("multi-unit app detail missing Chinese chip source:\n%s", detail)
	}

	m.SwitchScope(1)
	m.selectedPkg = GlobalPkgName
	m.buildOptionItems()
	if got := m.getValue(api.ToolchainOptionName); got != "host" {
		t.Fatalf("firmware toolchain = %v, want host", got)
	}
	if dc := m.pkgDerivedCount(GlobalPkgName); dc != 0 {
		t.Fatalf("firmware global derived count = %d, want 0", dc)
	}
}
