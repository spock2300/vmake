package config

import (
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestFirstEditOfClearedOptions(t *testing.T) {
	leaf := newConfigFile()
	leaf.Global = &GlobalConfig{ClearedFields: map[string]bool{"options": true}}
	s := NewSession(SessionSpec{BaseLeaf: leaf, Catalog: &Catalog{GlobalOptions: map[string]*api.Option{"debug_info": mkOpt("debug_info", api.OptionBool, true)}}})
	s.Active().Set("", "debug_info", false)
	if got := s.Active().Get("", "debug_info"); got != false {
		t.Fatalf("first edit = %v", got)
	}
	out, err := s.Commit(nil)
	if err != nil || out.Global.ClearedFields["options"] || out.Global.Options["debug_info"] != false {
		t.Fatalf("committed %#v, %v", out.Global, err)
	}
}

func TestConfigSessionSetRevertDiffProvenanceAndCommit(t *testing.T) {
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

	base := newConfigFile()
	base.SetOption("app", "demo", "music")
	base.Description = "init"

	s := testSingleSession(singleSessionInput{
		Options:        pkgOpts,
		BaseLeaf:       base,
		DerivedOptions: map[string]map[string]any{"board": {"graphics": true}},
		DerivedOwners:  map[string]map[string]string{"board": {"graphics": "app"}},
		GlobalOptions:  globalOpts,
		ChipProfiles:   profiles,
		Description:    "init",
	})
	u := s.Active()

	if s.HasChanges() {
		t.Fatal("fresh session should have no changes")
	}
	if diff := u.Diff(); len(diff) != 0 {
		t.Fatalf("fresh session diff = %+v, want empty", diff)
	}

	if res, ok := u.Resolved("", api.ToolchainOptionName); !ok || res.Value != "tc-a" || res.Provenance != ProvenanceChip || res.Explicit {
		t.Fatalf("initial toolchain = %+v (ok=%v), want tc-a chip non-explicit", res, ok)
	}
	if res, ok := u.Resolved("board", "graphics"); !ok || res.Value != true || res.Provenance != ProvenanceDerived || res.Owner != "app" || res.Explicit {
		t.Fatalf("initial board/graphics = %+v (ok=%v), want true derived(app)", res, ok)
	}
	if res, ok := u.Resolved("app", "demo"); !ok || res.Value != "music" || res.Provenance != ProvenanceUnit || !res.Explicit {
		t.Fatalf("initial app/demo = %+v (ok=%v), want music unit explicit", res, ok)
	}

	u.Set("", api.ChipOptionName, "chip-b")
	if got := u.Get("", api.ToolchainOptionName); got != "tc-b" {
		t.Fatalf("cascaded toolchain = %v, want tc-b", got)
	}
	if u.IsExplicit("", api.ToolchainOptionName) {
		t.Fatal("cascaded toolchain should not be explicit")
	}
	if got := u.Get("", api.TargetTripleOptionName); got != "triple-b" {
		t.Fatalf("cascaded target_triple = %v, want triple-b", got)
	}

	u.Set("app", "debug", true)
	if !u.IsModified("app", "debug") || !u.IsExplicit("app", "debug") {
		t.Fatal("app/debug should be modified and explicit after Set")
	}
	u.Revert("app", "debug")
	if u.IsModified("app", "debug") || u.IsExplicit("app", "debug") {
		t.Fatal("app/debug should be clean after Revert")
	}

	diff := s.AllDiffs()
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

	committed, err := s.Commit(nil)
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

func TestFailedPreviewBlocksPublicationAndCanRetry(t *testing.T) {
	leaf := newConfigFile()
	r, err := ResolveProjectConfig(t.TempDir(), "", leaf)
	if err != nil {
		t.Fatal(err)
	}
	ok := false
	calls := 0
	s := NewSession(SessionSpec{
		Resolved: r,
		Ports: Ports{
			EvaluateDraft: func(*ResolvedProjectConfig, bool) (DraftSnapshot, error) {
				return DraftSnapshot{Units: map[string]UnitSnapshot{DefaultUnitName: {HasPreview: ok}}}, nil
			},
		},
		Scopes: []ScopeSpec{{Name: DefaultUnitName}},
	})
	s.Active().Set("//app", "flag", true)
	write := func(*ResolvedProjectConfig) error { calls++; return nil }
	if _, err := s.Commit(write); err == nil || !s.HasChanges() || calls != 0 {
		t.Fatalf("failed preview published: %v %d", err, calls)
	}
	ok = true
	if _, err := s.Commit(write); err != nil || s.HasChanges() || calls != 1 {
		t.Fatalf("retry: %v %d", err, calls)
	}
}

func TestSessionCachesSuccessfulPreviewOfUnchangedDraft(t *testing.T) {
	d := api.NewConfigContext("//app")
	d.Option("flag").SetDefault(false)
	calls := 0
	u := NewSession(SessionSpec{
		Catalog: &Catalog{Options: map[string]map[string]*api.Option{"//app": api.BindConfigOptions(d)}},
		Ports: Ports{
			EvaluateDraft: func(*ResolvedProjectConfig, bool) (DraftSnapshot, error) {
				calls++
				return DraftSnapshot{Units: map[string]UnitSnapshot{DefaultUnitName: {HasPreview: true}}}, nil
			},
		},
		Scopes: []ScopeSpec{{}},
	}).Active()
	for i := 0; i < 2; i++ {
		u.Revert("//app", "flag")
		u.RefreshPreview()
	}
	if calls != 1 {
		t.Fatalf("unchanged draft ran preview %d times", calls)
	}
	u.Set("//app", "flag", true)
	u.RefreshPreview()
	if calls != 2 {
		t.Fatalf("changed draft did not run preview; calls=%d", calls)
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

	s := testSingleSession(singleSessionInput{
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
	u := s.Active()
	if s.HasChanges() {
		t.Fatal("fresh session should have no changes")
	}
	if got := u.Get("", api.ToolchainOptionName); got != "arm-none-eabi" {
		t.Fatalf("toolchain = %v, want arm-none-eabi", got)
	}
	if got := u.SelectedToolchain(); got != "arm-none-eabi" {
		t.Fatalf("SelectedToolchain = %q, want arm-none-eabi", got)
	}
	if got := u.Get("", api.TargetOSOptionName); got != "none" {
		t.Fatalf("target_os = %v, want none", got)
	}
	if got := u.Get("", api.TargetTripleOptionName); got != "arm-none-eabi" {
		t.Fatalf("target_triple = %v, want arm-none-eabi", got)
	}
	if res, ok := u.Resolved("", api.ToolchainOptionName); !ok || res.Provenance != ProvenanceChip || res.Owner != "hl/hl-soc-sdk/chip/py32f539" || res.Explicit {
		t.Fatalf("resolved toolchain = %+v (ok=%v)", res, ok)
	}

	u.Set("//app", "board", "evb-rv")
	u.ApplyPreview(Preview{
		ActiveChip: ActiveChipState{
			Known:   true,
			Profile: rv,
			Owner:   "sdk/chip/rv32",
		},
	})
	if got := u.Get("", api.ToolchainOptionName); got != "riscv-gcc" {
		t.Fatalf("switched toolchain = %v, want riscv-gcc", got)
	}
	if got := u.Get("", api.TargetTripleOptionName); got != "riscv32-unknown-elf" {
		t.Fatalf("switched target_triple = %v, want riscv32-unknown-elf", got)
	}
	if u.IsExplicit("", api.ToolchainOptionName) {
		t.Fatal("cascaded toolchain must remain non-explicit")
	}
	committed, err := s.Commit(nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if committed.Global != nil && committed.Global.Toolchain != "" {
		t.Fatalf("derived toolchain must not be persisted: %+v", committed.Global)
	}

	conflictMsg := `active chip profile conflict: //a declares "py32f539", //b declares "rv32"`
	u.ApplyPreview(Preview{
		ActiveChip: ActiveChipState{
			Known:    true,
			Conflict: conflictMsg,
		},
	})
	if u.ChipConflict() != conflictMsg {
		t.Fatalf("ChipConflict = %q, want %q", u.ChipConflict(), conflictMsg)
	}
	if got := u.SelectedToolchain(); got != "" {
		t.Fatalf("conflict SelectedToolchain = %q, want empty", got)
	}
	if got := u.Get("", api.ToolchainOptionName); got != nil && got != "" {
		t.Fatalf("conflict Get(toolchain) = %v, want empty/nil", got)
	}
	if got := u.Get("", api.TargetTripleOptionName); got != nil && got != "" {
		t.Fatalf("conflict Get(target_triple) = %v, want empty/nil", got)
	}

	u.Set("", api.ToolchainOptionName, "arm-none-eabi")
	if u.ChipConflict() != "" || u.SelectedToolchain() != "arm-none-eabi" {
		t.Fatalf("explicit override over conflict = (tc=%q, conflict=%q)", u.SelectedToolchain(), u.ChipConflict())
	}
	u.Revert("", api.ToolchainOptionName)
	if u.ChipConflict() != conflictMsg || u.SelectedToolchain() != "" {
		t.Fatalf("after revert over conflict = (tc=%q, conflict=%q)", u.SelectedToolchain(), u.ChipConflict())
	}

	fwOpts := map[string]*api.Option{
		api.ChipOptionName:         mkOpt(api.ChipOptionName, api.OptionChoice, "py32f539").SetValues("py32f539"),
		api.ToolchainOptionName:    mkOpt(api.ToolchainOptionName, api.OptionChoice, "arm-none-eabi").SetValues("arm-none-eabi", "host"),
		api.TargetOSOptionName:     mkOpt(api.TargetOSOptionName, api.OptionString, ""),
		api.TargetTripleOptionName: mkOpt(api.TargetTripleOptionName, api.OptionString, ""),
	}
	fw := testSingleSession(singleSessionInput{
		Options:          map[string]map[string]*api.Option{},
		CurrentToolchain: "host",
		GlobalOptions:    fwOpts,
		GlobalValues:     map[string]any{},
		ChipProfiles:     map[string]api.ChipProfile{"py32f539": py32},
		ActiveChip:       ActiveChipState{Known: true},
		DisplayDefaults:  displayDefaults,
	}).Active()
	if got := fw.SelectedToolchain(); got != "host" {
		t.Fatalf("no-chip unit SelectedToolchain = %q, want host", got)
	}
	if _, ok := fw.CurrentChipProfile(); ok {
		t.Fatal("no-chip unit should not report an active chip profile")
	}
}

// testSingleSession keeps the old single-scope mapping available to tests only;
// production goes through (*Workbench).SessionInput -> NewSession.
type singleSessionInput struct {
	Options          map[string]map[string]*api.Option
	Values           map[string]map[string]any
	DerivedOptions   map[string]map[string]any
	DerivedOwners    map[string]map[string]string
	CurrentToolchain string
	GlobalOptions    map[string]*api.Option
	GlobalValues     map[string]any
	ChipProfiles     map[string]api.ChipProfile
	ActiveChip       ActiveChipState
	KConfigs         map[string][]*api.KConfigEntry
	Description      string
	DisplayDefaults  func(toolchain string) map[string]any
	BaseLeaf         *ConfigFile
	Inherited        []ConfigTier
	InitialPreview   Preview
	FocusActive      bool
	Preview          func(cfg *ConfigFile) (Preview, bool)
}

func testSingleSession(in singleSessionInput) *ConfigSession {
	preview := in.InitialPreview
	if in.ActiveChip.Known && !preview.ActiveChip.Known {
		preview.ActiveChip = in.ActiveChip
	}
	var ports Ports
	if in.DisplayDefaults != nil {
		ports.LookupToolchain = func(tcName string) ToolchainInfo {
			if tcName == "" {
				tcName = "host"
			}
			m := in.DisplayDefaults(tcName)
			if m == nil {
				return ToolchainInfo{Available: true}
			}
			osVal, _ := m[api.TargetOSOptionName].(string)
			tripleVal, _ := m[api.TargetTripleOptionName].(string)
			return ToolchainInfo{Available: true, TargetOS: osVal, TargetTriple: tripleVal}
		}
	}
	if in.Preview != nil {
		ports.EvaluateDraft = func(next *ResolvedProjectConfig, _ bool) (DraftSnapshot, error) {
			var cfg *ConfigFile
			if next != nil && len(next.Units) > 0 {
				cfg = next.Units[0].Config
			}
			prev, ok := in.Preview(cfg)
			return DraftSnapshot{Units: map[string]UnitSnapshot{DefaultUnitName: {Preview: prev, HasPreview: ok}}}, nil
		}
	}
	scope := ScopeSpec{
		Name:             DefaultUnitName,
		Install:          true,
		Inherited:        in.Inherited,
		LeafConfig:       in.BaseLeaf,
		Values:           in.Values,
		GlobalValues:     in.GlobalValues,
		DerivedOptions:   in.DerivedOptions,
		DerivedOwners:    in.DerivedOwners,
		CurrentToolchain: in.CurrentToolchain,
		InitialPreview:   preview,
		FocusActive:      in.FocusActive,
	}
	return NewSession(SessionSpec{
		MultiUnit:   false,
		BaseLeaf:    in.BaseLeaf,
		Description: in.Description,
		Catalog: &Catalog{
			Options:       in.Options,
			GlobalOptions: in.GlobalOptions,
			ChipProfiles:  in.ChipProfiles,
			KConfigs:      in.KConfigs,
		},
		Ports:  ports,
		Scopes: []ScopeSpec{scope},
	})
}
