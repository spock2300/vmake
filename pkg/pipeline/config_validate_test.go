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
		{"", "levle", "global.options.levle: unknown global option (available: "},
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
