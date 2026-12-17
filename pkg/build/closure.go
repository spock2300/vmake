package build

import (
	"sort"

	"github.com/spock2300/vmake/pkg/api"
)

type ClosureOptions struct {
	IncludeTests bool
	ExtraRoots   []string
}

type ActivationKind uint8

const (
	ActivationNone ActivationKind = iota
	ActivationDefaultRoot
	ActivationTestRoot
	ActivationCrossUnit
	ActivationOnDemand
)

type TargetClosure struct {
	Order         []string
	Roots         []string
	Active        map[string]bool
	Activation    map[string]ActivationKind
	CrossUnitDeps []api.CrossUnitOutputEdge
}

func (c TargetClosure) Has(fullName string) bool {
	return c.Active[fullName]
}

func (c TargetClosure) ForEach(g *BuildGraph, fn func(node *BuildNode) error) error {
	for _, fullName := range c.Order {
		node, err := g.GetNode(fullName)
		if err != nil {
			return err
		}
		if err := fn(node); err != nil {
			return err
		}
	}
	return nil
}

func strongerActivation(cur, cand ActivationKind) ActivationKind {
	if cur == ActivationNone {
		return cand
	}
	if cand == ActivationNone {
		return cur
	}
	if cand < cur {
		return cand
	}
	return cur
}

func (g *BuildGraph) ActiveClosure(opts ClosureOptions) TargetClosure {
	out := TargetClosure{
		Active:     make(map[string]bool),
		Activation: make(map[string]ActivationKind),
	}
	if g == nil || len(g.Nodes) == 0 {
		return out
	}

	rootSet := make(map[string]bool)
	addRoot := func(fullName string, kind ActivationKind) {
		if g.Nodes[fullName] == nil {
			return
		}
		rootSet[fullName] = true
		out.Active[fullName] = true
		out.Activation[fullName] = strongerActivation(out.Activation[fullName], kind)
	}

	for fullName, node := range g.Nodes {
		if node == nil || node.Target == nil || !node.Target.IsDefault() {
			continue
		}
		if node.Target.IsTest() {
			if opts.IncludeTests {
				addRoot(fullName, ActivationTestRoot)
			}
			continue
		}
		addRoot(fullName, ActivationDefaultRoot)
	}
	for _, extra := range opts.ExtraRoots {
		addRoot(extra, ActivationCrossUnit)
	}

	out.Roots = make([]string, 0, len(rootSet))
	for name := range rootSet {
		out.Roots = append(out.Roots, name)
	}
	sort.Strings(out.Roots)

	queue := append([]string(nil), out.Roots...)
	for i := 0; i < len(queue); i++ {
		node := g.Nodes[queue[i]]
		if node == nil {
			continue
		}
		for _, dep := range node.Deps {
			if g.Nodes[dep] == nil {
				continue
			}
			if !out.Active[dep] {
				out.Active[dep] = true
				out.Activation[dep] = strongerActivation(out.Activation[dep], ActivationOnDemand)
				queue = append(queue, dep)
			}
		}
	}

	ordered := g.Order
	if len(ordered) == 0 {
		ordered = make([]string, 0, len(g.Nodes))
		for fullName := range g.Nodes {
			ordered = append(ordered, fullName)
		}
		sort.Strings(ordered)
	}
	for _, fullName := range ordered {
		if out.Active[fullName] {
			out.Order = append(out.Order, fullName)
		}
	}

	out.CrossUnitDeps = collectCrossUnitDeps(g, out.Order)
	return out
}

func collectCrossUnitDeps(g *BuildGraph, order []string) []api.CrossUnitOutputEdge {
	if g == nil {
		return nil
	}
	type cuKey struct {
		unit, pkg, target, output string
	}
	seenCU := make(map[cuKey]bool)
	var edges []api.CrossUnitOutputEdge
	for _, fullName := range order {
		node := g.Nodes[fullName]
		if node == nil || node.Target == nil {
			continue
		}
		for _, edge := range api.BindTargetUnitDeps(node.Target) {
			k := cuKey{edge.Unit, edge.Package, edge.Target, edge.OutputName}
			if seenCU[k] {
				continue
			}
			seenCU[k] = true
			edges = append(edges, edge)
		}
	}
	sort.Slice(edges, func(i, j int) bool {
		a, b := edges[i], edges[j]
		if a.Unit != b.Unit {
			return a.Unit < b.Unit
		}
		if a.Package != b.Package {
			return a.Package < b.Package
		}
		if a.Target != b.Target {
			return a.Target < b.Target
		}
		return a.OutputName < b.OutputName
	})
	return edges
}
