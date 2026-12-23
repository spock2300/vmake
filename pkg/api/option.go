package api

import "slices"

const GroupGlobal = "Global"

type Option struct {
	recipeDir       string
	name            string
	optType         OptionType
	typeSet         bool
	defaultVal      any
	description     string
	values          []string
	minVal          int
	maxVal          int
	rangeSet        bool
	showIf          Condition
	group           string
	onApply         func(ctx *ConfigContext, val any)
	macroName       string
	noExportDefine  bool
	exportDefineSet bool
	internal        bool
	advanced        bool
}

func BindCloneOption(o *Option) *Option {
	if o == nil {
		return nil
	}
	out := *o
	out.values = slices.Clone(o.values)
	out.showIf = cloneCondition(o.showIf)
	return &out
}

func BindCloneOptions(options map[string]*Option) map[string]*Option {
	if options == nil {
		return nil
	}
	out := make(map[string]*Option, len(options))
	for name, opt := range options {
		out[name] = BindCloneOption(opt)
	}
	return out
}

func (o *Option) SetType(t OptionType) *Option {
	o.optType = t
	o.typeSet = true
	return o
}

func (o *Option) SetDefault(v any) *Option {
	o.defaultVal = v
	if !o.typeSet && len(o.values) == 0 {
		switch v.(type) {
		case bool:
			o.optType = OptionBool
		case int:
			o.optType = OptionInt
		case string:
			o.optType = OptionString
		}
	}
	return o
}

func (o *Option) SetDescription(desc string) *Option {
	o.description = desc
	return o
}

func (o *Option) SetValues(vals ...string) *Option {
	o.values = vals
	if !o.typeSet {
		o.optType = OptionChoice
	}
	return o
}

func (o *Option) SetOnApply(fn func(ctx *ConfigContext, val any)) *Option {
	o.onApply = fn
	return o
}

func (o *Option) SetShowIf(c Condition) *Option {
	if c.op == "" {
		fatalScript("", "SetShowIf", "uninitialized condition for option %q", o.name)
	}
	o.showIf = cloneCondition(c)
	return o
}

func (o *Option) SetRange(min, max int) *Option {
	if min > max {
		fatalScript("", "SetRange", "option %q invalid range [%d, %d]: min > max", o.name, min, max)
	}
	if o.typeSet && o.optType != OptionInt {
		fatalScript("", "SetRange", "option %q of type %s cannot declare an integer range", o.name, o.optType)
	}
	if !o.typeSet {
		o.optType = OptionInt
	}
	o.minVal = min
	o.maxVal = max
	o.rangeSet = true
	return o
}

func (o *Option) SetGroup(group string) *Option {
	o.group = group
	return o
}

func (o *Option) SetMacroName(name string) *Option {
	o.macroName = name
	return o
}

func (o *Option) SetExportDefine(export bool) *Option {
	o.noExportDefine = !export
	o.exportDefineSet = true
	return o
}

func (o *Option) SetInternal(internal bool) *Option {
	o.internal = internal
	return o
}

func (o *Option) SetAdvanced(advanced bool) *Option {
	o.advanced = advanced
	return o
}

func (o *Option) Name() string                               { return o.name }
func (o *Option) Type() OptionType                           { return o.optType }
func (o *Option) Default() any                               { return o.defaultVal }
func (o *Option) Description() string                        { return o.description }
func (o *Option) Values() []string                           { return o.values }
func (o *Option) Range() (int, int, bool)                    { return o.minVal, o.maxVal, o.rangeSet }
func (o *Option) ShowIf() (Condition, bool)                  { return cloneCondition(o.showIf), o.showIf.op != "" }
func (o *Option) OnApply() func(ctx *ConfigContext, val any) { return o.onApply }
func (o *Option) Group() string                              { return o.group }
func (o *Option) MacroName() string                          { return o.macroName }
func (o *Option) ExportDefine() bool                         { return !o.noExportDefine }
func (o *Option) ExportDefineSet() bool                      { return o.exportDefineSet }
func (o *Option) IsGlobal() bool                             { return o.group == GroupGlobal }
func (o *Option) IsInternal() bool                           { return o.internal }
func (o *Option) IsAdvanced() bool                           { return o.advanced }
