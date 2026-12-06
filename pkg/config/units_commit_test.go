package config

import (
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

// TestCommitMultiUnitLeafSparseSet covers the explicit/derived/inherited/reverted
// matrix the multi-unit leaf commit must preserve: only unit-scope explicit
// edits are written, reverted or non-explicit values are dropped, and inherited
// values are never materialised as unit overrides.
func TestCommitMultiUnitLeafSparseSet(t *testing.T) {
	opts := map[string]map[string]*api.Option{
		"app": {"debug": mkOpt("debug", api.OptionBool, false)},
	}
	globalOpts := map[string]*api.Option{
		api.OptimizationOptionName: mkOpt(api.OptimizationOptionName, api.OptionString, "0"),
	}
	leaf := newConfigFile()
	leaf.SetUnitOption("app", "", api.OptimizationOptionName, "2")
	leaf.SetUnitOption("app", "app", "debug", true)
	leaf.SetUnitOption("bootloader", "", api.OptimizationOptionName, "s")
	leaf.Description = "leaf"

	resolved := &ResolvedProjectConfig{Leaf: leaf}

	t.Run("explicit unit edit is kept", func(t *testing.T) {
		session := NewSession(SessionInput{
			Options:       opts,
			GlobalOptions: globalOpts,
			GlobalValues:  map[string]any{api.OptimizationOptionName: "0"},
		})
		session.Set(GlobalScope, api.OptimizationOptionName, "3")
		session.Set("app", "debug", true)

		out, err := CommitMultiUnitLeaf(newConfigFile(), resolved, []MultiUnitCommitScope{{
			Name:   "app",
			Editor: session,
		}})
		if err != nil {
			t.Fatal(err)
		}
		unit := out.Units["app"]
		if unit.Global == nil || unit.Global.Options[api.OptimizationOptionName] != "3" {
			t.Fatalf("explicit global edit was not written: %+v", unit.Global)
		}
		if unit.Entries["app"] == nil || unit.Entries["app"].Options["debug"] != true {
			t.Fatalf("explicit entry edit was not written: %+v", unit.Entries)
		}
	})

	t.Run("reverted unit override is dropped", func(t *testing.T) {
		session := NewSession(SessionInput{
			Options:       opts,
			GlobalOptions: globalOpts,
			GlobalValues:  map[string]any{api.OptimizationOptionName: "0"},
		})
		out, err := CommitMultiUnitLeaf(newConfigFile(), resolved, []MultiUnitCommitScope{{
			Name:         "app",
			Editor:       session,
			RevertGlobal: map[string]bool{api.OptimizationOptionName: true},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if global := out.Units["app"].Global; global != nil {
			if _, exists := global.Options[api.OptimizationOptionName]; exists {
				t.Fatalf("reverted override survived: %+v", global.Options)
			}
		}
	})

	t.Run("untouched scope keeps the existing leaf override", func(t *testing.T) {
		session := NewSession(SessionInput{
			Options:       opts,
			GlobalOptions: globalOpts,
		})
		out, err := CommitMultiUnitLeaf(newConfigFile(), resolved, []MultiUnitCommitScope{{
			Name:   "app",
			Editor: session,
		}})
		if err != nil {
			t.Fatal(err)
		}
		unit := out.Units["app"]
		if unit.Global == nil || unit.Global.Options[api.OptimizationOptionName] != "2" {
			t.Fatalf("existing leaf override was not preserved: %+v", unit.Global)
		}
	})
}
