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

func TestYaegiSymbolsComplete(t *testing.T) {
	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "source", nil)
	pkg, err := imp.Import("github.com/spock2300/vmake/pkg/api")
	if err != nil {
		imp = importer.Default()
		pkg, err = imp.Import("github.com/spock2300/vmake/pkg/api")
		if err != nil {
			t.Skipf("cannot import pkg/api: %v", err)
		}
	}

	syms := YaegiSymbols()
	sc := pkg.Scope()

	hostOnly := map[string]bool{
		"SnapshotTarget":          true,
		"LocalContainerID":        true,
		"IsLocalPackageID":        true,
		"LocalRelPath":            true,
		"CanonicalizePackageRef":  true,
		"ValidatePackageRef":      true,
		"ValidateContainerID":     true,
		"CrossUnitOutputEdge":     true,
		"ParseCrossUnitOutputRef": true,
	}

	var missing []string
	for _, name := range sc.Names() {
		if hostOnly[name] || strings.HasPrefix(name, "Bind") {
			continue
		}
		o := sc.Lookup(name)
		if !o.Exported() {
			continue
		}

		switch o.(type) {
		case *types.Func:
			if _, ok := syms[name]; !ok {
				missing = append(missing, name+" (func)")
			}
		case *types.Var:
			if _, ok := syms[name]; !ok {
				missing = append(missing, name+" (var)")
			}
		case *types.Const:
			if _, ok := syms[name]; !ok {
				missing = append(missing, name+" (const)")
			}
		case *types.TypeName:
			if _, ok := syms[name]; !ok {
				missing = append(missing, name+" (type)")
			}
		}
	}

	if len(missing) > 0 {
		t.Errorf("YaegiSymbols() is missing %d exported symbols:\n  %s",
			len(missing), strings.Join(missing, "\n  "))
	}

	for name := range syms {
		if sc.Lookup(name) == nil {
			t.Errorf("YaegiSymbols() has extra symbol %q not in pkg/api", name)
		}
	}
}

func TestYaegiSymbolsNotNil(t *testing.T) {
	syms := YaegiSymbols()
	for _, name := range []string{
		"BindBuildRuntime", "SnapshotTarget", "BindSelectVersion",
		"LocalContainerID", "IsLocalPackageID", "LocalRelPath",
		"CanonicalizePackageRef", "ValidatePackageRef", "ValidateContainerID",
	} {
		if _, exists := syms[name]; exists {
			t.Fatalf("native function %s is exposed to scripts", name)
		}
	}
	for name, v := range syms {
		if !v.IsValid() {
			t.Errorf("symbol %q has invalid reflect.Value", name)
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
