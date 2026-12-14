package build

import (
	"fmt"
	"sort"
	"strings"
)

type TargetFilter struct {
	Packages []string
	Targets  []string
}

func (f TargetFilter) Empty() bool {
	return len(f.Packages) == 0 && len(f.Targets) == 0
}

func FilterClosure(g *BuildGraph, base TargetClosure, filter TargetFilter) (TargetClosure, error) {
	if filter.Empty() {
		return base, nil
	}
	if g == nil {
		return TargetClosure{}, fmt.Errorf("cannot filter targets without a build graph")
	}
	packages := make(map[string]bool, len(filter.Packages))
	for _, raw := range filter.Packages {
		pkg := strings.TrimSpace(raw)
		if pkg == "" {
			return TargetClosure{}, fmt.Errorf("package filter must not be empty")
		}
		packages[pkg] = true
	}
	targets := make(map[string]bool, len(filter.Targets))
	for _, raw := range filter.Targets {
		ref := strings.TrimSpace(raw)
		if ref == "" {
			return TargetClosure{}, fmt.Errorf("target filter must not be empty")
		}
		if !strings.Contains(ref, ":") {
			return TargetClosure{}, fmt.Errorf("target filter %q must use <package>:<target>", ref)
		}
		targets[ref] = true
	}

	selected := make(map[string]bool)
	var roots []string
	for _, fullName := range base.Order {
		if !base.Active[fullName] {
			continue
		}
		node := g.Nodes[fullName]
		if node == nil {
			continue
		}
		if packages[node.PkgName] || targets[fullName] {
			selected[fullName] = true
			roots = append(roots, fullName)
		}
	}
	if len(roots) == 0 {
		return TargetClosure{}, fmt.Errorf("target filter matched no active targets (packages: %s; targets: %s)", strings.Join(filter.Packages, ", "), strings.Join(filter.Targets, ", "))
	}

	active := make(map[string]bool)
	queue := append([]string(nil), roots...)
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if active[name] || !base.Active[name] {
			continue
		}
		active[name] = true
		node := g.Nodes[name]
		if node == nil {
			continue
		}
		for _, dep := range node.Deps {
			if !active[dep] && base.Active[dep] {
				queue = append(queue, dep)
			}
		}
	}
	out := TargetClosure{
		Active:     active,
		Activation: make(map[string]ActivationKind, len(active)),
		Roots:      append([]string(nil), roots...),
	}
	sort.Strings(out.Roots)
	for _, fullName := range base.Order {
		if active[fullName] {
			out.Order = append(out.Order, fullName)
			if kind, ok := base.Activation[fullName]; ok {
				out.Activation[fullName] = kind
			} else {
				out.Activation[fullName] = ActivationOnDemand
			}
		}
	}
	for _, edge := range base.CrossUnitDeps {
		if active[edge.Package+":"+edge.Target] {
			out.CrossUnitDeps = append(out.CrossUnitDeps, edge)
		}
	}
	return out, nil
}
