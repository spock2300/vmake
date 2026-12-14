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

type TargetFilterEntry struct {
	Package  string
	Target   string
	Raw      string
	IsTarget bool
}

func (f TargetFilter) Parse() ([]TargetFilterEntry, error) {
	entries := make([]TargetFilterEntry, 0, len(f.Packages)+len(f.Targets))
	for _, raw := range f.Packages {
		pkg := strings.TrimSpace(raw)
		if pkg == "" {
			return nil, fmt.Errorf("package filter must not be empty")
		}
		entries = append(entries, TargetFilterEntry{Package: pkg, Raw: pkg})
	}
	for _, raw := range f.Targets {
		ref := strings.TrimSpace(raw)
		if ref == "" {
			return nil, fmt.Errorf("target filter must not be empty")
		}
		pkg, target, ok := strings.Cut(ref, ":")
		if !ok || strings.TrimSpace(pkg) == "" || strings.TrimSpace(target) == "" || strings.Contains(target, ":") {
			return nil, fmt.Errorf("target filter %q must use <package>:<target>", ref)
		}
		entries = append(entries, TargetFilterEntry{Package: pkg, Target: target, Raw: ref, IsTarget: true})
	}
	return entries, nil
}

func (e TargetFilterEntry) Matches(fullName, pkgName string) bool {
	if e.IsTarget {
		return fullName == e.Package+":"+e.Target
	}
	return pkgName == e.Package
}

func SelectClosure(g *BuildGraph, base TargetClosure, roots []string) TargetClosure {
	out := TargetClosure{
		Active:     make(map[string]bool),
		Activation: make(map[string]ActivationKind),
	}
	if g == nil {
		return out
	}
	var rootList []string
	for _, name := range roots {
		if name == "" || out.Active[name] || !base.Active[name] || g.Nodes[name] == nil {
			continue
		}
		out.Active[name] = true
		kind := base.Activation[name]
		if kind == ActivationNone {
			kind = ActivationOnDemand
		}
		out.Activation[name] = kind
		out.Roots = append(out.Roots, name)
		rootList = append(rootList, name)
	}
	sort.Strings(out.Roots)
	queue := append([]string(nil), rootList...)
	for i := 0; i < len(queue); i++ {
		node := g.Nodes[queue[i]]
		if node == nil {
			continue
		}
		for _, dep := range node.Deps {
			if out.Active[dep] || !base.Active[dep] || g.Nodes[dep] == nil {
				continue
			}
			out.Active[dep] = true
			kind := base.Activation[dep]
			if kind == ActivationNone {
				kind = ActivationOnDemand
			}
			out.Activation[dep] = kind
			queue = append(queue, dep)
		}
	}
	seen := make(map[string]bool, len(out.Active))
	for _, fullName := range base.Order {
		if out.Active[fullName] {
			out.Order = append(out.Order, fullName)
			seen[fullName] = true
		}
	}
	if len(seen) != len(out.Active) {
		var rest []string
		for fullName := range out.Active {
			if !seen[fullName] {
				rest = append(rest, fullName)
			}
		}
		sort.Strings(rest)
		out.Order = append(out.Order, rest...)
		sort.SliceStable(out.Order, func(i, j int) bool {
			return graphOrderIndex(g, out.Order[i]) < graphOrderIndex(g, out.Order[j])
		})
	}
	out.CrossUnitDeps = collectCrossUnitDeps(g, out.Order)
	return out
}

func graphOrderIndex(g *BuildGraph, name string) int {
	for i, full := range g.Order {
		if full == name {
			return i
		}
	}
	return len(g.Order)
}

func FilterClosure(g *BuildGraph, base TargetClosure, filter TargetFilter) (TargetClosure, error) {
	if filter.Empty() {
		return base, nil
	}
	if g == nil {
		return TargetClosure{}, fmt.Errorf("cannot filter targets without a build graph")
	}
	entries, err := filter.Parse()
	if err != nil {
		return TargetClosure{}, err
	}
	matched := make([]bool, len(entries))
	var roots []string
	for _, fullName := range base.Order {
		if !base.Active[fullName] {
			continue
		}
		node := g.Nodes[fullName]
		if node == nil {
			continue
		}
		for idx, entry := range entries {
			if entry.Matches(fullName, node.PkgName) {
				matched[idx] = true
				roots = append(roots, fullName)
			}
		}
	}
	for idx, entry := range entries {
		if matched[idx] {
			continue
		}
		if entry.IsTarget {
			return TargetClosure{}, fmt.Errorf("target filter %q matched no active targets", entry.Raw)
		}
		return TargetClosure{}, fmt.Errorf("package filter %q matched no active targets", entry.Raw)
	}
	if len(roots) == 0 {
		return TargetClosure{}, fmt.Errorf("target filter matched no active targets (packages: %s; targets: %s)", strings.Join(filter.Packages, ", "), strings.Join(filter.Targets, ", "))
	}
	return SelectClosure(g, base, roots), nil
}
