package build

import (
	"slices"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func depWalkFixture(t *testing.T) (*Scheduler, *BuildNode, *BuildNode, *BuildNode) {
	t.Helper()
	app := makeTargetWithDeps("app").SetKind(api.TargetBinary).AddDeps("//lib:static", "//host:host", "//group:group")
	static := makeTargetWithDeps("static").SetKind(api.TargetStatic)
	host := makeTargetWithDeps("host").SetKind(api.TargetStatic)
	group := makeTargetWithDeps("group").SetKind(api.TargetVoid).AddDeps("//lib:leaf")
	leaf := makeTargetWithDeps("leaf").SetKind(api.TargetStatic)
	graph, err := NewBuildGraph(map[string]map[string]*api.Target{
		"//app":   {"app": app},
		"//lib":   {"static": static, "leaf": leaf},
		"//host":  {"host": host},
		"//group": {"group": group},
	}, nil)
	if err != nil {
		t.Fatalf("NewBuildGraph: %v", err)
	}
	s := &Scheduler{
		graph: graph,
		packages: map[string]PackageSpec{
			"//app":   {Host: false},
			"//lib":   {Host: false},
			"//host":  {Host: true},
			"//group": {Host: false},
		},
	}
	node, err := graph.GetNode("//app:app")
	if err != nil {
		t.Fatal(err)
	}
	staticNode, err := graph.GetNode("//lib:static")
	if err != nil {
		t.Fatal(err)
	}
	groupNode, err := graph.GetNode("//group:group")
	if err != nil {
		t.Fatal(err)
	}
	return s, node, staticNode, groupNode
}

func TestDepWalkStepSharedRules(t *testing.T) {
	s, _, _, _ := depWalkFixture(t)
	walk := artifactWalkPolicy.walk(s.graph, s.isCrossTargetToHostEdge, nil)

	step, err := walk.step("//lib:static", "//app", api.TargetBinary)
	if err != nil || step.Skip || step.Grouping {
		t.Fatalf("static step = %+v, %v", step, err)
	}
	if again, err := walk.step("//lib:static", "//app", api.TargetBinary); err != nil || !again.Skip {
		t.Fatalf("revisited static = %+v, %v; want skip", again, err)
	}

	hostStep, err := walk.step("//host:host", "//app", api.TargetBinary)
	if err != nil || !hostStep.Skip {
		t.Fatalf("host edge = %+v, %v; want skip", hostStep, err)
	}
	hostToApp, err := walk.step("//app:app", "//host", api.TargetBinary)
	if err != nil || hostToApp.Skip {
		t.Fatalf("host -> non-host = %+v, %v; want visited", hostToApp, err)
	}

	groupStep, err := walk.step("//group:group", "//app", api.TargetBinary)
	if err != nil || groupStep.Skip || !groupStep.Grouping {
		t.Fatalf("grouping step = %+v, %v; want grouping", groupStep, err)
	}
}

func TestDepWalkKeysSeparateConsumerKindsOnlyWhereNeeded(t *testing.T) {
	if nameKey("//p:t", api.TargetBinary) != nameKey("//p:t", api.TargetStatic) {
		t.Fatal("nameKey must ignore the consumer kind")
	}
	if nameKindKey("//p:t", api.TargetBinary) == nameKindKey("//p:t", api.TargetStatic) {
		t.Fatal("nameKindKey must separate consumer kinds")
	}
}

func TestDepWalkPoliciesAreData(t *testing.T) {
	s, node, _, _ := depWalkFixture(t)
	nodes := []string{node.FullName, "//lib:static", "//lib:leaf", "//group:group", "//host:host"}

	visited := func(p depWalkPolicy) []string {
		walk := p.walk(s.graph, s.isCrossTargetToHostEdge, nil)
		var seen []string
		for _, name := range nodes {
			step, err := walk.step(name, node.PkgName, api.TargetBinary)
			if err != nil {
				t.Fatalf("%s step(%s): %v", p.name, name, err)
			}
			if !step.Skip {
				seen = append(seen, name)
			}
		}
		return seen
	}

	artifact := visited(artifactWalkPolicy)
	includes := visited(includeWalkPolicy)
	if !slices.Contains(includes, "//host:host") {
		t.Fatalf("include policy skipped the host edge: %v", includes)
	}
	if slices.Contains(artifact, "//host:host") {
		t.Fatalf("artifact policy followed the host edge: %v", artifact)
	}

	if cxx := visited(cxxLinkWalkPolicy); slices.Contains(cxx, "//host:host") {
		t.Fatalf("cxx policy followed the host edge: %v", cxx)
	}
}
