package yaegibase

import (
	"log"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"testing"

	"github.com/traefik/yaegi/interp"

	"github.com/spock2300/vmake/internal/scriptfs"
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
}
