package config

import (
	"fmt"
	"maps"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
)

type declaration struct {
	condition api.Condition
	branch    string
}
type dependency struct {
	from, to     string
	alternatives []declaration
}
type DependencyIndex struct{ incoming, outgoing map[string][]*dependency }

func NewDependencyIndex(deps map[string][]string, visit func(string, func(string, api.Condition, string))) *DependencyIndex {
	idx := &DependencyIndex{incoming: make(map[string][]*dependency), outgoing: make(map[string][]*dependency)}
	for _, from := range slices.Sorted(maps.Keys(deps)) {
		idx.outgoing[from] = nil
		byTarget := make(map[string]*dependency)
		for _, to := range deps[from] {
			if _, ok := deps[to]; !ok || byTarget[to] != nil {
				continue
			}
			d := &dependency{from: from, to: to}
			byTarget[to] = d
			idx.incoming[to] = append(idx.incoming[to], d)
			idx.outgoing[from] = append(idx.outgoing[from], d)
		}
		visit(from, func(to string, c api.Condition, branch string) {
			if d := byTarget[to]; d != nil {
				d.alternatives = append(d.alternatives, declaration{c, branch})
			}
		})
	}
	return idx
}

type Explanation struct {
	Unit       string             `json:"unit"`
	Package    string             `json:"package"`
	Active     bool               `json:"active"`
	Root       bool               `json:"root"`
	Path       []string           `json:"path,omitempty"`
	OtherUnits []string           `json:"otherUnits,omitempty"`
	Incoming   []DependencyReason `json:"incoming,omitempty"`
	Outgoing   []DependencyReason `json:"outgoing,omitempty"`
}
type DependencyReason struct {
	From         string            `json:"from"`
	To           string            `json:"to"`
	SourceActive bool              `json:"sourceActive"`
	Matched      bool              `json:"matched"`
	Conditions   []ConditionReason `json:"conditions,omitempty"`
}
type ConditionReason struct {
	privateMatch bool
	privateOwner string
	mayChange    bool
	condition    api.Condition
	source       string
	Op           string            `json:"op"`
	Branch       string            `json:"branch,omitempty"`
	Package      string            `json:"package,omitempty"`
	Option       string            `json:"option,omitempty"`
	Current      *ResolvedOption   `json:"current,omitempty"`
	Values       []any             `json:"values,omitempty"`
	Children     []ConditionReason `json:"children,omitempty"`
	Matched      bool              `json:"matched"`
}

func (u *ScopeSession) Explain(pkg string) (Explanation, error) {
	if u == nil || u.disabledReason != "" || u.parent.dependencies == nil || u.preview.ActivePackages == nil || u.previewEC != u.curEC {
		return Explanation{}, fmt.Errorf("configuration preview unavailable")
	}
	idx := u.parent.dependencies()
	if _, ok := idx.outgoing[pkg]; !ok {
		return Explanation{}, fmt.Errorf("unknown package %q", pkg)
	}
	p := u.preview
	e := Explanation{Unit: u.name, Package: pkg, Active: p.ActivePackages[pkg], Root: slices.Contains(p.Roots, pkg)}
	if e.Active {
		e.Path = p.activePath(pkg)
	}
	for _, other := range u.parent.scopes {
		if other != u && other.previewEC == other.curEC && other.preview.ActivePackages[pkg] {
			e.OtherUnits = append(e.OtherUnits, other.name)
		}
	}
	for _, d := range idx.incoming[pkg] {
		e.Incoming = append(e.Incoming, u.reason(d))
	}
	for _, d := range idx.outgoing[pkg] {
		e.Outgoing = append(e.Outgoing, u.reason(d))
	}
	return e, nil
}

func (p Preview) activePath(pkg string) []string {
	queue := slices.Clone(p.Roots)
	prev := map[string]string{}
	for _, root := range queue {
		prev[root] = ""
	}
	for i := 0; i < len(queue); i++ {
		name := queue[i]
		if name == pkg {
			var path []string
			for name != "" {
				path = append(path, name)
				name = prev[name]
			}
			slices.Reverse(path)
			return path
		}
		for _, to := range p.ActiveDeps[name] {
			if _, seen := prev[to]; !seen && p.ActivePackages[to] {
				prev[to] = name
				queue = append(queue, to)
			}
		}
	}
	return nil
}

func (c ConditionReason) uses(e Edit) bool {
	if c.Option == e.Option && c.Package == e.Package {
		return true
	}
	for _, child := range c.Children {
		if c.Op != "not" && child.Matched != c.Matched {
			continue
		}
		if child.uses(e) {
			return true
		}
	}
	return false
}

func (u *ScopeSession) supportsActivation(pkg string, e Edit) bool {
	p := u.preview
	if !p.ActivePackages[e.Reason] {
		return false
	}
	for _, d := range u.parent.dependencies().outgoing[e.Reason] {
		if !slices.Contains(p.ActiveDeps[d.from], d.to) {
			continue
		}
		for _, c := range u.reason(d).Conditions {
			if c.Matched && c.uses(e) {
				p.Roots = []string{d.to}
				if len(p.activePath(pkg)) != 0 {
					return true
				}
				break
			}
		}
	}
	return false
}

func (c ConditionReason) lostOwner(before, after *ScopeSession, e Edit) bool {
	owner := c.privateOwner
	if c.Current != nil && c.Current.Provenance == ProvenanceDerived {
		owner = c.Current.Owner
	}
	if owner != "" && !after.preview.ActivePackages[owner] && before.supportsActivation(owner, e) {
		return true
	}
	return slices.ContainsFunc(c.Children, func(child ConditionReason) bool { return child.lostOwner(before, after, e) })
}

func (u *ScopeSession) activationSource(pkg string, e Edit, before *ScopeSession) string {
	if u.supportsActivation(pkg, e) {
		return e.Reason
	}
	idx := u.parent.dependencies()
	queue := []string{pkg}
	seen := map[string]bool{pkg: true}
	fallback := ""
	for i := 0; i < len(queue); i++ {
		for _, d := range idx.incoming[queue[i]] {
			if !u.preview.ActivePackages[d.from] || !slices.Contains(u.preview.ActiveDeps[d.from], d.to) {
				continue
			}
			if !seen[d.from] {
				seen[d.from] = true
				queue = append(queue, d.from)
			}
			for _, c := range u.reason(d).Conditions {
				if c.Matched && c.uses(e) {
					return d.from
				}
			}
			if !before.preview.ActivePackages[d.from] || slices.Contains(before.preview.ActiveDeps[d.from], d.to) {
				continue
			}
			if fallback == "" {
				fallback = d.from
			}
			if u.preview.ActivePackages[e.Reason] {
				for _, c := range before.reason(d).Conditions {
					if c.lostOwner(before, u, e) {
						return e.Reason
					}
				}
			}
		}
	}
	return fallback
}

func (u *ScopeSession) filterConfig() *EffectiveConfig {
	if u.preview.filter != nil {
		return u.preview.filter
	}
	return u.curEC
}

func (u *ScopeSession) conditionInputs(pkg string) (map[string]ResolvedOption, map[string]*api.Option) {
	ec := u.filterConfig()
	return ec.resolvePackageOptions(pkg, ec.projectGlobals), mergePackageAndGlobalOptions(ec.schemas[pkg].Options, ec.VisibleGlobalOptions(pkg))
}

func (u *ScopeSession) conditionValue(pkg, name string, current ResolvedOption) ResolvedOption {
	if visible := u.Value(Ref{Pkg: pkg, Option: name}); SameValue(visible.Value, current.Value) && visible.Explicit == current.Explicit && (current.Explicit || visible.Provenance == current.Provenance) {
		current = visible
	}
	return u.visibleOwner(current)
}

func (u *ScopeSession) reason(d *dependency) DependencyReason {
	r := DependencyReason{From: d.from, To: d.to, SourceActive: u.preview.ActivePackages[d.from], Matched: slices.Contains(u.preview.ActiveDeps[d.from], d.to)}
	if len(d.alternatives) == 0 {
		return r
	}
	resolved, opts := u.conditionInputs(d.from)
	vals := optionValues(resolved)
	var describe func(api.Condition) ConditionReason
	describe = func(c api.Condition) ConditionReason {
		op, name, vs, children, hit, err := api.BindCondition(c, vals, opts)
		if err != nil {
			return ConditionReason{Op: "unknown"}
		}
		if op == "" {
			op = "always"
		}
		fact := ConditionReason{Op: op, Values: vs, Matched: hit, condition: c, source: d.from}
		if name != "" {
			def := u.Options[d.from][name]
			if def == nil {
				value := u.visibleOwner(resolved[name])
				return ConditionReason{Op: "private", privateMatch: hit, privateOwner: value.Owner, mayChange: !r.SourceActive || value.Provenance == ProvenanceDerived}
			}
			fact.Package, fact.Option = d.from, name
			if def.IsGlobal() {
				fact.Package = ""
			}
			current := u.conditionValue(d.from, name, resolved[name])
			fact.Current = &current
		}
		for _, child := range children {
			fact.Children = append(fact.Children, describe(child))
		}
		return fact
	}
	for _, alt := range d.alternatives {
		fact := describe(alt.condition)
		if alt.branch != "" && u.Options[d.from][alt.branch] != nil {
			fact.Branch = alt.branch
		}
		r.Conditions = append(r.Conditions, fact)
	}
	if !r.SourceActive {
		r.Matched = slices.ContainsFunc(r.Conditions, func(c ConditionReason) bool { return c.Matched })
	}
	return r
}
