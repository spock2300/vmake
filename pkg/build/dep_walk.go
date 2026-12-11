package build

import "github.com/spock2300/vmake/pkg/api"

// depWalk is the traversal state the link walks share: the visited keys, the
// host-edge anchor of the current consumer, and the grouping-target
// classification. A walk supplies only its own key and gate; the queue rules
// live here so both intents skip and descend the same way.
type depWalk struct {
	graph    *BuildGraph
	isHost   func(pkg string) bool
	seen     map[string]bool
	key      func(name string, consumerKind api.TargetKind) string
	skipHost bool
}

func (s *Scheduler) policyWalk(p depWalkPolicy, seen map[string]bool) *depWalk {
	return &depWalk{graph: s.graph, isHost: s.isHostPkg, seen: seen, key: p.key, skipHost: p.skipHost}
}

type depWalkStep struct {
	Dep      *BuildNode
	Grouping bool
	Skip     bool
}

func (w *depWalk) step(name, consumerPkg string, consumerKind api.TargetKind) (depWalkStep, error) {
	key := w.key(name, consumerKind)
	if w.seen[key] {
		return depWalkStep{Skip: true}, nil
	}
	w.seen[key] = true
	dep, err := w.graph.GetNode(name)
	if err != nil {
		return depWalkStep{}, err
	}
	if w.skipHost && w.isHost != nil && !w.isHost(consumerPkg) && w.isHost(dep.PkgName) {
		return depWalkStep{Skip: true}, nil
	}
	return depWalkStep{
		Dep:      dep,
		Grouping: isGroupingVoidTarget(dep.Target) && len(dep.Deps) > 0,
	}, nil
}

// depWalkPolicy is the data form of a walk's rules: which key dedupes visits,
// whether host edges are skipped, and the gate a dependency must pass.
type depWalkPolicy struct {
	name     string
	key      func(name string, consumerKind api.TargetKind) string
	skipHost bool
	gate     func(consumerKind, depKind api.TargetKind, dep *api.Target) bool
}

var (
	artifactWalkPolicy = depWalkPolicy{name: "artifact", key: nameKey, skipHost: true, gate: func(_, _ api.TargetKind, dep *api.Target) bool { return linkArtifactRule(dep) }}
	cxxLinkWalkPolicy  = depWalkPolicy{name: "cxx-link", key: nameKindKey, skipHost: true, gate: cxxLinkSourceRule}
	includeWalkPolicy  = depWalkPolicy{name: "include", key: nameKey, skipHost: false}
)

func nameKey(name string, _ api.TargetKind) string { return name }

func nameKindKey(name string, kind api.TargetKind) string {
	return name + "\x00" + string(kind)
}
