package yaegibase

import (
	"fmt"
	"io"
	"os"

	"github.com/traefik/yaegi/interp"
	"github.com/traefik/yaegi/stdlib"

	"github.com/spock2300/vmake/internal/scriptwatch"
)

func EvalSource(i *interp.Interpreter, source string) error {
	defer scriptwatch.Enter()()
	_, err := i.Eval(source)
	return err
}

func EvalPath(i *interp.Interpreter, importPath string) error {
	defer scriptwatch.Enter()()
	_, err := i.EvalPath(importPath)
	return err
}

func New(extra, filesystem interp.Exports) (*interp.Interpreter, error) {
	return NewWithOptions(interp.Options{Stderr: io.Discard}, extra, filesystem)
}

// NewWithOptions is New with caller-provided interpreter options. Build
// scripts use it to expose local Go packages through a virtual GOPATH while
// keeping yaegi's default stderr sink.
func NewWithOptions(opts interp.Options, extra, filesystem interp.Exports) (*interp.Interpreter, error) {
	if len(opts.Env) == 0 {
		opts.Env = os.Environ()
	}
	i := interp.New(opts)
	for _, exports := range []interp.Exports{stdlib.Symbols, extra, filesystem} {
		if err := i.Use(exports); err != nil {
			return nil, fmt.Errorf("yaegi bindings: %w", err)
		}
	}
	return i, nil
}
