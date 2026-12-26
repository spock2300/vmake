package build

import (
	"slices"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestStrictAndAuditAgreeOnNodes(t *testing.T) {
	target := func(name string, kind api.TargetKind, deps ...string) *api.Target {
		target := api.NewTargetRegistry().Target(name)
		target.SetKind(kind)
		target.AddDeps(deps...)
		return target
	}
	voids := target("voids", api.TargetVoid, "//c:lib")
	voids.UseRequires()
	subObj := target("sub_obj", api.TargetObject).SetDefault(false).SetLinkable(false)
	mergedObj := target("merged", api.TargetObject).AddObjectInputs("sub_obj").AddPrivateDeps("//priv:iface")
	privIface := target("iface", api.TargetVoid).SetDefault(false)
	testT := target("unit_test", api.TargetBinary).SetTest(true)
	targets := map[string]map[string]*api.Target{
		"//a": {
			"lib":       target("lib", api.TargetStatic, "voids").AddPrivateDeps("//b:lib"),
			"app":       target("app", api.TargetBinary, ":lib", ":merged", "//b:lib", "//c:*", "//hosttool:tool"),
			"voids":     voids,
			"sub_obj":   subObj,
			"merged":    mergedObj,
			"unit_test": testT,
		},
		"//b":        {"lib": target("lib", api.TargetStatic)},
		"//c":        {"lib": target("lib", api.TargetStatic), "opt": target("opt", api.TargetObject).SetDefault(false)},
		"//priv":     {"iface": privIface},
		"//hosttool": {"tool": target("tool", api.TargetBinary, "//hostlib:lib")},
		"//hostlib":  {"lib": target("lib", api.TargetStatic)},
	}
	meta := map[string]PkgBuildMeta{
		"//a":        {Container: "//", Deps: []string{"//b", "//priv", "//hosttool"}},
		"//b":        {Container: "//"},
		"//c":        {Container: "//"},
		"//priv":     {Container: "//"},
		"//hosttool": {Container: "//", Deps: []string{"//hostlib"}, Host: true},
		"//hostlib":  {Container: "//", Host: true},
	}
	strict, err := NewBuildGraph(targets, meta)
	if err != nil {
		t.Fatalf("NewBuildGraph: %v", err)
	}
	audit := AuditBuildGraph(targets, meta)
	if len(strict.Nodes) != len(audit.Nodes) {
		t.Fatalf("node counts differ: strict=%d audit=%d", len(strict.Nodes), len(audit.Nodes))
	}
	for fullName, strictNode := range strict.Nodes {
		auditNode := audit.Nodes[fullName]
		if auditNode == nil {
			t.Fatalf("audit graph is missing %s", fullName)
		}
		if !slices.Equal(strictNode.Deps, auditNode.Deps) {
			t.Errorf("%s deps differ: strict=%v audit=%v", fullName, strictNode.Deps, auditNode.Deps)
		}
		if !slices.Equal(strictNode.DirectDeps, auditNode.DirectDeps) {
			t.Errorf("%s direct deps differ: strict=%v audit=%v", fullName, strictNode.DirectDeps, auditNode.DirectDeps)
		}
		if !slices.Equal(strictNode.DeclaredDepPkgs, auditNode.DeclaredDepPkgs) {
			t.Errorf("%s declared packages differ: strict=%v audit=%v", fullName, strictNode.DeclaredDepPkgs, auditNode.DeclaredDepPkgs)
		}
	}
	if !slices.Equal(strict.Order, audit.Order) {
		t.Errorf("order differs: strict=%v audit=%v", strict.Order, audit.Order)
	}
}
