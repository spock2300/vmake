package toolchain

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/scriptcall"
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
	for name, value := range YaegiSymbols() {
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

func TestToolchainReadOnlySymbolsAndManagerShadow(t *testing.T) {
	syms := YaegiSymbols()
	roSyms := BindReadOnlyYaegiSymbols()

	for name := range readOnlyAllowedFuncs {
		if readOnlyDeniedFuncs[name] {
			t.Errorf("symbol %q is in both readOnlyAllowedFuncs and readOnlyDeniedFuncs", name)
		}
		v, ok := syms[name]
		if !ok || v.Kind() != reflect.Func {
			t.Errorf("readOnlyAllowedFuncs names non-func symbol %q", name)
		}
	}
	for name := range readOnlyDeniedFuncs {
		v, ok := syms[name]
		if !ok || v.Kind() != reflect.Func {
			t.Errorf("readOnlyDeniedFuncs names non-func symbol %q", name)
		}
	}
	for name, v := range syms {
		if v.Kind() != reflect.Func {
			continue
		}
		if !readOnlyAllowedFuncs[name] && !readOnlyDeniedFuncs[name] {
			t.Errorf("func symbol %q must be classified in readOnlyAllowedFuncs or readOnlyDeniedFuncs", name)
		}
		ro := roSyms[name]
		if readOnlyAllowedFuncs[name] {
			if ro.Pointer() != v.Pointer() {
				t.Errorf("allowed read-only func %q was unexpectedly wrapped", name)
			}
			continue
		}
		if ro.Pointer() == v.Pointer() {
			t.Fatalf("denied read-only func %q exposed real implementation", name)
		}
		args := make([]reflect.Value, ro.Type().NumIn())
		for i := range args {
			args[i] = reflect.Zero(ro.Type().In(i))
		}
		func() {
			defer func() {
				r := recover()
				err, ok := r.(error)
				if !ok || !errors.Is(err, scriptcall.ErrReadOnlyInspection) {
					t.Errorf("denied func %q panic = %v, want ErrReadOnlyInspection", name, r)
				}
			}()
			if ro.Type().IsVariadic() {
				ro.CallSlice(args)
			} else {
				ro.Call(args)
			}
		}()
	}

	realType := reflect.TypeFor[*Manager]()
	shadowType := reflect.TypeFor[*readOnlyManager]()
	if roSyms["Manager"].Type() != shadowType {
		t.Fatalf("read-only Manager type = %v, want %v", roSyms["Manager"].Type(), shadowType)
	}
	if realType.NumMethod() != shadowType.NumMethod() {
		t.Fatalf("readOnlyManager exposes %d methods, Manager has %d", shadowType.NumMethod(), realType.NumMethod())
	}
	for i := 0; i < realType.NumMethod(); i++ {
		hostMethod := realType.Method(i)
		shadowMethod, ok := shadowType.MethodByName(hostMethod.Name)
		if !ok {
			t.Fatalf("readOnlyManager missing Manager method %s", hostMethod.Name)
		}
		if hostMethod.Type.NumIn() != shadowMethod.Type.NumIn() || hostMethod.Type.NumOut() != shadowMethod.Type.NumOut() || hostMethod.Type.IsVariadic() != shadowMethod.Type.IsVariadic() {
			t.Fatalf("readOnlyManager.%s signature shape mismatch", hostMethod.Name)
		}
		for j := 1; j < hostMethod.Type.NumIn(); j++ {
			if hostMethod.Type.In(j) != shadowMethod.Type.In(j) {
				t.Fatalf("readOnlyManager.%s arg %d = %v, want %v", hostMethod.Name, j, shadowMethod.Type.In(j), hostMethod.Type.In(j))
			}
		}
		for j := 0; j < hostMethod.Type.NumOut(); j++ {
			if hostMethod.Type.Out(j) != shadowMethod.Type.Out(j) {
				t.Fatalf("readOnlyManager.%s result %d = %v, want %v", hostMethod.Name, j, shadowMethod.Type.Out(j), hostMethod.Type.Out(j))
			}
		}
		args := make([]reflect.Value, shadowMethod.Type.NumIn())
		args[0] = reflect.New(shadowType.Elem())
		for j := 1; j < len(args); j++ {
			args[j] = reflect.Zero(shadowMethod.Type.In(j))
		}
		func() {
			defer func() {
				r := recover()
				err, ok := r.(error)
				if !ok || !errors.Is(err, scriptcall.ErrReadOnlyInspection) || !strings.Contains(err.Error(), "read-only inspection") {
					t.Fatalf("readOnlyManager.%s panic = %v, want read-only inspection", hostMethod.Name, r)
				}
			}()
			if shadowMethod.Type.IsVariadic() {
				shadowMethod.Func.CallSlice(args)
			} else {
				shadowMethod.Func.Call(args)
			}
		}()
	}
}
