package build

import (
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestCXXLinkSourceRule(t *testing.T) {
	target := func(kind api.TargetKind, prebuilt bool, linkable bool) *api.Target {
		tgt := api.NewTargetRegistry().Target("dep").SetKind(kind)
		if prebuilt {
			tgt.SetPrebuilt("shipped/libdep.a")
		}
		if !linkable {
			tgt.SetLinkable(false)
		}
		return tgt
	}
	tests := []struct {
		name         string
		consumerKind api.TargetKind
		dep          *api.Target
		want         bool
	}{
		{"binary-static", api.TargetBinary, target(api.TargetStatic, false, true), true},
		{"binary-object", api.TargetBinary, target(api.TargetObject, false, true), true},
		{"binary-shared", api.TargetBinary, target(api.TargetShared, false, true), false},
		{"binary-prebuilt", api.TargetBinary, target(api.TargetStatic, true, true), false},
		{"binary-not-linkable", api.TargetBinary, target(api.TargetStatic, false, false), false},
		{"static-object", api.TargetStatic, target(api.TargetObject, false, true), true},
		{"static-static", api.TargetStatic, target(api.TargetStatic, false, true), false},
		{"object-static", api.TargetObject, target(api.TargetStatic, false, true), false},
		{"object-object", api.TargetObject, target(api.TargetObject, false, true), false},
		{"nil-dep", api.TargetBinary, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var kind api.TargetKind
			if tt.dep != nil {
				kind = tt.dep.Kind()
			}
			if got := cxxLinkSourceRule(tt.consumerKind, kind, tt.dep); got != tt.want {
				t.Fatalf("cxxLinkSourceRule(%s, %s) = %v, want %v", tt.consumerKind, kind, got, tt.want)
			}
		})
	}
}

func TestLinkArtifactRuleOnlyFollowsLinkableTargets(t *testing.T) {
	linkable := api.NewTargetRegistry().Target("dep").SetKind(api.TargetStatic)
	if !linkArtifactRule(linkable) {
		t.Fatal("linkArtifactRule(linkable static) = false")
	}
	if linkArtifactRule(api.NewTargetRegistry().Target("void").SetKind(api.TargetVoid).SetLinkable(false)) {
		t.Fatal("linkArtifactRule(non-linkable) = true")
	}
	if linkArtifactRule(nil) {
		t.Fatal("linkArtifactRule(nil) = true")
	}
}

// The two link walks anchor the host edge differently: the artifact walk asks
// from the root package, the C++ walk from the consumer. Pin both so a future
// closure extraction keeps the distinction.
func TestHostEdgeAnchoringDiffersPerWalk(t *testing.T) {
	s := &Scheduler{packages: map[string]PackageSpec{
		"//app":      {Host: false},
		"//consumer": {Host: false},
		"//tool":     {Host: true},
	}}
	if !s.isCrossTargetToHostEdge("//app", "//tool") {
		t.Fatal("root -> host edge was not detected")
	}
	if s.isCrossTargetToHostEdge("//consumer", "//tool") != s.isCrossTargetToHostEdge("//app", "//tool") {
		t.Fatal("host edge detection is not uniform for non-host consumers")
	}
	if s.isCrossTargetToHostEdge("//tool", "//app") {
		t.Fatal("host -> non-host edge must not be a host edge")
	}
}

func TestGroupingPredicatesNarrowInTheHeaderWalk(t *testing.T) {
	grouping := api.NewTargetRegistry().Target("group").SetKind(api.TargetVoid)
	withIncludes := api.NewTargetRegistry().Target("with-includes").SetKind(api.TargetVoid).AddPublicIncludes("include")
	if !isGroupingVoidTarget(grouping) || !isGroupingVoidTarget(withIncludes) {
		t.Fatal("grouping void targets were not recognised")
	}
	if !isGroupingUmbrellaTarget(grouping) {
		t.Fatal("a grouping void target with no includes is an umbrella")
	}
	if isGroupingUmbrellaTarget(withIncludes) {
		t.Fatal("a grouping void target that exports includes is not an umbrella")
	}
}
