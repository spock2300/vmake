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
	opts := map[string]map[string]*api.Option{"//app": api.BindConfigOptions(appCtx)}
	leaf := newConfigFile()
	scope := ScopeSpec{Name: DefaultUnitName, Install: true, LeafConfig: leaf}
	if inherited != nil {
		scope.Inherited = []ConfigTier{{Source: ProvenanceExtends, Config: inherited}}
	}
	session := NewSession(SessionSpec{
		BaseLeaf: leaf,
		Catalog:  &Catalog{Options: opts},
		Scopes:   []ScopeSpec{scope},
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
	session := NewSession(SessionSpec{
		BaseLeaf: leaf,
		Catalog:  &Catalog{Options: map[string]map[string]*api.Option{"//app": api.BindConfigOptions(appCtx)}},
		Clear:    ClearDeletes,
		Scopes: []ScopeSpec{{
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
	session := NewSession(SessionSpec{
		BaseLeaf: leaf,
		Catalog:  &Catalog{Options: map[string]map[string]*api.Option{"//app": api.BindConfigOptions(appCtx)}},
		Scopes:   []ScopeSpec{{Name: "custom", Install: true, LeafConfig: leaf}},
	})
	unit := session.Active()
	if unit == nil || unit.Name() != "custom" {
		t.Fatalf("active scope = %+v, want custom", unit)
	}
	if got := unit.Get("//app", "algo"); got != "rsa" {
		t.Fatalf("initial algo = %v, want rsa", got)
	}
	unit.Set("//app", "algo", "ecdsa")
	if got := unit.Get("//app", "algo"); got != "ecdsa" {
		t.Fatalf("updated algo = %v, want ecdsa", got)
	}
}
