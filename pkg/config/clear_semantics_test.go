package config

import (
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func newClearSession(t *testing.T, inherited *ConfigFile) (*ConfigSession, *api.ConfigContext) {
	t.Helper()
	appCtx := api.NewConfigContext("//app")
	appCtx.Option("algo").SetType(api.OptionString).SetDefault("rsa")
	appCtx.Option("level").SetType(api.OptionString).SetDefault("low")
	opts := map[string]map[string]*api.Option{"//app": appCtx.GetOptions()}
	leaf := newConfigFile()
	scope := WorkbenchScope{Name: DefaultUnitName, Install: true, LeafConfig: leaf}
	if inherited != nil {
		scope.Inherited = []ConfigTier{{Source: ProvenanceExtends, Config: inherited}}
	}
	session := NewSession(SessionInput{
		BaseLeaf: leaf,
		Options:  opts,
		Scopes:   []WorkbenchScope{scope},
	})
	return session, appCtx
}

func TestClearWritesNullOnlyWhenAnInheritedLayerProvidesTheValue(t *testing.T) {
	inherited := newConfigFile()
	inherited.SetOption("//app", "algo", "ecdsa")

	session, _ := newClearSession(t, inherited)
	unit := session.Active()
	unit.Set("//app", "level", "high")
	unit.Clear("//app", "algo")
	unit.Clear("//app", "level")

	out, err := session.Commit(nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	entry := GetEntry(out, "//app")
	if value, exists := entry.Options["algo"]; !exists || value != nil {
		t.Fatalf("cleared inherited option = %v (exists %v), want an explicit null mask", value, exists)
	}
	if _, exists := entry.Options["level"]; exists {
		t.Fatalf("cleared local option survived as %v, want the key removed", entry.Options["level"])
	}
}

func TestClearWithoutInheritanceLeavesNoEntry(t *testing.T) {
	session, _ := newClearSession(t, nil)
	unit := session.Active()
	unit.Set("//app", "algo", "ecdsa")
	unit.Clear("//app", "algo")

	out, err := session.Commit(nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if entry, ok := out.Entries["//app"]; ok {
		if _, exists := entry.Options["algo"]; exists {
			t.Fatalf("cleared option survived: %+v", entry.Options)
		}
	}
}

func TestClearPolicyDeletesInsteadOfMasking(t *testing.T) {
	inherited := newConfigFile()
	inherited.SetOption("//app", "algo", "ecdsa")

	appCtx := api.NewConfigContext("//app")
	appCtx.Option("algo").SetType(api.OptionString).SetDefault("rsa")
	leaf := newConfigFile()
	session := NewSession(SessionInput{
		BaseLeaf: leaf,
		Options:  map[string]map[string]*api.Option{"//app": appCtx.GetOptions()},
		Clear:    ClearDeletes,
		Scopes: []WorkbenchScope{{
			Name:       DefaultUnitName,
			Install:    true,
			Inherited:  []ConfigTier{{Source: ProvenanceExtends, Config: inherited}},
			LeafConfig: leaf,
		}},
	})
	session.Active().Clear("//app", "algo")

	out, err := session.Commit(nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if entry, ok := out.Entries["//app"]; ok {
		if _, exists := entry.Options["algo"]; exists {
			t.Fatalf("ClearDeletes wrote %v, want the key removed", entry.Options["algo"])
		}
	}
}

func TestRevertUsesTheSameRuleAsClear(t *testing.T) {
	inherited := newConfigFile()
	inherited.SetOption("//app", "algo", "ecdsa")

	session, _ := newClearSession(t, inherited)
	unit := session.Active()
	unit.Revert("//app", "algo")

	out, err := session.Commit(nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	entry, ok := out.Entries["//app"]
	if !ok {
		t.Fatal("Revert of an inherited option left no entry, want an explicit null mask")
	}
	if value, exists := entry.Options["algo"]; !exists || value != nil {
		t.Fatalf("reverted inherited option = %v (exists %v), want an explicit null mask", value, exists)
	}
}

func TestReevalSkipsUnchangedInputs(t *testing.T) {
	inherited := newConfigFile()
	inherited.SetOption("//app", "algo", "ecdsa")
	session, _ := newClearSession(t, inherited)
	unit := session.Active()

	unit.Set("//app", "algo", "rsa")
	first := unit.curEC
	if first == nil {
		t.Fatal("no effective config after Set")
	}
	unit.Set("//app", "algo", "rsa")
	if got := unit.curEC; got != first {
		t.Fatal("a mutation that leaves the draft unchanged re-ran the evaluation")
	}
	unit.Set("//app", "algo", "ed25519")
	if got := unit.curEC; got == first {
		t.Fatal("a real change reused the cached evaluation")
	}
}

func TestSessionEvalIsTheLeafToValuesPath(t *testing.T) {
	appCtx := api.NewConfigContext("//app")
	appCtx.Option("algo").SetType(api.OptionString).SetDefault("rsa")
	leaf := newConfigFile()
	var sawLeaf *ConfigFile
	var sawScope ScopeInput
	calls := 0
	session := NewSession(SessionInput{
		BaseLeaf: leaf,
		Options:  map[string]map[string]*api.Option{"//app": appCtx.GetOptions()},
		Eval: func(l *ConfigFile, scope ScopeInput) (*EffectiveConfig, error) {
			calls++
			sawLeaf = l
			sawScope = scope
			ec := &EffectiveConfig{Globals: map[string]ResolvedOption{}}
			return ec, nil
		},
		Scopes: []WorkbenchScope{{Name: "custom", Install: true, LeafConfig: leaf}},
	})
	unit := session.Active()
	if unit == nil {
		t.Fatal("no active scope")
	}
	if sawLeaf == nil {
		t.Fatal("injected Eval was not called for the initial evaluation")
	}
	if sawScope.Name != "custom" || sawScope.Leaf == nil {
		t.Fatalf("scope input = %+v, want name custom and the draft leaf", sawScope)
	}
	before := calls
	unit.Set("//app", "algo", "ecdsa")
	if calls != before+1 || GetEntry(sawLeaf, "//app").Options["algo"] != "ecdsa" {
		t.Fatal("injected Eval did not receive the draft leaf after a mutation")
	}
}
