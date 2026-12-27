package pipeline

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func guidanceSession(t *testing.T, ctx *RuntimeContext) *config.ConfigSession {
	t.Helper()
	return config.NewSession(guidanceSessionSpec(t, ctx))
}
func guidanceSessionSpec(t *testing.T, ctx *RuntimeContext) config.SessionSpec {
	t.Helper()
	ctx.WorkDir = ctx.Paths.ProjectDir
	if ctx.Config.Global != nil && !ctx.Config.HasUnitsField {
		ctx.Config.Global.Toolchain = "host"
	}
	ctx.ConfigPath = filepath.Join(ctx.WorkDir, "configs", "default.json")
	var err error
	if err = ctx.Resolver.UpdateOrder(); err != nil {
		t.Fatal(err)
	}
	ctx.ResolvedConfig, err = config.ResolveProjectConfig(ctx.WorkDir, ctx.ConfigPath, ctx.Config)
	if err != nil {
		t.Fatal(err)
	}
	if !ctx.ResolvedConfig.MultiUnit {
		ctx.Config = ctx.ResolvedConfig.Units[0].Config
	}
	if err = ApplyConfigured(ctx); err != nil {
		t.Fatal(err)
	}
	return ctx.Workspace().SessionSpec(true)
}

func TestGuidanceSeed(t *testing.T) {
	ctx := sessionFixture(t).ctx
	app := ctx.DepGraph.Packages["//app"]
	ctx.Config.Entries["//app"] = &config.EntryConfig{KConfig: "CONFIG_A=y\n"}
	if err := os.WriteFile(filepath.Join(app.Source.Dir, "Kconfig"), []byte("config A\n  bool \"A\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	seed := "CONFIG_A=y\n"
	calls := 0
	app.Pkg.OnConfig(func(c *api.ConfigContext) {
		c.KConfig("app").SetRoot(".").SetSeed(func() string { calls++; return seed })
	})
	s := guidanceSession(t, ctx)
	entry := ctx.Workspace().staticFacts.kconfigs["//app"][0]
	before := *entry
	if calls != 0 {
		t.Fatalf("already seeded %d", calls)
	}
	s.Active().SetKConfigText("//app", "")
	issues, err := s.CheckDraft(t.Context())
	if err != nil || len(issues) > 0 {
		t.Fatalf("strict: %v %v", issues, err)
	}
	seed = "CONFIG_A=n\n"
	got, want := api.BindKConfigSeedText(entry), api.BindKConfigSeedText(&before)
	if got != want {
		t.Errorf("CheckDraft changed shared KConfigEntry; live seed=%q, untouched copy=%q", got, want)
	}
}

func TestGuidanceExplainChip(t *testing.T) {
	s := guidanceFixture(t, func(app, dep *api.Package) {
		app.OnConfig(func(c *api.ConfigContext) {
			c.GlobalOption("target_os").SetDefault("")
			c.SetChipProfile(api.ChipProfile{Name: "chip", TargetOS: "none"})
		})
		app.AddRequiresIf(api.Eq("target_os", "none"), "//dep")
	})
	u := s.Active()
	e, err := u.Explain("//dep")
	if err != nil {
		t.Fatal(err)
	}
	a, err := u.Analyze(t.Context(), "//dep", true)
	if err != nil {
		t.Fatal(err)
	}
	u.Set("", "target_os", "none")
	p, ok := u.RefreshPreview()
	if !ok || !p.ActivePackages["//dep"] {
		t.Fatal(p)
	}
	if a.Status != "suggestions" || e.Incoming[0].Matched != e.Incoming[0].Conditions[0].Matched {
		t.Errorf("inactive=%v, edge=%v, only condition=%v, current=%+v; analysis=%+v; manually setting target_os=none activates //dep", !e.Active, e.Incoming[0].Matched, e.Incoming[0].Conditions[0].Matched, *e.Incoming[0].Conditions[0].Current, a)
	}
}

func TestGuidanceCompoundUnset(t *testing.T) {
	s := guidanceFixture(t, func(app, dep *api.Package) {
		app.OnConfig(func(c *api.ConfigContext) {
			c.Option("name").SetType(api.OptionString)
			c.Option("flag").SetDefault(false)
		})
		app.AddRequiresIf(api.All(api.Eq("name", ""), api.Enabled("flag")), "//dep")
	})
	u := s.Active()
	e, err := u.Explain("//dep")
	if err != nil {
		t.Fatal(err)
	}
	a, err := u.Analyze(t.Context(), "//dep", true)
	if err != nil {
		t.Fatal(err)
	}
	u.Set("//app", "flag", true)
	p, ok := u.RefreshPreview()
	if !ok || !p.ActivePackages["//dep"] {
		t.Fatal(p)
	}
	if a.Status != "suggestions" || len(a.Suggestions[0].Edits) != 1 {
		t.Errorf("unset string matched=%v, analysis=%+v; manually setting flag activates //dep", e.Incoming[0].Conditions[0].Children[0].Matched, a)
	}
}

func TestGuidanceHostPermission(t *testing.T) {
	bad := registerTargetDefaultsToolchain(t, "zz-foreign", "none", "arm-none-eabi")
	ctx := sessionFixture(t).ctx
	app, dep := ctx.DepGraph.Packages["//app"], ctx.DepGraph.Packages["//dep"]
	app.Deps = []string{"//dep"}
	app.Pkg.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true); c.Option("toolchain").SetDefault("host") }).AddRequiresIf(api.Eq("toolchain", bad), "//dep")
	dep.Pkg.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(true) })
	s := guidanceSession(t, ctx)
	u := s.Active()
	a, err := u.Analyze(t.Context(), "//dep", true)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != "blocked" || u.ApplySuggestion(a.Suggestions[0]) == nil || s.HasChanges() {
		t.Fatalf("foreign toolchain accepted for host: %+v", a)
	}
}

func missingGuidanceCompiler(t *testing.T) string {
	t.Helper()
	bad := registerTargetDefaultsToolchain(t, "zz-uninstalled", "", "")
	tc, err := toolchain.GetManager().GetToolchain(bad)
	if err != nil {
		t.Fatal(err)
	}
	tc.Tools = toolchain.GetBuiltinHost().Tools
	tc.Tools.CC = filepath.Join(t.TempDir(), "absent")
	_, err = installedTools.bind(nil, bad, build.CompilerTools)
	if err == nil {
		t.Fatal("fake tool valid")
	}
	return bad
}

func TestGuidanceToolBinding(t *testing.T) {
	bad := missingGuidanceCompiler(t)
	for _, multi := range []bool{false, true} {
		for _, kind := range []string{"native", "host-library", "host-void"} {
			host := kind != "native"
			ctx := sessionFixture(t).ctx
			app, dep := ctx.DepGraph.Packages["//app"], ctx.DepGraph.Packages["//dep"]
			app.Deps = []string{"//dep"}
			app.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("switch").SetDefault(false) }).AddRequiresIf(api.Enabled("switch"), "//dep")
			dep.Pkg.OnConfig(func(c *api.ConfigContext) { c.SetHostPackage(host); c.ToolchainOption().SetDefault(bad) })
			declared := false
			dep.Pkg.OnBuild(func(c *api.BuildContext) {
				declared = true
				if kind == "host-void" {
					c.Target("dep").SetKind(api.TargetVoid)
				} else {
					c.Target("dep").SetKind(api.TargetStatic)
				}
			})
			if multi {
				ctx.Config.HasUnitsField = true
				ctx.Config.Units = map[string]*config.UnitConfig{"main": {Roots: []string{"//app"}, Global: &config.GlobalConfig{Toolchain: "host"}}}
			}
			s := guidanceSession(t, ctx)
			u := s.Active()
			a, err := u.Analyze(t.Context(), "//dep", true)
			if err != nil || len(a.Suggestions) == 0 {
				t.Fatalf("no plan %v %+v", err, a)
			}
			c, err := u.CheckSuggestion(t.Context(), a.Suggestions[0])
			if err != nil {
				t.Fatal(err)
			}
			if declared != host || (c.Check == "passed") != (kind == "host-void") || (kind != "host-void" && !strings.Contains(c.Blocked, bad)) {
				t.Errorf("multi=%t kind=%s declared=%v strict=%s error=%s", multi, kind, declared, c.Check, c.Blocked)
			}
		}
	}
}

func TestGuidancePrivateDiagnostic(t *testing.T) {
	for _, relative := range []bool{false, true} {
		ctx := sessionFixture(t).ctx
		ctx.Config.Global.Toolchain = "host"
		app := ctx.DepGraph.Packages["//app"]
		const pub = "org/sdk/api"
		const priv = "org/sdk/hidden"
		ctx.DepGraph.Containers["org/sdk"] = &resolver.ContainerNode{ID: "org/sdk", Kind: resolver.SourceKindNative, Manifest: &buildscript.Manifest{Exports: map[string]string{"api": "//api"}}, Dir: t.TempDir(), LocalPath: true}
		for _, id := range []string{pub, priv} {
			dir := t.TempDir()
			src := buildscript.NewSource(id, filepath.Join(dir, "build.go"), dir, true)
			src.Container = "org/sdk"
			src.RelPath = strings.TrimPrefix(id, "org/sdk/")
			n := resolver.NewPackageNode(id, "org/sdk", src.RelPath, resolver.SourceKindNative, src, api.BindNewTestPackage(id, ""))
			n.Exported = id == pub
			ctx.DepGraph.Packages[id] = n
		}
		app.Deps = []string{pub}
		app.Pkg.OnConfig(func(c *api.ConfigContext) {
			c.Option("switch").SetDefault(false)
			c.SetChipProfile(api.ChipProfile{Name: "A"})
		}).AddRequiresIf(api.Enabled("switch"), pub)
		pubnode := ctx.DepGraph.Packages[pub]
		pubnode.Deps = []string{priv}
		if relative {
			pubnode.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("fork").SetDefault(false) }).AddRequiresIf(api.Enabled("fork"), "//hidden").OnConfigureDeps(func(c *api.DepConfigContext) { c.SetDefault("//hidden", "mode", true) })
			ctx.DepGraph.Packages[priv].Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("mode").SetInternal(true).SetDefault(false) })
		} else {
			pubnode.Pkg.AddRequires("//hidden")
			setChipProfile(ctx.DepGraph.Packages[priv], api.ChipProfile{Name: "B"})
		}
		s := guidanceSession(t, ctx)
		u := s.Active()
		if _, err := u.Explain(priv); err == nil {
			t.Fatal("private package visible")
		}
		a, err := u.Analyze(t.Context(), pub, true)
		if err != nil || len(a.Suggestions) == 0 {
			t.Fatalf("no plan %v %+v", err, a)
		}
		js, _ := json.Marshal(a)
		if relative && a.Status != "blocked" || !relative && len(a.Suggestions[0].Impact.After.Diagnostics) == 0 || strings.Contains(string(js), "hidden") {
			t.Errorf("relative=%v: %s", relative, js)
		}
	}
}

func guidanceSource(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "build.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func guidanceSDK(t *testing.T, ctx *RuntimeContext, ids ...string) {
	t.Helper()
	exports := map[string]string{}
	ctx.DepGraph.Containers["org/sdk"] = &resolver.ContainerNode{ID: "org/sdk", Kind: resolver.SourceKindNative, Manifest: &buildscript.Manifest{Exports: exports}, Dir: t.TempDir(), LocalPath: true}
	for _, id := range ids {
		dir := filepath.Join(ctx.DepGraph.Containers["org/sdk"].Dir, strings.TrimPrefix(id, "org/sdk/"))
		source := buildscript.NewSource(id, guidanceSource(t, dir), dir, true)
		source.Container = "org/sdk"
		source.RelPath = strings.TrimPrefix(id, "org/sdk/")
		node := resolver.NewPackageNode(id, "org/sdk", source.RelPath, resolver.SourceKindNative, source, api.BindNewTestPackage(id, ""))
		node.Exported = true
		ctx.DepGraph.Packages[id] = node
		exports[source.RelPath] = "//" + source.RelPath
	}
}

func TestGuidancePrivateReplacementIdentifiesPublicEdge(t *testing.T) {
	for _, distance := range []int{0, 1, 10} {
		t.Run(fmt.Sprint(distance), func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			const owner, src, target = "org/sdk/a", "org/sdk/b", "org/sdk/feature"
			guidanceSDK(t, ctx, owner, src, target)
			app, a, b := ctx.DepGraph.Packages["//app"], ctx.DepGraph.Packages[owner], ctx.DepGraph.Packages[src]
			define := func(c *api.ConfigContext) { c.GlobalOption("gate").SetDefault(false) }
			gate := api.Enabled("gate")
			app.Deps = []string{owner, src}
			app.Pkg.OnConfig(define).AddRequiresIf(api.Not(gate), owner).AddRequires(src)
			to := src
			for i := distance; i > 0; i-- {
				via := localNode(fmt.Sprintf("//via%d", i), to)
				via.Source.Dir = filepath.Join(ctx.Paths.ProjectDir, via.RelPath)
				via.Source.Path = guidanceSource(t, via.Source.Dir)
				ctx.DepGraph.Packages[via.ID] = via
				if i == 1 {
					via.Pkg.OnConfig(define).AddRequiresIf(api.Any(gate, api.Not(gate)), to)
				} else {
					via.Pkg.AddRequires(to)
				}
				to = via.ID
			}
			if distance != 0 {
				app.Deps = append(app.Deps, to)
				app.Pkg.AddRequires(to)
			}
			a.Deps = []string{src, target}
			a.Pkg.OnConfig(define).AddRequires("//b").AddRequiresIf(gate, "//feature").OnConfigureDeps(func(c *api.DepConfigContext) { c.SetDefault("//b", "secret", false) })
			b.Deps = []string{target}
			b.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("secret").SetInternal(true).SetDefault(true) }).AddRequiresIf(api.Enabled("secret"), "//feature")
			u := guidanceSession(t, ctx).Active()
			analysis, err := u.Analyze(t.Context(), target, true)
			data, _ := json.Marshal(analysis)
			if err != nil || analysis.Status != "suggestions" || analysis.Trials != 1 || len(analysis.Suggestions[0].Edits) != 1 || strings.Contains(string(data), "secret") {
				t.Fatalf("analysis: %s %v", data, err)
			}
			p, err := u.CheckSuggestion(t.Context(), analysis.Suggestions[0])
			if err != nil || p.Check != "passed" || p.Edits[0].Reason != src {
				t.Fatal(err, p)
			}
			if err := u.ApplySuggestion(p); err != nil || u.Preview().ActivePackages[owner] || !u.Preview().ActivePackages[target] {
				t.Fatal(err, p.Edits)
			}
		})
	}
}

func TestGuidanceKeepsDerivedControllerReason(t *testing.T) {
	for _, kind := range []string{"unconditional", "masked", "unrelated-ne"} {
		t.Run(kind, func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			const owner, src, bridge, target = "org/sdk/a", "org/sdk/b", "org/sdk/bridge", "org/sdk/feature"
			guidanceSDK(t, ctx, owner, src, bridge, target)
			app := ctx.DepGraph.Packages["//app"]
			ctrl := localNode("//controller", owner)
			ctrl.Source.Dir = filepath.Join(ctx.Paths.ProjectDir, "controller")
			ctrl.Source.Path = guidanceSource(t, ctrl.Source.Dir)
			ctx.DepGraph.Packages[ctrl.ID] = ctrl
			app.Deps = []string{ctrl.ID, src}
			app.Pkg.AddRequires(ctrl.ID, src)
			platform := func(c *api.ConfigContext) { c.GlobalOption("target_os").SetDefault("") }
			if kind == "unconditional" {
				ctrl.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("enable").SetDefault(true) }).AddRequiresIf(api.Enabled("enable"), owner)
			} else {
				ctrl.Pkg.OnConfig(platform).AddRequiresIf(api.Ne("target_os", "linux"), owner)
				ctx.Config.SetOption(bridge, "target_os", "none")
				ctx.Config.SetOption("", "target_os", "darwin")
			}
			a, b, via := ctx.DepGraph.Packages[owner], ctx.DepGraph.Packages[src], ctx.DepGraph.Packages[bridge]
			a.Deps = []string{src}
			a.Pkg.AddRequires("//b").OnConfigureDeps(func(c *api.DepConfigContext) { c.SetDefault("//b", "secret", true) })
			b.Deps = []string{bridge}
			b.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("secret").SetInternal(true).SetDefault(false) }).AddRequiresIf(api.Not(api.Enabled("secret")), "//bridge")
			via.Deps = []string{target}
			switch kind {
			case "unconditional":
				via.Pkg.AddRequires("//feature")
			case "masked":
				via.Pkg.OnConfig(platform).AddRequiresIf(api.Eq("target_os", "none"), "//feature")
			case "unrelated-ne":
				via.Pkg.OnConfig(platform).AddRequiresIf(api.Ne("target_os", "windows"), "//feature")
			}
			u := guidanceSession(t, ctx).Active()
			r, err := u.Analyze(t.Context(), target, true)
			if err != nil || r.Status != "suggestions" || r.Trials != 1 || len(r.Suggestions[0].Edits) != 1 {
				t.Fatal(err, r)
			}
			checked, err := u.CheckSuggestion(t.Context(), r.Suggestions[0])
			if err != nil || checked.Check != "passed" || checked.Edits[0].Reason != ctrl.ID {
				t.Fatal(err, checked)
			}
			if err := u.ApplySuggestion(checked); err != nil || u.Preview().ActivePackages[owner] || !u.Preview().ActivePackages[target] {
				t.Fatal(err, checked.Edits)
			}
		})
	}
}

func TestGuidanceDerivedInternal(t *testing.T) {
	for _, scenario := range []string{"activate", "deactivate", "compound"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			const owner, src, target = "org/sdk/a", "org/sdk/b", "org/sdk/feature"
			guidanceSDK(t, ctx, owner, src, target)
			app, a, b := ctx.DepGraph.Packages["//app"], ctx.DepGraph.Packages[owner], ctx.DepGraph.Packages[src]
			want := scenario != "deactivate"
			app.Deps = []string{owner}
			app.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("enable").SetDefault(!want) }).AddRequiresIf(api.Enabled("enable"), owner)
			a.Deps = []string{src}
			a.Pkg.AddRequires("//b").OnConfigureDeps(func(c *api.DepConfigContext) { c.SetDefault("//b", "secret", true) })
			if !want {
				app.Deps = append(app.Deps, src)
				app.Pkg.AddRequires(src)
				a.Deps = append(a.Deps, target)
				a.Pkg.AddRequires("//feature")
			}
			condition := api.Enabled("secret")
			if scenario == "compound" {
				condition = api.All(condition, api.Enabled("ready"))
			}
			b.Deps = []string{target}
			b.Pkg.OnConfig(func(c *api.ConfigContext) {
				c.Option("secret").SetInternal(true).SetDefault(false)
				c.Option("ready").SetDefault(true)
			}).AddRequiresIf(condition, "//feature")
			s := guidanceSession(t, ctx)
			u := s.Active()
			analysis, err := u.Analyze(t.Context(), target, want)
			data, _ := json.Marshal(analysis)
			if err != nil || analysis.Status != "suggestions" || analysis.Trials != 1 || strings.Contains(string(data), "secret") {
				t.Fatalf("analysis: %s %v", data, err)
			}
			p, err := u.CheckSuggestion(t.Context(), analysis.Suggestions[0])
			if err != nil || p.Check != "passed" || len(p.Edits) != 1 || p.Edits[0].Option != "enable" || s.HasChanges() {
				t.Fatal(err, p)
			}
			if err := u.ApplySuggestion(p); err != nil || u.Preview().ActivePackages[target] != want {
				t.Fatal(err)
			}
		})
	}
}

func TestGuidancePrivateSiblingKeepsPublicContradiction(t *testing.T) {
	for _, kind := range []string{"all", "not-any"} {
		t.Run(kind, func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			const src, other, target = "org/sdk/a", "org/sdk/b", "org/sdk/feature"
			guidanceSDK(t, ctx, src, other, target)
			app, a, b := ctx.DepGraph.Packages["//app"], ctx.DepGraph.Packages[src], ctx.DepGraph.Packages[other]
			app.Deps = []string{src, other}
			app.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("enable").SetDefault(false) }).AddRequiresIf(api.Enabled("enable"), src).AddRequires(other)
			secret, ready := api.Enabled("secret"), api.Enabled("ready")
			condition := api.All(secret, ready, api.Not(ready))
			if kind == "not-any" {
				condition = api.Not(api.Any(api.Not(secret), ready, api.Not(ready)))
			}
			a.Deps = []string{target, other}
			a.Pkg.OnConfig(func(c *api.ConfigContext) {
				c.Option("secret").SetInternal(true).SetDefault(true)
				c.Option("ready").SetDefault(false)
			}).AddRequiresIf(condition, "//feature").AddRequires("//b").OnConfigureDeps(func(c *api.DepConfigContext) { c.SetDefault("//b", "derived", true) })
			b.Deps = []string{target}
			b.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("derived").SetInternal(true).SetDefault(false) }).AddRequiresIf(api.Enabled("derived"), "//feature")
			s := guidanceSession(t, ctx)
			u := s.Active()
			analysis, err := u.Analyze(t.Context(), target, true)
			if err != nil || s.HasChanges() {
				t.Fatal(err, analysis)
			}
			for _, p := range analysis.Suggestions {
				for _, edit := range p.Edits {
					if edit.Option == "ready" {
						t.Fatalf("contradictory public branch: %+v", p.Edits)
					}
				}
			}
			u.Set("//app", "enable", true)
			if p, ok := u.RefreshPreview(); !ok || !p.ActivePackages[target] || u.Get(src, "ready") != false {
				t.Fatal(p.Err)
			}
			if issues, err := s.CheckDraft(t.Context()); err != nil || len(issues) != 0 {
				t.Fatal(err, issues)
			}
		})
	}
}

func TestGuidanceMultipleDerivedOwners(t *testing.T) {
	ctx := sessionFixture(t).ctx
	const target = "org/sdk/feature"
	app := ctx.DepGraph.Packages["//app"]
	var members []string
	for _, name := range []string{"a", "b", "c", "d"} {
		members = append(members, "org/sdk/"+name, "org/sdk/"+name+"-sub")
	}
	guidanceSDK(t, ctx, append(members, target)...)
	app.Deps = members
	for i := 0; i < len(members); i += 2 {
		owner, src := ctx.DepGraph.Packages[members[i]], ctx.DepGraph.Packages[members[i+1]]
		key := owner.RelPath
		ref := "//" + src.RelPath
		app.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option(key).SetDefault(true) }).AddRequiresIf(api.Enabled(key), owner.ID).AddRequires(src.ID)
		owner.Deps = []string{src.ID}
		owner.Pkg.AddRequires(ref).OnConfigureDeps(func(c *api.DepConfigContext) { c.SetDefault(ref, "secret", true) })
		src.Deps = []string{target}
		src.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("secret").SetInternal(true).SetDefault(false) }).AddRequiresIf(api.Enabled("secret"), "//feature")
	}
	u := guidanceSession(t, ctx).Active()
	a, err := u.Analyze(t.Context(), target, false)
	if err != nil || a.Status != "suggestions" || a.Trials != 1 || len(a.Suggestions[0].Edits) != 4 {
		t.Fatalf("derived cut: %s %d %v", a.Status, a.Trials, err)
	}
	p, err := u.CheckSuggestion(t.Context(), a.Suggestions[0])
	if err != nil || p.Check != "passed" {
		t.Fatal(err, p.Blocked)
	}
}

func TestGuidanceCutAlsoClearsDerivedDefault(t *testing.T) {
	ctx := sessionFixture(t).ctx
	const common, source, target = "org/sdk/common", "org/sdk/a", "org/sdk/feature"
	guidanceSDK(t, ctx, common, source, target)
	app, owner, src := ctx.DepGraph.Packages["//app"], ctx.DepGraph.Packages[common], ctx.DepGraph.Packages[source]
	app.Deps = []string{common}
	app.Pkg.AddRequires(common)
	owner.Deps = []string{source, target}
	owner.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("keep").SetDefault(true); c.Option("enable").SetDefault(true) }).AddRequiresIf(api.Enabled("keep"), "//a").AddRequiresIf(api.Enabled("enable"), "//feature").OnConfigureDeps(func(c *api.DepConfigContext) {
		if c.Bool("enable") && c.Bool("keep") {
			c.SetDefault("//a", "secret", true)
		}
	})
	src.Deps = []string{target}
	src.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("secret").SetInternal(true).SetDefault(false) }).AddRequiresIf(api.Enabled("secret"), "//feature")
	u := guidanceSession(t, ctx).Active()
	a, err := u.Analyze(t.Context(), target, false)
	if err != nil || a.Status != "suggestions" || len(a.Suggestions[0].Edits) != 1 || a.Suggestions[0].Edits[0].Option != "enable" {
		t.Fatalf("unnecessary cut: %+v %v", a, err)
	}
}

func TestGuidanceMandatoryPrivateOwner(t *testing.T) {
	ctx := sessionFixture(t).ctx
	const common, target = "org/sdk/common", "org/sdk/feature"
	sources := []string{"org/sdk/a", "org/sdk/b", "org/sdk/c", "org/sdk/d"}
	guidanceSDK(t, ctx, append(sources, common, target)...)
	app, owner := ctx.DepGraph.Packages["//app"], ctx.DepGraph.Packages[common]
	app.Deps = []string{common}
	app.Pkg.AddRequires(common)
	owner.Deps = sources
	for _, id := range sources {
		src := ctx.DepGraph.Packages[id]
		key, ref := src.RelPath, "//"+src.RelPath
		owner.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option(key).SetDefault(true) }).AddRequiresIf(api.Enabled(key), ref).OnConfigureDeps(func(c *api.DepConfigContext) {
			if c.Bool(key) {
				c.SetDefault(ref, "secret", true)
			}
		})
		src.Deps = []string{target}
		src.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("secret").SetInternal(true).SetDefault(false) }).AddRequiresIf(api.Enabled("secret"), "//feature")
	}
	spec := guidanceSessionSpec(t, ctx)
	eval := spec.Ports.EvaluateDraft
	var active []bool
	spec.Ports.EvaluateDraft = func(next *config.ResolvedProjectConfig, includeActivity bool) (config.DraftSnapshot, error) {
		snap, err := eval(next, includeActivity)
		active = append(active, snap.Units[config.DefaultUnitName].Preview.ActivePackages[target])
		return snap, err
	}
	u := config.NewSession(spec).Active()
	active = nil
	a, err := u.Analyze(t.Context(), target, false)
	if err != nil || a.Status != "suggestions" || a.Complete || a.Trials != 8 || len(active) != a.Trials || active[0] || len(a.Suggestions[0].Edits) != 4 {
		t.Fatalf("mandatory owner: previews=%v %+v %v", active, a, err)
	}
	p, err := u.CheckSuggestion(t.Context(), a.Suggestions[0])
	if err != nil || p.Check != "passed" {
		t.Fatal(err, p.Blocked)
	}
}

func TestGuidanceDerivedAlternatives(t *testing.T) {
	for _, scenario := range []string{"switches", "fallback", "choice"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := sessionFixture(t).ctx
			const common, first, second, target = "org/sdk/common", "org/sdk/a", "org/sdk/b", "org/sdk/feature"
			guidanceSDK(t, ctx, common, first, second, target)
			app, owner := ctx.DepGraph.Packages["//app"], ctx.DepGraph.Packages[common]
			app.Deps = []string{common}
			app.Pkg.AddRequires(common)
			owner.Deps = []string{first, second}
			for _, id := range owner.Deps {
				src := ctx.DepGraph.Packages[id]
				src.Deps = []string{target}
				src.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("secret").SetInternal(true).SetDefault(false) }).AddRequiresIf(api.Enabled("secret"), "//feature")
			}
			want := map[any]bool{false: true}
			if scenario == "choice" {
				want = map[any]bool{"a": true, "b": true}
				owner.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("mode").SetValues("a", "b", "both").SetDefault("both") }).AddRequiresIf(api.Ne("mode", "a"), "//b").AddRequiresIf(api.Ne("mode", "b"), "//a").OnConfigureDeps(func(c *api.DepConfigContext) {
					if c.String("mode") == "both" {
						c.SetDefault("//a", "secret", true)
						c.SetDefault("//b", "secret", true)
					}
				})
			} else {
				ctx.Config.SetOption(common, "keep", true)
				owner.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("enable").SetDefault(true); c.Option("keep").SetDefault(true) }).AddRequiresIf(api.Enabled("enable"), "//b").AddRequiresIf(api.Enabled("keep"), "//a").OnConfigureDeps(func(c *api.DepConfigContext) {
					if c.Bool("enable") {
						c.SetDefault("//b", "secret", true)
						if c.Bool("keep") {
							c.SetDefault("//a", "secret", true)
						}
					}
				})
				if scenario == "fallback" {
					owner.Deps = append(owner.Deps, target)
					owner.Pkg.AddRequiresIf(api.Not(api.Enabled("keep")), "//feature")
				}
			}
			u := guidanceSession(t, ctx).Active()
			a, err := u.Analyze(t.Context(), target, false)
			if err != nil || a.Status != "suggestions" {
				t.Fatal(err, a)
			}
			for _, p := range a.Suggestions {
				if p.Blocked != "" {
					continue
				}
				if len(p.Edits) != 1 || p.Edits[0].Option == "keep" || !want[p.Edits[0].Value] {
					t.Fatalf("unexpected edits: %+v", p.Edits)
				}
				checked, err := u.CheckSuggestion(t.Context(), p)
				if err != nil || checked.Check != "passed" {
					t.Fatal(err, checked.Blocked)
				}
				delete(want, p.Edits[0].Value)
			}
			if len(want) != 0 {
				t.Fatalf("missing %v: %+v", want, a)
			}
		})
	}
}

func TestGuidanceMatchedPrivateSources(t *testing.T) {
	ctx := sessionFixture(t).ctx
	const target = "org/sdk/feature"
	sources := []string{"org/sdk/a", "org/sdk/b", "org/sdk/c", "org/sdk/d"}
	guidanceSDK(t, ctx, append(sources, target)...)
	app := ctx.DepGraph.Packages["//app"]
	app.Deps = sources
	for _, id := range sources {
		src := ctx.DepGraph.Packages[id]
		key := src.Source.RelPath
		app.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option(key).SetDefault(true) }).AddRequiresIf(api.Enabled(key), id)
		src.Deps = []string{target}
		src.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("secret").SetInternal(true).SetDefault(true) }).AddRequiresIf(api.Enabled("secret"), "//feature")
	}
	u := guidanceSession(t, ctx).Active()
	a, err := u.Analyze(t.Context(), target, false)
	if err != nil || a.Status != "suggestions" || !a.Complete || a.Trials != 1 || len(a.Suggestions[0].Edits) != 4 {
		t.Fatalf("incomplete cut: %+v %v", a, err)
	}
	p, err := u.CheckSuggestion(t.Context(), a.Suggestions[0])
	if err != nil || p.Check != "passed" {
		t.Fatal(err, p.Blocked)
	}
}

func TestGuidanceUnmatchedPrivateSource(t *testing.T) {
	ctx := sessionFixture(t).ctx
	const src, dst = "org/sdk/api", "org/sdk/feature"
	guidanceSDK(t, ctx, src, dst)
	app, m := ctx.DepGraph.Packages["//app"], ctx.DepGraph.Packages[src]
	app.Deps = []string{src, dst}
	app.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("public").SetDefault(true) }).AddRequires(src).AddRequiresIf(api.Enabled("public"), dst)
	m.Deps = []string{dst}
	m.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("secret").SetInternal(true).SetDefault(false) }).AddRequiresIf(api.Enabled("secret"), "//feature")
	u := guidanceSession(t, ctx).Active()
	a, err := u.Analyze(t.Context(), dst, false)
	data, _ := json.Marshal(a)
	if err != nil || a.Status != "suggestions" || a.Trials != 1 || len(a.Suggestions[0].Edits) != 1 || strings.Contains(string(data), "secret") {
		t.Fatalf("analysis: %s %v", data, err)
	}
	if err := u.ApplySuggestion(a.Suggestions[0]); err != nil || u.Preview().ActivePackages[dst] {
		t.Fatalf("apply: %v", err)
	}
}

func TestGuidanceHiddenDefaultSource(t *testing.T) {
	ctx := sessionFixture(t).ctx
	const src, hidden, dst = "org/sdk/pub", "org/sdk/hidden", "org/sdk/target"
	guidanceSDK(t, ctx, src, hidden, dst)
	delete(ctx.DepGraph.Containers["org/sdk"].Manifest.Exports, "hidden")
	pkg := ctx.DepGraph.Packages
	pkg[hidden].Exported = false
	pkg["//app"].Deps = []string{src, dst}
	pkg["//app"].Pkg.AddRequires(src, dst)
	pkg[src].Deps = []string{hidden}
	pkg[src].Pkg.AddRequires("//hidden")
	pkg[hidden].Deps = []string{dst}
	pkg[hidden].Pkg.AddRequires("//target").OnConfigureDeps(func(c *api.DepConfigContext) { c.SetDefault("//target", "test", true) })
	pkg[dst].Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("test").SetDefault(false) })
	u := guidanceSession(t, ctx).Active()
	if u.Get(dst, "test") != true || u.DerivedOwner(dst, "test") != "" || u.Preview().DerivedOwners[dst]["test"] != "" {
		t.Fatal(u.Get(dst, "test"), u.DerivedOwner(dst, "test"), u.Preview().DerivedOwners)
	}
}

func TestPrivateReferenceBoundary(t *testing.T) {
	if !mentionsPrivate("invalid public board choice", "", nil) {
		t.Fatal("empty private key must fail closed")
	}
	if mentionsPrivate("invalid public board choice", "id", nil) || !mentionsPrivate("org/sdk:foo:id=3", "id", nil) {
		t.Fatal("private option name must match a whole identifier")
	}
	for _, key := range []string{"//a", "org/sdk/a"} {
		for _, suffix := range []string{"pp", "/ui", ".v2", "pi"} {
			message := "package " + key + suffix + ": missing clock"
			visible := map[string][]string{key + suffix: nil}
			if mentionsPrivate(message, key, visible) || !mentionsPrivate(message+" requires "+key+":mode", key, visible) || !mentionsPrivate(key+"/build.go", key, visible) {
				t.Errorf("private reference %s in %s", key, message)
			}
		}
	}
}

func TestGuidancePrivateOption(t *testing.T) {
	ctx := sessionFixture(t).ctx
	ctx.Config.Global.Toolchain = "host"
	app := ctx.DepGraph.Packages["//app"]
	const A = "org/sdk/a"
	const B = "org/sdk/b"
	const C = "org/sdk/c"
	ctx.DepGraph.Containers["org/sdk"] = &resolver.ContainerNode{ID: "org/sdk", Kind: resolver.SourceKindNative, Manifest: &buildscript.Manifest{Exports: map[string]string{"a": "//a", "b": "//b", "c": "//c"}}, Dir: t.TempDir(), LocalPath: true}
	for _, id := range []string{A, B, C} {
		dir := t.TempDir()
		src := buildscript.NewSource(id, filepath.Join(dir, "build.go"), dir, true)
		src.Container = "org/sdk"
		src.RelPath = strings.TrimPrefix(id, "org/sdk/")
		n := resolver.NewPackageNode(id, "org/sdk", src.RelPath, resolver.SourceKindNative, src, api.BindNewTestPackage(id, ""))
		n.Exported = true
		ctx.DepGraph.Packages[id] = n
	}
	app.Deps = []string{B, A, "//dep"}
	app.Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("switch").SetDefault(false); c.Option("gate").SetDefault(false) }).AddRequires(B).AddRequiresIf(api.All(api.Enabled("switch"), api.Not(api.Enabled("gate"))), A).AddRequiresIf(api.Enabled("gate"), "//dep")
	for _, id := range []string{A, B} {
		p := ctx.DepGraph.Packages[id]
		p.Deps = []string{C}
		p.Pkg.AddRequires("//c").OnConfigureDeps(func(c *api.DepConfigContext) { c.SetDefault("//c", "secret", id == A) })
	}
	ctx.DepGraph.Packages[C].Pkg.OnConfig(func(c *api.ConfigContext) { c.Option("secret").SetInternal(true).SetDefault(false) })
	if err := ctx.Resolver.UpdateOrder(); err != nil {
		t.Fatal(err)
	}
	s := guidanceSession(t, ctx)
	u := s.Active()
	if u.Options()[C]["secret"] != nil {
		t.Fatal("not filtered")
	}
	a, err := u.Analyze(t.Context(), A, true)
	if err != nil || len(a.Suggestions) == 0 {
		t.Fatalf("no plan %v %+v", err, a)
	}
	js, _ := json.Marshal(a)
	if strings.Contains(string(js), "secret") || a.Status != "blocked" {
		t.Fatalf("private analysis: %s", js)
	}
	activate, err := u.Analyze(t.Context(), "//dep", true)
	if err != nil || activate.Status != "suggestions" {
		t.Fatal(activate, err)
	}
	if err := u.ApplySuggestion(activate.Suggestions[0]); err != nil {
		t.Fatal(err)
	}
	u.Set("//app", "switch", true)
	if p, ok := u.RefreshPreview(); !ok {
		t.Fatal(p.Err)
	}
	if err := u.UndoSuggestion(); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("private undo: %v", err)
	}
}
