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

func (idx *DependencyIndex) UnconditionalReachable(roots []string, active map[string]bool) map[string]bool {
	out := make(map[string]bool, len(roots))
	queue := make([]string, 0, len(roots))
	for _, r := range roots {
		if r == "" || (len(active) > 0 && !active[r]) || out[r] {
			continue
		}
		out[r] = true
		queue = append(queue, r)
	}
	if idx == nil {
		return out
	}
	for i := 0; i < len(queue); i++ {
		cur := queue[i]
		for _, d := range idx.outgoing[cur] {
			if out[d.to] || (len(active) > 0 && !active[d.to]) {
				continue
			}
			uncond := len(d.alternatives) == 0 || slices.ContainsFunc(d.alternatives, func(alt declaration) bool {
				res, err := api.BindCondition(alt.condition, nil, nil)
				return err == nil && res.Op == "" && alt.branch == ""
			})
			if uncond {
				out[d.to] = true
				queue = append(queue, d.to)
			}
		}
	}
	return out
}

func (u *ScopeSession) UnconditionalActivePackages() map[string]bool {
	if u == nil {
		return nil
	}
	return u.explanationIndex().UnconditionalReachable(u.preview.Roots, u.preview.ActivePackages)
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
type ConditionOp string

const (
	OpAlways  ConditionOp = "always"
	OpEq      ConditionOp = "eq"
	OpNe      ConditionOp = "ne"
	OpIn      ConditionOp = "in"
	OpNotIn   ConditionOp = "notIn"
	OpAll     ConditionOp = "all"
	OpAny     ConditionOp = "any"
	OpNot     ConditionOp = "not"
	OpPrivate ConditionOp = "private"
	OpUnknown ConditionOp = "unknown"
)

type ConditionReason struct {
	privateMatch bool
	privateOwner string
	mayChange    bool
	condition    api.Condition
	source       string
	Op           ConditionOp       `json:"op"`
	Branch       string            `json:"branch,omitempty"`
	Package      string            `json:"package,omitempty"`
	Option       string            `json:"option,omitempty"`
	Current      *ResolvedOption   `json:"current,omitempty"`
	Values       []any             `json:"values,omitempty"`
	Children     []ConditionReason `json:"children,omitempty"`
	Matched      bool              `json:"matched"`
}

func (c ConditionReason) HasTruth() bool {
	return c.Op != OpPrivate && c.Op != OpUnknown
}

type PackageActivity uint8

const (
	PackageMandatory PackageActivity = iota
	PackageActiveOptional
	PackageInactive
)

func (u *ScopeSession) PackageActivity(pkg string) PackageActivity {
	if u == nil || pkg == "" || pkg == GlobalScope {
		return PackageMandatory
	}
	if u.Catalog().Dependencies == nil {
		if len(u.preview.ActivePackages) > 0 && !u.preview.ActivePackages[pkg] {
			return PackageInactive
		}
		return PackageMandatory
	}
	if !u.PreviewAvailable() {
		return PackageMandatory
	}
	if !u.preview.ActivePackages[pkg] {
		return PackageInactive
	}
	u.explainView.Refresh(u)
	if u.explainView.IsUnconditionalActive(pkg) {
		return PackageMandatory
	}
	return PackageActiveOptional
}

func (u *ScopeSession) PreviewAvailable() bool {
	return u != nil && u.disabledReason == "" && u.preview.ActivePackages != nil && u.previewFailure == nil && u.previewEC == u.curEC
}

func (u *ScopeSession) explanationIndex() *DependencyIndex {
	if !u.PreviewAvailable() || u.Catalog().Dependencies == nil {
		return nil
	}
	return u.Catalog().Dependencies()
}

func (u *ScopeSession) Explain(pkg string) (Explanation, error) {
	if u == nil {
		return Explanation{}, fmt.Errorf("configuration preview unavailable")
	}
	u.explainView.Refresh(u)
	return u.explainView.Explain(pkg)
}

type ExplanationView struct {
	scope         *ScopeSession
	ec            *EffectiveConfig
	index         *DependencyIndex
	reasons       map[*dependency]DependencyReason
	unconditional map[string]bool
}

func (v *ExplanationView) Refresh(u *ScopeSession) {
	if v.scope == u && v.ec == u.previewEC {
		return
	}
	*v = ExplanationView{scope: u, ec: u.previewEC, index: u.explanationIndex()}
	if v.index == nil {
		return
	}
	v.reasons = make(map[*dependency]DependencyReason)
	for _, edges := range v.index.outgoing {
		for _, d := range edges {
			v.reasons[d] = u.reason(d)
		}
	}
	v.unconditional = v.index.UnconditionalReachable(u.preview.Roots, u.preview.ActivePackages)
}

func (v *ExplanationView) IsUnconditionalActive(pkg string) bool {
	return v != nil && v.unconditional[pkg]
}

func (v *ExplanationView) Explain(pkg string) (Explanation, error) {
	u := v.scope
	if u == nil || v.ec != u.previewEC || v.ec != u.curEC {
		return Explanation{}, fmt.Errorf("configuration preview unavailable")
	}
	return u.explain(pkg, v.index, func(d *dependency) DependencyReason { return v.reasons[d] })
}

func (u *ScopeSession) explain(pkg string, idx *DependencyIndex, reason func(*dependency) DependencyReason) (Explanation, error) {
	if idx == nil {
		return Explanation{}, fmt.Errorf("configuration preview unavailable")
	}
	if _, ok := idx.outgoing[pkg]; !ok {
		return Explanation{}, fmt.Errorf("unknown package %q", pkg)
	}
	p := u.preview
	e := Explanation{Unit: u.name, Package: pkg, Active: p.ActivePackages[pkg], Root: slices.Contains(p.Roots, pkg)}
	if e.Active {
		e.Path = p.activePath(pkg)
	}
	for _, other := range u.parent.scopes {
		if other != u && other.PreviewAvailable() && other.preview.ActivePackages[pkg] {
			e.OtherUnits = append(e.OtherUnits, other.name)
		}
	}
	for _, d := range idx.incoming[pkg] {
		e.Incoming = append(e.Incoming, reason(d))
	}
	for _, d := range idx.outgoing[pkg] {
		e.Outgoing = append(e.Outgoing, reason(d))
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

func (u *ScopeSession) edgeDependsOn(d *dependency, e Edit, before *ScopeSession) bool {
	opt := u.Options()[d.from][e.Option]
	if opt == nil || opt.IsGlobal() != (e.Package == "") || e.Package != "" && e.Package != d.from {
		return false
	}
	current, opts := u.conditionInputs(d.from)
	old, _ := before.conditionInputs(d.from)
	if SameValue(current[e.Option].Value, old[e.Option].Value) {
		return false
	}
	vals := optionValues(current)
	if prior, ok := old[e.Option]; ok {
		vals[e.Option] = prior.Value
	} else {
		delete(vals, e.Option)
	}
	for _, alt := range d.alternatives {
		res, err := api.BindCondition(alt.condition, vals, opts)
		if err != nil || res.Matched {
			return false
		}
	}
	return len(d.alternatives) > 0
}

type attribution struct {
	indirect  bool
	truncated bool
}

func (c ConditionReason) lostOwner(before, after *ScopeSession, e Edit, depth int, evidence *attribution) bool {
	owner := c.privateOwner
	if c.Current != nil && c.Current.Provenance == ProvenanceDerived {
		owner = c.Current.Owner
	}
	if owner != "" && !after.preview.ActivePackages[owner] {
		if source, direct := before.changedSource(owner, e, after, depth, false, evidence); direct && source == e.Reason {
			return true
		}
	}
	return slices.ContainsFunc(c.Children, func(child ConditionReason) bool { return child.lostOwner(before, after, e, depth, evidence) })
}

func (u *ScopeSession) changedSource(pkg string, e Edit, before *ScopeSession, depth int, traceOwner bool, evidence *attribution) (string, bool) {
	idx := u.Catalog().Dependencies()
	queue := []string{pkg}
	remaining := map[string]int{pkg: depth}
	fallback := ""
	for i := 0; i < len(queue); i++ {
		left := remaining[queue[i]]
		if left <= 0 {
			evidence.truncated = true
			break
		}
		for _, d := range idx.incoming[queue[i]] {
			if !u.preview.ActivePackages[d.from] || !slices.Contains(u.preview.ActiveDeps[d.from], d.to) {
				continue
			}
			if u.edgeDependsOn(d, e, before) {
				return d.from, true
			}
			if _, seen := remaining[d.from]; !seen && len(idx.incoming[d.from]) != 0 {
				remaining[d.from] = left - 1
				queue = append(queue, d.from)
			}
			if !before.preview.ActivePackages[d.from] || slices.Contains(before.preview.ActiveDeps[d.from], d.to) {
				continue
			}
			if fallback == "" {
				fallback = d.from
			}
			if traceOwner && u.preview.ActivePackages[e.Reason] {
				for _, c := range before.reason(d).Conditions {
					if c.lostOwner(before, u, e, left-1, evidence) {
						return e.Reason, false
					}
				}
			}
		}
	}
	return fallback, false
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
	if visible := u.Value(Ref{Pkg: pkg, Option: name}); SameValue(visible.Value, current.Value) && visible.Explicit == current.Explicit && visible.Provenance == current.Provenance {
		current = visible
	}
	return u.visibleOwner(current)
}

func (u *ScopeSession) describeCondition(sourcePkg string, sourceActive bool, c api.Condition, resolved map[string]ResolvedOption, vals map[string]any, opts map[string]*api.Option) ConditionReason {
	res, err := api.BindCondition(c, vals, opts)
	if err != nil {
		return ConditionReason{Op: OpUnknown}
	}
	op := ConditionOp(res.Op)
	if op == "" {
		op = OpAlways
	}
	fact := ConditionReason{Op: op, Values: res.Values, Matched: res.Matched, condition: c, source: sourcePkg}
	if res.Option != "" {
		def := u.Options()[sourcePkg][res.Option]
		if def == nil && opts[res.Option] != nil && opts[res.Option].IsGlobal() {
			def = u.GlobalOptions()[res.Option]
		}
		if def == nil {
			value := u.visibleOwner(resolved[res.Option])
			return ConditionReason{Op: OpPrivate, privateMatch: res.Matched, privateOwner: value.Owner, mayChange: !sourceActive || value.Provenance == ProvenanceDerived}
		}
		fact.Package, fact.Option = sourcePkg, res.Option
		if def.IsGlobal() {
			fact.Package = ""
		}
		current := u.conditionValue(sourcePkg, res.Option, resolved[res.Option])
		fact.Current = &current
	}
	for _, child := range res.Children {
		fact.Children = append(fact.Children, u.describeCondition(sourcePkg, sourceActive, child, resolved, vals, opts))
	}
	return fact
}

func (u *ScopeSession) reason(d *dependency) DependencyReason {
	r := DependencyReason{From: d.from, To: d.to, SourceActive: u.preview.ActivePackages[d.from], Matched: slices.Contains(u.preview.ActiveDeps[d.from], d.to)}
	if len(d.alternatives) == 0 {
		return r
	}
	resolved, opts := u.conditionInputs(d.from)
	vals := optionValues(resolved)
	for _, alt := range d.alternatives {
		fact := u.describeCondition(d.from, r.SourceActive, alt.condition, resolved, vals, opts)
		if alt.branch != "" && u.Options()[d.from][alt.branch] != nil {
			fact.Branch = alt.branch
		}
		r.Conditions = append(r.Conditions, fact)
	}
	if !r.SourceActive {
		r.Matched = slices.ContainsFunc(r.Conditions, func(c ConditionReason) bool { return c.Matched })
	}
	return r
}
