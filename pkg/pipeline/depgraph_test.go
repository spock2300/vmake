package pipeline

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

func TestResolvePackageRefCanonicalizesContainerRelative(t *testing.T) {
	ctx := &RuntimeContext{
		Resolver: resolver.NewResolver(nil, t.TempDir()),
	}
	ctx.DepGraph = ctx.Resolver.Graph()
	ctx.DepGraph.Packages["//from"] = &resolver.PackageNode{ID: "//from", Container: "//"}
	ctx.DepGraph.Packages["hl/sdk/sub_a"] = &resolver.PackageNode{ID: "hl/sdk/sub_a", Container: "hl/sdk"}

	for _, tc := range []struct {
		name string
		from string
		ref  string
		want string
	}{
		{"empty", "//from", "", ""},
		{"external path", "//from", "hl/sdk/sub_a", "hl/sdk/sub_a"},
		{"local ref from local", "//from", "//dep", "//dep"},
		{"container-relative ref from native", "hl/sdk/sub_a", "//sub_b", "hl/sdk/sub_b"},
		{"container root ref from native", "hl/sdk/sub_a", "//", "hl/sdk"},
	} {
		if got := ResolvePackageRef(ctx, NeededSet{tc.from: true}, tc.from, tc.ref); got != tc.want {
			t.Fatalf("%s: ResolvePackageRef = %q, want %q", tc.name, got, tc.want)
		}
	}

	if got := ResolvePackageRef(nil, nil, "//from", "//dep"); got != "//dep" {
		t.Fatalf("nil context = %q, want //dep", got)
	}
}

func TestBuildUnifiedGraphDeclaresTargetsOnce(t *testing.T) {
	s := sessionFixture(t)
	declarations := 0
	app := s.ctx.DepGraph.Packages["//app"]
	app.Pkg.OnBuild(func(ctx *api.BuildContext) {
		declarations++
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("src/main.c")
	})
	inspection := &Inspection{
		needed:  NeededSet{"//app": true},
		pkgDirs: map[string]*api.PkgDirs{"//app": {SourceDir: app.Source.Dir}},
	}

	g, err := BuildUnifiedGraph(s.ctx, inspection, GraphOptions{IncludeAll: true, DeclareTargets: true})
	if err != nil {
		t.Fatal(err)
	}
	if declarations != 1 {
		t.Fatalf("OnBuild ran %d times, want 1", declarations)
	}
	targets := g.DeclaredTargets("//app")
	if len(targets) != 1 || targets["app"] == nil {
		t.Fatalf("DeclaredTargets(//app) = %+v", targets)
	}
	buildCtx, ok := g.BuildContext("//app")
	if !ok || buildCtx == nil {
		t.Fatal("BuildContext(//app) missing after a declaration")
	}
	if again := g.DeclaredTargets("//app"); len(again) != len(targets) {
		t.Fatalf("re-reading declarations changed them: %+v", again)
	}

	quiet, err := BuildUnifiedGraph(s.ctx, inspection, GraphOptions{IncludeAll: true})
	if err != nil {
		t.Fatal(err)
	}
	if declarations != 1 {
		t.Fatalf("OnBuild ran %d times with DeclareTargets=false, want 1", declarations)
	}
	if got := quiet.DeclaredTargets("//app"); len(got) != 0 {
		t.Fatalf("DeclareTargets=false still declared %+v", got)
	}
	if _, ok := quiet.BuildContext("//app"); ok {
		t.Fatal("DeclareTargets=false still stored a build context")
	}
}

func TestProjectGraphFactsMergesPackageAndTargetDeps(t *testing.T) {
	proj := &ProjectInspection{
		MultiUnit: true,
		Units: []*UnitInspection{
			{Name: "app", Inspection: &Inspection{declarations: &declarationSet{facts: GraphFacts{
				Needed:      NeededSet{"//app": true},
				Roots:       []string{"//app"},
				Packages:    []string{"//app", "//lib"},
				PackageDeps: map[string][]string{"//app": {"//lib"}},
				TargetDeps:  map[string][]string{"//app:app": {"//lib:lib"}},
			}}}},
			{Name: "boot", Inspection: &Inspection{declarations: &declarationSet{facts: GraphFacts{
				Needed:      NeededSet{"//boot": true},
				Roots:       []string{"//boot"},
				Packages:    []string{"//boot"},
				PackageDeps: map[string][]string{"//boot": {"//drv"}},
				TargetDeps:  map[string][]string{"//boot:boot": {"//drv:drv"}},
			}}}},
		},
	}
	facts, err := proj.GraphFacts()
	if err != nil {
		t.Fatalf("GraphFacts: %v", err)
	}
	if got := facts.PackageDeps["@app://app"]; len(got) != 1 || got[0] != "@app://lib" {
		t.Fatalf("PackageDeps[@app://app] = %v, want [@app://lib]", got)
	}
	if got := facts.PackageDeps["@boot://boot"]; len(got) != 1 || got[0] != "@boot://drv" {
		t.Fatalf("PackageDeps[@boot://boot] = %v, want [@boot://drv]", got)
	}
	if got := facts.TargetDeps["@app://app:app"]; len(got) != 1 || got[0] != "@app://lib:lib" {
		t.Fatalf("TargetDeps[@app://app:app] = %v, want [@app://lib:lib]", got)
	}
	if !facts.Needed.Has("@app://app") || !facts.Needed.Has("@boot://boot") {
		t.Fatalf("Needed = %v, want both prefixed units", facts.Needed)
	}
}

func TestProjectInspectionAuditsBoundariesOnlyWhenRequested(t *testing.T) {
	ctx := sessionFixture(t).ctx
	ctx.WorkDir = ctx.Paths.ProjectDir
	app := ctx.DepGraph.Packages["//app"]
	app.Pkg.OnBuild(func(b *api.BuildContext) { b.Target("app").SetKind(api.TargetBinary).AddFiles("main.c") })
	for name, text := range map[string]string{"app/main.c": "#include \"../dep/private.h\"\n", "dep/private.h": ""} {
		if err := os.WriteFile(filepath.Join(ctx.WorkDir, name), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	for _, audit := range []bool{false, true} {
		proj, err := InspectProject(ctx, ProjectInspectOptions{IncludeTargets: true, AuditBoundaries: audit, Inspect: InspectOptions{Facts: true}})
		if err != nil {
			t.Fatal(err)
		}
		issues := proj.CheckDeps().Issues
		if audit && (len(issues) != 1 || issues[0].Kind != "header-boundary") || !audit && len(issues) != 0 {
			t.Fatalf("audit=%v: issues = %v", audit, issues)
		}
	}
}

func TestProjectInspectionCheckDepsReadsTheModelAlone(t *testing.T) {
	proj := &ProjectInspection{
		Units: []*UnitInspection{{
			Name:  config.DefaultUnitName,
			Roots: []string{"//app"},
			Inspection: &Inspection{declarations: &declarationSet{
				facts: GraphFacts{
					Needed:       NeededSet{"//app": true},
					Roots:        []string{"//app"},
					Packages:     []string{"//app", "//lib"},
					Targets:      []string{"//app:app"},
					PackageEdges: []PackageEdge{{From: "//app", To: "//lib"}},
					TargetEdges:  []TargetEdge{{From: "//app:app", To: "//lib:lib"}},
					PackageDeps:  map[string][]string{"//app": {"//lib"}},
					TargetDeps:   map[string][]string{"//app:app": {"//lib:lib"}},
					Issues:       []GraphIssue{{Kind: "target-declare", Package: "//app", Message: "boom"}},
				},
				audit: []GraphIssue{{Kind: "header-inclusion", Package: "//app", Message: "audit"}},
			}},
		}},
	}
	report := proj.CheckDeps()
	if !reflect.DeepEqual(report.Roots, []string{"//app"}) {
		t.Fatalf("roots = %v, want [//app]", report.Roots)
	}
	if report.PackageCount != 2 || report.TargetCount != 1 || report.PackageEdgeCount != 1 || report.TargetEdgeCount != 1 {
		t.Fatalf("counts = %+v, want packages=2 targets=1 packageEdges=1 targetEdges=1", report)
	}
	if len(report.Issues) != 2 {
		t.Fatalf("issues = %+v, want the declaration issue and the audit issue", report.Issues)
	}
	if report.Issues[0].Message != "boom" || report.Issues[1].Message != "audit" {
		t.Fatalf("issue order = %+v, want declaration issues before the audit", report.Issues)
	}
}
