package config

import (
	"context"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestApplyBatchRepairsBrokenOptionWithUnsetBeforeSet(t *testing.T) {
	leaf := newConfigFile()
	leaf.SetOption("//app", "stale_removed_opt", true)
	appCtx := api.NewConfigContext("//app")
	appCtx.Option("active_opt").SetType(api.OptionBool).SetDefault(false)

	s := NewSession(SessionSpec{
		BaseLeaf: leaf,
		Catalog: &Catalog{
			Options: map[string]map[string]*api.Option{"//app": api.BindConfigOptions(appCtx)},
			InGraph: map[string]bool{"//app": true},
		},
	})
	edits, err := s.ApplyBatch(BatchEdit{
		Unsets: []UnsetEdit{{Pkg: "//app", Opt: "stale_removed_opt"}},
		Sets:   []SetEdit{{Pkg: "//app", Opt: "active_opt", Raw: "true"}},
	})
	if err != nil {
		t.Fatalf("ApplyBatch: %v", err)
	}
	if len(edits) != 2 || edits[0].Kind != "unset" || edits[1].Kind != "set" || edits[1].Value != true {
		t.Fatalf("edits = %+v", edits)
	}
	out, err := s.Commit(nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if out.HasExplicitOption("//app", "stale_removed_opt") {
		t.Fatalf("stale option survived unset: %+v", out.Entries["//app"])
	}
	if out.Entries["//app"].Options["active_opt"] != true {
		t.Fatalf("active_opt = %v, want true", out.Entries["//app"].Options["active_opt"])
	}
}

func TestFullASTActivateUnitAndUndo(t *testing.T) {
	fwCtx := api.NewConfigContext("//firmware")
	blOpt := fwCtx.Option("bootloader").SetType(api.OptionChoice).SetValues("none", "bundled", "external").SetDefault("none")
	safeOpt := fwCtx.Option("safe_mode").SetType(api.OptionBool).SetDefault(true)
	bootCtx := api.NewConfigContext("//boot")
	bootCtx.Option("rescue").SetType(api.OptionBool).SetDefault(false)

	cond := api.All(api.Eq("bootloader", "bundled"), api.Not(api.Enabled("safe_mode")))
	leaf := newConfigFile()
	leaf.HasUnitsField = true
	leaf.Units = map[string]*UnitConfig{
		"firmware": {Roots: []string{"//firmware"}},
		"boot":     {Roots: []string{"//boot"}},
	}

	evalSnap := func(next *ResolvedProjectConfig, includeActivity bool) (DraftSnapshot, error) {
		mode := "none"
		safe := true
		if fw := next.UnitMap["firmware"]; fw != nil && fw.Config != nil && fw.Config.Entries["//firmware"] != nil {
			opts := fw.Config.Entries["//firmware"].Options
			if v, ok := opts["bootloader"].(string); ok && v != "" {
				mode = v
			}
			if v, ok := opts["safe_mode"].(bool); ok {
				safe = v
			}
		}
		res, _ := api.BindCondition(cond, map[string]any{"bootloader": mode, "safe_mode": safe}, map[string]*api.Option{"bootloader": blOpt, "safe_mode": safeOpt})
		var consumers []string
		if res.Matched {
			consumers = []string{"firmware"}
		}
		return DraftSnapshot{
			Units: map[string]UnitSnapshot{
				"firmware": {
					HasPreview: true,
					Preview:    Preview{Roots: []string{"//firmware"}, ActivePackages: map[string]bool{"//firmware": true}},
				},
				"boot": {
					HasPreview:   true,
					InactiveUnit: !res.Matched,
					Consumers:    consumers,
					Preview:      Preview{Roots: []string{"//boot"}, ActivePackages: map[string]bool{"//boot": true}},
				},
			},
		}, nil
	}

	s := NewSession(SessionSpec{
		MultiUnit: true,
		BaseLeaf:  leaf,
		Catalog: &Catalog{
			Packages: []CatalogPackage{{Name: "//firmware"}, {Name: "//boot"}},
			Options: map[string]map[string]*api.Option{
				"//firmware": api.BindConfigOptions(fwCtx),
				"//boot":     api.BindConfigOptions(bootCtx),
			},
			UnitRequires: map[string][]api.BindUnitRequire{
				"//firmware": {{Condition: cond, Units: []string{"boot"}}},
			},
		},
		Ports: Ports{EvaluateDraft: evalSnap},
		Scopes: []ScopeSpec{
			{
				Name:           "firmware",
				Install:        true,
				Roots:          []string{"//firmware"},
				FocusActive:    true,
				InitialPreview: Preview{Roots: []string{"//firmware"}, ActivePackages: map[string]bool{"//firmware": true}},
			},
			{
				Name:           "boot",
				Install:        false,
				InactiveUnit:   true,
				Roots:          []string{"//boot"},
				FocusActive:    true,
				InitialPreview: Preview{Roots: []string{"//boot"}, ActivePackages: map[string]bool{"//boot": true}},
			},
		},
	})

	acts := s.InactiveUnitActivators("boot")
	if len(acts) != 1 || !acts[0].AutoSet || len(acts[0].Edits) != 2 {
		t.Fatalf("compound When/RequireUnit activators = %+v, want 1 AutoSet activator with 2 edits", acts)
	}

	res := s.ActivateUnit("boot")
	if !res.Activated || s.Scope("boot").InactiveUnit() {
		t.Fatalf("ActivateUnit = %+v, boot inactive=%v", res, s.Scope("boot").InactiveUnit())
	}
	if s.Scope("firmware").Get("//firmware", "bootloader") != "bundled" || s.Scope("firmware").Get("//firmware", "safe_mode") != false {
		t.Fatalf("firmware options not updated: bootloader=%v safe_mode=%v", s.Scope("firmware").Get("//firmware", "bootloader"), s.Scope("firmware").Get("//firmware", "safe_mode"))
	}

	if err := s.Scope("firmware").UndoSuggestion(); err != nil {
		t.Fatalf("UndoSuggestion after ActivateUnit: %v", err)
	}
	if !s.Scope("boot").InactiveUnit() || s.Scope("firmware").Get("//firmware", "bootloader") != "none" || s.Scope("firmware").Get("//firmware", "safe_mode") != true {
		t.Fatalf("UndoSuggestion did not restore compound state: boot inactive=%v", s.Scope("boot").InactiveUnit())
	}
}

func TestTogglePackageDirectAndUndo(t *testing.T) {
	appCtx := api.NewConfigContext("//app")
	appCtx.Option("wifi").SetType(api.OptionBool).SetDefault(false)
	deps := map[string][]string{"//app": {"//wifi"}, "//wifi": nil}
	idx := NewDependencyIndex(deps, func(from string, add func(string, api.Condition, string)) {
		if from == "//app" {
			add("//wifi", api.Enabled("wifi"), "")
		}
	})
	evalSnap := func(next *ResolvedProjectConfig, _ bool) (DraftSnapshot, error) {
		on := false
		if u := next.Units[0]; u != nil && u.Config != nil && u.Config.Entries["//app"] != nil {
			on, _ = u.Config.Entries["//app"].Options["wifi"].(bool)
		}
		active := map[string]bool{"//app": true}
		var activeDeps map[string][]string
		if on {
			active["//wifi"] = true
			activeDeps = map[string][]string{"//app": {"//wifi"}}
		}
		return DraftSnapshot{
			Units: map[string]UnitSnapshot{
				DefaultUnitName: {
					HasPreview: true,
					Preview:    Preview{Roots: []string{"//app"}, ActivePackages: active, ActiveDeps: activeDeps},
				},
			},
		}, nil
	}

	s := NewSession(SessionSpec{
		Catalog: &Catalog{
			Packages:     []CatalogPackage{{Name: "//app"}, {Name: "//wifi"}},
			Deps:         deps,
			Options:      map[string]map[string]*api.Option{"//app": api.BindConfigOptions(appCtx)},
			Dependencies: func() *DependencyIndex { return idx },
		},
		Ports: Ports{EvaluateDraft: evalSnap},
		Scopes: []ScopeSpec{{
			Name:           DefaultUnitName,
			Install:        true,
			Roots:          []string{"//app"},
			FocusActive:    true,
			InitialPreview: Preview{Roots: []string{"//app"}, ActivePackages: map[string]bool{"//app": true}},
		}},
	})
	u := s.Active()
	if got := u.PackageActivity("//app"); got != PackageMandatory {
		t.Fatalf("//app activity = %v, want PackageMandatory", got)
	}
	if got := u.PackageActivity("//wifi"); got != PackageInactive {
		t.Fatalf("//wifi activity = %v, want PackageInactive", got)
	}

	tr, err := u.TogglePackage(context.Background(), "//wifi")
	if err != nil || tr.Outcome != ToggleApplied || u.PackageActivity("//wifi") != PackageActiveOptional {
		t.Fatalf("TogglePackage enable = %+v, err=%v, activity=%v", tr, err, u.PackageActivity("//wifi"))
	}
	if err := u.UndoSuggestion(); err != nil || u.PackageActivity("//wifi") != PackageInactive {
		t.Fatalf("UndoSuggestion after TogglePackage = %v, activity=%v", err, u.PackageActivity("//wifi"))
	}
}

func TestActivateUnitUndoRestoresNonExplicitBaselineAndSequentialShowIf(t *testing.T) {
	rootCtx := api.NewConfigContext("//firmware")
	rootCtx.Option("enable_boot").SetType(api.OptionBool).SetDefault(true)
	rootCtx.Option("enable_feat").SetType(api.OptionBool).SetDefault(false)
	rootCtx.Option("feat_mode").SetValues("basic", "pro").SetDefault("basic").SetShowIf(api.Enabled("enable_feat"))

	overrideBootOff := newConfigFile()
	overrideBootOff.SetOption("//firmware", "enable_boot", false)

	evalSnap := func(next *ResolvedProjectConfig, _ bool) (DraftSnapshot, error) {
		fw := next.UnitMap["firmware"]
		bootOn := true
		featOn := false
		featMode := "basic"
		if fw != nil && fw.Config != nil && fw.Config.Entries["//firmware"] != nil {
			opts := fw.Config.Entries["//firmware"].Options
			if v, ok := opts["enable_boot"].(bool); ok {
				bootOn = v
			}
			if v, ok := opts["enable_feat"].(bool); ok {
				featOn = v
			}
			if v, ok := opts["feat_mode"].(string); ok {
				featMode = v
			}
		}
		return DraftSnapshot{
			Units: map[string]UnitSnapshot{
				"firmware": {
					HasPreview: true,
					Preview:    Preview{Roots: []string{"//firmware"}, ActivePackages: map[string]bool{"//firmware": true}},
				},
				"boot": {
					HasPreview:   true,
					InactiveUnit: !bootOn,
					Preview:      Preview{Roots: []string{"//boot"}, ActivePackages: map[string]bool{"//boot": true}},
				},
				"feat": {
					HasPreview:   true,
					InactiveUnit: !(featOn && featMode == "pro"),
					Preview:      Preview{Roots: []string{"//feat"}, ActivePackages: map[string]bool{"//feat": true}},
				},
			},
		}, nil
	}

	fwLeaf := newConfigFile()
	bootLeaf := newConfigFile()
	featLeaf := newConfigFile()
	base := newConfigFile()
	base.HasUnitsField = true
	base.Units = map[string]*UnitConfig{
		"firmware": {Roots: []string{"//firmware"}},
		"boot":     {Roots: []string{"//boot"}},
		"feat":     {Roots: []string{"//feat"}},
	}
	fwUnit := &ResolvedUnit{Name: "firmware", Install: true, Roots: []string{"//firmware"}, Config: fwLeaf.Clone(), Leaf: fwLeaf.Clone()}
	bootUnit := &ResolvedUnit{Name: "boot", Roots: []string{"//boot"}, Config: bootLeaf.Clone(), Leaf: bootLeaf.Clone()}
	featUnit := &ResolvedUnit{Name: "feat", Roots: []string{"//feat"}, Config: featLeaf.Clone(), Leaf: featLeaf.Clone()}
	resolved := &ResolvedProjectConfig{
		MultiUnit: true,
		Leaf:      base,
		Units:     []*ResolvedUnit{fwUnit, bootUnit, featUnit},
		UnitMap:   map[string]*ResolvedUnit{"firmware": fwUnit, "boot": bootUnit, "feat": featUnit},
		UnitOrder: []string{"firmware", "boot", "feat"},
	}

	s := NewSession(SessionSpec{
		MultiUnit: true,
		Resolved:  resolved,
		BaseLeaf:  base,
		Catalog: &Catalog{
			Packages: []CatalogPackage{{Name: "//firmware"}, {Name: "//boot"}, {Name: "//feat"}},
			Options:  map[string]map[string]*api.Option{"//firmware": api.BindConfigOptions(rootCtx)},
			UnitRequires: map[string][]api.BindUnitRequire{
				"//firmware": {
					{Condition: api.Enabled("enable_boot"), Units: []string{"boot"}},
					{Condition: api.All(api.Enabled("enable_feat"), api.Eq("feat_mode", "pro")), Units: []string{"feat"}},
				},
			},
		},
		Ports: Ports{EvaluateDraft: evalSnap},
		Scopes: []ScopeSpec{
			{
				Name:           "firmware",
				Install:        true,
				Roots:          []string{"//firmware"},
				LeafConfig:     fwLeaf,
				OverrideConfig: overrideBootOff,
				InitialPreview: Preview{Roots: []string{"//firmware"}, ActivePackages: map[string]bool{"//firmware": true}},
			},
			{
				Name:           "boot",
				InactiveUnit:   true,
				Roots:          []string{"//boot"},
				LeafConfig:     bootLeaf,
				InitialPreview: Preview{Roots: []string{"//boot"}, ActivePackages: map[string]bool{"//boot": true}},
			},
			{
				Name:           "feat",
				InactiveUnit:   true,
				Roots:          []string{"//feat"},
				LeafConfig:     featLeaf,
				InitialPreview: Preview{Roots: []string{"//feat"}, ActivePackages: map[string]bool{"//feat": true}},
			},
		},
	})

	resBoot := s.ActivateUnit("boot")
	if !resBoot.Activated || s.Scope("boot").InactiveUnit() {
		t.Fatalf("ActivateUnit(boot) = %+v, inactive=%v", resBoot, s.Scope("boot").InactiveUnit())
	}
	if err := s.Scope("firmware").UndoSuggestion(); err != nil {
		t.Fatalf("UndoSuggestion after ActivateUnit(boot): %v", err)
	}
	if !s.Scope("boot").InactiveUnit() || s.Scope("firmware").Get("//firmware", "enable_boot") != false {
		t.Fatalf("boot should be inactive with -s override restored after undo, got inactive=%v val=%v", s.Scope("boot").InactiveUnit(), s.Scope("firmware").Get("//firmware", "enable_boot"))
	}

	resFeat := s.ActivateUnit("feat")
	if !resFeat.Activated || s.Scope("feat").InactiveUnit() {
		t.Fatalf("ActivateUnit(feat) with sequential ShowIf = %+v, inactive=%v", resFeat, s.Scope("feat").InactiveUnit())
	}
	if err := s.Scope("firmware").UndoSuggestion(); err != nil {
		t.Fatalf("UndoSuggestion after ActivateUnit(feat): %v", err)
	}
	if !s.Scope("feat").InactiveUnit() {
		t.Fatal("feat should be inactive again after UndoSuggestion")
	}
}
