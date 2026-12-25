package api

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

type conditionOp string

const (
	opEq    conditionOp = "eq"
	opNe    conditionOp = "ne"
	opIn    conditionOp = "in"
	opNotIn conditionOp = "notIn"
	opAll   conditionOp = "all"
	opAny   conditionOp = "any"
	opNot   conditionOp = "not"
)

type Condition struct {
	op       conditionOp
	option   string
	values   []any
	children []Condition
}

type BindRejectRule struct {
	Condition Condition
	Reason    string
}

type BindUnitRequire struct {
	Condition Condition
	Units     []string
}

func cloneCondition(c Condition) Condition {
	out := c
	out.values = slices.Clone(c.values)
	if len(c.children) > 0 {
		out.children = make([]Condition, len(c.children))
		for i, child := range c.children {
			out.children[i] = cloneCondition(child)
		}
	}
	return out
}

func BindCloneRejectRules(rules []BindRejectRule) []BindRejectRule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]BindRejectRule, len(rules))
	for i, r := range rules {
		out[i] = BindRejectRule{Condition: cloneCondition(r.Condition), Reason: r.Reason}
	}
	return out
}

func BindCloneUnitRequires(rules []BindUnitRequire) []BindUnitRequire {
	if len(rules) == 0 {
		return nil
	}
	out := make([]BindUnitRequire, len(rules))
	for i, r := range rules {
		out[i] = BindUnitRequire{
			Condition: cloneCondition(r.Condition),
			Units:     slices.Clone(r.Units),
		}
	}
	return out
}

func BindValidateConfigConditions(opts map[string]*Option, rules []BindRejectRule, unitReqs ...BindUnitRequire) error {
	for _, name := range slices.Sorted(maps.Keys(opts)) {
		opt := opts[name]
		if opt == nil {
			continue
		}
		cond, ok := opt.ShowIf()
		if !ok {
			continue
		}
		if err := cond.validateWithContext("ShowIf for option "+fmt.Sprintf("%q", name), opts); err != nil {
			return err
		}
	}
	for _, rule := range rules {
		if err := rule.Condition.validateWithContext("RejectIf", opts); err != nil {
			return err
		}
	}
	for _, req := range unitReqs {
		if req.Condition.op == "" {
			continue
		}
		if err := req.Condition.validateWithContext("RequireUnitIf", opts); err != nil {
			return err
		}
	}
	return nil
}

func (c Condition) validateWithContext(where string, opts map[string]*Option) error {
	if c.option != "" {
		opt := opts[c.option]
		if opt == nil {
			return fmt.Errorf("unknown option %q in %s", c.option, where)
		}
		for _, v := range c.values {
			if err := ValidateOptionValue(opt, v); err != nil {
				return err
			}
		}
	}
	for _, child := range c.children {
		if err := child.validateWithContext(where, opts); err != nil {
			return err
		}
	}
	return nil
}

func Enabled(option string) Condition         { return Eq(option, true) }
func Eq(option string, v any) Condition       { return predicate(opEq, option, []any{v}) }
func Ne(option string, v any) Condition       { return predicate(opNe, option, []any{v}) }
func In(option string, v ...any) Condition    { return predicate(opIn, option, v) }
func NotIn(option string, v ...any) Condition { return predicate(opNotIn, option, v) }
func All(cs ...Condition) Condition           { return combination(opAll, cs) }
func Any(cs ...Condition) Condition           { return combination(opAny, cs) }
func Not(c Condition) Condition               { return combination(opNot, []Condition{c}) }

func predicate(op conditionOp, option string, values []any) Condition {
	if strings.TrimSpace(option) == "" || strings.Contains(option, ":") || len(values) == 0 {
		fatalScript("", string(op), "expected a local or declared global option and at least one value, got %q", option)
	}
	for _, v := range values {
		switch v.(type) {
		case int, string, bool:
		default:
			fatalScript("", string(op), "invalid condition value for %q: %T", option, v)
		}
	}
	return Condition{op: op, option: option, values: slices.Clone(values)}
}
func combination(op conditionOp, cs []Condition) Condition {
	if len(cs) == 0 {
		fatalScript("", string(op), "empty combination")
	}
	for _, c := range cs {
		if c.op == "" {
			fatalScript("", string(op), "uninitialized condition")
		}
	}
	return Condition{op: op, children: slices.Clone(cs)}
}
func (c Condition) validate(opts map[string]*Option) error {
	if c.option != "" {
		opt := opts[c.option]
		if opt == nil {
			return fmt.Errorf("unknown option %q in conditional dependency", c.option)
		}
		for _, v := range c.values {
			if err := ValidateOptionValue(opt, v); err != nil {
				return err
			}
		}
	}
	for _, child := range c.children {
		if err := child.validate(opts); err != nil {
			return err
		}
	}
	return nil
}
func (c Condition) matches(values map[string]any, opts map[string]*Option) (bool, error) {
	switch c.op {
	case "":
		return true, nil
	case opNot:
		hit, err := c.children[0].matches(values, opts)
		return !hit, err
	case opAll, opAny:
		all := c.op == opAll
		for _, child := range c.children {
			hit, err := child.matches(values, opts)
			if err != nil || hit != all {
				return hit, err
			}
		}
		return all, nil
	}
	v, ok := values[c.option]
	if opt := opts[c.option]; opt != nil {
		if !ok {
			v = opt.Default()
			if opt.Type() == OptionString || opt.Type() == OptionChoice {
				v = optionDefault[string](opt)
			}
		} else if !c.unsetChoice(opt, v) {
			if err := ValidateOptionValue(opt, v); err != nil {
				return false, fmt.Errorf("dependency condition %q: %w", c.option, err)
			}
		}
	}
	hit := slices.ContainsFunc(c.values, func(w any) bool { return valuesEqual(v, w) })
	return hit != (c.op == opNe || c.op == opNotIn), nil
}

func (c Condition) unsetChoice(opt *Option, value any) bool {
	return opt.Type() == OptionChoice && value == "" && (opt.Default() == "" || c.option == TargetOSOptionName || c.option == TargetTripleOptionName)
}

type RequireCase struct {
	key      *string
	fallback bool
	deps     []string
}

func Case(key string, deps ...any) RequireCase {
	return RequireCase{key: &key, deps: slices.Clone(flattenAny(deps))}
}
func Default(deps ...any) RequireCase {
	return RequireCase{fallback: true, deps: slices.Clone(flattenAny(deps))}
}
func Cases(mapping map[string]string) []RequireCase {
	var cases []RequireCase
	for _, key := range slices.Sorted(maps.Keys(mapping)) {
		cases = append(cases, Case(key, mapping[key]))
	}
	return cases
}
func (p *Package) AddRequiresIf(c Condition, deps ...any) *Package {
	if c.op == "" {
		fatalScript(p.FullName(), "AddRequiresIf", "uninitialized condition")
	}
	p.GetRequires().declare(p.FullName(), "AddRequiresIf", c, "", deps...)
	return p
}
func (p *Package) AddSourceRequiresIf(c Condition, deps ...any) *Package {
	if c.op == "" {
		fatalScript(p.FullName(), "AddSourceRequiresIf", "uninitialized condition")
	}
	p.GetSourceRequires().declare(p.FullName(), "AddSourceRequiresIf", c, "", deps...)
	return p
}
func (p *Package) AddRequiresBy(option string, cases ...RequireCase) *Package {
	if len(cases) == 0 || strings.TrimSpace(option) == "" || strings.Contains(option, ":") {
		fatalScript(p.FullName(), "AddRequiresBy", "expected an option and at least one branch")
	}
	var keys []any
	fallback := false
	for _, b := range cases {
		if b.fallback {
			if fallback {
				fatalScript(p.FullName(), "AddRequiresBy", "duplicate default for %q", option)
			}
			fallback = true
			continue
		}
		if b.key == nil {
			fatalScript(p.FullName(), "AddRequiresBy", "uninitialized case for %q", option)
		}
		if slices.Contains(keys, any(*b.key)) {
			fatalScript(p.FullName(), "AddRequiresBy", "duplicate key %q for %q", *b.key, option)
		}
		keys = append(keys, *b.key)
	}
	for _, b := range cases {
		var c Condition
		if !b.fallback {
			c = Eq(option, *b.key)
		} else if len(keys) > 0 {
			c = NotIn(option, keys...)
		}
		p.GetRequires().declare(p.FullName(), "AddRequiresBy", c, option, b.deps)
	}
	return p
}

func validateRequireDecls(decls []requirement, opts map[string]*Option) error {
	for _, d := range decls {
		if d.branch != "" {
			o := opts[d.branch]
			if o == nil || (o.Type() != OptionChoice && o.Type() != OptionString) {
				return fmt.Errorf("AddRequiresBy: expected string or choice option %q", d.branch)
			}
		}
		if err := d.condition.validate(opts); err != nil {
			return err
		}
	}
	return nil
}

func BindValidateRequires(p *Package, opts map[string]*Option) error {
	if err := validateRequireDecls(p.requires.declarations, opts); err != nil {
		return err
	}
	return validateRequireDecls(p.sourceRequires.declarations, opts)
}

func BindValidateSourceRequires(p *Package, opts map[string]*Option) error {
	return validateRequireDecls(p.sourceRequires.declarations, opts)
}
