package pipeline

import (
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestConditionalGlobalUsesEffectiveSchema(t *testing.T) {
	for _, tc := range []struct {
		option, def, key string
		invalid          bool
	}{{api.ChipOptionName, "a", "b", false}, {api.OptimizationOptionName, "0", "turbo", true}} {
		s := sessionFixture(t)
		app := s.ctx.DepGraph.Packages["//app"]
		setChipProfile(s.ctx.DepGraph.Packages["//dep"], api.ChipProfile{Name: "b"})
		app.Pkg.OnConfig(func(c *api.ConfigContext) {
			o := c.GlobalOption(tc.option).SetDefault(tc.def).SetValues(tc.def)
			if tc.invalid {
				o.SetValues(tc.def, tc.key)
			}
		})
		app.Pkg.AddRequiresBy(tc.option, api.Case(tc.key, "//dep"))
		err := CollectStaticConfig(s.ctx)
		if tc.invalid != (err != nil) || err != nil && !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: %v", tc.option, err)
		}
	}
}
func TestUndeclaredGlobalCannotDriveDependency(t *testing.T) {
	s := sessionFixture(t)
	s.ctx.DepGraph.Packages["//dep"].Pkg.OnConfig(func(c *api.ConfigContext) { c.GlobalOption("secret").SetDefault(true) })
	s.ctx.DepGraph.Packages["//app"].Pkg.AddRequiresIf(api.Enabled("secret"), "//dep")
	if err := CollectStaticConfig(s.ctx); err == nil || !strings.Contains(err.Error(), "secret") {
		t.Fatalf("undeclared global: %v", err)
	}
}
func TestStaticConditionsValidateEveryBranch(t *testing.T) {
	for _, tc := range []struct {
		name    string
		declare func(*api.Package)
		want    string
	}{
		{"short circuited", func(p *api.Package) { p.AddRequiresIf(api.Any(api.Enabled("flag"), api.Enabled("typo")), "//dep") }, "typo"},
		{"empty branch", func(p *api.Package) { p.AddRequiresBy("board", api.Case("typo"), api.Default("//dep")) }, "typo"},
		{"wrong type", func(p *api.Package) { p.AddRequiresIf(api.Eq("flag", 1), "//dep") }, "bool"},
		{"unknown default", func(p *api.Package) { p.AddRequiresBy("typo", api.Default("//dep")) }, "typo"},
		{"nested", func(p *api.Package) {
			p.AddRequiresIf(api.Not(api.All(api.Enabled("flag"), api.NotIn("board", "a", "b"))), "//dep")
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := sessionFixture(t)
			p := s.ctx.DepGraph.Packages["//dep"].Pkg
			p.OnConfig(func(c *api.ConfigContext) {
				c.Option("flag").SetDefault(true)
				c.Option("board").SetDefault("a").SetValues("a", "b")
			})
			tc.declare(p)
			err := CollectStaticConfig(s.ctx)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "//dep") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected package and %q, got %v", tc.want, err)
			}
		})
	}
}
