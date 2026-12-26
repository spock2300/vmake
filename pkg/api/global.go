package api

import (
	"fmt"
	"maps"
	"slices"
)

const (
	OptimizationOptionName = "optimization"
	DebugInfoOptionName    = "debug_info"
	AssertionsOptionName   = "assertions"
	ToolchainOptionName    = "toolchain"

	axisOn  = "on"
	axisOff = "off"
	optSize = "s"
)

var BuiltInGlobalOptions = BindCloneOptions(builtInGlobalOptions)

var builtInGlobalOptions = map[string]*Option{
	OptimizationOptionName: (&Option{name: OptimizationOptionName, isGlobal: true}).
		SetType(OptionChoice).
		SetDefault("0").
		SetDescription("Optimization level: -O<level>").
		SetValues("0", "1", "2", "3", optSize),
	DebugInfoOptionName: (&Option{name: DebugInfoOptionName, isGlobal: true}).
		SetType(OptionChoice).
		SetDefault(axisOn).
		SetDescription("Emit debug info (-g)").
		SetValues(axisOn, axisOff),
	AssertionsOptionName: (&Option{name: AssertionsOptionName, isGlobal: true}).
		SetType(OptionChoice).
		SetDefault(axisOn).
		SetDescription("Enable assert() by leaving NDEBUG undefined").
		SetValues(axisOn, axisOff),
}

func MergeGlobalOptions(allDefs map[string]map[string]*Option, toolchainList []string) (map[string]*Option, error) {
	result := BindCloneOptions(builtInGlobalOptions)

	if len(toolchainList) > 0 {
		defaultTC := toolchainList[0]
		result[ToolchainOptionName] = (&Option{name: ToolchainOptionName, isGlobal: true}).
			SetType(OptionChoice).
			SetDefault(defaultTC).
			SetDescription("Build toolchain").
			SetValues(slices.Clone(toolchainList)...)
	}

	for _, pkgName := range slices.Sorted(maps.Keys(allDefs)) {
		opts := allDefs[pkgName]
		for _, name := range slices.Sorted(maps.Keys(opts)) {
			opt := opts[name]
			if !opt.IsGlobal() {
				continue
			}
			existing, ok := result[name]
			if !ok {
				result[name] = opt
				continue
			}
			if err := validateGlobalOption(name, existing, opt, pkgName); err != nil {
				return nil, err
			}
			if existing.ExportDefine() != opt.ExportDefine() {
				return nil, fmt.Errorf("global option '%s' export define mismatch: already defined as %v, but %s defines as %v",
					name, existing.ExportDefine(), pkgName, opt.ExportDefine())
			}
			merged := existing
			cloned := false
			ensureClone := func() *Option {
				if !cloned {
					merged = BindCloneOption(merged)
					result[name] = merged
					cloned = true
				}
				return merged
			}
			if name == ChipOptionName {
				if isUnsetDefault(merged.Default()) && !isUnsetDefault(opt.Default()) {
					ensureClone().SetDefault(opt.Default())
				}
				for _, v := range opt.Values() {
					if !slices.Contains(merged.Values(), v) {
						ensureClone().values = append(merged.values, v)
					}
				}
			}
			if opt.MacroName() == merged.MacroName() || opt.MacroName() == "" {
				continue
			}
			if merged.MacroName() == "" {
				ensureClone().SetMacroName(opt.MacroName())
				continue
			}
			return nil, fmt.Errorf("global option '%s' macro name mismatch: already defined as %q, but %s defines as %q",
				name, merged.MacroName(), pkgName, opt.MacroName())
		}
	}

	return result, nil
}

func isBuiltinGlobalOption(name string) bool {
	if _, ok := builtInGlobalOptions[name]; ok {
		return true
	}
	return name == ToolchainOptionName
}

func isUnsetDefault(v any) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	return ok && s == ""
}

func validateGlobalOption(name string, existing, newOpt *Option, fromPkg string) error {
	if existing.Type() != newOpt.Type() {
		return fmt.Errorf("global option '%s' type mismatch: already defined as %s, but %s defines as %s",
			name, existing.Type(), fromPkg, newOpt.Type())
	}

	defaultMismatch := existing.Default() != newOpt.Default()
	if name == ChipOptionName {
		defaultMismatch = defaultMismatch && !isUnsetDefault(existing.Default()) && !isUnsetDefault(newOpt.Default())
	}
	if defaultMismatch {
		return fmt.Errorf("global option '%s' default value mismatch: already defined as %v, but %s defines as %v",
			name, existing.Default(), fromPkg, newOpt.Default())
	}

	if !isBuiltinGlobalOption(name) && name != ChipOptionName && !slices.Equal(existing.Values(), newOpt.Values()) {
		return fmt.Errorf("global option '%s' values mismatch: already defined as %v, but %s defines as %v",
			name, existing.Values(), fromPkg, newOpt.Values())
	}

	return nil
}

// BuildAxes is the resolved build configuration. The three axes are independent:
// the optimization level emits -O<level>, DebugInfo emits -g, and an enabled
// assertion axis leaves NDEBUG undefined so assert() stays live.
type BuildAxes struct {
	Optimization string
	DebugInfo    bool
	Assertions   bool
}

func defaultBuildAxes() BuildAxes {
	return BuildAxes{Optimization: "0", DebugInfo: true, Assertions: true}
}

func BindHostBuildAxes() BuildAxes {
	return BuildAxes{Optimization: "2", DebugInfo: false, Assertions: true}
}

// ResolveBuildAxes applies the global axis values over the built-in defaults. A
// missing or empty value keeps the default.
func ResolveBuildAxes(values map[string]any) BuildAxes {
	axes := defaultBuildAxes()
	if v, ok := axisValue(values[OptimizationOptionName]); ok {
		axes.Optimization = v
	}
	if v, ok := axisValue(values[DebugInfoOptionName]); ok {
		axes.DebugInfo = v == axisOn
	}
	if v, ok := axisValue(values[AssertionsOptionName]); ok {
		axes.Assertions = v == axisOn
	}
	return axes
}

func axisValue(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok && s != ""
}

// withDefaultOptimization fills an unset optimization level from the defaults so
// that a zero BuildAxes normalizes exactly like ResolveBuildAxes(nil).
func withDefaultOptimization(axes BuildAxes) BuildAxes {
	if axes.Optimization == "" {
		axes.Optimization = defaultBuildAxes().Optimization
	}
	return axes
}

// BuildAxesFlags returns the compiler flags and defines for resolved axes.
func BuildAxesFlags(axes BuildAxes) (cflags []string, defines []string) {
	axes = withDefaultOptimization(axes)
	cflags = append(cflags, "-O"+axes.Optimization)
	if axes.DebugInfo {
		cflags = append(cflags, "-g")
	}
	if !axes.Assertions {
		defines = append(defines, "NDEBUG")
	}
	return cflags, defines
}

// BuildAxesCMakeBuildType maps the axes onto the closest CMAKE_BUILD_TYPE. CMake
// offers four presets, so an axis combination outside them is approximated.
func BuildAxesCMakeBuildType(axes BuildAxes) string {
	axes = withDefaultOptimization(axes)
	switch {
	case axes.DebugInfo && axes.Optimization == "0":
		return "Debug"
	case axes.DebugInfo:
		return "RelWithDebInfo"
	case axes.Optimization == optSize:
		return "MinSizeRel"
	default:
		return "Release"
	}
}

// BuildAxesKeySignature returns the build-key material for resolved axes.
func BuildAxesKeySignature(axes BuildAxes) string {
	axes = withDefaultOptimization(axes)
	return fmt.Sprintf("opt=%s;dbg=%s;assert=%s", axes.Optimization, axisName(axes.DebugInfo), axisName(axes.Assertions))
}

func axisName(on bool) string {
	if on {
		return axisOn
	}
	return axisOff
}
