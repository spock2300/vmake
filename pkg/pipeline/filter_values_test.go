package pipeline

import (
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func TestDependencyDispatchImplicitPlatform(t *testing.T) {
	for _, tc := range []struct {
		name string
		host bool
	}{{api.TargetOSOptionName, false}, {api.TargetTripleOptionName, false}, {api.TargetTripleOptionName, true}} {
		name := tc.name
		label := name
		if tc.host {
			label = "host_" + name
		}
		t.Run(label, func(t *testing.T) {
			s := sessionFixture(t)
			s.ctx.Config.Global.Toolchain = "host"
			app := s.ctx.DepGraph.Packages["//app"]
			app.Deps = []string{"//dep"}
			app.Pkg.OnConfig(func(c *api.ConfigContext) {
				opt := c.Option(name).SetValues("other")
				if tc.host {
					c.SetHostPackage(true)
					opt.SetDefault("other")
				}
			})
			app.Pkg.AddRequiresBy(name, api.Case("other"), api.Default("//dep"))
			if err := ApplyConfigured(s.ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := evalTopologicalConfig(s.ctx, []string{"//app"}, false); err != nil {
				t.Fatal(err)
			}
			if !containsString(s.ctx.packageDeps("//app"), "//dep") {
				t.Fatal("implicit platform did not select default branch")
			}
		})
	}
}

func TestFilterDependenciesSeesPackageGlobalOption(t *testing.T) {
	for _, test := range []struct {
		name   string
		global string
		entry  string
		needed bool
	}{
		{name: "configured global", global: "chip-b", needed: true},
		{name: "default global", needed: false},
		{name: "configured entry", entry: "chip-b", needed: true},
		{name: "entry overrides global", global: "chip-a", entry: "chip-b", needed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := sessionFixture(t)
			app := s.ctx.DepGraph.Packages["//app"]
			app.Pkg.OnConfig(func(ctx *api.ConfigContext) {
				ctx.GlobalOption(api.ChipOptionName).SetType(api.OptionChoice).
					SetDefault("chip-a").SetValues("chip-a", "chip-b")
			})
			app.Pkg.AddRequiresIf(api.Eq(api.ChipOptionName, "chip-b"), "//dep")
			if err := ApplyConfigured(s.ctx); err != nil {
				t.Fatal(err)
			}
			if test.global != "" {
				s.ctx.Config.Global.Options[api.ChipOptionName] = test.global
			}
			if test.entry != "" {
				config.SetEntry(s.ctx.Config, "//app", &config.EntryConfig{
					Options: map[string]any{api.ChipOptionName: test.entry},
				})
			}
			if _, err := evalTopologicalConfig(s.ctx, []string{"//app"}, false); err != nil {
				t.Fatal(err)
			}
			if got := containsString(s.ctx.packageDeps("//app"), "//dep"); got != test.needed {
				t.Fatalf("//dep needed = %v, want %v (deps=%v)", got, test.needed, s.ctx.packageDeps("//app"))
			}
		})
	}
}

func TestFilterDependenciesSeesSharedDeclaredGlobalOption(t *testing.T) {
	s := sessionFixture(t)
	app := s.ctx.DepGraph.Packages["//app"]
	dep := s.ctx.DepGraph.Packages["//dep"]
	leaf := localNode("//leaf")
	leaf.Source.Dir = t.TempDir()
	s.ctx.DepGraph.Packages["//leaf"] = leaf
	app.Deps = []string{"//dep"}
	app.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("sdcard").SetDefault(false)
	})
	app.Pkg.AddRequires("//dep")
	dep.Deps = []string{"//leaf"}
	dep.Pkg.OnConfig(func(ctx *api.ConfigContext) { ctx.GlobalOption("sdcard").SetDefault(false) })
	dep.Pkg.AddRequiresIf(api.Enabled("sdcard"), "//leaf")
	if err := s.ctx.Resolver.UpdateOrder(); err != nil {
		t.Fatal(err)
	}
	if err := ApplyConfigured(s.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := evalTopologicalConfig(s.ctx, []string{"//app"}, false); err != nil {
		t.Fatal(err)
	}
	if containsString(s.ctx.packageDeps("//dep"), "//leaf") {
		t.Fatalf("//leaf should be filtered out when sdcard=false, got deps=%v", s.ctx.packageDeps("//dep"))
	}
	if !containsString(dep.Deps, "//leaf") {
		t.Fatalf("eager dep.Deps must not be mutated, got %v", dep.Deps)
	}

	s2 := sessionFixture(t)
	app2 := s2.ctx.DepGraph.Packages["//app"]
	dep2 := s2.ctx.DepGraph.Packages["//dep"]
	leaf2 := localNode("//leaf")
	leaf2.Source.Dir = t.TempDir()
	s2.ctx.DepGraph.Packages["//leaf"] = leaf2
	app2.Deps = []string{"//dep"}
	app2.Pkg.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("sdcard").SetDefault(false)
	})
	app2.Pkg.AddRequires("//dep")
	dep2.Deps = []string{"//leaf"}
	dep2.Pkg.OnConfig(func(ctx *api.ConfigContext) { ctx.GlobalOption("sdcard").SetDefault(false) })
	dep2.Pkg.AddRequiresIf(api.Enabled("sdcard"), "//leaf")
	if err := s2.ctx.Resolver.UpdateOrder(); err != nil {
		t.Fatal(err)
	}
	s2.ctx.Config.Global.Options["sdcard"] = true
	if err := ApplyConfigured(s2.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := evalTopologicalConfig(s2.ctx, []string{"//app"}, false); err != nil {
		t.Fatal(err)
	}
	if !containsString(s2.ctx.packageDeps("//dep"), "//leaf") {
		t.Fatalf("//leaf should be kept when sdcard=true, got deps=%v", s2.ctx.packageDeps("//dep"))
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
