package build

import "github.com/spock2300/vmake/pkg/api"

// depWalk is the traversal state the link walks share: the visited keys, the
// host-edge anchor of the current consumer, and the grouping-target
// classification. A walk supplies only its own key and gate; the queue rules
// live here so both intents skip and descend the same way.
type depWalk struct {
	depWalkPolicy
	graph    *BuildGraph
	hostEdge func(from, to string) bool
	seen     map[depVisitKey]bool
}

type depVisitKey struct {
	name string
	kind api.TargetKind
}

func (p depWalkPolicy) walk(graph *BuildGraph, hostEdge func(string, string) bool, root *BuildNode) *depWalk {
	w := &depWalk{depWalkPolicy: p, graph: graph, hostEdge: hostEdge, seen: make(map[depVisitKey]bool)}
	if root != nil {
		w.seen[p.key(root.FullName, root.Target.Kind())] = true
	}
	return w
}

type depWalkStep struct {
	Dep      *BuildNode
	Grouping bool
	Eligible bool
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
	if w.skipHost && w.hostEdge(consumerPkg, dep.PkgName) {
		return depWalkStep{Skip: true}, nil
	}
	return depWalkStep{
		Dep:      dep,
		Grouping: isGroupingVoidTarget(dep.Target) && len(dep.Deps) > 0,
		Eligible: w.gate == nil || w.gate(consumerKind, dep.Target.Kind(), dep.Target),
	}, nil
}

// depWalkPolicy is the data form of a walk's rules: which key dedupes visits,
// whether host edges are skipped, and the gate a dependency must pass.
type depWalkPolicy struct {
	name     string
	key      func(name string, consumerKind api.TargetKind) depVisitKey
	skipHost bool
	gate     func(consumerKind, depKind api.TargetKind, dep *api.Target) bool
}

var (
	artifactWalkPolicy = depWalkPolicy{name: "artifact", key: nameKey, skipHost: true, gate: func(_, _ api.TargetKind, dep *api.Target) bool { return linkArtifactRule(dep) }}
	cxxLinkWalkPolicy  = depWalkPolicy{name: "cxx-link", key: nameKindKey, skipHost: true, gate: cxxLinkSourceRule}
	includeWalkPolicy  = depWalkPolicy{name: "include", key: nameKey, skipHost: false}
)

func nameKey(name string, _ api.TargetKind) depVisitKey { return depVisitKey{name: name} }

func nameKindKey(name string, kind api.TargetKind) depVisitKey {
	return depVisitKey{name: name, kind: kind}
}
