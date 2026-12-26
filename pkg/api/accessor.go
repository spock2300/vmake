package api

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

type configReader struct {
	cfgVals map[string]any
	options map[string]*Option
	owner   string
	strict  bool

	lookup       func(pkg, name string) (any, *Option, error)
	lenientCross bool
}

func newConfigReader(cfgVals map[string]any, options map[string]*Option) configReader {
	if cfgVals == nil {
		cfgVals = make(map[string]any)
	}
	if options == nil {
		options = make(map[string]*Option)
	}
	return configReader{cfgVals: cfgVals, options: options}
}

func (a *configReader) setStrictOwner(owner string) {
	a.owner = owner
	a.strict = true
}

func (a *configReader) setConfigLookup(fn func(pkg, name string) (any, *Option, error)) *configReader {
	a.lookup = fn
	return a
}

func configRef(name string) (pkg, opt string, cross bool, err error) {
	pkg, opt, hasColon := strings.Cut(name, ":")
	if !hasColon {
		return "", "", false, nil
	}
	if pkg == "" || opt == "" || strings.Contains(opt, ":") {
		return "", "", true, fmt.Errorf("invalid cross-package option reference %q", name)
	}
	if err := ValidatePackageRef(pkg); err != nil {
		return "", "", true, fmt.Errorf("invalid cross-package option reference %q: %w", name, err)
	}
	return pkg, opt, true, nil
}

func (a *configReader) resolveCross(name, op string, checkAccessor bool) (val any, opt *Option, hasVal, cross bool) {
	pkg, optName, isCross, err := configRef(name)
	if !isCross {
		return nil, nil, false, false
	}
	if err != nil {
		if a.lenientCross {
			return nil, nil, false, true
		}
		fatalScript(a.owner, op, "%v", err)
	}
	if a.lenientCross {
		return nil, nil, false, true
	}
	if a.lookup == nil {
		fatalScript(a.owner, op, "cross-package option %q is only available in OnConfigureDeps or OnBuild; declare a GlobalOption or read it in the owning package", name)
	}
	val, opt, err = a.lookup(pkg, optName)
	if err != nil {
		fatalScript(a.owner, op, "read %q: %v", name, err)
	}
	if opt == nil {
		fatalScript(a.owner, op, "unknown option %q", name)
	}
	if checkAccessor {
		a.checkAccessorType(opt, op, name)
	}
	if val != nil {
		a.checkValueType(opt, val, name, op)
	}
	return val, opt, val != nil, true
}

func (a *configReader) resolvedValue(name, op string, checkAccessor bool) (any, *Option, bool) {
	if val, opt, hasVal, cross := a.resolveCross(name, op, checkAccessor); cross {
		return val, opt, hasVal
	}
	val, hasVal := a.cfgVals[name]
	opt, hasOpt := a.options[name]
	if a.strict && a.owner != "" {
		if !hasVal && !hasOpt {
			fatalScript(a.owner, op, "unknown option %q (fix the name or declare it via ctx.Option first)", name)
		}
		if hasOpt && opt != nil {
			if checkAccessor {
				a.checkAccessorType(opt, op, name)
			}
			if hasVal && (checkAccessor || val != nil) {
				a.checkValueType(opt, val, name, op)
			}
		}
	}
	return val, opt, hasVal
}

func (a *configReader) checkAccessorType(opt *Option, op, name string) {
	var want string
	switch opt.Type() {
	case OptionBool:
		want = "Bool"
	case OptionInt:
		want = "Int"
	case OptionString, OptionChoice:
		want = "String"
	}
	if want != "" && want != op {
		fatalScript(a.owner, op, "option %q is declared as %s; use ctx.%s(...) to read it", name, opt.Type(), want)
	}
}

func (a *configReader) checkValueType(opt *Option, val any, name, op string) {
	switch opt.Type() {
	case OptionBool:
		if _, ok := val.(bool); !ok {
			fatalScript(a.owner, op, "option %q is bool, got %T value %v", name, val, val)
		}
	case OptionInt:
		switch val.(type) {
		case int, int64, float64:
		default:
			fatalScript(a.owner, op, "option %q is int, got %T value %v", name, val, val)
		}
	case OptionString, OptionChoice:
		if _, ok := val.(string); !ok {
			fatalScript(a.owner, op, "option %q is string, got %T value %v", name, val, val)
		}
	}
}

func optionDefault[T any](o *Option) T {
	var zero T
	if o != nil {
		if d, ok := o.defaultVal.(T); ok {
			return d
		}
	}
	return zero
}

func getTypedValueResolved[T any](val any, opt *Option, hasVal bool, coerce func(any) (T, bool)) T {
	if hasVal {
		if v, ok := val.(T); ok {
			return v
		}
		if coerce != nil {
			if v, ok := coerce(val); ok {
				return v
			}
		}
	}
	return optionDefault[T](opt)
}

func coerceInt(val any) (int, bool) {
	switch v := val.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	}
	return 0, false
}

func (a *configReader) Bool(name string) bool {
	val, opt, hasVal := a.resolvedValue(name, "Bool", true)
	return getTypedValueResolved[bool](val, opt, hasVal, nil)
}

func (a *configReader) String(name string) string {
	val, opt, hasVal := a.resolvedValue(name, "String", true)
	return getTypedValueResolved[string](val, opt, hasVal, nil)
}

func (a *configReader) Int(name string) int {
	val, opt, hasVal := a.resolvedValue(name, "Int", true)
	return getTypedValueResolved(val, opt, hasVal, coerceInt)
}

func (a *configReader) Matches(c Condition) bool {
	if c.op == "" {
		fatalScript(a.owner, "Matches", "uninitialized condition")
	}
	return a.evalCondition(c)
}

func (a *configReader) evalCondition(c Condition) bool {
	switch c.op {
	case "":
		return true
	case opNot:
		return !a.evalCondition(c.children[0])
	case opAll, opAny:
		all := c.op == opAll
		for _, child := range c.children {
			if hit := a.evalCondition(child); hit != all {
				return hit
			}
		}
		return all
	}
	v, opt, hasVal := a.resolvedValue(c.option, "Matches", false)
	if opt != nil {
		if a.strict && a.owner != "" {
			for _, w := range c.values {
				if err := ValidateOptionValue(opt, w); err != nil {
					fatalScript(a.owner, "Matches", "%v", err)
				}
			}
		}
		if !hasVal {
			v = opt.Default()
			if opt.Type() == OptionString || opt.Type() == OptionChoice {
				v = optionDefault[string](opt)
			}
		} else if !c.unsetChoice(opt, v) {
			if err := ValidateOptionValue(opt, v); err != nil {
				fatalScript(a.owner, "Matches", "condition %q: %v", c.option, err)
			}
		}
	}
	hit := slices.ContainsFunc(c.values, func(w any) bool { return valuesEqual(v, w) })
	return hit != (c.op == opNe || c.op == opNotIn)
}

func ValuesEqual(a, b any) bool {
	return valuesEqual(a, b)
}

func ValidateOptionValue(opt *Option, val any) error {
	if opt == nil {
		return nil
	}
	if val == nil {
		return fmt.Errorf("option %q value must not be nil", opt.Name())
	}
	if err := validateOptionValueType(opt, val); err != nil {
		return err
	}
	return validateOptionMacroValue(opt, opt.Name(), val)
}

func valuesEqual(a, b any) bool {
	if a == b {
		return true
	}
	if ai, aok := exactIntValue(a); aok {
		if bi, bok := exactIntValue(b); bok {
			return ai == bi
		}
	}
	af, aok := numericValue(a)
	bf, bok := numericValue(b)
	if aok && bok {
		return af == bf
	}
	return false
}

func exactIntValue(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		if n == math.Trunc(n) && n >= -9.223372036854776e18 && n < 9.223372036854776e18 {
			return int64(n), true
		}
	}
	return 0, false
}

func numericValue(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

func declareOptionInMap(owner string, options map[string]*Option, name string) *Option {
	if strings.ContainsAny(name, "/:") {
		fatalScript(owner, "Option", "option name %q must not contain '/' or ':'; cross-package reads are read-only, use ctx.Bool(%q)", name, "//pkg:option")
	}
	if !validOptionName(name) {
		fatalScript(owner, "Option", "option name %q must form a valid C macro name (ASCII letters, digits, '_' or '-')", name)
	}
	if opt, ok := options[name]; ok {
		return opt
	}
	opt := &Option{name: name}
	options[name] = opt
	return opt
}

func (a *configReader) declareOption(name string) *Option {
	if a.options == nil {
		a.options = make(map[string]*Option)
	}
	return declareOptionInMap(a.owner, a.options, name)
}

func (a *configReader) setOptions(options map[string]*Option) {
	a.options = options
}

func (a *configReader) mergeGlobals(globalOptions map[string]*Option, globalVals map[string]any) {
	if a.options == nil {
		a.options = make(map[string]*Option)
	}
	if a.cfgVals == nil {
		a.cfgVals = make(map[string]any)
	}
	for k, gOpt := range globalOptions {
		if existing, exists := a.options[k]; !exists || (existing != nil && existing.IsGlobal()) {
			a.options[k] = gOpt
		}
	}
	mergeMapNoOverwrite(a.cfgVals, globalVals)
}

func NormalizeOptionValue(opt *Option, val any) any {
	if opt == nil || val == nil {
		return val
	}
	switch opt.Type() {
	case OptionInt:
		switch v := val.(type) {
		case float64:
			return int(v)
		case int64:
			return int(v)
		}
	}
	return val
}

func ValidateOption(o *Option) error {
	if o == nil {
		return nil
	}
	if strings.ContainsAny(o.name, "/:") {
		return fmt.Errorf("option name %q must not contain '/' or ':'", o.name)
	}
	if !validOptionName(o.name) {
		return fmt.Errorf("option name %q must form a valid C macro name (ASCII letters, digits, '_' or '-')", o.name)
	}
	if o.IsGlobal() && o.IsInternal() {
		return fmt.Errorf("option %q cannot be both global and internal", o.name)
	}
	if o.rangeSet && o.optType != OptionInt {
		return fmt.Errorf("option %q: SetRange requires OptionInt, got %s", o.name, o.optType)
	}
	if err := validateOptionMacroTemplate(o); err != nil {
		return err
	}
	for _, v := range o.values {
		if err := validateOptionMacroValue(o, o.name, v); err != nil {
			return err
		}
	}
	if o.defaultVal == nil {
		return nil
	}
	switch o.optType {
	case OptionBool:
		if _, ok := o.defaultVal.(bool); !ok {
			return fmt.Errorf("option %q: SetDefault value %T does not match type OptionBool; call SetType before SetDefault or fix the value", o.name, o.defaultVal)
		}
	case OptionInt:
		n, ok := o.defaultVal.(int)
		if !ok {
			return fmt.Errorf("option %q: SetDefault value %T does not match type OptionInt", o.name, o.defaultVal)
		}
		if o.rangeSet && (n < o.minVal || n > o.maxVal) {
			return fmt.Errorf("option %q: default %d is out of range [%d, %d]", o.name, n, o.minVal, o.maxVal)
		}
	case OptionString, OptionChoice:
		s, ok := o.defaultVal.(string)
		if !ok {
			return fmt.Errorf("option %q: SetDefault value %T does not match type %s", o.name, o.defaultVal, o.optType)
		}
		if o.optType == OptionChoice && s != "" && len(o.values) > 0 && !slices.Contains(o.values, s) {
			return fmt.Errorf("option %q: default %q is not in SetValues(%v)", o.name, s, o.values)
		}
	default:
		return fmt.Errorf("option %q has invalid type %v", o.name, o.optType)
	}
	return validateOptionMacroValue(o, o.name, o.defaultVal)
}
