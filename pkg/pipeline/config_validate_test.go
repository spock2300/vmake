package pipeline

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func TestConfigWorkspaceFiltersOnlySharedAndBroadcastGlobals(t *testing.T) {
	ctx := sessionFixture(t).ctx
	ctx.DepGraph.Packages["//app"].Pkg.OnConfig(func(c *api.ConfigContext) {
		c.GlobalOption("board").SetDefault("revA")
	})
	project := ctx.Paths.ProjectDir
	leaf := &config.ConfigFile{
		HasUnitsField: true,
		Shared:        &config.SharedConfig{Global: &config.GlobalConfig{Options: map[string]any{"board": "revB"}}},
		Units:         map[string]*config.UnitConfig{"app": {Root: "//app"}, "boot": {Root: "//dep"}},
	}
	resolved, err := config.ResolveProjectConfig(project, filepath.Join(project, "configs", "default.json"), leaf)
	if err != nil {
		t.Fatal(err)
	}
	ws := ctx.Workspace()
	broadcast := EphemeralOverride{Opt: "board", Raw: "revC"}
	for _, tc := range []struct {
		overrides []EphemeralOverride
		want      string
	}{
		{nil, "revB"},
		{[]EphemeralOverride{broadcast}, "revC"},
		{[]EphemeralOverride{broadcast, {Unit: "app", Opt: "board", Raw: "revD"}}, "revD"},
	} {
		units, err := ws.Evaluate(EvaluateOptions{Resolved: resolved, Overrides: tc.overrides})
		if err != nil {
			t.Fatal(err)
		}
		if len(units) != 2 || units[0].Name != "app" || units[1].Name != "boot" {
			t.Fatalf("expected app and boot, got %v", units)
		}
		if got := units[0].Ctx.Values().GlobalValues()["board"]; got != tc.want {
			t.Errorf("app board = %v, want %s", got, tc.want)
		}
		if _, ok := units[1].Ctx.Values().GlobalValues()["board"]; ok {
			t.Error("boot inherited board from a filtered package")
		}
	}
	explicit := EphemeralOverride{Unit: "boot", Opt: "board", Raw: "revB"}
	for _, overrides := range [][]EphemeralOverride{{explicit}, {broadcast, explicit}, {explicit, broadcast}} {
		_, err := ws.Evaluate(EvaluateOptions{Resolved: resolved, Overrides: overrides})
		if err == nil || !strings.Contains(err.Error(), `unit "boot": global.options.board: unknown global option`) {
			t.Errorf("overrides %v: expected invalid explicit key, got %v", overrides, err)
		}
	}
	if got := resolved.UnitMap["boot"].Config.Global.Options["board"]; got != "revB" {
		t.Errorf("changed source configuration: %v", got)
	}
}

func TestConfigMisplacedGlobalInDependencyCondition(t *testing.T) {
	ctx := sessionFixture(t).ctx
	app := ctx.DepGraph.Packages["//app"]
	app.Deps = []string{"//dep"}
	declareBoard := func(c *api.ConfigContext) {
		c.GlobalOption("board").SetDefault("revA").SetValues("revA", "revB")
	}
	app.Pkg.OnConfig(declareBoard)
	app.Pkg.AddRequiresIf(api.Eq("board", "revB"), "//dep")
	ctx.DepGraph.Packages["//dep"].Pkg.OnConfig(declareBoard)
	ctx.Config.Global.Toolchain = "host"
	ctx.Config.SetOption("", "debug_info", "off")
	ctx.Config.SetOption("//app", "board", "private.value")
	ctx.Config.SetOption("//app", "another_key", true)
	ctx.Config.SetOption("//dep", "board", "private.value")
	if err := ApplyConfigured(ctx); err != nil {
		t.Fatal(err)
	}
	const want = "entries.//app.options.board: option is global; set it under global.options instead"
	check := func(stage string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(strings.ToLower(err.Error()), "private.value") {
			t.Errorf("%s: expected %q without the value, got %v", stage, want, err)
		}
	}
	_, err := BuildMultiUnitPlan(ctx, BuildOptions{})
	check("build", err)
	if globals := ReportGlobalValues(ctx); globals["debug_info"] != "off" || globals["board"] != "revA" {
		t.Errorf("wrong global facts for the failure report: %v", globals)
	}
	_, err = InspectProject(ctx, ProjectInspectOptions{Inspect: InspectOptions{FilterDeps: true}, IncludeTargets: true})
	check("inspect", err)
	_, err = InspectProject(ctx, ProjectInspectOptions{Inspect: InspectOptions{FilterDeps: true, ReadOnly: true}})
	check("inspect --no-targets", err)
	_, err = InspectProject(ctx, ProjectInspectOptions{Inspect: InspectOptions{FilterDeps: true, ConfigOnly: true}})
	check("query config", err)
	_, err = ValidateConfigStrict(ctx)
	check("config check", err)
	preview, _ := NewConfigPreviewer(ctx)(ctx.Config)
	check("preview", preview.Err)

	ctx.Config.UnsetOption("//app", "board")
	ctx.Config.UnsetOption("//app", "another_key")
	if _, err := BuildMultiUnitPlan(ctx, BuildOptions{}); err != nil {
		t.Errorf("inactive //dep entry blocked build: %v", err)
	}
}

func TestConfigPrebindReportPreservesValidValues(t *testing.T) {
	for _, tc := range []struct{ key, raw, want string }{
		{"legacy_key", "private-value", "unknown global option"},
		{"board", "private.value", "invalid choice (available: revA, revB)"},
		{"optimization", "private-value", "invalid choice"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			ctx.DepGraph.Packages["//app"].Pkg.OnConfig(func(c *api.ConfigContext) {
				c.GlobalOption("board").SetDefault("revA").SetValues("revA", "revB")
				c.GlobalOption("trace").SetDefault(true)
			})
			ctx.Config.Global.Toolchain = "host"
			ctx.Config.Global.Options = map[string]any{tc.key: tc.raw, "debug_info": "off", "trace": false}
			if err := ApplyConfigured(ctx); err != nil {
				t.Fatalf("could not bind valid report fields: %v", err)
			}
			globals := ReportGlobalValues(ctx)
			if _, found := globals[tc.key]; found || globals["debug_info"] != "off" || globals["trace"] != false || globals["toolchain"] != "host" {
				t.Errorf("invalid pre-build report projection: %v", globals)
			}
			if ctx.Config.Global.Options[tc.key] != tc.raw {
				t.Fatal("report projection changed the input configuration")
			}
			want := "global.options." + tc.key + ": " + tc.want
			if err := ValidateConfigValues(ctx, NeededSet{"//app": true}); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(strings.ToLower(err.Error()), tc.raw) {
				t.Errorf("expected safe validation error %q, got %v", want, err)
			}
			session := config.NewSession(ctx.Workspace().Workbench().SessionInput())
			if _, err := session.Active().Explain("//app"); err != nil {
				t.Fatal(err)
			}
			issues, err := session.CheckDraft(t.Context())
			if err != nil || len(issues) != 1 || !strings.Contains(issues[0], want) || strings.Contains(strings.ToLower(issues[0]), tc.raw) {
				t.Errorf("expected safe draft diagnostic %q, got %v, %v", want, issues, err)
			}
		})
	}
}

func TestConfigMacroErrorsDoNotExposeOptionValues(t *testing.T) {
	for _, tc := range []struct{ name, macro, value, want string }{
		{"invalid template result", "CONFIG_%s", "private.value", "global.options.board: invalid C macro name"},
		{"conflicting definitions", "CONFIG_SHARED", "private.value", "conflict between global.options.board and global.options.other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			ctx.DepGraph.Packages["//app"].Pkg.OnConfig(func(c *api.ConfigContext) {
				c.GlobalOption("board").SetDefault("a").SetMacroName(tc.macro)
				c.GlobalOption("other").SetDefault("b").SetMacroName("CONFIG_SHARED")
			})
			ctx.Config.SetOption("", "board", tc.value)
			err := Configure(ctx)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(strings.ToLower(err.Error()), tc.value) {
				t.Errorf("want %q without option values, got %v", tc.want, err)
			}
		})
	}
}

func TestConfigActiveOptionKeysMatchStrictCheck(t *testing.T) {
	for _, tc := range []struct{ pkg, key, want string }{
		{"//app", "wfi", "entries.//app.options.wfi: unknown option (available: lan, wifi)"},
		{"//app", "level", "entries.//app.options.level: option is global"},
		{"//app", "optimization", "entries.//app.options.optimization: option is global"},
		{"", "levle", "global.options.levle: unknown global option (available: assertions, debug_info, level, optimization)"},
		{"", "toolchain", "global.options.toolchain: set global.toolchain"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			ctx.DepGraph.Packages["//app"].Pkg.OnConfig(func(c *api.ConfigContext) {
				c.Option("wifi").SetDefault(false)
				c.Option("lan").SetDefault(true)
				c.GlobalOption("level").SetDefault("info")
			})
			if err := Configure(ctx); err != nil {
				t.Fatal(err)
			}
			needed := NeededSet{"//app": true}
			ctx.Config.SetOption("//dep", "typo", true)
			ctx.Config.SetOption("//missing", "typo", true)
			if err := ValidateConfigValues(ctx, needed); err != nil {
				t.Fatalf("inactive entries blocked the build: %v", err)
			}
			if tc.pkg == "" {
				ctx.Config.Global.Options[tc.key] = "private-value"
			} else {
				ctx.Config.SetOption(tc.pkg, tc.key, "private-value")
			}
			err := ValidateConfigValues(ctx, needed)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private-value") {
				t.Fatalf("expected %q without the value, got %v", tc.want, err)
			}
			issues, checkErr := ValidateConfigStrict(ctx)
			text := strings.Join(issues, "\n")
			if checkErr != nil || strings.Count(text, err.Error()) != 1 || !strings.Contains(text, "not reachable") || !strings.Contains(text, "not found") {
				t.Fatalf("strict check should add reachability issues to %q, got %v, %v", err, issues, checkErr)
			}
		})
	}
}
