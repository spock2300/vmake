package toolchain

import (
	"slices"
	"testing"
)

var toolchainScriptMethodAllowlist = map[string][]string{
	"DefinitionError": {
		"Error",
		"Name",
		"Path",
		"Unwrap",
	},
	"Manager": {
		"AddGlobalCFlags",
		"AddGlobalCxxFlags",
		"AddGlobalLdFlags",
		"AddGlobalLinks",
		"GetDefaultToolchain",
		"GetGlobalCFlags",
		"GetGlobalCxxFlags",
		"GetGlobalLdFlags",
		"GetGlobalLinks",
		"GetToolchain",
		"ListToolchains",
		"RegisterRepo",
		"RegisterToolchain",
		"ResolveToolPath",
		"SelectToolchain",
		"SetOnMissing",
		"ToolchainErrors",
	},
	"Toolchain": {
		"CommandEnv",
		"Env",
		"MakeTool",
	},
	"ToolchainDef": {
		"InstallDir",
		"Installation",
		"ToToolchain",
		"Validate",
	},
	"Tools": {
		"Entries",
	},
}

func TestToolchainScriptMethodManifestMatchesVisibleSurface(t *testing.T) {
	visible := make(map[string][]string)
	for name, value := range PluginYaegiSymbols() {
		if !value.IsValid() {
			continue
		}
		typ := value.Type()
		if typ.NumMethod() == 0 {
			continue
		}
		methods := make([]string, 0, typ.NumMethod())
		for i := 0; i < typ.NumMethod(); i++ {
			methods = append(methods, typ.Method(i).Name)
		}
		slices.Sort(methods)
		visible[name] = methods
	}
	for typeName, methods := range toolchainScriptMethodAllowlist {
		if _, ok := visible[typeName]; !ok {
			t.Errorf("allowlist names unregistered type %q", typeName)
			continue
		}
		for i := 1; i < len(methods); i++ {
			if methods[i-1] >= methods[i] {
				t.Errorf("allowlist/%s is not sorted and unique", typeName)
				break
			}
		}
	}
	for typeName, methods := range visible {
		expected := toolchainScriptMethodAllowlist[typeName]
		if !slices.Equal(expected, methods) {
			t.Errorf("%s visible=%v, allowlist=%v; host-only helpers belong on Bind* functions", typeName, methods, expected)
		}
	}
}
