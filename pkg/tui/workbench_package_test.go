package tui

import (
	"slices"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func TestWorkbenchPackageLocalRemoteClassification(t *testing.T) {
	packages := []config.CatalogPackage{
		{Name: "//app", Origin: api.SourceLocal},
		{Name: "hl/sdk/sub", Origin: api.SourceRemote},
		{Name: "", Origin: api.SourceLocal},
	}
	localOrder, localSet := config.ExtractLocalPackages(packages)
	if !slices.Equal(localOrder, []string{"//app"}) {
		t.Fatalf("local order = %v, want [//app]", localOrder)
	}
	if !localSet["//app"] || localSet["hl/sdk/sub"] || localSet[""] {
		t.Fatalf("local set = %v", localSet)
	}
	deps := config.NormalizeCatalogDeps(packages, map[string][]string{
		"//app": {"hl/sdk/sub", "//app", "hl/sdk/sub", ""},
	})
	if !slices.Equal(deps["//app"], []string{"hl/sdk/sub"}) {
		t.Fatalf("normalized deps = %v", deps)
	}
	if _, ok := deps["hl/sdk/sub"]; !ok {
		t.Fatalf("remote package missing from normalized deps: %v", deps)
	}
	tree := buildDepGraph(packages, deps)
	if len(tree) != 3 || tree[0].PkgName != GlobalPkgName || tree[1].PkgName != "//app" || tree[2].PkgName != RemoteGroupPkgName {
		t.Fatalf("top-level nodes = %v", flatNodeNames(tree))
	}
	remote := tree[2]
	if len(remote.Children) != 1 || remote.Children[0].PkgName != "hl/sdk" || !remote.Children[0].IsGroup {
		t.Fatalf("remote root = %v", flatNodeNames(remote.Children))
	}
	if !contains(flatNodeNames(remote.Children[0].Children), "sub") {
		t.Fatalf("remote subpackage missing: %v", flatNodeNames(remote.Children[0].Children))
	}
}
