package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func benchEvalInput() EvalInput {
	schemas := map[string]PackageSchema{}
	order := []string{"//app", "//mid", "//leaf", "//util"}
	for _, name := range order {
		cfgCtx := api.NewConfigContext(name)
		for _, optName := range []string{"feature_a", "feature_b", "level", "flavor"} {
			cfgCtx.Option(optName).SetType(api.OptionString).SetDefault("base")
		}
		cfgCtx.Option("enabled").SetType(api.OptionBool).SetDefault(false)
		schemas[name] = PackageSchema{Name: name, Local: true, Options: api.BindConfigOptions(cfgCtx)}
	}
	cfg := &ConfigFile{
		Version: ConfigVersion,
		Global:  &GlobalConfig{Options: map[string]any{"jobs": 8}},
		Entries: map[string]*EntryConfig{
			"//app":  {Options: map[string]any{"feature_a": "app-a", "level": "app"}},
			"//mid":  {Options: map[string]any{"feature_b": "mid-b"}},
			"//leaf": {Options: map[string]any{"level": "leaf"}},
		},
	}
	return EvalInput{
		Tiers: []ConfigTier{
			{Source: ProvenanceExtends, Config: &ConfigFile{Version: ConfigVersion, Entries: map[string]*EntryConfig{
				"//mid": {Options: map[string]any{"level": "base"}},
			}}},
			{Source: ProvenanceUnit, Config: cfg},
		},
		Config:           cfg,
		GlobalOverrides:  map[string]any{"jobs": 12},
		PackageOverrides: map[string]map[string]any{"//app": {"flavor": "override"}},
		Packages:         schemas,
		GlobalOptions:    map[string]*api.Option{"jobs": api.NewConfigContext("//").GlobalOption("jobs").SetType(api.OptionInt).SetDefault(4)},
		Roots:            []string{"//app"},
		Active:           map[string]bool{"//app": true, "//mid": true, "//leaf": true, "//util": true},
		Order:            order,
	}
}

func BenchmarkEval(b *testing.B) {
	in := benchEvalInput()
	engine := NewConfigEngine()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := engine.Eval(in); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPackageValues(b *testing.B) {
	ec, err := NewConfigEngine().Eval(benchEvalInput())
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ec.PackageValues("//app"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBuildKeyOptions(b *testing.B) {
	ec, err := NewConfigEngine().Eval(benchEvalInput())
	if err != nil {
		b.Fatal(err)
	}
	needed := map[string]bool{"//app": true, "//mid": true, "//leaf": true}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ec.BuildKeyOptions(needed)
	}
}

func benchSession(b *testing.B) (*ConfigSession, *api.Option) {
	appCtx := api.NewConfigContext("//app")
	appCtx.Option("algo").SetType(api.OptionString).SetDefault("rsa")
	appCtx.Option("level").SetType(api.OptionString).SetDefault("low")
	opts := map[string]map[string]*api.Option{"//app": api.BindConfigOptions(appCtx)}
	leaf := newConfigFile()
	session := NewSession(SessionSpec{
		BaseLeaf: leaf,
		Catalog:  &Catalog{Options: opts},
		Scopes:   []ScopeSpec{{Name: DefaultUnitName, Install: true, LeafConfig: leaf}},
	})
	return session, opts["//app"]["level"]
}

func BenchmarkSessionSet(b *testing.B) {
	session, _ := benchSession(b)
	unit := session.Active()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		unit.Set("//app", "level", "high")
	}
}

func BenchmarkSessionCommit(b *testing.B) {
	session, _ := benchSession(b)
	session.Active().Set("//app", "level", "high")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := session.Commit(nil); err != nil {
			b.Fatal(err)
		}
	}
}

func TestEvalKeepsTheTopologyErrorOnTheValue(t *testing.T) {
	in := benchEvalInput()
	in.ConfigureDeps = func(string, *EffectiveConfig, map[string]bool) ([]DerivedWrite, error) {
		return nil, errors.New("configure-deps exploded")
	}
	ec, err := NewConfigEngine().Eval(in)
	if err == nil {
		t.Fatal("Eval = nil error, want the callback failure")
	}
	if ec == nil {
		t.Fatal("Eval returned no configuration alongside the error")
	}
	if got := ec.BlockingError(); got == nil || !strings.Contains(got.Error(), "configure-deps exploded") {
		t.Fatalf("BlockingError = %v, want the callback failure", got)
	}
	diags := ec.Diagnostics()
	if len(diags) != 1 || diags[0].Kind != DiagEvaluation || !diags[0].Blocking {
		t.Fatalf("diagnostics = %+v, want one blocking evaluation diagnostic", diags)
	}
}

func TestBuildKeyOptionsAgreesWithValue(t *testing.T) {
	ec, err := NewConfigEngine().Eval(benchEvalInput())
	if err != nil {
		t.Fatalf("Eval: %v", err)
	}
	needed := map[string]bool{"//app": true, "//mid": true, "//leaf": true}
	for pkg, opts := range ec.BuildKeyOptions(needed) {
		for name, got := range opts {
			want := ec.Value(Ref{Pkg: pkg, Option: name}).Value
			if !SameValue(got, want) {
				t.Fatalf("BuildKeyOptions[%s][%s] = %v, Value() = %v", pkg, name, got, want)
			}
			exported := ec.Export(pkg, ec.BuildGlobalValues())[name]
			if !SameValue(got, exported) {
				t.Fatalf("BuildKeyOptions[%s][%s] = %v, Export() = %v", pkg, name, got, exported)
			}
		}
	}
	if _, ok := ec.BuildKeyOptions(needed)["//util"]; ok {
		t.Fatal("BuildKeyOptions included a package outside the needed set")
	}
}

func BenchmarkSessionSetSameValue(b *testing.B) {
	session, _ := benchSession(b)
	unit := session.Active()
	unit.Set("//app", "level", "high")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		unit.Set("//app", "level", "high")
	}
}
