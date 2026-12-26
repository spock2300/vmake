package toolchain

import "reflect"

func PluginYaegiSymbols() map[string]reflect.Value {
	return map[string]reflect.Value{
		"Toolchain":          reflect.ValueOf((*Toolchain)(nil)),
		"ToolchainDef":       reflect.ValueOf((*ToolchainDef)(nil)),
		"DefinitionError":    reflect.ValueOf((*DefinitionError)(nil)),
		"Tools":              reflect.ValueOf((*Tools)(nil)),
		"InstallConfig":      reflect.ValueOf((*InstallConfig)(nil)),
		"ToolchainSource":    reflect.ValueOf((*ToolchainSource)(nil)),
		"Manager":            reflect.ValueOf((*Manager)(nil)),
		"OnMissingToolchain": reflect.ValueOf((*OnMissingToolchain)(nil)),

		"GetManager":         reflect.ValueOf(GetManager),
		"Install":            reflect.ValueOf(Install),
		"GetBuiltinHost":     reflect.ValueOf(GetBuiltinHost),
		"ResolveToolPath":    reflect.ValueOf(ResolveToolPath),
		"ValidateToolchain":  reflect.ValueOf(ValidateToolchain),
		"LoadToolchainDef":   reflect.ValueOf(LoadToolchainDef),
		"ScanRepoToolchains": reflect.ValueOf(ScanRepoToolchains),
	}
}
