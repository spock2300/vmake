package build

import (
	"cmp"
	"fmt"
	"slices"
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
		parsed := ParseDependencyRef(ref)
		pkg, target := parsed.Package, parsed.Target
		if !parsed.HasTarget || strings.TrimSpace(pkg) == "" || strings.TrimSpace(target) == "" || strings.Contains(target, ":") {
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
	kindFor := func(name string) ActivationKind {
		if kind := base.Activation[name]; kind != ActivationNone {
			return kind
		}
		return ActivationOnDemand
	}
	for _, name := range roots {
		if name == "" || out.Active[name] || !base.Active[name] || g.Nodes[name] == nil {
			continue
		}
		out.Active[name] = true
		out.Activation[name] = kindFor(name)
		out.Roots = append(out.Roots, name)
	}
	expandClosure(g, &out, func(dep string) bool { return base.Active[dep] }, kindFor)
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
		slices.Sort(rest)
		out.Order = append(out.Order, rest...)
		orderIdx := func(name string) int {
			if idx := slices.Index(g.Order, name); idx >= 0 {
				return idx
			}
			return len(g.Order)
		}
		slices.SortStableFunc(out.Order, func(a, b string) int {
			return cmp.Compare(orderIdx(a), orderIdx(b))
		})
	}
	out.CrossUnitDeps = collectCrossUnitDeps(g, out.Order)
	return out
}

type TargetSelection struct {
	entries []TargetFilterEntry
	matched []bool
}

func (f TargetFilter) Selection() (*TargetSelection, error) {
	entries, err := f.Parse()
	if err != nil {
		return nil, err
	}
	return &TargetSelection{entries: entries}, nil
}

func (s *TargetSelection) Match(g *BuildGraph, base TargetClosure) []string {
	if s.matched == nil {
		s.matched = make([]bool, len(s.entries))
	}
	var roots []string
	for _, fullName := range base.Order {
		if !base.Active[fullName] {
			continue
		}
		node := g.Nodes[fullName]
		if node == nil {
			continue
		}
		match := false
		for idx, entry := range s.entries {
			if entry.Matches(fullName, node.PkgName) {
				s.matched[idx] = true
				match = true
			}
		}
		if match {
			roots = append(roots, fullName)
		}
	}
	return roots
}

func (s *TargetSelection) Validate() error {
	for idx, entry := range s.entries {
		if s.matched != nil && s.matched[idx] {
			continue
		}
		if entry.IsTarget {
			return fmt.Errorf("target filter %q matched no active targets", entry.Raw)
		}
		return fmt.Errorf("package filter %q matched no active targets", entry.Raw)
	}
	return nil
}
