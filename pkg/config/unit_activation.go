package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
)

type UnitActivator struct {
	CallerUnit string
	Package    string
	Option     string
	Current    any
	Target     any
	Condition  string
	AutoSet    bool
	Edits      []Edit
}

type UnitActivationResult struct {
	Activated bool
	Jump      UnitActivator
	HasTarget bool
}

func cloneUnitRequiresMap(in map[string][]api.BindUnitRequire) map[string][]api.BindUnitRequire {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string][]api.BindUnitRequire, len(in))
	for pkg, reqs := range in {
		if cloned := api.BindCloneUnitRequires(reqs); len(cloned) > 0 {
			out[pkg] = cloned
		}
	}
	return out
}

func formatConditionAtomValue(v any) string {
	switch x := v.(type) {
	case bool:
		if x {
			return "on"
		}
		return "off"
	case string:
		return fmt.Sprintf("%q", x)
	default:
		return fmt.Sprint(x)
	}
}

func summarizeUnitCondition(c api.Condition, vals map[string]any, opts map[string]*api.Option) string {
	res, err := api.BindCondition(c, vals, opts)
	if err != nil || res.Op == "" {
		return ""
	}
	switch ConditionOp(res.Op) {
	case OpEq:
		if len(res.Values) == 1 {
			return fmt.Sprintf("%s = %s", res.Option, formatConditionAtomValue(res.Values[0]))
		}
	case OpNe:
		if len(res.Values) == 1 {
			return fmt.Sprintf("%s != %s", res.Option, formatConditionAtomValue(res.Values[0]))
		}
	case OpIn:
		parts := make([]string, len(res.Values))
		for i, v := range res.Values {
			parts[i] = formatConditionAtomValue(v)
		}
		return fmt.Sprintf("%s in [%s]", res.Option, strings.Join(parts, ", "))
	case OpNotIn:
		parts := make([]string, len(res.Values))
		for i, v := range res.Values {
			parts[i] = formatConditionAtomValue(v)
		}
		return fmt.Sprintf("%s not in [%s]", res.Option, strings.Join(parts, ", "))
	case OpNot:
		if len(res.Children) == 1 {
			return "!(" + summarizeUnitCondition(res.Children[0], vals, opts) + ")"
		}
	case OpAll, OpAny:
		sep := " & "
		if ConditionOp(res.Op) == OpAny {
			sep = " | "
		}
		var parts []string
		for _, ch := range res.Children {
			if s := summarizeUnitCondition(ch, vals, opts); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, sep)
	}
	return res.Option
}

func firstEditableConditionLeaf(u *ScopeSession, pkg string, c api.Condition, vals map[string]any, opts map[string]*api.Option) (string, string, bool) {
	res, err := api.BindCondition(c, vals, opts)
	if err != nil || res.Matched {
		return "", "", false
	}
	if res.Option != "" {
		opt := u.option(pkg, res.Option)
		if opt == nil {
			opt = u.option("", res.Option)
		}
		if opt == nil || opt.IsInternal() {
			return "", "", false
		}
		optPkg := pkg
		if opt.IsGlobal() {
			optPkg = ""
		}
		return optPkg, res.Option, true
	}
	for _, ch := range res.Children {
		if optPkg, optName, ok := firstEditableConditionLeaf(u, pkg, ch, vals, opts); ok {
			return optPkg, optName, true
		}
	}
	return "", "", false
}

func buildUnitActivator(u *ScopeSession, pkg string, c api.Condition, resolved map[string]ResolvedOption, vals map[string]any, opts map[string]*api.Option) (UnitActivator, bool) {
	res, err := api.BindCondition(c, vals, opts)
	if err != nil || res.Matched || res.Op == "" {
		return UnitActivator{}, false
	}
	summary := summarizeUnitCondition(c, vals, opts)
	reason := u.describeCondition(pkg, true, c, resolved, vals, opts)
	solver := search{scope: u}
	plans := solver.condition(reason, true, nil)
	plans = slices.DeleteFunc(plans, func(p plan) bool { return len(p) == 0 })

	var editablePlans []plan
	for _, p := range plans {
		allEditable := true
		for _, e := range p {
			opt := u.option(e.Package, e.Option)
			if opt == nil || opt.IsInternal() {
				allEditable = false
				break
			}
			if u.parent != nil {
				if err := u.parent.ValidateHostOption(e.Package, e.Option, e.Value); err != nil {
					allEditable = false
					break
				}
			}
		}
		if !allEditable {
			continue
		}
		if u.parent != nil {
			snap := u.parent.Snapshot()
			v := snap.Scope(u.Name())
			for _, e := range p {
				v.setGuidedOption(e.Package, e.Option, e.Value)
			}
			v.reeval()
			for _, e := range p {
				opt := v.option(e.Package, e.Option)
				visible, visErr := v.visibility(e.Package, opt)
				if visErr != nil || !visible || !SameValue(v.Get(e.Package, e.Option), e.Value) {
					allEditable = false
					break
				}
			}
		} else {
			for _, e := range p {
				opt := u.option(e.Package, e.Option)
				visible, visErr := u.visibility(e.Package, opt)
				if visErr != nil || !visible {
					allEditable = false
					break
				}
			}
		}
		if allEditable {
			editablePlans = append(editablePlans, p)
		}
	}

	if len(editablePlans) == 1 {
		chosen := editablePlans[0]
		first := chosen[0]
		return UnitActivator{
			CallerUnit: u.Name(),
			Package:    first.Package,
			Option:     first.Option,
			Current:    u.Get(first.Package, first.Option),
			Target:     first.Value,
			Condition:  summary,
			AutoSet:    true,
			Edits:      slices.Clone(chosen),
		}, true
	}

	optPkg, optName, ok := firstEditableConditionLeaf(u, pkg, c, vals, opts)
	if !ok {
		return UnitActivator{}, false
	}
	return UnitActivator{
		CallerUnit: u.Name(),
		Package:    optPkg,
		Option:     optName,
		Current:    u.Get(optPkg, optName),
		Condition:  summary,
		AutoSet:    false,
	}, true
}

func (u *ScopeSession) HasBlockingError() bool {
	if u == nil {
		return true
	}
	if u.previewFailure != nil || u.curEC.BlockingError() != nil || u.preview.Err != nil {
		return true
	}
	for _, d := range u.Diagnostics() {
		if d.Blocking {
			return true
		}
	}
	return false
}

func (s *ConfigSession) InactiveUnitActivators(targetUnit string) []UnitActivator {
	if s == nil || !s.multiUnit {
		return nil
	}
	unitRequires := s.Catalog().UnitRequires
	if len(unitRequires) == 0 {
		return nil
	}
	targetScope := s.Scope(targetUnit)
	if targetScope == nil || targetScope.Install() || !targetScope.InactiveUnit() {
		return nil
	}
	var out []UnitActivator
	for _, caller := range s.scopes {
		if caller == nil || caller.DisabledReason() != "" || caller.Name() == targetUnit {
			continue
		}
		if !caller.Install() && caller.InactiveUnit() {
			continue
		}
		activePkgs := caller.Preview().ActivePackages
		if len(activePkgs) == 0 && len(caller.roots) > 0 {
			activePkgs = make(map[string]bool, len(caller.roots))
			for _, r := range caller.roots {
				activePkgs[r] = true
			}
		}
		for _, pkg := range slices.Sorted(maps.Keys(activePkgs)) {
			if !activePkgs[pkg] {
				continue
			}
			reqs := unitRequires[pkg]
			if len(reqs) == 0 {
				continue
			}
			resolved, opts := caller.conditionInputs(pkg)
			vals := optionValues(resolved)
			for _, req := range reqs {
				if !slices.Contains(req.Units, targetUnit) {
					continue
				}
				if act, ok := buildUnitActivator(caller, pkg, req.Condition, resolved, vals, opts); ok {
					out = append(out, act)
				}
			}
		}
	}
	return out
}

func (s *ConfigSession) ActivateUnit(targetUnit string) UnitActivationResult {
	if s == nil || !s.multiUnit {
		return UnitActivationResult{}
	}
	targetScope := s.Scope(targetUnit)
	if targetScope == nil || targetScope.DisabledReason() != "" || !targetScope.InactiveUnit() {
		return UnitActivationResult{}
	}
	acts := s.InactiveUnitActivators(targetUnit)
	if len(acts) == 0 {
		return UnitActivationResult{}
	}
	act := acts[0]
	if len(acts) == 1 && act.AutoSet && len(act.Edits) > 0 {
		snap := s.Snapshot()
		snapCaller := snap.Scope(act.CallerUnit)
		if snapCaller != nil && snapCaller.DisabledReason() == "" {
			for _, e := range act.Edits {
				snapCaller.setGuidedOption(e.Package, e.Option, e.Value)
			}
			snapCaller.reeval()
			_ = snap.RefreshDraft(true)
			if !snapCaller.HasBlockingError() {
				sc := snap.Scope(targetUnit)
				if sc != nil && (!sc.InactiveUnit() || snap.ports.EvaluateDraft == nil) {
					caller := s.Scope(act.CallerUnit)
					before := caller.draftLeaf.Clone()
					beforeSuperseded := maps.Clone(caller.supersededOverrides)
					for _, e := range act.Edits {
						caller.setGuidedOption(e.Package, e.Option, e.Value)
					}
					caller.reeval()
					caller.undo = &guidedEdit{
						before:           before,
						beforeSuperseded: beforeSuperseded,
						edits:            slices.Clone(act.Edits),
					}
					_ = s.RefreshDraft(true)
					return UnitActivationResult{Activated: true, Jump: act, HasTarget: true}
				}
			}
		}
	}
	return UnitActivationResult{Activated: false, Jump: act, HasTarget: true}
}
