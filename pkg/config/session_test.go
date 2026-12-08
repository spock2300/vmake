package config

import (
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestConfigSessionSetUnsetDiffProvenanceAndCommit(t *testing.T) {
	globalOpts := map[string]*api.Option{
		api.ChipOptionName:         mkOpt(api.ChipOptionName, api.OptionChoice, "chip-a").SetValues("chip-a", "chip-b"),
		api.ToolchainOptionName:    mkOpt(api.ToolchainOptionName, api.OptionChoice, "tc-a").SetValues("tc-a", "tc-b"),
		api.TargetOSOptionName:     mkOpt(api.TargetOSOptionName, api.OptionString, ""),
		api.TargetTripleOptionName: mkOpt(api.TargetTripleOptionName, api.OptionString, ""),
		"build_profile":            mkOpt("build_profile", api.OptionChoice, "dev").SetValues("dev", "prod"),
	}
	pkgOpts := map[string]map[string]*api.Option{
		"app": {
			"demo":  mkOpt("demo", api.OptionChoice, "widgets").SetValues("widgets", "music"),
			"debug": mkOpt("debug", api.OptionBool, false),
		},
		"board": {
			"graphics": mkOpt("graphics", api.OptionBool, false),
		},
	}
	profiles := map[string]api.ChipProfile{
		"chip-a": {Name: "chip-a", PreferredToolchain: "tc-a", TargetOS: "none", TargetTriple: "triple-a"},
		"chip-b": {Name: "chip-b", PreferredToolchain: "tc-b", TargetOS: "none", TargetTriple: "triple-b"},
	}

	s := NewSession(SessionInput{
		Options:        pkgOpts,
		Values:         map[string]map[string]any{"app": {"demo": "music"}},
		DerivedOptions: map[string]map[string]any{"board": {"graphics": true}},
		DerivedOwners:  map[string]map[string]string{"board": {"graphics": "app"}},
		GlobalOptions:  globalOpts,
		GlobalValues:   map[string]any{},
		ChipProfiles:   profiles,
		Description:    "init",
	})

	if s.HasChanges() {
		t.Fatal("fresh session should have no changes")
	}
	if diff := s.Diff(); len(diff) != 0 {
		t.Fatalf("fresh session diff = %+v, want empty", diff)
	}

	// Verify initial resolved values and provenance from EffectiveConfig.
	if res, ok := s.Resolved("", api.ToolchainOptionName); !ok || res.Value != "tc-a" || res.Provenance != ProvenanceChip || res.Explicit {
		t.Fatalf("initial toolchain = %+v (ok=%v), want tc-a chip non-explicit", res, ok)
	}
	if res, ok := s.Resolved("board", "graphics"); !ok || res.Value != true || res.Provenance != ProvenanceDerived || res.Owner != "app" || res.Explicit {
		t.Fatalf("initial board/graphics = %+v (ok=%v), want true derived(app)", res, ok)
	}
	if res, ok := s.Resolved("app", "demo"); !ok || res.Value != "music" || res.Provenance != ProvenanceConfig || !res.Explicit {
		t.Fatalf("initial app/demo = %+v (ok=%v), want music config explicit", res, ok)
	}

	// Set chip -> cascades toolchain & target triple while keeping them non-explicit.
	s.Set("", api.ChipOptionName, "chip-b")
	if got := s.Get("", api.ToolchainOptionName); got != "tc-b" {
		t.Fatalf("cascaded toolchain = %v, want tc-b", got)
	}
	if s.IsExplicit("", api.ToolchainOptionName) {
		t.Fatal("cascaded toolchain should not be explicit")
	}
	if got := s.Get("", api.TargetTripleOptionName); got != "triple-b" {
		t.Fatalf("cascaded target_triple = %v, want triple-b", got)
	}

	// Set and then Unset a package option.
	s.Set("app", "debug", true)
	if !s.IsModified("app", "debug") || !s.IsExplicit("app", "debug") {
		t.Fatal("app/debug should be modified and explicit after Set")
	}
	s.Unset("app", "debug")
	if s.IsModified("app", "debug") || s.IsExplicit("app", "debug") {
		t.Fatal("app/debug should be clean after Unset")
	}

	// Diff should show only the chip change (and cascaded globals are not explicit changes).
	diff := s.Diff()
	if len(diff) == 0 {
		t.Fatal("expected non-empty diff after chip change")
	}
	foundChip := false
	for _, d := range diff {
		if d.Package == "" && d.Option == api.ChipOptionName {
			foundChip = true
			if d.Old != "chip-a" || d.New != "chip-b" {
				t.Fatalf("chip diff = %+v, want chip-a -> chip-b", d)
			}
		}
	}
	if !foundChip {
		t.Fatalf("diff missing chip change: %+v", diff)
	}

	// Commit produces sparse ConfigFile.
	base := newConfigFile()
	base.SetOption("app", "demo", "music")
	committed, err := s.Commit(base, nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if committed.Global == nil || committed.Global.Toolchain != "" {
		t.Fatalf("derived toolchain must not be persisted: %+v", committed.Global)
	}
	if committed.Global.Options[api.ChipOptionName] != "chip-b" {
		t.Fatalf("committed chip = %v, want chip-b", committed.Global.Options[api.ChipOptionName])
	}
	if _, ok := committed.Entries["board"]; ok {
		t.Fatalf("derived board option must remain sparse: %+v", committed.Entries["board"])
	}
	if committed.Entries["app"] == nil || committed.Entries["app"].Options["demo"] != "music" {
		t.Fatalf("explicit app/demo lost: %+v", committed.Entries["app"])
	}
}

func TestConfigSessionActiveChipStatePreviewAndConflict(t *testing.T) {
	globalOpts := map[string]*api.Option{
		api.ToolchainOptionName:    mkOpt(api.ToolchainOptionName, api.OptionChoice, "arm-none-eabi").SetValues("arm-none-eabi", "host", "riscv-gcc"),
		api.TargetOSOptionName:     mkOpt(api.TargetOSOptionName, api.OptionString, ""),
		api.TargetTripleOptionName: mkOpt(api.TargetTripleOptionName, api.OptionString, ""),
	}
	pkgOpts := map[string]map[string]*api.Option{
		"//app": {
			"board": mkOpt("board", api.OptionChoice, "evb-f539").SetValues("evb-f539", "evb-rv"),
		},
	}
	py32 := api.ChipProfile{Name: "py32f539", PreferredToolchain: "arm-none-eabi", TargetOS: "none", TargetTriple: "arm-none-eabi"}
	rv := api.ChipProfile{Name: "rv32", PreferredToolchain: "riscv-gcc", TargetOS: "none", TargetTriple: "riscv32-unknown-elf"}
	displayDefaults := func(tc string) map[string]any {
		switch tc {
		case "arm-none-eabi":
			return map[string]any{api.TargetOSOptionName: "none", api.TargetTripleOptionName: "arm-none-eabi"}
		case "riscv-gcc":
			return map[string]any{api.TargetOSOptionName: "none", api.TargetTripleOptionName: "riscv32-unknown-elf"}
		default:
			return nil
		}
	}

	s := NewSession(SessionInput{
		Options:          pkgOpts,
		Values:           map[string]map[string]any{"//app": {}},
		CurrentToolchain: "arm-none-eabi",
		GlobalOptions:    globalOpts,
		GlobalValues:     map[string]any{},
		ActiveChip: ActiveChipState{
			Known:   true,
			Profile: py32,
			Owner:   "hl/hl-soc-sdk/chip/py32f539",
		},
		DisplayDefaults: displayDefaults,
	})
	if s.HasChanges() {
		t.Fatal("fresh session should have no changes")
	}
	if got := s.Get("", api.ToolchainOptionName); got != "arm-none-eabi" {
		t.Fatalf("toolchain = %v, want arm-none-eabi", got)
	}
	if got := s.SelectedToolchain(); got != "arm-none-eabi" {
		t.Fatalf("SelectedToolchain = %q, want arm-none-eabi", got)
	}
	if got := s.Get("", api.TargetOSOptionName); got != "none" {
		t.Fatalf("target_os = %v, want none", got)
	}
	if got := s.Get("", api.TargetTripleOptionName); got != "arm-none-eabi" {
		t.Fatalf("target_triple = %v, want arm-none-eabi", got)
	}
	if res, ok := s.Resolved("", api.ToolchainOptionName); !ok || res.Provenance != ProvenanceChip || res.Owner != "hl/hl-soc-sdk/chip/py32f539" || res.Explicit {
		t.Fatalf("resolved toolchain = %+v (ok=%v)", res, ok)
	}

	s.Set("//app", "board", "evb-rv")
	s.ApplyPreview(Preview{
		ActiveChip: ActiveChipState{
			Known:   true,
			Profile: rv,
			Owner:   "sdk/chip/rv32",
		},
	})
	if got := s.Get("", api.ToolchainOptionName); got != "riscv-gcc" {
		t.Fatalf("switched toolchain = %v, want riscv-gcc", got)
	}
	if got := s.Get("", api.TargetTripleOptionName); got != "riscv32-unknown-elf" {
		t.Fatalf("switched target_triple = %v, want riscv32-unknown-elf", got)
	}
	if s.IsExplicit("", api.ToolchainOptionName) {
		t.Fatal("cascaded toolchain must remain non-explicit")
	}
	committed, err := s.Commit(newConfigFile(), nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if committed.Global != nil && committed.Global.Toolchain != "" {
		t.Fatalf("derived toolchain must not be persisted: %+v", committed.Global)
	}

	conflictMsg := `active chip profile conflict: //a declares "py32f539", //b declares "rv32"`
	s.ApplyPreview(Preview{
		ActiveChip: ActiveChipState{
			Known:    true,
			Conflict: conflictMsg,
		},
	})
	if s.ChipConflict() != conflictMsg {
		t.Fatalf("ChipConflict = %q, want %q", s.ChipConflict(), conflictMsg)
	}
	if got := s.SelectedToolchain(); got != "" {
		t.Fatalf("conflict SelectedToolchain = %q, want empty", got)
	}
	if got := s.Get("", api.ToolchainOptionName); got != nil && got != "" {
		t.Fatalf("conflict Get(toolchain) = %v, want empty/nil", got)
	}
	if got := s.Get("", api.TargetTripleOptionName); got != nil && got != "" {
		t.Fatalf("conflict Get(target_triple) = %v, want empty/nil", got)
	}

	s.Set("", api.ToolchainOptionName, "arm-none-eabi")
	if s.ChipConflict() != "" || s.SelectedToolchain() != "arm-none-eabi" {
		t.Fatalf("explicit override over conflict = (tc=%q, conflict=%q)", s.SelectedToolchain(), s.ChipConflict())
	}
	s.Unset("", api.ToolchainOptionName)
	if s.ChipConflict() != conflictMsg || s.SelectedToolchain() != "" {
		t.Fatalf("after unset over conflict = (tc=%q, conflict=%q)", s.SelectedToolchain(), s.ChipConflict())
	}

	fwOpts := map[string]*api.Option{
		api.ChipOptionName:         mkOpt(api.ChipOptionName, api.OptionChoice, "py32f539").SetValues("py32f539"),
		api.ToolchainOptionName:    mkOpt(api.ToolchainOptionName, api.OptionChoice, "arm-none-eabi").SetValues("arm-none-eabi", "host"),
		api.TargetOSOptionName:     mkOpt(api.TargetOSOptionName, api.OptionString, ""),
		api.TargetTripleOptionName: mkOpt(api.TargetTripleOptionName, api.OptionString, ""),
	}
	fw := NewSession(SessionInput{
		Options:          map[string]map[string]*api.Option{},
		CurrentToolchain: "host",
		GlobalOptions:    fwOpts,
		GlobalValues:     map[string]any{},
		ChipProfiles:     map[string]api.ChipProfile{"py32f539": py32},
		ActiveChip:       ActiveChipState{Known: true},
		DisplayDefaults:  displayDefaults,
	})
	if got := fw.SelectedToolchain(); got != "host" {
		t.Fatalf("no-chip unit SelectedToolchain = %q, want host", got)
	}
	if _, ok := fw.CurrentChipProfile(); ok {
		t.Fatal("no-chip unit should not report an active chip profile")
	}
}
