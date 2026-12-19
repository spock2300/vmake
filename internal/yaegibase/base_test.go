package yaegibase

import (
	"log"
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
