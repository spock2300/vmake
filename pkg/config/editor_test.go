package config

import (
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func mkOpt(name string, t api.OptionType, def any) *api.Option {
	return (&api.Option{}).SetType(t).SetDefault(def)
}

func TestHeadlessSessionSparseCommitAndChipCascade(t *testing.T) {
	globalOpts := map[string]*api.Option{
		api.ChipOptionName:         mkOpt(api.ChipOptionName, api.OptionChoice, "chip-a").SetValues("chip-a", "chip-b"),
		api.ToolchainOptionName:    mkOpt(api.ToolchainOptionName, api.OptionChoice, "tc-a").SetValues("tc-a", "tc-b"),
		"build_profile":            mkOpt("build_profile", api.OptionChoice, "dev").SetValues("dev", "prod"),
		api.TargetTripleOptionName: mkOpt(api.TargetTripleOptionName, api.OptionString, ""),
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
		GlobalOptions:  globalOpts,
		ChipProfiles:   profiles,
		Description:    "init",
	})
	u := s.Active()

	if s.HasChanges() {
		t.Fatal("initial session should not report changes")
	}
	if got := u.Get("", api.ToolchainOptionName); got != "tc-a" {
		t.Fatalf("derived toolchain = %v, want tc-a", got)
	}
	if got := u.Get("board", "graphics"); got != true {
		t.Fatalf("derived board/graphics = %v, want true", got)
	}

	u.Set("", api.ChipOptionName, "chip-b")
	if got := u.Get("", api.ToolchainOptionName); got != "tc-b" {
		t.Fatalf("cascaded toolchain = %v, want tc-b", got)
	}
	if !u.IsDerivedGlobal(api.ToolchainOptionName) {
		t.Fatal("cascaded toolchain should remain derived")
	}

	committed, err := s.Commit(nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if committed.Global == nil || committed.Global.Toolchain != "" {
		t.Fatalf("derived toolchain must not be persisted in Global.Toolchain: %+v", committed.Global)
	}
	if committed.Global.Options[api.ChipOptionName] != "chip-b" {
		t.Fatalf("explicit chip = %v, want chip-b", committed.Global.Options[api.ChipOptionName])
	}
	if _, ok := committed.Entries["board"]; ok {
		t.Fatalf("untouched derived board options must remain sparse: %+v", committed.Entries["board"])
	}
	if committed.Entries["app"] == nil || committed.Entries["app"].Options["demo"] != "music" {
		t.Fatalf("explicit app/demo lost: %+v", committed.Entries["app"])
	}
}

func TestConfigFileSetUnsetAndParseFlags(t *testing.T) {
	unit, pkg, opt, val, err := ParseUnitSetFlag("vendor/pkg:opt=true")
	if err != nil || unit != "" || pkg != "vendor/pkg" || opt != "opt" || val != "true" {
		t.Fatalf("ParseUnitSetFlag = (%q, %q, %q, %q, %v)", unit, pkg, opt, val, err)
	}
	uUnit, uPkg, uOpt, err := ParseUnitUnsetFlag("vendor/pkg:opt")
	if err != nil || uUnit != "" || uPkg != "vendor/pkg" || uOpt != "opt" {
		t.Fatalf("ParseUnitUnsetFlag = (%q, %q, %q, %v)", uUnit, uPkg, uOpt, err)
	}

	cfg := newConfigFile()
	cfg.SetOption("", "optimization", "2")
	cfg.SetOption("app", "flag", true)
	if !cfg.HasExplicitOption("", "optimization") || !cfg.HasExplicitOption("app", "flag") {
		t.Fatal("HasExplicitOption returned false for set option")
	}
	cfg.UnsetUnitOption("", "", "optimization", false)
	cfg.UnsetUnitOption("", "app", "flag", false)
	PruneEmptyEntries(cfg)
	if cfg.Global != nil || len(cfg.Entries) != 0 {
		t.Fatalf("expected pruned empty config, got Global=%+v Entries=%+v", cfg.Global, cfg.Entries)
	}
}

func TestSameValueAndCloneNestedAny(t *testing.T) {
	if !SameValue(4, float64(4)) {
		t.Fatal("SameValue should treat int(4) and float64(4) as equal")
	}
	if SameValue(true, false) {
		t.Fatal("differing bools should not be equal")
	}

	srcVals := map[string]map[string]any{"p": {"x": 1}}
	dstVals := CloneNestedMap(srcVals)
	dstVals["p"]["x"] = 99
	if srcVals["p"]["x"] == 99 {
		t.Fatal("CloneNestedMap should isolate original from mutations")
	}
}

func TestApplyDerivedOptionsPreservesOrigBaselineAcrossCascadeAndRevert(t *testing.T) {
	pkgOpts := map[string]map[string]*api.Option{
		"firmware": {"graphics_accel": mkOpt("graphics_accel", api.OptionBool, true)},
		"board":    {"gpu": mkOpt("gpu", api.OptionBool, false)},
	}
	s := testSingleSession(singleSessionInput{
		Options:        pkgOpts,
		Values:         map[string]map[string]any{},
		DerivedOptions: map[string]map[string]any{"board": {"gpu": true}},
	})
	u := s.Active()
	if s.HasChanges() || u.IsModified("board", "gpu") || !u.HasDerivedDefault("board", "gpu") {
		t.Fatal("initial derived option should not be modified")
	}

	u.Set("firmware", "graphics_accel", false)
	u.ApplyDerived(nil, nil)
	if got := u.Get("board", "gpu"); got != false {
		t.Fatalf("cascaded board/gpu = %v, want false", got)
	}
	if u.IsModified("board", "gpu") {
		t.Fatal("cascaded non-explicit board/gpu must not be marked modified")
	}

	u.Set("board", "gpu", true)
	if !u.IsModified("board", "gpu") || !u.IsExplicit("board", "gpu") {
		t.Fatal("manual edit on board/gpu after cascade must be explicit and modified")
	}

	u.Reset("firmware", "graphics_accel")
	u.ApplyDerived(map[string]map[string]any{"board": {"gpu": true}}, nil)
	if got := u.Orig("board", "gpu"); got != true {
		t.Fatalf("Orig(board/gpu) corrupted to %v, want true", got)
	}
	if !u.IsModified("board", "gpu") {
		t.Fatal("explicit board/gpu override should still report modified until reset")
	}

	u.Reset("board", "gpu")
	if u.IsModified("board", "gpu") || s.HasChanges() || !u.HasDerivedDefault("board", "gpu") {
		t.Fatalf("after resetting board/gpu, session should be clean and derived again (modified=%v changes=%v)", u.IsModified("board", "gpu"), s.HasChanges())
	}
}
