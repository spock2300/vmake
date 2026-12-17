package build

import (
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestFilterClosureSelectsPackageAndTargetDeps(t *testing.T) {
	targets := map[string]map[string]*api.Target{
		"//app": {
			"app":   api.NewTargetRegistry().Target("app").SetKind(api.TargetBinary).AddDeps("//lib:lib"),
			"other": api.NewTargetRegistry().Target("other").SetKind(api.TargetBinary).SetDefault(false),
		},
		"//lib": {
			"lib": api.NewTargetRegistry().Target("lib").SetKind(api.TargetStatic),
		},
	}
	graph, err := NewBuildGraph(targets, map[string]PkgBuildMeta{})
	if err != nil {
		t.Fatal(err)
	}
	base := graph.ActiveClosure(ClosureOptions{})
	selection, err := (TargetFilter{Targets: []string{"//app:app"}}).Selection()
	if err != nil {
		t.Fatal(err)
	}
	filtered := SelectClosure(graph, base, selection.Match(graph, base))
	if err := selection.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(filtered.Order) != 2 || filtered.Order[0] != "//lib:lib" || filtered.Order[1] != "//app:app" {
		t.Fatalf("filtered order = %v", filtered.Order)
	}
	if filtered.Has("//app:other") {
		t.Fatal("filtered closure retained unselected target")
	}
	selection, err = (TargetFilter{Packages: []string{"//app"}}).Selection()
	if err != nil {
		t.Fatal(err)
	}
	byPkg := SelectClosure(graph, base, selection.Match(graph, base))
	if err := selection.Validate(); err != nil {
		t.Fatal(err)
	}
	if !byPkg.Has("//app:app") || !byPkg.Has("//lib:lib") {
		t.Fatalf("package filtered closure = %v", byPkg.Order)
	}
}

func TestFilterClosureRejectsUnknownTarget(t *testing.T) {
	targets := map[string]map[string]*api.Target{
		"//app": {"app": api.NewTargetRegistry().Target("app").SetKind(api.TargetVoid)},
	}
	graph, err := NewBuildGraph(targets, map[string]PkgBuildMeta{})
	if err != nil {
		t.Fatal(err)
	}
	base := graph.ActiveClosure(ClosureOptions{})
	selection, err := (TargetFilter{Targets: []string{"//app:missing"}}).Selection()
	if err != nil {
		t.Fatal(err)
	}
	selection.Match(graph, base)
	if err := selection.Validate(); err == nil || !strings.Contains(err.Error(), "matched no active targets") {
		t.Fatalf("FilterClosure error = %v", err)
	}
	if _, err := (TargetFilter{Targets: []string{"app"}}).Selection(); err == nil || !strings.Contains(err.Error(), "package>:<target") {
		t.Fatalf("FilterClosure error = %v", err)
	}
}
