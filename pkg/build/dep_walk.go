package build

import "github.com/spock2300/vmake/pkg/api"

// depWalk is the traversal state the link walks share: the visited keys, the
// host-edge anchor of the current consumer, and the grouping-target
// classification. A walk supplies only its own key and gate; the queue rules
// live here so both intents skip and descend the same way.
type depWalk struct {
	s    *Scheduler
	seen map[string]bool
	key  func(name string, consumerKind api.TargetKind) string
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
	dep, err := w.s.graph.GetNode(name)
	if err != nil {
		return depWalkStep{}, err
	}
	if w.s.isCrossTargetToHostEdge(consumerPkg, dep.PkgName) {
		return depWalkStep{Skip: true}, nil
	}
	return depWalkStep{
		Dep:      dep,
		Grouping: isGroupingVoidTarget(dep.Target) && len(dep.Deps) > 0,
	}, nil
}

func nameKey(name string, _ api.TargetKind) string { return name }

func nameKindKey(name string, kind api.TargetKind) string {
	return name + "\x00" + string(kind)
}
