package pipeline

import (
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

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
