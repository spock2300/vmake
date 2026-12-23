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

func buildUnitActivator(u *ScopeSession, pkg string, c api.Condition, vals map[string]any, opts map[string]*api.Option) (UnitActivator, bool) {
	res, err := api.BindCondition(c, vals, opts)
	if err != nil || res.Matched || res.Op == "" {
		return UnitActivator{}, false
	}
	summary := summarizeUnitCondition(c, vals, opts)

	resolveScalar := func(op ConditionOp, optName string, values []any) (UnitActivator, bool) {
		opt := u.option(pkg, optName)
		if opt == nil || opt.IsInternal() {
			return UnitActivator{}, false
		}
		optPkg := pkg
		if opt.IsGlobal() {
			optPkg = ""
		}
		cur := u.Get(optPkg, optName)
		visible, visErr := u.visibility(optPkg, opt)
		canEdit := visErr == nil && visible

		var target any
		unambiguous := false
		switch op {
		case OpEq:
			if len(values) == 1 {
				target = api.NormalizeOptionValue(opt, values[0])
				unambiguous = true
			}
		case OpIn:
			if len(values) == 1 {
				target = api.NormalizeOptionValue(opt, values[0])
				unambiguous = true
			}
		case OpNe, OpNotIn:
			switch opt.Type() {
			case api.OptionBool:
				if len(values) == 1 {
					if b, ok := api.NormalizeOptionValue(opt, values[0]).(bool); ok {
						target = !b
						unambiguous = true
					}
				}
			case api.OptionChoice:
				var rem []string
				for _, cand := range opt.Values() {
					excluded := slices.ContainsFunc(values, func(v any) bool {
						return SameValue(cand, api.NormalizeOptionValue(opt, v))
					})
					if !excluded {
						rem = append(rem, cand)
					}
				}
				if len(rem) == 1 {
					target = rem[0]
					unambiguous = true
				}
			}
		}
		return UnitActivator{
			CallerUnit: u.Name(),
			Package:    optPkg,
			Option:     optName,
			Current:    cur,
			Target:     target,
			Condition:  summary,
			AutoSet:    unambiguous && canEdit && !SameValue(cur, target),
		}, true
	}

	switch ConditionOp(res.Op) {
	case OpEq, OpNe, OpIn, OpNotIn:
		return resolveScalar(ConditionOp(res.Op), res.Option, res.Values)
	case OpNot:
		if len(res.Children) == 1 {
			chRes, chErr := api.BindCondition(res.Children[0], vals, opts)
			if chErr == nil && ConditionOp(chRes.Op) == OpEq && len(chRes.Values) == 1 {
				return resolveScalar(OpNe, chRes.Option, chRes.Values)
			}
		}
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

func (s *ConfigSession) HasUnitActivityRefresher() bool {
	return s != nil && s.refreshActivity != nil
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
	if s == nil || !s.multiUnit || len(s.unitRequires) == 0 {
		return nil
	}
	targetScope := s.Scope(targetUnit)
	if targetScope == nil || targetScope.IsShared() || targetScope.Install() || !targetScope.InactiveUnit() {
		return nil
	}
	var out []UnitActivator
	for _, caller := range s.scopes {
		if caller == nil || caller.IsShared() || caller.DisabledReason() != "" || caller.Name() == targetUnit {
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
			reqs := s.unitRequires[pkg]
			if len(reqs) == 0 {
				continue
			}
			resolved, opts := caller.conditionInputs(pkg)
			vals := optionValues(resolved)
			for _, req := range reqs {
				if !slices.Contains(req.Units, targetUnit) {
					continue
				}
				if act, ok := buildUnitActivator(caller, pkg, req.Condition, vals, opts); ok {
					out = append(out, act)
				}
			}
		}
	}
	return out
}
