package pipeline

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func TestBroadcastOverridesSkipPresentation(t *testing.T) {
	root := sessionFixture(t).ctx
	calls := 0
	root.DepGraph.Packages["//app"].Pkg.OnConfigureDeps(func(*api.DepConfigContext) { calls++ })
	root.DepGraph.Packages["//app"].Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("flag").SetDefault(false) })
	if err := CollectStaticConfig(root); err != nil {
		t.Fatal(err)
	}
	r := &config.ResolvedProjectConfig{MultiUnit: true, UnitOrder: []string{"a", "b"}}
	units := map[string]*RuntimeContext{}
	for _, name := range r.UnitOrder {
		units[name] = newUnitRuntimeContext(root, &config.ResolvedUnit{Name: name, Config: emptyConfig(), Roots: []string{"//app"}})
	}
	calls = 0
	flag := func(raw string) EphemeralOverride { return EphemeralOverride{Pkg: "//app", Opt: "flag", Raw: raw} }
	if err := applyUnitOverrides(r, units, []EphemeralOverride{flag("true"), flag("false"), flag("true")}); err != nil {
		t.Fatal(err)
	}
	for name, ctx := range units {
		if config.GetEntry(ctx.Config, "//app").Options["flag"] != true {
			t.Fatal(name)
		}
	}
	if calls != len(units) {
		t.Errorf("2 units x 3 broadcasts ran OnConfigureDeps %d times, want once per unit", calls)
	}
	if err := applyUnitOverrides(r, units, []EphemeralOverride{flag("bad-bool"), {Unit: "absent"}}); err == nil || !strings.Contains(err.Error(), `unit "a"`) {
		t.Fatalf("first error: %v", err)
	}
}

func TestMutateConfigReopensCommittedUnit(t *testing.T) {
	ctx := sessionFixture(t).ctx
	ctx.WorkDir = ctx.Paths.ProjectDir
	path := filepath.Join(ctx.WorkDir, "configs", "default.json")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"units":{"app":{"root":"//app","entries":{"//app":{"options":{"flag":false}}}},"other":{"root":"//dep"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	r, _, err := config.LoadResolvedProjectWithOverride(ctx.WorkDir, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx.Config, ctx.ResolvedConfig, ctx.ConfigPath = r.Leaf, r, path
	ctx.facts().options = map[string]map[string]*api.Option{"//app": {"flag": testBoolOption()}}
	ws := ctx.Workspace()
	for _, want := range []bool{true, false} {
		if _, err := MutateConfig(ctx, ConfigMutation{Sets: []SetItem{{Unit: "app", Pkg: "//app", Opt: "flag", Raw: strconv.FormatBool(want)}}}); err != nil {
			t.Fatal(err)
		}
		after := ws.ConfigSession()
		u := ctx.ResolvedConfig.UnitMap["app"]
		for name, got := range map[string]any{"project": ctx.Config.Units["app"].Entries["//app"].Options["flag"], "leaf": u.Leaf.Entries["//app"].Options["flag"], "merged": u.Config.Entries["//app"].Options["flag"], "reopened": after.Scope("app").Get("//app", "flag")} {
			if got != want {
				t.Errorf("%s = %v, want %v", name, got, want)
			}
		}
		if after.HasChanges() {
			t.Error("reopened dirty")
		}
	}
}

func TestWorkbenchEvaluatorPreservesHostPackagePlatform(t *testing.T) {
	ctx := sessionFixture(t).ctx
	ctx.facts().hostFlags = map[string]bool{"//dep": true}
	d := api.NewConfigContext("//dep")
	d.Option("flag").SetDefault(false)
	ctx.facts().options = map[string]map[string]*api.Option{"//dep": d.GetOptions()}
	ctx.Config.Global = &config.GlobalConfig{Options: map[string]any{"target_os": "none"}}
	in := ctx.Workspace().Workbench().SessionInput()
	if in.Eval == nil {
		t.Fatal("workspace did not bind a draft evaluator")
	}
	scope := config.NewSession(in).Active()
	scope.Set("//dep", "flag", true)
	if got := scope.Value(config.Ref{Pkg: "//dep", Option: "target_os"}).Value; got != runtime.GOOS {
		t.Fatalf("host package platform = %v, want %s", got, runtime.GOOS)
	}
}

func TestSetAndSessionEditCommitTheSameLeaf(t *testing.T) {
	s := sessionFixture(t)
	ctx := s.ctx
	optCtx := api.NewConfigContext("//app")
	optCtx.Option("mode").SetType(api.OptionString).SetDefault("slow")
	if ctx.facts().options == nil {
		ctx.facts().options = map[string]map[string]*api.Option{}
	}
	ctx.facts().options["//app"] = optCtx.GetOptions()

	fromSession := testSessionFromWorkbench(ctx.Workspace().Workbench())
	fromSession.Active().Set("//app", "mode", "fast")
	committed, err := fromSession.Commit(nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	sessionValue := config.GetEntry(committed, "//app").Options["mode"]

	if _, err := MutateConfig(ctx, ConfigMutation{Sets: []SetItem{{Pkg: "//app", Opt: "mode", Raw: "fast"}}}); err != nil {
		t.Fatalf("MutateConfig: %v", err)
	}
	setValue := config.GetEntry(ctx.Config, "//app").Options["mode"]
	if !reflect.DeepEqual(setValue, sessionValue) {
		t.Fatalf("--set wrote %v, session wrote %v", setValue, sessionValue)
	}
}

func TestSetAndWorkbenchSessionAgreeOnStateAndDiff(t *testing.T) {
	s := sessionFixture(t)
	ctx := s.ctx
	optCtx := api.NewConfigContext("//app")
	optCtx.Option("mode").SetType(api.OptionString).SetDefault("slow")
	if ctx.facts().options == nil {
		ctx.facts().options = map[string]map[string]*api.Option{}
	}
	ctx.facts().options["//app"] = optCtx.GetOptions()

	session := testSessionFromWorkbench(ctx.Workspace().Workbench())
	session.Active().Set("//app", "mode", "fast")
	tuiState := session.Active().State("//app", "mode")
	tuiDiff := session.Active().Diff()
	if tuiState.Value != "fast" || !tuiState.Explicit {
		t.Fatalf("session state = %+v", tuiState)
	}
	if len(tuiDiff) != 1 || tuiDiff[0].Option != "mode" || tuiDiff[0].New != "fast" || !tuiDiff[0].NewExplicit {
		t.Fatalf("session diff = %+v", tuiDiff)
	}

	if _, err := MutateConfig(ctx, ConfigMutation{Sets: []SetItem{{Pkg: "//app", Opt: "mode", Raw: "fast"}}}); err != nil {
		t.Fatalf("MutateConfig: %v", err)
	}
	after := ctx.Workspace().ConfigSession()
	setState := after.Active().State("//app", "mode")
	if setState.Value != tuiState.Value || setState.Explicit != tuiState.Explicit {
		t.Fatalf("--set state = %+v, session state = %+v", setState, tuiState)
	}
	if diff := after.Active().Diff(); len(diff) != 0 {
		t.Fatalf("committed session reports pending changes: %+v", diff)
	}
}
