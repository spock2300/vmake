package pipeline

import (
	"slices"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func guidanceFixture(t *testing.T, declare func(*api.Package, *api.Package)) *config.ConfigSession {
	t.Helper()
	s := sessionFixture(t)
	app := s.ctx.DepGraph.Packages["//app"]
	dep := s.ctx.DepGraph.Packages["//dep"]
	app.Deps = []string{"//dep"}
	s.ctx.Config.Global.Toolchain = "host"
	declare(app.Pkg, dep.Pkg)
	if err := s.ctx.Resolver.UpdateOrder(); err != nil {
		t.Fatal(err)
	}
	if err := Configure(s.ctx); err != nil {
		t.Fatal(err)
	}
	return config.NewSession(s.ctx.Workspace().Workbench().SessionInput())
}

func alternatives(app, dep *api.Package) {
	app.OnConfig(func(c *api.ConfigContext) { c.Option("wifi").SetDefault(false); c.Option("lan").SetDefault(false) })
	app.AddRequiresIf(api.Enabled("wifi"), "//dep").AddRequiresIf(api.Enabled("lan"), "//dep")
	dep.OnConfig(func(c *api.ConfigContext) { c.Option("log").SetDefault(false) })
}

func TestExplainFilteredPackage(t *testing.T) {
	u := guidanceFixture(t, alternatives).Active()
	e, err := u.Explain("//dep")
	if err != nil || e.Active || len(e.Incoming) != 1 || e.Incoming[0].Matched || len(e.Incoming[0].Conditions) != 2 {
		t.Fatalf("inactive: %+v %v", e, err)
	}
	leaf := e.Incoming[0].Conditions[0]
	if leaf.Option != "wifi" || leaf.Current.Value != false || leaf.Current.Provenance != config.ProvenanceDefault {
		t.Fatalf("condition: %+v", leaf)
	}
	u.Set("//app", "lan", true)
	if _, ok := u.RefreshPreview(); !ok {
		t.Fatal("preview failed")
	}
	e, err = u.Explain("//dep")
	if err != nil || !e.Active || !e.Incoming[0].Matched || !e.Incoming[0].Conditions[1].Matched || !slices.Equal(e.Path, []string{"//app", "//dep"}) {
		t.Fatalf("active: %+v %v", e, err)
	}
	root, err := u.Explain("//app")
	if err != nil || !root.Root || len(root.Outgoing) != 1 {
		t.Fatalf("root: %+v %v", root, err)
	}
	if _, err := u.Explain("//missing"); err == nil {
		t.Fatal("accepted unknown package")
	}
}
