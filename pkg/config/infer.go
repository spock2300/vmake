package config

import (
	"cmp"
	"maps"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
)

const (
	maxPlans   = 32
	maxEdits   = 8
	maxDepth   = 8
	maxTrials  = 8
	maxResults = 3
	maxSteps   = 4096
)

type Edit struct {
	Package string         `json:"package"`
	Option  string         `json:"option"`
	Before  ResolvedOption `json:"before"`
	Value   any            `json:"value"`
	Reason  string         `json:"reason"`
}
type plan []Edit
type search struct {
	scope     *ScopeSession
	steps     int
	truncated bool
}

func (s *search) step() bool {
	s.steps++
	if s.steps > maxSteps {
		s.truncated = true
		return false
	}
	return true
}
func (p plan) includes(other plan) bool {
	for _, e := range other {
		if !slices.ContainsFunc(p, func(x Edit) bool {
			return x.Package == e.Package && x.Option == e.Option && SameValue(x.Value, e.Value)
		}) {
			return false
		}
	}
	return true
}
func (s *search) collect(out []plan, p plan) []plan {
	for _, other := range out {
		if len(p) == len(other) && p.includes(other) {
			return out
		}
	}
	if len(out) >= maxPlans {
		s.truncated = true
		return out
	}
	return append(out, p)
}
func (s *search) combine(a, b []plan, all bool) []plan {
	if !all {
		for _, p := range b {
			a = s.collect(a, p)
		}
		return a
	}
	var out []plan
	for _, x := range a {
	next:
		for _, y := range b {
			if !s.step() {
				return out
			}
			p := slices.Clone(x)
			for _, e := range y {
				i := slices.IndexFunc(x, func(o Edit) bool { return e.Package == o.Package && e.Option == o.Option })
				if i >= 0 {
					if !SameValue(e.Value, x[i].Value) {
						continue next
					}
					continue
				}
				if len(p) >= maxEdits {
					s.truncated = true
					continue next
				}
				p = append(p, e)
			}
			out = s.collect(out, p)
		}
	}
	return out
}
func (s *search) projectedEdits(source string, p plan) (direct, projected map[string]any) {
	direct = make(map[string]any, len(p))
	ec := *s.scope.filterConfig()
	var globals map[string]any
	for _, e := range p {
		if e.Package == source && e.Option == api.ToolchainOptionName {
			local := map[string]any{}
			maps.Copy(local, ec.pkgOverrides[source])
			local[e.Option] = e.Value
			ec.pkgOverrides = map[string]map[string]any{source: local}
		} else if e.Package != "" {
			continue
		}
		if globals == nil {
			globals = ec.GlobalValues()
		}
		if e.Package == "" {
			globals[e.Option] = e.Value
		}
	}
	if globals != nil {
		projected = ec.packageValuesWithBase(source, globals)
		for _, e := range p {
			if e.Package == "" {
				direct[e.Option] = projected[e.Option]
			}
		}
	}
	for _, e := range p {
		if e.Package == source {
			direct[e.Option] = e.Value
			if projected != nil {
				projected[e.Option] = e.Value
			}
		}
	}
	return direct, projected
}

func (s *search) possible(c ConditionReason, want bool, vals map[string]any) bool {
	if !s.step() {
		return false
	}
	switch c.Op {
	case "unknown":
		return false
	case "private":
		return c.mayChange || c.privateMatch == want
	case "not":
		return s.possible(c.Children[0], !want, vals)
	case "all", "any":
		all := (c.Op == "all") == want
		for _, child := range c.Children {
			if s.possible(child, want, vals) != all {
				return !all
			}
		}
		return all
	}
	if _, ok := vals[c.Option]; !ok {
		return c.Matched == want
	}
	_, _, _, _, hit, err := api.BindCondition(c.condition, vals, nil)
	return err == nil && hit == want
}

func (s *search) condition(c ConditionReason, want bool, path []string) []plan {
	if !s.step() {
		return nil
	}
	switch c.Op {
	case "unknown":
		return nil
	case "private":
		if c.privateMatch != want {
			if !c.mayChange {
				return nil
			}
			if c.privateOwner != "" {
				if cuts := s.paths(c.privateOwner, false, path); len(cuts) != 0 {
					return cuts
				}
			}
		}
		return []plan{{}}
	case "always":
		if want {
			return []plan{{}}
		}
		return nil
	case "not":
		return s.condition(c.Children[0], !want, path)
	case "all", "any":
		all := (c.Op == "all") == want
		var out []plan
		if all {
			out = []plan{{}}
		}
		for _, child := range c.Children {
			out = s.combine(out, s.condition(child, want, path), all)
			if all && len(out) == 0 || s.steps > maxSteps {
				break
			}
		}
		return slices.DeleteFunc(out, func(p plan) bool {
			direct, projected := s.projectedEdits(c.source, p)
			return !s.possible(c, want, direct) && (projected == nil || !s.possible(c, want, projected))
		})
	}
	if c.Matched == want {
		return []plan{{}}
	}
	opt := s.scope.option(c.Package, c.Option)
	if opt == nil || c.Current == nil {
		return nil
	}
	before := s.scope.publicValue(c.Package, c.Option)
	var out []plan
	add := func(v any) {
		if SameValue(v, c.Current.Value) || api.ValidateOptionValue(opt, v) != nil {
			return
		}
		p := plan{{Package: c.Package, Option: c.Option, Value: v, Before: before, Reason: c.source}}
		if c.Package == "" {
			direct, _ := s.projectedEdits(c.source, p)
			if !SameValue(direct[c.Option], v) {
				return
			}
		}
		out = s.collect(out, p)
	}
	if want != (c.Op == "ne" || c.Op == "notIn") {
		for _, v := range c.Values {
			if !s.step() {
				break
			}
			add(v)
		}
	} else if opt.Type() == api.OptionBool {
		for _, v := range []bool{false, true} {
			if !slices.Contains(c.Values, any(v)) {
				add(v)
			}
		}
	} else {
		for _, v := range opt.Values() {
			if !s.step() {
				break
			}
			if !slices.Contains(c.Values, any(v)) {
				add(v)
			}
		}
	}
	return out
}
func (u *ScopeSession) option(pkg, name string) *api.Option {
	if pkg == "" {
		return u.GlobalOptions[name]
	}
	return u.Options[pkg][name]
}

func (s *search) paths(pkg string, active bool, path []string) []plan {
	u := s.scope
	if u.preview.ActivePackages[pkg] == active {
		return []plan{{}}
	}
	if slices.Contains(u.preview.Roots, pkg) || slices.Contains(path, pkg) {
		return nil
	}
	if len(path) >= maxDepth || !s.step() {
		s.truncated = true
		return nil
	}
	path = append(path, pkg)
	var plans []plan
	if !active {
		plans = []plan{{}}
	}
	for _, d := range u.parent.dependencies().incoming[pkg] {
		if !s.step() {
			break
		}
		if !active && !u.preview.ActivePackages[d.from] {
			continue
		}
		r := u.reason(d)
		var edge []plan
		if len(r.Conditions) == 0 {
			if r.Matched == active {
				edge = []plan{{}}
			}
		} else {
			if !active {
				edge = []plan{{}}
			}
			for _, c := range r.Conditions {
				edge = s.combine(edge, s.condition(c, active, path), !active)
				if s.steps > maxSteps || (!active && len(edge) == 0) {
					break
				}
			}
		}
		if active && len(edge) == 0 {
			continue
		}
		if active || r.Matched {
			edge = s.combine(edge, s.paths(d.from, active, path), active)
		} else {
			edge = s.combine([]plan{{}}, edge, false)
		}
		if !active && r.Matched && len(edge) > 1 {
			if i := slices.IndexFunc(edge, func(p plan) bool { return len(p) == 0 }); i >= 0 {
				edge = append(slices.Delete(edge, i, i+1), plan{})
			}
		}
		if !active && len(plans)*len(edge) > maxPlans {
			rankCandidates(plans, false)
		}
		plans = s.combine(plans, edge, !active)
		if !active && len(plans) == 0 {
			break
		}
	}
	return plans
}
func (s *search) reduce(plans []plan, current plan, verified []Edit) ([]plan, bool) {
	if slices.EqualFunc(current, verified, func(a, b Edit) bool { return a.Reason == b.Reason }) {
		return plans, true
	}
	covered := true
	for i := range current {
		smaller := slices.Delete(slices.Clone(current), i, i+1)
		plans = s.collect(plans, smaller)
		if !slices.ContainsFunc(plans[:min(len(plans), maxTrials)], func(other plan) bool { return len(other) == len(smaller) && other.includes(smaller) }) {
			covered = false
		}
	}
	return plans, covered
}

func (s *search) refine(plans []plan, current plan, trial *ScopeSession, pkg string, active bool) []plan {
	base := s.scope
	s.scope = trial
	more := s.candidates(pkg, active)
	s.scope = base
	for _, p := range more {
		for i, e := range p {
			p[i].Before = base.publicValue(e.Package, e.Option)
		}
	}
	for _, p := range s.combine([]plan{current}, more, true) {
		plans = s.collect(plans, p)
	}
	return plans
}

func (p plan) cost() int {
	n := len(p) * 10
	for _, e := range p {
		if e.Before.Explicit {
			n++
		}
		if e.Package == "" {
			n += 5
		}
	}
	return n
}
func rankCandidates(plans []plan, active bool) {
	if !active && len(plans) > 1 {
		plans = plans[1:]
	}
	slices.SortStableFunc(plans, func(a, b plan) int { return cmp.Compare(a.cost(), b.cost()) })
}
func (s *search) candidates(pkg string, active bool) []plan {
	plans := s.paths(pkg, active, nil)
	plans = slices.DeleteFunc(plans, func(p plan) bool { return len(p) == 0 })
	rankCandidates(plans, active)
	return plans
}
