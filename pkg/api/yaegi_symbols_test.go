package api

import (
	"errors"
	"go/importer"
	"go/token"
	"go/types"
	"reflect"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/scriptcall"
)

func TestYaegiSymbolsAllowlistAndTransitiveTypeClosure(t *testing.T) {
	const (
		apiPkgPath       = "github.com/spock2300/vmake/pkg/api"
		repoModulePrefix = "github.com/spock2300/vmake/"
	)

	syms := YaegiSymbols()
	if len(syms) == 0 {
		t.Fatal("YaegiSymbols() returned empty map")
	}

	var sc *types.Scope
	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "source", nil)
	if pkg, err := imp.Import(apiPkgPath); err == nil {
		sc = pkg.Scope()
	} else if pkg, err := importer.Default().Import(apiPkgPath); err == nil {
		sc = pkg.Scope()
	}

	allowedTypes := make(map[reflect.Type]bool)
	for name, v := range syms {
		if !v.IsValid() {
			t.Fatalf("symbol %q has invalid reflect.Value", name)
		}
		isTypeSymbol := v.Kind() == reflect.Ptr && v.IsNil()
		if isTypeSymbol {
			allowedTypes[v.Type()] = true
			allowedTypes[v.Type().Elem()] = true
		} else {
			switch v.Kind() {
			case reflect.Func, reflect.Interface, reflect.Map, reflect.Slice, reflect.Chan:
				if v.IsNil() {
					t.Errorf("symbol %q has nil %s value", name, v.Kind())
				}
			}
		}

		if sc != nil {
			obj := sc.Lookup(name)
			if obj == nil {
				t.Errorf("YaegiSymbols() contains %q which does not exist in pkg/api", name)
				continue
			}
			if !obj.Exported() {
				t.Errorf("YaegiSymbols() contains unexported symbol %q", name)
			}
			if _, ok := obj.(*types.TypeName); ok && !isTypeSymbol {
				t.Errorf("type symbol %q must be registered as typed nil pointer (*T)(nil), got %v", name, v)
			}
			if _, ok := obj.(*types.TypeName); !ok && isTypeSymbol {
				t.Errorf("non-type symbol %q has nil pointer value", name)
			}
		}
	}

	seen := make(map[reflect.Type]bool)
	var walkType func(where string, typ reflect.Type)
	walkType = func(where string, typ reflect.Type) {
		if typ == nil || seen[typ] {
			return
		}
		seen[typ] = true

		if pkgPath := typ.PkgPath(); pkgPath != "" {
			if pkgPath == apiPkgPath {
				if typ.Name() != "" && !allowedTypes[typ] {
					t.Errorf("%s references non-allowlisted pkg/api type %s", where, typ)
				}
			} else if strings.HasPrefix(pkgPath, repoModulePrefix) {
				t.Errorf("%s leaks internal/engine type %s.%s", where, pkgPath, typ.Name())
			}
		}

		switch typ.Kind() {
		case reflect.Ptr, reflect.Slice, reflect.Array, reflect.Chan:
			walkType(where, typ.Elem())
		case reflect.Map:
			walkType(where, typ.Key())
			walkType(where, typ.Elem())
		case reflect.Func:
			for i := 0; i < typ.NumIn(); i++ {
				walkType(where, typ.In(i))
			}
			for i := 0; i < typ.NumOut(); i++ {
				walkType(where, typ.Out(i))
			}
		case reflect.Struct:
			for i := 0; i < typ.NumField(); i++ {
				f := typ.Field(i)
				if f.IsExported() {
					walkType(where+"."+f.Name, f.Type)
				}
			}
		case reflect.Interface:
			for i := 0; i < typ.NumMethod(); i++ {
				m := typ.Method(i)
				if m.IsExported() {
					walkType(where+"."+m.Name, m.Type)
				}
			}
		}
	}

	for name, v := range syms {
		typ := v.Type()
		walkType(name, typ)
		if v.Kind() == reflect.Ptr && v.IsNil() {
			elem := typ.Elem()
			walkType(name, elem)
			for _, owner := range []reflect.Type{typ, elem} {
				for i := 0; i < owner.NumMethod(); i++ {
					m := owner.Method(i)
					if m.IsExported() {
						walkType(name+"."+m.Name, m.Type)
					}
				}
			}
			if elem.Kind() == reflect.Struct {
				for i := 0; i < elem.NumField(); i++ {
					f := elem.Field(i)
					if f.IsExported() {
						walkType(name+"."+f.Name, f.Type)
					}
				}
			}
		} else {
			for i := 0; i < typ.NumMethod(); i++ {
				m := typ.Method(i)
				if m.IsExported() {
					walkType(name+"."+m.Name, m.Type)
				}
			}
		}
	}

	for name := range syms {
		if strings.HasPrefix(name, "Bind") {
			t.Errorf("host-only Bind* symbol %q is exposed in YaegiSymbols()", name)
		}
	}
	for _, forbidden := range []string{
		"SnapshotTarget",
		"NewPackage",
		"NewBuildContext",
		"NewConfigContext",
		"NewConfigContextWithPackage",
		"NewDepConfigContext",
		"NewCleanContext",
		"NewConfigAccessor",
		"NewTargetRegistry",
		"PkgDirs",
		"Platform",
		"BuildAxes",
		"ResolveBuildAxes",
		"DefaultFlags",
		"DefaultBuildFlags",
		"BuiltInGlobalOptions",
		"ConfigToDefines",
		"ConfigToHeader",
		"WriteConfigHeader",
		"Version",
		"Constraint",
		"Requires",
		"RequireInfo",
		"PostLinkStep",
		"GenRule",
		"InstallItem",
		"DepOptionDefault",
		"LocalContainerID",
		"IsLocalPackageID",
		"LocalRelPath",
		"CanonicalizePackageRef",
		"ValidatePackageRef",
		"ValidateContainerID",
		"CrossUnitOutputEdge",
		"ParseCrossUnitOutputRef",
		"YaegiSymbols",
	} {
		if _, exists := syms[forbidden]; exists {
			t.Errorf("host-only symbol %q must not be in YaegiSymbols()", forbidden)
		}
	}
}

func TestYaegiSymbolsReadOnlyComplete(t *testing.T) {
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
}
