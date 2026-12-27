package pipeline

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestGuidanceChangingSharedGate(t *testing.T) {
	for _, scenario := range []string{"alternate-source", "two-gates", "inactive-chip"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			mid := localNode("//mid", "//dep")
			mid.Source.Dir = t.TempDir()
			ctx.DepGraph.Packages["//mid"] = mid
			app := ctx.DepGraph.Packages["//app"]
			app.Deps = []string{"//mid"}
			want := scenario != "alternate-source"
			gate, b := api.Enabled("gate"), api.Enabled("b")
			app.Pkg.OnConfig(func(c *api.ConfigContext) {
				c.GlobalOption("gate").SetDefault(!want)
				if scenario == "inactive-chip" {
					c.SetChipProfile(api.ChipProfile{Name: "x", TargetOS: "none"})
				}
			})
			mid.Pkg.OnConfig(func(c *api.ConfigContext) { c.GlobalOption("gate").SetDefault(!want); c.Option("b").SetDefault(!want) })
			if want {
				app.Pkg.AddRequiresIf(gate, "//mid")
			} else {
				app.Deps = append(app.Deps, "//dep")
				app.Pkg.AddRequires("//mid").AddRequiresIf(gate, "//dep")
			}
			switch scenario {
			case "alternate-source":
				mid.Pkg.AddRequiresIf(api.All(api.Not(gate), b), "//dep")
			case "two-gates":
				mid.Pkg.AddRequiresIf(api.Any(api.Not(gate), b), "//dep")
			case "inactive-chip":
				mid.Pkg.OnConfig(func(c *api.ConfigContext) { c.GlobalOption("target_os").SetDefault("") }).AddRequiresIf(api.Eq("target_os", "none"), "//dep")
			}
			u := guidanceSession(t, ctx).Active()
			a, err := u.Analyze(t.Context(), "//dep", want)
			if err != nil || a.Status != "suggestions" || len(a.Suggestions[0].Edits) != 2 {
				t.Fatalf("analysis: %+v %v", a, err)
			}
			if err := u.ApplySuggestion(a.Suggestions[0]); err != nil || u.Preview().ActivePackages["//dep"] != want {
				t.Fatalf("apply: %v", err)
			}
		})
	}
}

func TestGuidanceRechecksReachabilityAfterChangingGate(t *testing.T) {
	for _, scenario := range []string{"cut-ancestor", "new-source", "keep-ancestor"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			mid := localNode("//mid", "//dep")
			mid.Source.Dir = t.TempDir()
			ctx.DepGraph.Packages["//mid"] = mid
			app := ctx.DepGraph.Packages["//app"]
			app.Deps = []string{"//mid"}
			want := scenario == "keep-ancestor"
			g, h := api.Enabled("gate"), api.Enabled("other")
			app.Pkg.OnConfig(func(c *api.ConfigContext) {
				c.GlobalOption("gate").SetDefault(true)
				c.Option("other").SetDefault(!want)
			})
			mid.Pkg.OnConfig(func(c *api.ConfigContext) {
				c.GlobalOption("gate").SetDefault(true)
				c.Option("switch").SetDefault(true)
			})
			if !want {
				app.Deps = append(app.Deps, "//dep")
				app.Pkg.AddRequiresIf(g, "//dep")
			}
			switch scenario {
			case "cut-ancestor":
				app.Pkg.AddRequiresIf(h, "//mid")
				mid.Pkg.AddRequiresIf(api.Not(g), "//dep")
			case "new-source":
				app.Pkg.AddRequiresIf(api.Not(g), "//mid")
				mid.Pkg.AddRequiresIf(api.Enabled("switch"), "//dep")
			case "keep-ancestor":
				app.Pkg.AddRequiresIf(api.Any(g, h), "//mid")
				mid.Pkg.AddRequiresIf(api.Not(g), "//dep")
			}
			s := guidanceSession(t, ctx)
			u := s.Active()
			a, err := u.Analyze(t.Context(), "//dep", want)
			if err != nil || a.Status != "suggestions" || a.Trials != 2 || len(a.Suggestions[0].Edits) != 2 || s.HasChanges() {
				t.Fatalf("refinement: %+v %v", a, err)
			}
			if err := u.ApplySuggestion(a.Suggestions[0]); err != nil || u.Preview().ActivePackages["//dep"] != want {
				t.Fatalf("apply: %v", err)
			}
			if err := u.UndoSuggestion(); err != nil || s.HasChanges() {
				t.Fatalf("undo: %v", err)
			}
		})
	}
}

func TestGuidanceCompoundProjectsGlobalAtSource(t *testing.T) {
	ctx := sessionFixture(t).ctx
	const owner, source, target = "org/sdk/a", "org/sdk/b", "org/sdk/feature"
	guidanceSDK(t, ctx, owner, source, target)
	app, a, b := ctx.DepGraph.Packages["//app"], ctx.DepGraph.Packages[owner], ctx.DepGraph.Packages[source]
	platform := func(c *api.ConfigContext) { c.GlobalOption("target_os").SetDefault("") }
	app.Deps = []string{owner, source}
	app.Pkg.OnConfig(platform).AddRequiresIf(api.Ne("target_os", "linux"), owner).AddRequires(source)
	a.Deps = []string{source}
	a.Pkg.AddRequires("//b").OnConfigureDeps(func(c *api.DepConfigContext) { c.SetDefault("//b", "secret", true) })
	b.Deps = []string{target}
	b.Pkg.OnConfig(platform).OnConfig(func(c *api.ConfigContext) { c.Option("secret").SetInternal(true).SetDefault(false) }).AddRequiresIf(api.All(api.Eq("target_os", "none"), api.Not(api.Enabled("secret"))), "//feature")
	ctx.Config.SetOption(source, "target_os", "none")
	ctx.Config.SetOption("", "target_os", "darwin")
	u := guidanceSession(t, ctx).Active()
	a1, err := u.Analyze(t.Context(), target, true)
	if err != nil || a1.Status != "suggestions" || len(a1.Suggestions[0].Edits) != 1 {
		t.Fatal(err, a1)
	}
	p, err := u.CheckSuggestion(t.Context(), a1.Suggestions[0])
	if err != nil || p.Check != "passed" {
		t.Fatal(err, p.Blocked)
	}
	if err := u.ApplySuggestion(p); err != nil || u.Get("", "target_os") != "linux" || u.Get(source, "target_os") != "none" {
		t.Fatal(err, p.Edits)
	}
}

func TestGuidanceSharedGlobalWithMaskedSource(t *testing.T) {
	for _, masked := range []string{"//app", "//mid"} {
		t.Run(masked[2:], func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			mid := localNode("//mid", "//dep")
			mid.Source.Dir = filepath.Join(ctx.Paths.ProjectDir, "mid")
			mid.Source.Path = guidanceSource(t, mid.Source.Dir)
			ctx.DepGraph.Packages["//mid"] = mid
			app := ctx.DepGraph.Packages["//app"]
			app.Deps = []string{"//mid", "//dep"}
			app.Pkg.AddRequires("//mid")
			for _, pkg := range []*api.Package{app.Pkg, mid.Pkg} {
				pkg.OnConfig(func(c *api.ConfigContext) { c.GlobalOption("target_os").SetDefault("") }).AddRequiresIf(api.Eq("target_os", "linux"), "//dep")
			}
			ctx.Config.SetOption(masked, "target_os", "none")
			ctx.Config.SetOption("", "target_os", "darwin")
			u := guidanceSession(t, ctx).Active()
			a, err := u.Analyze(t.Context(), "//dep", true)
			if err != nil || a.Status != "suggestions" || a.Trials != 1 || len(a.Suggestions[0].Edits) != 1 {
				t.Fatal(err, a)
			}
			edit := a.Suggestions[0].Edits[0]
			if edit.Reason == masked || edit.Before.Value != "darwin" || edit.Package != "" || edit.Value != "linux" {
				t.Fatalf("wrong global edit: %+v", edit)
			}
			p, err := u.CheckSuggestion(t.Context(), a.Suggestions[0])
			if err != nil || p.Check != "passed" {
				t.Fatal(err, p.Blocked)
			}
		})
	}
}

func TestGuidancePackagePlatform(t *testing.T) {
	ctx := sessionFixture(t).ctx
	app := ctx.DepGraph.Packages["//app"]
	app.Deps = []string{"//dep"}
	app.Pkg.OnConfig(func(c *api.ConfigContext) { c.GlobalOption("target_os").SetDefault("") }).AddRequiresIf(api.Eq("target_os", "linux"), "//dep")
	ctx.Config.SetOption("//app", "target_os", "none")
	s := guidanceSession(t, ctx)
	u := s.Active()
	for range 2 {
		a, err := u.Analyze(t.Context(), "//dep", true)
		if err != nil || a.Status == "suggestions" {
			t.Fatalf("global edit bypasses package override: %+v %v", a, err)
		}
		if _, err := s.Commit(nil); err != nil {
			t.Fatal(err)
		}
		if p, ok := u.RefreshPreview(); !ok || p.ActivePackages["//dep"] {
			t.Fatal(p)
		}
	}
}

func TestGuidanceRefinementDoesNotCarryUnrelatedChanges(t *testing.T) {
	for _, scenario := range []string{"opposite-conditions", "masked-global"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			app := ctx.DepGraph.Packages["//app"]
			app.Deps = []string{"//dep"}
			app.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("direct").SetDefault(false) }).AddRequiresIf(api.Enabled("direct"), "//dep")
			if scenario == "masked-global" {
				app.Pkg.OnConfig(func(c *api.ConfigContext) { c.GlobalOption("target_os").SetDefault("") }).AddRequiresIf(api.Eq("target_os", "linux"), "//dep")
				ctx.Config.SetOption("//app", "target_os", "none")
				ctx.Config.SetOption("", "target_os", "darwin")
			} else {
				mid := localNode("//mid", "//dep")
				mid.Source.Dir = t.TempDir()
				ctx.DepGraph.Packages["//mid"] = mid
				app.Deps = append(app.Deps, "//mid")
				define := func(c *api.ConfigContext) { c.GlobalOption("gate").SetDefault(false) }
				app.Pkg.OnConfig(define).AddRequiresIf(api.Enabled("gate"), "//mid")
				mid.Pkg.OnConfig(define).AddRequiresIf(api.Not(api.Enabled("gate")), "//dep")
			}
			u := guidanceSession(t, ctx).Active()
			a, err := u.Analyze(t.Context(), "//dep", true)
			if err != nil || a.Status != "suggestions" {
				t.Fatal(err, a)
			}
			for _, p := range a.Suggestions {
				if p.Blocked == "" && (len(p.Edits) != 1 || p.Edits[0].Option != "direct") {
					t.Fatalf("unrelated edits: %+v", p.Edits)
				}
				for _, e := range p.Edits {
					if e.Option == "target_os" && e.Before.Value != "darwin" {
						t.Fatalf("global edit reports package value: %+v", e)
					}
				}
			}
		})
	}
}

func guidanceToolchains(t *testing.T) (string, string) {
	t.Helper()
	old := registerTargetDefaultsToolchain(t, "zz-from", "linux", "")
	next := registerTargetDefaultsToolchain(t, "zz-to", "none", "")
	for _, name := range []string{old, next} {
		tc, err := toolchain.GetManager().GetToolchain(name)
		if err != nil {
			t.Fatal(err)
		}
		tc.Tools = toolchain.GetBuiltinHost().Tools
	}
	return old, next
}

func TestGuidanceReasonRequiresSurvivingPath(t *testing.T) {
	for _, right := range []string{"//b", "//z"} {
		t.Run(right[2:], func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			app := ctx.DepGraph.Packages["//app"]
			left, mid, live := localNode("//a", "//mid"), localNode("//mid", "//dep"), localNode(right, "//dep")
			for _, node := range []*resolver.PackageNode{left, mid, live} {
				node.Source.Dir = filepath.Join(ctx.Paths.ProjectDir, node.RelPath)
				node.Source.Path = guidanceSource(t, node.Source.Dir)
				ctx.DepGraph.Packages[node.ID] = node
			}
			app.Deps = []string{left.ID, live.ID}
			app.Pkg.AddRequires(left.ID, live.ID)
			define := func(c *api.ConfigContext) { c.GlobalOption("gate").SetDefault(false) }
			gate := api.Enabled("gate")
			left.Pkg.OnConfig(define).AddRequiresIf(gate, mid.ID)
			mid.Pkg.OnConfig(define).AddRequiresIf(api.Not(gate), "//dep")
			live.Pkg.OnConfig(define).AddRequiresIf(gate, "//dep")
			u := guidanceSession(t, ctx).Active()
			a, err := u.Analyze(t.Context(), "//dep", true)
			if err != nil || a.Status != "suggestions" || a.Trials != 1 || len(a.Suggestions[0].Edits) != 1 {
				t.Fatal(err, a)
			}
			p, err := u.CheckSuggestion(t.Context(), a.Suggestions[0])
			if err != nil || p.Check != "passed" || p.Edits[0].Reason != right {
				t.Fatal(err, p)
			}
			if err := u.ApplySuggestion(p); err != nil {
				t.Fatal(err)
			}
			e, err := u.Explain("//dep")
			if err != nil || !slices.Equal(e.Path, []string{app.ID, right, "//dep"}) || !u.Preview().ActivePackages[mid.ID] {
				t.Fatal(err, e)
			}
		})
	}
}

func guidanceLocal(t *testing.T, ctx *RuntimeContext, id string, deps ...string) *resolver.PackageNode {
	t.Helper()
	n := localNode(id, deps...)
	n.Source.Dir = filepath.Join(ctx.Paths.ProjectDir, n.RelPath)
	n.Source.Path = guidanceSource(t, n.Source.Dir)
	ctx.DepGraph.Packages[id] = n
	return n
}

func guidanceGlobalPlatform(c *api.ConfigContext) {
	tools := c.Toolchains()
	c.GlobalOption("toolchain").SetType(api.OptionChoice).SetDefault(tools[0]).SetValues(tools...)
	c.GlobalOption("target_os").SetDefault("")
}

func TestGuidanceMixedGroupKeepsExplicitSetting(t *testing.T) {
	old, next := guidanceToolchains(t)
	ctx := sessionFixture(t).ctx
	app := ctx.DepGraph.Packages["//app"]
	mid := guidanceLocal(t, ctx, "//mid", "//dep")
	alt := guidanceLocal(t, ctx, "//a", mid.ID)
	app.Deps = []string{alt.ID, mid.ID, "//dep"}
	app.Pkg.OnConfig(guidanceGlobalPlatform).AddRequiresIf(api.Eq("toolchain", old), alt.ID).AddRequiresIf(api.Ne("target_os", "linux"), mid.ID, "//dep")
	alt.Pkg.OnConfig(guidanceGlobalPlatform).AddRequiresIf(api.Eq("toolchain", next), mid.ID)
	mid.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("feature").SetDefault(false) }).AddRequiresIf(api.Enabled("feature"), "//dep")
	u := guidanceSession(t, ctx).Active()
	u.Set("", "toolchain", old)
	u.Set(mid.ID, "feature", false)
	if p, ok := u.RefreshPreview(); !ok || p.ActivePackages["//dep"] {
		t.Fatal(p.Err)
	}
	r, err := u.Analyze(t.Context(), "//dep", true)
	if err != nil || r.Status != "suggestions" || !r.Complete || r.Trials != 3 || len(r.Suggestions) != 1 || len(r.Suggestions[0].Edits) != 1 {
		t.Fatal(err, r)
	}
	p, err := u.CheckSuggestion(t.Context(), r.Suggestions[0])
	if err != nil || p.Check != "passed" {
		t.Fatal(err, p.Blocked)
	}
	if err := u.ApplySuggestion(p); err != nil || u.Get("", "toolchain") != next || !u.Preview().ActivePackages["//dep"] {
		t.Fatal(err, p.Edits)
	}
	if v := u.Value(config.Ref{Pkg: mid.ID, Option: "feature"}); v.Value != false || !v.Explicit {
		t.Fatalf("changed explicit setting: %+v", v)
	}
}

func TestGuidanceVerifiedSubsetAtBudget(t *testing.T) {
	old, next := guidanceToolchains(t)
	for _, count := range []int{2, 3} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			app := ctx.DepGraph.Packages["//app"]
			mid := guidanceLocal(t, ctx, "//mid", "//dep")
			alt := guidanceLocal(t, ctx, "//alt", mid.ID)
			app.Deps = []string{alt.ID, mid.ID}
			defs := func(c *api.ConfigContext) { guidanceGlobalPlatform(c); c.GlobalOption("extra").SetDefault(false) }
			app.Pkg.OnConfig(defs).AddRequiresIf(api.Eq("toolchain", old), alt.ID).AddRequiresIf(api.Ne("target_os", "linux"), mid.ID)
			alt.Pkg.OnConfig(defs).AddRequiresIf(api.All(api.Eq("toolchain", next), api.Enabled("extra")), mid.ID)
			keys := []string{"a", "b", "c"}[:count]
			var conditions []api.Condition
			for _, key := range keys {
				conditions = append(conditions, api.Enabled(key))
			}
			mid.Pkg.OnConfig(func(c *api.ConfigContext) {
				for _, key := range keys {
					c.Option(key).SetDefault(false)
				}
			}).AddRequiresIf(api.All(conditions...), "//dep")
			spec := guidanceSessionSpec(t, ctx)
			eval := spec.Ports.EvaluateDraft
			smallerReached := false
			spec.Ports.EvaluateDraft = func(next *config.ResolvedProjectConfig, includeActivity bool) (config.DraftSnapshot, error) {
				snap, err := eval(next, includeActivity)
				if err == nil {
					us := snap.Units[config.DefaultUnitName]
					cfg := next.Units[0].Config
					if us.HasPreview && us.Preview.ActivePackages["//dep"] && cfg.Global != nil && cfg.Global.Options["extra"] == false {
						smallerReached = true
					}
				}
				return snap, err
			}
			u := config.NewSession(spec).Active()
			u.Set("", "toolchain", old)
			u.Set("", "extra", false)
			if p, ok := u.RefreshPreview(); !ok || p.ActivePackages["//dep"] {
				t.Fatal(p.Err)
			}
			r, err := u.Analyze(t.Context(), "//dep", true)
			if err != nil || !smallerReached || r.Trials != 8 || r.Complete != (count == 2) || u.Get("", "extra") != false {
				t.Fatalf("verified subset=%v analysis=%+v err=%v", smallerReached, r, err)
			}
			if count == 3 {
				if len(r.Suggestions) != 0 {
					t.Fatalf("published a redundant or unchecked group: %+v", r)
				}
				return
			}
			if len(r.Suggestions) != 1 || len(r.Suggestions[0].Edits) != 3 {
				t.Fatal(r)
			}
			p, err := u.CheckSuggestion(t.Context(), r.Suggestions[0])
			if err != nil || p.Check != "passed" {
				t.Fatal(err, p.Blocked)
			}
			if err := u.ApplySuggestion(p); err != nil || u.Get("", "extra") != false || !u.Preview().ActivePackages["//dep"] {
				t.Fatal(err, p.Edits)
			}
		})
	}
}

func TestGuidanceReplacementDepth(t *testing.T) {
	old, next := guidanceToolchains(t)
	for _, depth := range []int{8, 9, 10} {
		t.Run(fmt.Sprint(depth), func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			app := ctx.DepGraph.Packages["//app"]
			alt := guidanceLocal(t, ctx, "//a", "//dep")
			alt.Pkg.OnConfig(guidanceGlobalPlatform).AddRequiresIf(api.Eq("toolchain", next), "//dep")
			to := "//dep"
			for i := 1; i < depth; i++ {
				via := guidanceLocal(t, ctx, fmt.Sprintf("//via%d", i), to)
				if i == 1 {
					via.Pkg.OnConfig(guidanceGlobalPlatform).AddRequiresIf(api.Ne("target_os", "linux"), to)
				} else {
					via.Pkg.AddRequires(to)
				}
				to = via.ID
			}
			app.Deps = []string{alt.ID, to}
			app.Pkg.OnConfig(guidanceGlobalPlatform).AddRequiresIf(api.Eq("toolchain", old), alt.ID).AddRequiresIf(api.Eq("toolchain", next), to)
			u := guidanceSession(t, ctx).Active()
			u.Set("", "toolchain", old)
			if p, ok := u.RefreshPreview(); !ok || p.ActivePackages["//dep"] {
				t.Fatal(p.Err)
			}
			r, err := u.Analyze(t.Context(), "//dep", true)
			if err != nil || r.Status != "suggestions" || r.Complete != (depth == 8) || r.Trials != 1 || len(r.Suggestions[0].Edits) != 1 {
				t.Fatal(err, r)
			}
			p, err := u.CheckSuggestion(t.Context(), r.Suggestions[0])
			if err != nil || p.Check != "passed" || depth == 8 && p.Edits[0].Reason != app.ID {
				t.Fatal(err, p)
			}
			if err := u.ApplySuggestion(p); err != nil || !u.Preview().ActivePackages["//dep"] {
				t.Fatal(err, p.Edits)
			}
		})
	}
}

func TestGuidanceLosingSourceDoesNotContributeEdits(t *testing.T) {
	old, next := guidanceToolchains(t)
	for _, scenario := range []string{"same-edit", "alternative", "derived-only", "lost-edge", "lost-edge-alternative"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			alt := localNode("//a", "//dep")
			alt.Source.Dir = filepath.Join(ctx.Paths.ProjectDir, "a")
			alt.Source.Path = guidanceSource(t, alt.Source.Dir)
			ctx.DepGraph.Packages["//a"] = alt
			app := ctx.DepGraph.Packages["//app"]
			app.Deps = []string{"//a", "//dep"}
			defs := func(c *api.ConfigContext) {
				tools := c.Toolchains()
				c.GlobalOption("toolchain").SetType(api.OptionChoice).SetDefault(tools[0]).SetValues(tools...)
				c.GlobalOption("target_os").SetDefault("")
				c.GlobalOption("feature").SetDefault(false)
			}
			root := api.Eq("toolchain", next)
			via := api.All(root, api.Any(api.Eq("toolchain", old), api.Ne("target_os", "linux")))
			if scenario != "same-edit" {
				via = api.All(via, api.Enabled("feature"))
				root = api.Eq("target_os", "none")
			}
			if scenario == "derived-only" || scenario == "lost-edge" {
				root = api.Ne("target_os", "linux")
			}
			binding := ""
			if strings.HasPrefix(scenario, "lost-edge") {
				binding = "//app"
				app.Pkg.OnConfig(func(c *api.ConfigContext) {
					c.ToolchainOption().SetDefault(old)
					c.GlobalOption("target_os").SetDefault("")
					c.GlobalOption("feature").SetDefault(false)
				}).AddRequiresIf(via, "//a").AddRequiresIf(root, "//dep")
				alt.Pkg.OnConfig(func(c *api.ConfigContext) { c.GlobalOption("feature").SetDefault(false) }).AddRequiresIf(api.Not(api.Enabled("feature")), "//dep")
			} else {
				app.Pkg.OnConfig(defs).AddRequiresIf(api.Eq("toolchain", old), "//a").AddRequiresIf(root, "//dep")
				alt.Pkg.OnConfig(defs).AddRequiresIf(via, "//dep")
			}
			u := guidanceSession(t, ctx).Active()
			u.Set(binding, "toolchain", old)
			if p, ok := u.RefreshPreview(); !ok || p.ActivePackages["//dep"] || p.ActivePackages["//a"] != (binding == "") {
				t.Fatal(p.Err)
			}
			a, err := u.Analyze(t.Context(), "//dep", true)
			if err != nil || a.Status != "suggestions" {
				t.Fatal(err, a)
			}
			found := false
			for _, p := range a.Suggestions {
				if p.Blocked != "" {
					continue
				}
				if len(p.Edits) != 1 || p.Edits[0].Reason != "//app" || p.Edits[0].Option == "feature" {
					t.Fatalf("obsolete source: %+v", p.Edits)
				}
				if p.Edits[0].Option != "toolchain" {
					continue
				}
				found = true
				checked, err := u.CheckSuggestion(t.Context(), p)
				if err != nil || checked.Check != "passed" {
					t.Fatal(err, checked.Blocked)
				}
				if err := u.ApplySuggestion(checked); err != nil || u.Get("", "feature") != false || u.Preview().ActivePackages["//a"] || !u.Preview().ActivePackages["//dep"] {
					t.Fatal(err, checked.Edits)
				}
			}
			if !found {
				t.Fatal("missing switch-only suggestion")
			}
		})
	}
}

func TestGuidanceToolchainSwitchReplacesMatchedBranch(t *testing.T) {
	old, next := guidanceToolchains(t)
	for _, scenario := range []string{"activate", "deactivate", "avoid-override", "local-active", "local-inactive", "local-eq"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			app := ctx.DepGraph.Packages["//app"]
			app.Deps = []string{"//dep"}
			platform := api.Ne("target_os", "linux")
			if scenario == "avoid-override" || scenario == "local-eq" {
				platform = api.Eq("target_os", "none")
			}
			gate := api.All(api.Eq("toolchain", next), api.Any(api.Eq("toolchain", old), platform))
			want := scenario != "deactivate" && scenario != "local-inactive"
			if !want {
				gate = api.Not(gate)
			}
			binding := ""
			if strings.HasPrefix(scenario, "local-") {
				binding = "//app"
			}
			app.Pkg.OnConfig(func(c *api.ConfigContext) {
				if binding == "" {
					tools := c.Toolchains()
					c.GlobalOption("toolchain").SetType(api.OptionChoice).SetDefault(tools[0]).SetValues(tools...)
				} else {
					c.ToolchainOption().SetDefault(old)
				}
				c.GlobalOption("target_os").SetDefault("")
			}).AddRequiresIf(gate, "//dep")
			u := guidanceSession(t, ctx).Active()
			u.Set(binding, "toolchain", old)
			if p, ok := u.RefreshPreview(); !ok || p.ActivePackages["//dep"] == want {
				t.Fatal(p.Err)
			}
			a, err := u.Analyze(t.Context(), "//dep", want)
			if err != nil || a.Status != "suggestions" || !a.Complete || len(a.Suggestions) != 1 || len(a.Suggestions[0].Edits) != 1 {
				t.Fatalf("analysis: %+v %v", a, err)
			}
			p, err := u.CheckSuggestion(t.Context(), a.Suggestions[0])
			if err != nil || p.Check != "passed" {
				t.Fatal(err, p.Blocked)
			}
			if err := u.ApplySuggestion(p); err != nil || u.Get(binding, "toolchain") != next || u.Preview().ActivePackages["//dep"] != want {
				t.Fatal(err, p.Edits)
			}
			if v := u.Value(config.Ref{Pkg: binding, Option: "target_os"}); v.Explicit || v.Value != "none" {
				t.Fatalf("platform not derived: %+v", v)
			}
		})
	}
}

func TestGuidanceReevaluatesPlatformAfterToolchainChange(t *testing.T) {
	old := registerTargetDefaultsToolchain(t, "zz-projection", "linux", "")
	tc, err := toolchain.GetManager().GetToolchain(old)
	if err != nil {
		t.Fatal(err)
	}
	tc.Tools = toolchain.GetBuiltinHost().Tools
	for _, scenario := range []string{"replace-default", "local-binding"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			app := ctx.DepGraph.Packages["//app"]
			app.Pkg.OnConfig(func(c *api.ConfigContext) {
				tools := c.Toolchains()
				c.GlobalOption("toolchain").SetType(api.OptionChoice).SetDefault(tools[0]).SetValues(tools...)
			})
			target, want := "//dep", 2
			if scenario == "replace-default" {
				app.Deps = []string{target}
				app.Pkg.OnConfig(func(c *api.ConfigContext) { c.GlobalOption("target_os").SetDefault("") }).AddRequiresIf(api.All(api.Eq("toolchain", "host"), api.Eq("target_os", "linux")), target)
			} else {
				const owner, source = "org/sdk/a", "org/sdk/b"
				target, want = "org/sdk/feature", 1
				guidanceSDK(t, ctx, owner, source, target)
				a, b := ctx.DepGraph.Packages[owner], ctx.DepGraph.Packages[source]
				app.Deps = []string{owner, source}
				app.Pkg.AddRequiresIf(api.Ne("toolchain", "host"), owner).AddRequires(source).OnConfigureDeps(func(c *api.DepConfigContext) {
					if c.String("toolchain") == "host" {
						c.SetDefault(source, "toolchain", old)
					}
				})
				a.Deps = []string{source}
				a.Pkg.AddRequires("//b").OnConfigureDeps(func(c *api.DepConfigContext) { c.SetDefault("//b", "secret", true) })
				b.Deps = []string{target}
				b.Pkg.OnConfig(func(c *api.ConfigContext) {
					c.Option("toolchain").SetDefault("")
					c.GlobalOption("target_os").SetDefault("")
					c.Option("secret").SetDefault(false).SetInternal(true)
				}).AddRequiresIf(api.All(api.Eq("target_os", "linux"), api.Not(api.Enabled("secret"))), "//feature")
			}
			u := guidanceSession(t, ctx).Active()
			u.Set("", "toolchain", old)
			if p, ok := u.RefreshPreview(); !ok || p.ActivePackages[target] {
				t.Fatal(p.Err)
			}
			a, err := u.Analyze(t.Context(), target, true)
			trials := 1
			if scenario == "replace-default" {
				trials = 3
			}
			if err != nil || a.Status != "suggestions" || a.Trials != trials || len(a.Suggestions) != 1 || len(a.Suggestions[0].Edits) != want {
				t.Fatalf("analysis: %+v %v", a, err)
			}
			p, err := u.CheckSuggestion(t.Context(), a.Suggestions[0])
			if err != nil || p.Check != "passed" {
				t.Fatal(err, p.Blocked)
			}
			if err := u.ApplySuggestion(p); err != nil || u.Get("", "toolchain") != "host" || !u.Preview().ActivePackages[target] {
				t.Fatal(err, p.Edits)
			}
		})
	}
}

func TestGuidanceToolchainProvenance(t *testing.T) {
	project := registerTargetDefaultsToolchain(t, "zz-project", "linux", "x86-linux-gnu")
	member := registerTargetDefaultsToolchain(t, "zz-member", "none", "arm-none-eabi")
	u := guidanceFixture(t, func(app, dep *api.Package) {
		app.OnConfig(func(c *api.ConfigContext) {
			c.GlobalOption("target_os").SetDefault("")
			c.ToolchainOption().SetDefault(member)
		}).AddRequiresIf(api.Eq("target_os", "none"), "//dep")
	}).Active()
	u.Set("", "toolchain", project)
	if p, ok := u.RefreshPreview(); !ok {
		t.Fatal(p.Err)
	}
	e, err := u.Explain("//dep")
	if err != nil || !e.Active {
		t.Fatal(e, err)
	}
	if v := e.Incoming[0].Conditions[0].Current; v.Value != "none" || v.Provenance != config.ProvenanceToolchain {
		t.Fatal(v)
	}
}

func TestGuidanceConsumerDiscoveryUsesDefinitions(t *testing.T) {
	ctx := sessionFixture(t).ctx
	bad := missingGuidanceCompiler(t)
	ctx.DepGraph.Roots = []string{"//app", "//dep"}
	ctx.DepGraph.Packages["//app"].Pkg.OnBuild(func(c *api.BuildContext) { c.Target("bundle").SetKind(api.TargetVoid).UseTargetOutput("@up://dep:lib") })
	ctx.DepGraph.Packages["//dep"].Pkg.OnConfig(func(c *api.ConfigContext) { c.ToolchainOption().SetDefault(bad) }).OnBuild(func(c *api.BuildContext) { c.Target("lib").SetKind(api.TargetStatic) })
	ctx.Config = &config.ConfigFile{Version: config.ConfigVersion, HasUnitsField: true, Units: map[string]*config.UnitConfig{"up": {Roots: []string{"//dep"}, Global: &config.GlobalConfig{Toolchain: "host"}}, "down": {Roots: []string{"//app"}, Global: &config.GlobalConfig{Toolchain: "host"}}}}
	s := guidanceSession(t, ctx)
	if got := s.Scope("up").Consumers(); !slices.Equal(got, []string{"down"}) {
		t.Fatalf("consumers=%v", got)
	}
}
