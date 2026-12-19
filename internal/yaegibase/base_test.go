package yaegibase

import (
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/traefik/yaegi/interp"
	"github.com/traefik/yaegi/stdlib"

	"github.com/spock2300/vmake/internal/scriptfs"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestControlledSymbols(t *testing.T) {
	bindings := scriptfs.New(t.TempDir()).Exports()
	for _, mode := range []string{"trusted", "inspection"} {
		t.Run(mode, func(t *testing.T) {
			var i *interp.Interpreter
			var err error
			if mode == "inspection" {
				i, err = NewReadOnly(interp.Options{}, nil, bindings)
			} else {
				i, err = New(nil, bindings)
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(i.Symbols("syscall")) != 0 || len(i.Symbols("github.com/traefik/yaegi/stdlib/unrestricted")) != 0 {
				t.Error("unrestricted process control exported")
			}
			logSyms := i.Symbols("log")["log"]
			if i.Symbols("os")["os"]["Exit"].Pointer() == reflect.ValueOf(os.Exit).Pointer() ||
				logSyms["Fatal"].Pointer() == reflect.ValueOf(log.Fatal).Pointer() ||
				logSyms["Default"].Pointer() == reflect.ValueOf(log.Default).Pointer() ||
				logSyms["Logger"].Type() == reflect.TypeFor[*log.Logger]() {
				t.Error("real process exit exported")
			}
			if mode == "inspection" && i.Symbols("os/exec")["os/exec"]["Cmd"].Type() == reflect.TypeFor[*exec.Cmd]() {
				t.Error("inspection exposes executable Cmd methods")
			}
		})
	}
}

func TestReadOnlyBindingsExcludeSideEffects(t *testing.T) {
	i, err := NewReadOnly(interp.Options{}, nil, scriptfs.New(t.TempDir()).Exports())
	if err != nil {
		t.Fatal(err)
	}
	osSyms := i.Symbols("os")["os"]
	for name, real := range map[string]any{
		"WriteFile": os.WriteFile,
		"OpenFile":  os.OpenFile,
		"Create":    os.Create,
		"Mkdir":     os.Mkdir,
		"MkdirAll":  os.MkdirAll,
		"Remove":    os.Remove,
		"RemoveAll": os.RemoveAll,
		"Rename":    os.Rename,
		"Symlink":   os.Symlink,
		"Chdir":     os.Chdir,
		"Exit":      os.Exit,
	} {
		sym, ok := osSyms[name]
		if !ok {
			t.Fatalf("os symbol %s missing", name)
		}
		if sym.Kind() != reflect.Func {
			t.Fatalf("os.%s kind = %s, want func", name, sym.Kind())
		}
		if sym.Pointer() == reflect.ValueOf(real).Pointer() {
			t.Fatalf("os.%s exposes real function", name)
		}
	}
	for _, name := range []string{"ReadFile", "ReadDir", "Stat", "Lstat", "Getenv", "LookupEnv", "Environ"} {
		if _, ok := osSyms[name]; !ok {
			t.Fatalf("read-only os symbol %s missing", name)
		}
	}
	if got := i.Symbols("reflect")["reflect"]["ValueOf"]; got.IsValid() && got.Pointer() == reflect.ValueOf(reflect.ValueOf).Pointer() {
		t.Fatal("reflect.ValueOf is allowed in read-only inspection")
	}
	if got := i.Symbols("net/http")["http"]["Get"]; got.IsValid() && got.Pointer() == reflect.ValueOf(http.Get).Pointer() {
		t.Fatal("net/http.Get exposes the real network entry point")
	}
	if got := i.Symbols("os/exec")["os/exec"]["Command"]; got.IsValid() && got.Pointer() == reflect.ValueOf(exec.Command).Pointer() {
		t.Fatal("os/exec.Command exposes the real process entry point")
	}
	if got := i.Symbols("os")["os"]["Process"]; got.IsValid() && got.Type() == reflect.TypeFor[*os.Process]() {
		t.Fatal("os.Process exposes the real process type")
	}
}

func TestInspectionPreservesStdlibConstantsAndAllowedFunctions(t *testing.T) {
	bindings := inspectionStdlib()
	for key, symbols := range stdlib.Symbols {
		if key == "." {
			continue
		}
		pkg := key[:strings.LastIndex(key, "/")]
		current := bindings[key]
		for name, symbol := range symbols {
			if symbol.Kind() == reflect.Func {
				if !inspectionCallAllowed(pkg, name) {
					continue
				}
				got, ok := current[name]
				if pkg == "go/parser" && (name == "ParseFile" || name == "ParseExprFrom" || name == "ParseDir") {
					if !ok || got.Kind() != reflect.Func || got.Pointer() == symbol.Pointer() {
						t.Errorf("go/parser.%s must be wrapped to gate Trace mode", name)
					}
					continue
				}
				if !ok || got.Kind() != reflect.Func || got.Pointer() != symbol.Pointer() {
					t.Errorf("allowed pure function %s.%s was wrapped or dropped", pkg, name)
				}
				continue
			}
			constant := inspectionYaegiConstant(symbol)
			if !constant {
				switch symbol.Kind() {
				case reflect.Bool,
					reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
					reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
					reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128,
					reflect.String:
					constant = true
				}
			}
			if constant {
				if _, ok := current[name]; !ok {
					t.Errorf("constant %s.%s (%s) was dropped", pkg, name, symbol.Type())
				}
			}
		}
	}
	if got := bindings["net/http/http"]["MethodGet"]; !got.IsValid() {
		t.Fatal("net/http.MethodGet missing from read-only bindings")
	}
	if got := bindings["text/scanner/scanner"]["Scanner"].Type(); got == stdlib.Symbols["text/scanner/scanner"]["Scanner"].Type() {
		t.Fatal("text/scanner.Scanner exposes the default host stderr error handler")
	}
	for pkg, names := range map[string][]string{
		"go/ast/ast":         {"Print"},
		"go/format/format":   {"Node"},
		"go/printer/printer": {"Fprint"},
	} {
		for _, name := range names {
			real := stdlib.Symbols[pkg][name]
			got := bindings[pkg][name]
			if got.Kind() != reflect.Func || got.Pointer() == real.Pointer() {
				t.Errorf("unsafe host-stream function %s.%s was not gated", pkg, name)
			}
		}
	}
}

func TestInspectionManagerMethodsDenied(t *testing.T) {
	realType := reflect.TypeOf((*toolchain.Manager)(nil))
	wrapperType := reflect.TypeOf((*inspectionManager)(nil))
	if realType.NumMethod() != wrapperType.NumMethod() {
		t.Fatalf("inspectionManager exposes %d methods, toolchain.Manager has %d", wrapperType.NumMethod(), realType.NumMethod())
	}
	for i := 0; i < realType.NumMethod(); i++ {
		name := realType.Method(i).Name
		method, ok := wrapperType.MethodByName(name)
		if !ok {
			t.Fatalf("inspectionManager missing Manager method %s", name)
		}
		args := make([]reflect.Value, method.Type.NumIn())
		args[0] = reflect.New(wrapperType.Elem())
		for j := 1; j < len(args); j++ {
			args[j] = reflect.Zero(method.Type.In(j))
		}
		func() {
			defer func() {
				r := recover()
				if r == nil {
					t.Fatalf("inspectionManager.%s did not panic", name)
				}
				err, ok := r.(error)
				if !ok || !strings.Contains(err.Error(), "read-only inspection") {
					t.Fatalf("inspectionManager.%s panic = %v, want read-only inspection", name, r)
				}
			}()
			if method.Type.IsVariadic() {
				method.Func.CallSlice(args)
			} else {
				method.Func.Call(args)
			}
		}()
	}
	exports := interp.Exports{"github.com/spock2300/vmake/pkg/toolchain/toolchain": toolchain.YaegiSymbols()}
	bindings := inspectionBindings(exports)["github.com/spock2300/vmake/pkg/toolchain/toolchain"]
	if got := bindings["Manager"].Type(); got != wrapperType {
		t.Fatalf("read-only toolchain.Manager type = %v, want %v", got, wrapperType)
	}
}

func TestInspectionProcessMethodsDenied(t *testing.T) {
	p := &inspectionProcess{Pid: os.Getpid()}
	for name, call := range map[string]func(){
		"Kill":       func() { _ = p.Kill() },
		"Release":    func() { _ = p.Release() },
		"Signal":     func() { _ = p.Signal(os.Kill) },
		"Wait":       func() { _, _ = p.Wait() },
		"WithHandle": func() { _ = p.WithHandle(func(uintptr) {}) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				r := recover()
				if r == nil {
					t.Fatalf("%s did not panic", name)
				}
				err, ok := r.(error)
				if !ok || !errors.Is(err, ErrReadOnlyInspection) || !strings.Contains(err.Error(), "read-only inspection") {
					t.Fatalf("%s panic = %v, want read-only inspection", name, r)
				}
			}()
			call()
		})
	}
}
