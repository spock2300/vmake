package config

import (
	"slices"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestMultiScopeSessionVerbsProvenanceAndKConfigCommit(t *testing.T) {
	opts := map[string]map[string]*api.Option{
		"app":    {"debug": mkOpt("debug", api.OptionBool, false)},
		"common": {"algo": mkOpt("algo", api.OptionChoice, "none").SetValues("none", "ecdsa", "ed25519")},
	}
	globalOpts := map[string]*api.Option{
		api.OptimizationOptionName: mkOpt(api.OptimizationOptionName, api.OptionChoice, "0").SetValues("0", "2", "3", "s"),
	}

	shared := newConfigFile()
	shared.SetOption("common", "algo", "ecdsa")
	extendsApp := newConfigFile()
	extendsApp.SetOption("", api.OptimizationOptionName, "2")

	leaf := newConfigFile()
	leaf.HasUnitsField = true
	leaf.Description = "leaf"
	leaf.Shared = &SharedConfig{Entries: map[string]*EntryConfig{"common": {Options: map[string]any{"algo": "ecdsa"}}}}
	leaf.SetUnitOption("app", "", api.OptimizationOptionName, "0")
	leaf.SetUnitOption("app", "app", "debug", true)
	leaf.SetUnitOption("app", "common", "algo", "ed25519")
	leaf.SetUnitOption("bootloader", "", api.OptimizationOptionName, "s")

	newMultiSession := func() *ConfigSession {
		return NewSession(SessionInput{
			MultiUnit:     true,
			BaseLeaf:      leaf.Clone(),
			Description:   leaf.Description,
			Options:       opts,
			GlobalOptions: globalOpts,
			KConfigs: map[string][]*api.KConfigEntry{
				"kernel": {&api.KConfigEntry{}},
			},
			Scopes: []WorkbenchScope{
				{
					Name:    "app",
					Install: true,
					Inherited: []ConfigTier{
						{Source: ProvenanceShared, Config: shared.Clone()},
						{Source: ProvenanceExtends, Config: extendsApp.Clone()},
					},
					LeafConfig: unitToConfigFile(leaf.Units["app"]),
				},
				{
					Name:    "bootloader",
					Install: false,
					Inherited: []ConfigTier{
						{Source: ProvenanceShared, Config: shared.Clone()},
					},
					LeafConfig: unitToConfigFile(leaf.Units["bootloader"]),
				},
			},
		})
	}

	t.Run("explicit unit edit keeps other units and shared intact", func(t *testing.T) {
		s := newMultiSession()
		app := s.Scope("app")
		app.Set(GlobalScope, api.OptimizationOptionName, "3")
		app.Set("app", "debug", false)

		out, err := s.Commit(nil)
		if err != nil {
			t.Fatal(err)
		}
		if out.Units["app"].Global.Options[api.OptimizationOptionName] != "3" {
			t.Fatalf("app optimization = %+v, want 3", out.Units["app"].Global)
		}
		if out.Units["app"].Entries["app"].Options["debug"] != false {
			t.Fatalf("app debug = %+v, want false", out.Units["app"].Entries["app"])
		}
		if out.Units["bootloader"].Global.Options[api.OptimizationOptionName] != "s" {
			t.Fatalf("bootloader optimization = %+v, want s", out.Units["bootloader"].Global)
		}
		if out.Shared == nil || out.Shared.Entries["common"].Options["algo"] != "ecdsa" {
			t.Fatalf("shared section was not preserved: %+v", out.Shared)
		}
	})

	t.Run("Revert masks inherited extends and shared values like Clear", func(t *testing.T) {
		s := newMultiSession()
		app := s.Scope("app")

		st := app.State(GlobalScope, api.OptimizationOptionName)
		if st.Provenance != ProvenanceUnit || !st.HasInherited || st.Inherited != "2" || st.InheritedProvenance != ProvenanceExtends {
			t.Fatalf("initial app optimization state = %+v", st)
		}

		app.Revert(GlobalScope, api.OptimizationOptionName)
		st = app.State(GlobalScope, api.OptimizationOptionName)
		if st.Value != "0" || st.Provenance != ProvenanceDefault || !st.Modified || st.LeafExplicit || !st.LeafCleared {
			t.Fatalf("after Revert optimization state = %+v", st)
		}

		app.Revert("common", "algo")
		stAlgo := app.State("common", "algo")
		if stAlgo.Value != "none" || stAlgo.Provenance != ProvenanceDefault || !stAlgo.Modified || stAlgo.LeafExplicit || !stAlgo.LeafCleared {
			t.Fatalf("after Revert algo state = %+v", stAlgo)
		}

		out, err := s.Commit(nil)
		if err != nil {
			t.Fatal(err)
		}
		if g := out.Units["app"].Global; g == nil {
			t.Fatal("expected the reverted optimization to be masked in the leaf")
		} else if v, exists := g.Options[api.OptimizationOptionName]; !exists || v != nil {
			t.Fatalf("reverted optimization = %v (exists %v), want an explicit null mask", v, exists)
		}
		if e := out.Units["app"].Entries["common"]; e == nil {
			t.Fatal("expected the reverted common option to be masked in the leaf")
		} else if v, exists := e.Options["algo"]; !exists || v != nil {
			t.Fatalf("reverted algo = %v (exists %v), want an explicit null mask", v, exists)
		}
	})

	t.Run("Clear writes JSON null mask when inherited tier defines option", func(t *testing.T) {
		s := newMultiSession()
		boot := s.Scope("bootloader")

		st := boot.State("common", "algo")
		if st.Value != "ecdsa" || st.Provenance != ProvenanceShared || st.LeafExplicit {
			t.Fatalf("initial boot algo state = %+v", st)
		}

		// Clear writes a null mask so the default ("none") takes effect.
		boot.Clear("common", "algo")
		st = boot.State("common", "algo")
		if st.Value != "none" || !st.LeafCleared || !st.Modified || st.Explicit {
			t.Fatalf("after Clear algo state = %+v", st)
		}

		// Clear on a non-inherited option removes the leaf key without writing null.
		boot.Clear(GlobalScope, api.OptimizationOptionName)
		stOpt := boot.State(GlobalScope, api.OptimizationOptionName)
		if stOpt.Value != "0" || stOpt.LeafCleared || !stOpt.Modified {
			t.Fatalf("after Clear non-inherited optimization state = %+v", stOpt)
		}

		out, err := s.Commit(nil)
		if err != nil {
			t.Fatal(err)
		}
		bootEntry := out.Units["bootloader"].Entries["common"]
		if bootEntry == nil {
			t.Fatal("expected null-masked common entry in bootloader leaf")
		}
		if v, exists := bootEntry.Options["algo"]; !exists || v != nil {
			t.Fatalf("expected explicit nil mask for common:algo, got exists=%v val=%v", exists, v)
		}
		if out.Units["bootloader"].Global != nil {
			if _, exists := out.Units["bootloader"].Global.Options[api.OptimizationOptionName]; exists {
				t.Fatalf("non-inherited cleared option must not leave null mask: %+v", out.Units["bootloader"].Global.Options)
			}
		}

		boot.Set("common", "algo", "ecdsa")
		boot.Reset("common", "algo")
		if s.HasChanges() || boot.Get("common", "algo") != "none" || !boot.State("common", "algo").LeafCleared {
			t.Fatalf("Reset did not restore committed null mask")
		}
	})

	t.Run("same effective value and mask are different leaf edits", func(t *testing.T) {
		s := newMultiSession()
		u := s.Scope("bootloader")
		u.Set("common", "algo", "ecdsa")
		if diff := u.Diff(); len(diff) != 1 || !diff[0].NewExplicit || diff[0].NewCleared || diff[0].Old != diff[0].New {
			t.Fatalf("override: %+v", diff)
		}
		u.Revert("common", "algo")
		if diff := u.Diff(); len(diff) != 1 || diff[0].NewExplicit || !diff[0].NewCleared {
			t.Fatalf("mask: %+v", diff)
		}
		u.Reset("common", "algo")
		s.SetDescription("new")
		u.SetKConfigText("kernel", "K=y\n")
		s.Scope("app").Clear("app", "debug")
		want := []Change{{Kind: ChangeDescription}, {ChangeOption, "app", "app", "debug"}, {ChangeKConfig, "bootloader", "kernel", ""}}
		if got := s.Changes(); !slices.Equal(got, want) || s.TotalModifiedCount() != len(want) {
			t.Fatalf("changes = %+v", got)
		}
		u.SetKConfigText("kernel", "")
		s.Scope("app").Reset("app", "debug")
		s.SetDescription("leaf")
		if s.HasChanges() || len(s.Changes()) != 0 {
			t.Fatalf("undo = %+v", s.Changes())
		}
	})

	t.Run("multi-unit KConfig edits persist independently per unit", func(t *testing.T) {
		s := newMultiSession()
		s.Scope("app").SelectPreset("kernel", "full")
		s.Scope("app").SetKConfigText("kernel", "CONFIG_FULL=y\n")
		s.Scope("bootloader").SetKConfigText("kernel", "CONFIG_BOOT=y\n")

		if !s.HasChanges() || s.TotalModifiedCount() != 2 || s.Scope("app").PkgModifiedCount("kernel") != 1 {
			t.Fatalf("want one persistent Kconfig edit per scope, got total=%d app=%d", s.TotalModifiedCount(), s.Scope("app").PkgModifiedCount("kernel"))
		}

		out, err := s.Commit(nil)
		if err != nil {
			t.Fatal(err)
		}
		appKC := out.Units["app"].Entries["kernel"]
		if appKC == nil || appKC.SelectedPreset != "full" || appKC.KConfig != "CONFIG_FULL=y\n" {
			t.Fatalf("app kconfig = %+v, want preset=full KConfig=CONFIG_FULL=y", appKC)
		}
		bootKC := out.Units["bootloader"].Entries["kernel"]
		if bootKC == nil || bootKC.KConfig != "CONFIG_BOOT=y\n" {
			t.Fatalf("bootloader kconfig = %+v, want KConfig=CONFIG_BOOT=y", bootKC)
		}
	})
}
