package pipeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func TestGuidanceComposite(t *testing.T) {
	for _, on := range []bool{true, false} {
		s := guidanceFixture(t, func(app, dep *api.Package) {
			app.OnConfig(func(c *api.ConfigContext) { c.Option("a").SetDefault(true); c.Option("b").SetDefault(!on) })
			a, b := api.Enabled("a"), api.Enabled("b")
			if on {
				app.AddRequiresIf(api.All(api.Any(a, b), api.Not(a)), "//dep")
			} else {
				app.AddRequiresIf(a, "//dep").AddRequiresIf(api.All(api.Not(a), b), "//dep")
			}
		})
		u := s.Active()
		r, err := u.Analyze(t.Context(), "//dep", on)
		if err != nil || r.Status != "suggestions" || len(r.Suggestions[0].Edits) != 2 {
			t.Fatalf("want %v with two edits: %+v %v", on, r, err)
		}
		if err := u.ApplySuggestion(r.Suggestions[0]); err != nil || u.Preview().ActivePackages["//dep"] != on {
			t.Fatalf("apply: %v", err)
		}
	}
}

func TestGuidanceChipImpactAndUndo(t *testing.T) {
	s := guidanceFixture(t, func(app, dep *api.Package) {
		app.OnConfig(func(c *api.ConfigContext) {
			c.GlobalOption("chip").SetValues("mcu").SetDefault("")
			c.Option("go").SetDefault(false)
		}).AddRequiresIf(api.Enabled("go"), "//dep")
		dep.OnConfig(func(c *api.ConfigContext) { c.SetChipProfile(api.ChipProfile{Name: "mcu"}) })
	})
	u := s.Active()
	u.Set("", "chip", "mcu")
	u.RefreshPreview()
	r, err := u.Analyze(t.Context(), "//dep", true)
	if err != nil || r.Status != "suggestions" {
		t.Fatal(err, r)
	}
	if err := u.ApplySuggestion(r.Suggestions[0]); err != nil {
		t.Fatal(err)
	}
	off, err := u.Analyze(t.Context(), "//dep", false)
	if err != nil || off.Status != "blocked" || len(off.Suggestions[0].Impact.After.Diagnostics) == 0 {
		t.Fatalf("lost blocking impact: %+v %v", off, err)
	}
	if err := u.UndoSuggestion(); err != nil || u.Preview().ActivePackages["//dep"] || len(u.Diagnostics()) == 0 {
		t.Fatalf("undo did not restore original conflict: %v", err)
	}
}

func TestGuidanceUndoABA(t *testing.T) {
	u := guidanceFixture(t, alternatives).Active()
	r, err := u.Analyze(t.Context(), "//dep", true)
	if err != nil || r.Status != "suggestions" {
		t.Fatal(err, r)
	}
	if err := u.ApplySuggestion(r.Suggestions[0]); err != nil {
		t.Fatal(err)
	}
	for _, value := range []bool{false, true} {
		u.Set("//app", "wifi", value)
		u.RefreshPreview()
	}
	if u.UndoSuggestion() == nil || u.Get("//app", "wifi") != true {
		t.Fatal("undo overwrote a later edit")
	}
}

func TestGuidanceWorkbenchDoesNotExecuteCommands(t *testing.T) {
	ctx := sessionFixture(t).ctx
	ctx.Config = &config.ConfigFile{Version: config.ConfigVersion, HasUnitsField: true, Units: map[string]*config.UnitConfig{"one": {Roots: []string{"//app"}, Global: &config.GlobalConfig{Toolchain: "host"}}}}
	ran := false
	ctx.DepGraph.Packages["//app"].Pkg.OnBuild(func(c *api.BuildContext) {
		act := api.BindNewActionContext(c, "", "")
		act.Run("unused-nonexistent-program")
		ran = true
	})
	guidanceSession(t, ctx)
	if ran {
		t.Fatal("consumer discovery allowed command execution")
	}
}

func TestGuidanceReadOnlyCheck(t *testing.T) {
	for _, op := range []string{"missing", "ensure", "make", "run", "cmake"} {
		t.Run(op, func(t *testing.T) {
			tmp := t.TempDir()
			if err := os.WriteFile(filepath.Join(tmp, "Makefile"), []byte("probe_defconfig:\n\t@echo CONFIG_TEST=y > .config\n"), 0600); err != nil {
				t.Fatal(err)
			}
			u := guidanceFixture(t, func(app, dep *api.Package) {
				alternatives(app, dep)
				if op == "missing" {
					dep.SetGit("file:///unmaterialized")
				}
				dep.OnConfig(func(c *api.ConfigContext) {
					c.KConfig("probe").SetSrcDir(tmp).AddPreset("probe_defconfig").SetDefaultPreset("probe_defconfig")
				})
				dep.OnBuild(func(c *api.BuildContext) {
					if op == "cmake" {
						c.SetCMakeBuildDir(filepath.Join(tmp, "cmake"))
					}
					act := api.BindNewActionContext(c, tmp, filepath.Join(tmp, "build"))
					switch op {
					case "ensure":
						act.EnsureConfig(tmp)
					case "make":
						act.Make("-C", tmp, "probe_defconfig")
					case "run":
						act.Run("unused")
					case "cmake":
						act.CMakeConfigure()
					}
					c.Target("probe").SetKind(api.TargetVoid)
				})
			}).Active()
			a, err := u.Analyze(t.Context(), "//dep", true)
			if err != nil || a.Status != "suggestions" {
				t.Fatal(err, a)
			}
			p, err := u.CheckSuggestion(t.Context(), a.Suggestions[0])
			if err != nil || p.Check != "failed" {
				t.Fatal(err, p)
			}
			if op != "missing" && !strings.Contains(p.Blocked, "read-only") {
				t.Fatalf("wrong failure: %s", p.Blocked)
			}
			if err := u.ApplySuggestion(a.Suggestions[0]); err == nil {
				t.Fatal("applied stale unchecked suggestion")
			}
			for _, name := range []string{".config", "cmake"} {
				if _, err := os.Stat(filepath.Join(tmp, name)); !os.IsNotExist(err) {
					t.Fatalf("check created %s", name)
				}
			}
		})
	}
}

func TestGuidanceStaleImpact(t *testing.T) {
	u := guidanceFixture(t, func(app, dep *api.Package) {
		alternatives(app, dep)
		app.OnConfigureDeps(func(c *api.DepConfigContext) {
			if c.Bool("wifi") {
				panic("broken wifi")
			}
		})
	}).Active()
	u.Set("//app", "wifi", true)
	if _, ok := u.RefreshPreview(); ok {
		t.Fatal("expected failure")
	}
	imp := u.DraftImpact()
	_, err := u.Explain("//dep")
	if err == nil || len(imp.After.Diagnostics) == 0 || len(imp.Added) != 0 {
		t.Fatalf("stale preview: %+v %v", imp, err)
	}
}

func TestGuidanceInvalidOptionImpact(t *testing.T) {
	ctx := sessionFixture(t).ctx
	app, dep := ctx.DepGraph.Packages["//app"], ctx.DepGraph.Packages["//dep"]
	app.Deps = []string{"//dep"}
	alternatives(app.Pkg, dep.Pkg)
	if err := json.Unmarshal([]byte(`{"version":"1","entries":{"//dep":{"options":{"log":[]}}}}`), ctx.Config); err != nil {
		t.Fatal(err)
	}
	if err := ApplyConfigured(ctx); err != nil {
		t.Fatal(err)
	}
	u := ctx.Workspace().InteractiveSession().Active()
	if changes := u.DraftImpact().Options; len(changes) != 0 {
		t.Fatalf("unexpected change: %+v", changes)
	}
	if _, err := u.Analyze(t.Context(), "//dep", true); err != nil {
		t.Fatal(err)
	}
}

func TestGuidanceChipMulti(t *testing.T) {
	ctx := sessionFixture(t).ctx
	app, dep := ctx.DepGraph.Packages["//app"], ctx.DepGraph.Packages["//dep"]
	app.Pkg.OnConfig(func(c *api.ConfigContext) { c.GlobalOption("chip").SetValues("a").SetDefault("") }).AddRequiresIf(api.Eq("chip", "b"), "//dep")
	app.Deps = []string{"//dep"}
	dep.Pkg.OnConfig(func(c *api.ConfigContext) { c.SetChipProfile(api.ChipProfile{Name: "b"}) })
	ctx.Config = &config.ConfigFile{Version: config.ConfigVersion, HasUnitsField: true, Units: map[string]*config.UnitConfig{"one": {Roots: []string{"//app"}}, "two": {Roots: []string{"//app"}}}}
	s := guidanceSession(t, ctx)
	u := s.Scope("one")
	r, err := u.Analyze(t.Context(), "//dep", true)
	if err != nil || r.Status != "suggestions" {
		t.Fatal(err, r)
	}
	if err := s.Scope("two").ApplySuggestion(r.Suggestions[0]); err == nil {
		t.Fatal("accepted other unit")
	}
	if err := u.ApplySuggestion(r.Suggestions[0]); err != nil {
		t.Fatal(err)
	}
	if issues, err := s.CheckDraft(t.Context()); err != nil || len(issues) > 0 {
		t.Fatal(err, issues)
	}
	other, err := s.Scope("two").Explain("//dep")
	if err != nil || other.Active || len(other.OtherUnits) != 1 || other.OtherUnits[0] != "one" {
		t.Fatal(err, other)
	}
}

func TestGuidanceCombinationBounds(t *testing.T) {
	for _, n := range []int{8, 9, 6} {
		s := guidanceFixture(t, func(app, dep *api.Package) {
			var conditions []api.Condition
			for _, letter := range "abcdefghi"[:n] {
				a, b := string(letter)+"1", string(letter)+"2"
				app.OnConfig(func(c *api.ConfigContext) { c.Option(a).SetDefault(false); c.Option(b).SetDefault(false) })
				cond := api.Enabled(a)
				if n == 6 {
					cond = api.Any(cond, api.Enabled(b))
				}
				conditions = append(conditions, cond)
			}
			app.AddRequiresIf(api.All(conditions...), "//dep")
		})
		r, err := s.Active().Analyze(t.Context(), "//dep", true)
		if err != nil {
			t.Fatal(err)
		}
		if n == 8 && (!r.Complete || len(r.Suggestions) != 1 || len(r.Suggestions[0].Edits) != 8) || n == 9 && (r.Complete || r.Trials != 0) || n == 6 && (r.Complete || r.Trials != 8 || len(r.Suggestions) != 3) {
			t.Fatalf("budget for %d: %+v", n, r)
		}
	}
}
