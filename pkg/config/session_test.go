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
