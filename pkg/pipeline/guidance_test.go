package pipeline

import (
	"context"
	"fmt"
	"slices"
	"strings"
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

func TestGuidanceTrialsAndUndo(t *testing.T) {
	s := guidanceFixture(t, alternatives)
	u := s.Active()
	u.Set("//dep", "log", true)
	u.RefreshPreview()
	a, err := u.Analyze(t.Context(), "//dep", true)
	if err != nil || len(a.Suggestions) != 2 || a.Trials != 2 || !a.Complete {
		t.Fatalf("choices: %+v %v", a, err)
	}
	if len(s.Changes()) != 1 || u.Preview().ActivePackages["//dep"] {
		t.Fatal("trial leaked into draft")
	}
	p := a.Suggestions[0]
	if !slices.Equal(p.Impact.Added, []string{"//dep"}) || len(p.Edits) != 1 {
		t.Fatalf("impact: %+v", p)
	}
	if err := u.ApplySuggestion(p); err != nil {
		t.Fatal(err)
	}
	if !u.Preview().ActivePackages["//dep"] || len(s.Changes()) != 2 {
		t.Fatal("apply missing")
	}
	if err := u.ApplySuggestion(a.Suggestions[1]); err == nil {
		t.Fatal("accepted stale suggestion")
	}
	u.Set("//app", "lan", true)
	u.RefreshPreview()
	if err := u.UndoSuggestion(); err != nil {
		t.Fatal(err)
	}
	if u.Get("//app", "wifi") != false || u.Get("//app", "lan") != true || u.Get("//dep", "log") != true {
		t.Fatal("undo lost unrelated edits")
	}
	u.Set("//app", "wifi", true)
	u.RefreshPreview()
	off, err := u.Analyze(t.Context(), "//dep", false)
	if err != nil || len(off.Suggestions) != 1 || len(off.Suggestions[0].Edits) != 2 {
		t.Fatalf("all sources: %+v %v", off, err)
	}
	if err := u.ApplySuggestion(off.Suggestions[0]); err != nil || u.Preview().ActivePackages["//dep"] {
		t.Fatalf("group: %v", err)
	}
	if _, err := s.Commit(nil); err != nil {
		t.Fatal(err)
	}
	if err := u.UndoSuggestion(); err == nil {
		t.Fatal("undo survived commit")
	}
}

func TestGuidanceUndoPerUnit(t *testing.T) {
	ctx := sessionFixture(t).ctx
	app := ctx.DepGraph.Packages["//app"]
	app.Deps = []string{"//dep"}
	alternatives(app.Pkg, ctx.DepGraph.Packages["//dep"].Pkg)
	ctx.Config = &config.ConfigFile{Version: config.ConfigVersion, HasUnitsField: true, Units: map[string]*config.UnitConfig{"one": {Root: "//app"}, "two": {Root: "//app"}}}
	s := guidanceSession(t, ctx)
	for _, u := range s.Scopes() {
		if u.IsShared() {
			continue
		}
		a, err := u.Analyze(t.Context(), "//dep", true)
		if err != nil || len(a.Suggestions) != 2 {
			t.Fatal(a, err)
		}
		if err := u.ApplySuggestion(a.Suggestions[0]); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Scope("one").UndoSuggestion(); err != nil || s.Scope("one").Preview().ActivePackages["//dep"] || !s.Scope("two").Preview().ActivePackages["//dep"] {
		t.Fatal(err, s.Changes())
	}
	if err := s.Scope("two").UndoSuggestion(); err != nil || s.HasChanges() {
		t.Fatal(err, s.Changes())
	}
}

func TestGuidanceBudgetAndCancellation(t *testing.T) {
	s := guidanceFixture(t, func(app, dep *api.Package) {
		app.OnConfig(func(c *api.ConfigContext) {
			for i := range 45 {
				c.Option(fmt.Sprintf("o%d", i)).SetDefault(false)
			}
		})
		for i := range 45 {
			app.AddRequiresIf(api.Enabled(fmt.Sprintf("o%d", i)), "//dep")
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Active().Analyze(ctx, "//dep", true); err != context.Canceled {
		t.Fatalf("cancel: %v", err)
	}
	snapshot := s.Snapshot()
	a, err := snapshot.Active().Analyze(t.Context(), "//dep", true)
	if err != nil || a.Complete || a.Trials != 8 || len(a.Suggestions) != 3 {
		t.Fatalf("budget: %+v %v", a, err)
	}
	p := a.Suggestions[0]
	p.Edits[0].Option = "other"
	if err := s.Active().ApplySuggestion(p); err == nil {
		t.Fatal("accepted modified suggestion")
	}
	s.Active().SetKConfigText("//app", "CONFIG_OLD=y")
	if s.SameDraft(snapshot) || s.Active().ApplySuggestion(a.Suggestions[1]) == nil {
		t.Fatal("accepted stale snapshot")
	}
}

func TestGuidanceAcrossInactiveAncestor(t *testing.T) {
	s := sessionFixture(t)
	s.ctx.Config.Global.Toolchain = "host"
	graph := s.ctx.DepGraph.Packages
	leaf := localNode("//leaf")
	leaf.Source.Dir = t.TempDir()
	graph["//leaf"] = leaf
	app, dep := graph["//app"], graph["//dep"]
	app.Deps = []string{"//dep"}
	dep.Deps = []string{"//leaf"}
	app.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("model").SetValues("a", "b").SetDefault("a") }).AddRequiresBy("model", api.Case("a"), api.Default("//dep"))
	dep.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("display").SetDefault(false) }).AddRequiresIf(api.Enabled("display"), "//leaf")
	if err := s.ctx.Resolver.UpdateOrder(); err != nil {
		t.Fatal(err)
	}
	if err := Configure(s.ctx); err != nil {
		t.Fatal(err)
	}
	u := config.NewSession(s.ctx.Workspace().Workbench().SessionInput()).Active()
	a, err := u.Analyze(t.Context(), "//leaf", true)
	if err != nil || len(a.Suggestions) != 1 || len(a.Suggestions[0].Edits) != 2 || len(a.Suggestions[0].Impact.Added) != 2 {
		t.Fatalf("multilevel: %+v %v", a, err)
	}
	if err := u.ApplySuggestion(a.Suggestions[0]); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(u.DraftImpact().Added, []string{"//dep", "//leaf"}) {
		t.Fatalf("draft: %+v", u.DraftImpact())
	}
}

func TestGuidanceStrictChecksUnsavedDraft(t *testing.T) {
	declarations := 0
	s := guidanceFixture(t, func(app, dep *api.Package) {
		alternatives(app, dep)
		dep.OnBuild(func(c *api.BuildContext) {
			declarations++
			if c.Bool("log") {
				panic("log needs storage")
			}
			c.Target("sink").SetKind(api.TargetVoid)
		})
	})
	u := s.Active()
	u.Set("//dep", "log", true)
	u.RefreshPreview()
	a, err := u.Analyze(t.Context(), "//dep", true)
	if err != nil || len(a.Suggestions) != 2 || declarations != 0 {
		t.Fatalf("analysis unexpectedly ran declaration: %d %v", declarations, err)
	}
	checked, err := u.CheckSuggestion(t.Context(), a.Suggestions[0])
	if err != nil || checked.Check != "failed" || !strings.Contains(checked.Blocked, "log needs storage") {
		t.Fatalf("strict: %+v %v", checked, err)
	}
	if u.ApplySuggestion(checked) == nil || u.Preview().ActivePackages["//dep"] || len(s.Changes()) != 1 {
		t.Fatal("blocked trial was applied")
	}
	u.Set("//dep", "log", false)
	u.RefreshPreview()
	a, err = u.Analyze(t.Context(), "//dep", true)
	if err != nil {
		t.Fatal(err)
	}
	checked, err = u.CheckSuggestion(t.Context(), a.Suggestions[0])
	if err != nil || checked.Check != "passed" {
		t.Fatalf("repaired: %+v %v", checked, err)
	}
	if err := u.ApplySuggestion(checked); err != nil {
		t.Fatal(err)
	}
	if issues, err := s.CheckDraft(t.Context()); err != nil || len(issues) != 0 {
		t.Fatalf("draft: %v %v", issues, err)
	}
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
