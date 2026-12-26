package api

import (
	"reflect"

	"github.com/spock2300/vmake/internal/scriptcall"
)

func YaegiSymbols() map[string]reflect.Value {
	return map[string]reflect.Value{
		"ActionContext":     reflect.ValueOf((*ActionContext)(nil)),
		"ActionFunc":        reflect.ValueOf((*ActionFunc)(nil)),
		"BuildContext":      reflect.ValueOf((*BuildContext)(nil)),
		"BuildFunc":         reflect.ValueOf((*BuildFunc)(nil)),
		"BuildScriptError":  reflect.ValueOf((*BuildScriptError)(nil)),
		"ChipProfile":       reflect.ValueOf((*ChipProfile)(nil)),
		"CleanContext":      reflect.ValueOf((*CleanContext)(nil)),
		"CleanFunc":         reflect.ValueOf((*CleanFunc)(nil)),
		"Cmd":               reflect.ValueOf((*Cmd)(nil)),
		"Condition":         reflect.ValueOf((*Condition)(nil)),
		"ConfigContext":     reflect.ValueOf((*ConfigContext)(nil)),
		"ConfigFunc":        reflect.ValueOf((*ConfigFunc)(nil)),
		"ConfigureDepsFunc": reflect.ValueOf((*ConfigureDepsFunc)(nil)),
		"CopyFilter":        reflect.ValueOf((*CopyFilter)(nil)),
		"DepConfigContext":  reflect.ValueOf((*DepConfigContext)(nil)),
		"Diagnostic":        reflect.ValueOf((*Diagnostic)(nil)),
		"KConfigEntry":      reflect.ValueOf((*KConfigEntry)(nil)),
		"KConfigResult":     reflect.ValueOf((*KConfigResult)(nil)),
		"Option":            reflect.ValueOf((*Option)(nil)),
		"OptionType":        reflect.ValueOf((*OptionType)(nil)),
		"Package":           reflect.ValueOf((*Package)(nil)),
		"RenderResult":      reflect.ValueOf((*RenderResult)(nil)),
		"RequireCase":       reflect.ValueOf((*RequireCase)(nil)),
		"Target":            reflect.ValueOf((*Target)(nil)),
		"TargetKind":        reflect.ValueOf((*TargetKind)(nil)),

		"All":               reflect.ValueOf(All),
		"Any":               reflect.ValueOf(Any),
		"Case":              reflect.ValueOf(Case),
		"Cases":             reflect.ValueOf(Cases),
		"CopyDir":           reflect.ValueOf(CopyDir),
		"CopyDirIfExists":   reflect.ValueOf(CopyDirIfExists),
		"CopyDirWithFilter": reflect.ValueOf(CopyDirWithFilter),
		"CopyFile":          reflect.ValueOf(CopyFile),
		"Default":           reflect.ValueOf(Default),
		"Enabled":           reflect.ValueOf(Enabled),
		"Eq":                reflect.ValueOf(Eq),
		"HostExeName":       reflect.ValueOf(HostExeName),
		"In":                reflect.ValueOf(In),
		"MatchPatterns":     reflect.ValueOf(MatchPatterns),
		"Ne":                reflect.ValueOf(Ne),
		"Not":               reflect.ValueOf(Not),
		"NotIn":             reflect.ValueOf(NotIn),
		"TargetFilename":    reflect.ValueOf(TargetFilename),

		"AssertionsOptionName":   reflect.ValueOf(AssertionsOptionName),
		"ChipOptionName":         reflect.ValueOf(ChipOptionName),
		"DebugInfoOptionName":    reflect.ValueOf(DebugInfoOptionName),
		"OptimizationOptionName": reflect.ValueOf(OptimizationOptionName),
		"OptionBool":             reflect.ValueOf(OptionBool),
		"OptionChoice":           reflect.ValueOf(OptionChoice),
		"OptionInt":              reflect.ValueOf(OptionInt),
		"OptionString":           reflect.ValueOf(OptionString),
		"TargetBinary":           reflect.ValueOf(TargetBinary),
		"TargetOSOptionName":     reflect.ValueOf(TargetOSOptionName),
		"TargetObject":           reflect.ValueOf(TargetObject),
		"TargetShared":           reflect.ValueOf(TargetShared),
		"TargetStatic":           reflect.ValueOf(TargetStatic),
		"TargetTripleOptionName": reflect.ValueOf(TargetTripleOptionName),
		"TargetVoid":             reflect.ValueOf(TargetVoid),
		"ToolchainOptionName":    reflect.ValueOf(ToolchainOptionName),
	}
}

var readOnlyAllowedFuncs = map[string]bool{
	"All":            true,
	"Any":            true,
	"Case":           true,
	"Cases":          true,
	"Default":        true,
	"Enabled":        true,
	"Eq":             true,
	"HostExeName":    true,
	"In":             true,
	"MatchPatterns":  true,
	"Ne":             true,
	"Not":            true,
	"NotIn":          true,
	"TargetFilename": true,
}

var readOnlyDeniedFuncs = map[string]bool{
	"CopyDir":           true,
	"CopyDirIfExists":   true,
	"CopyDirWithFilter": true,
	"CopyFile":          true,
}

func BindReadOnlyYaegiSymbols() map[string]reflect.Value {
	syms := YaegiSymbols()
	for name, val := range syms {
		if val.Kind() == reflect.Func && !readOnlyAllowedFuncs[name] {
			syms[name] = scriptcall.DenyReadOnlyFunc(val, "github.com/spock2300/vmake/pkg/api."+name)
		}
	}
	return syms
}
