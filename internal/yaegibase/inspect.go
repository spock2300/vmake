package yaegibase

import (
	"fmt"
	"io"
	"os"
	"path"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/traefik/yaegi/interp"
	"github.com/traefik/yaegi/stdlib"

	"github.com/spock2300/vmake/internal/scriptcall"
)

// NewReadOnly limits configuration callbacks to data processing and reads.
// Keep the signatures of deferred build operations so their declarations can
// still be interpreted. This is not an OS sandbox. Repository trust is required
// before any remote code runs, including imported script packages.
func NewReadOnly(opts interp.Options, extra, filesystem interp.Exports) (*interp.Interpreter, error) {
	if len(opts.Env) == 0 {
		opts.Env = os.Environ()
	}
	if opts.Stdin == nil {
		opts.Stdin = strings.NewReader("")
	}
	if opts.Stdout == nil {
		opts.Stdout = io.Discard
	}
	if opts.Stderr == nil {
		opts.Stderr = io.Discard
	}
	i := interp.New(opts)
	bindings := inspectionBindings(filesystem)
	cmd := inspectionExecBindings()
	for name, value := range bindings["os/exec/exec"] {
		if _, ok := cmd[name]; !ok {
			cmd[name] = value
		}
	}
	bindings["os/exec/exec"] = cmd
	if osBindings := bindings["os/os"]; osBindings != nil {
		osBindings["Setenv"] = reflect.ValueOf(func(string, string) error {
			panic(inspectionDenied("os.Setenv"))
		})
		osBindings["Unsetenv"] = reflect.ValueOf(func(string) error {
			panic(inspectionDenied("os.Unsetenv"))
		})
		osBindings["Clearenv"] = reflect.ValueOf(func() {
			panic(inspectionDenied("os.Clearenv"))
		})
	}
	httpBindings := bindings["net/http/http"]
	if httpBindings == nil {
		httpBindings = make(map[string]reflect.Value)
	}
	for name, value := range inspectionHTTPBindings() {
		httpBindings[name] = value
	}
	bindings["net/http/http"] = httpBindings
	bindings["net/http/cookiejar/cookiejar"] = inspectionCookieJarBindings()
	bindings["github.com/spock2300/vmake/internal/yaegibase/yaegibase"] = inspectionInterfaceWrapperBindings()
	for _, key := range []string{"text/template/template", "html/template/template"} {
		templateBindings := bindings[key]
		if templateBindings == nil {
			templateBindings = make(map[string]reflect.Value)
		}
		for name, value := range inspectionTemplateBindings(path.Dir(key)) {
			templateBindings[name] = value
		}
		bindings[key] = templateBindings
	}
	logBindings := bindings["log/log"]
	if logBindings == nil {
		logBindings = make(map[string]reflect.Value)
	}
	logBindings["Logger"] = reflect.ValueOf((*inspectionLogger)(nil))
	logBindings["Default"] = reflect.ValueOf(func() *inspectionLogger {
		panic(inspectionDenied("log.Default"))
	})
	logBindings["New"] = reflect.ValueOf(func(io.Writer, string, int) *inspectionLogger {
		panic(inspectionDenied("log.New"))
	})
	bindings["log/log"] = logBindings
	for _, exports := range []interp.Exports{inspectionStdlib(), inspectionExtraBindings(extra), bindings} {
		if err := i.Use(exports); err != nil {
			return nil, fmt.Errorf("yaegi read-only bindings: %w", err)
		}
	}
	return i, nil
}

var inspectionStdlib = sync.OnceValue(func() interp.Exports {
	return inspectionBindings(stdlib.Symbols)
})

var ErrReadOnlyInspection = scriptcall.ErrReadOnlyInspection

func inspectionDenied(name string) error {
	return scriptcall.ReadOnlyDenied(name)
}

func inspectionExtraBindings(src interp.Exports) interp.Exports {
	out := make(interp.Exports, len(src))
	for key, symbols := range src {
		if key == "." {
			out[key] = symbols
			continue
		}
		pkg := path.Dir(key)
		if strings.HasPrefix(pkg, "github.com/traefik/yaegi/") {
			continue
		}
		bindings := make(map[string]reflect.Value, len(symbols))
		for name, symbol := range symbols {
			if !symbol.IsValid() {
				continue
			}
			if inspectionTypeTouchesPackage(symbol.Type(), "reflect", make(map[reflect.Type]bool)) {
				continue
			}
			bindings[name] = symbol
		}
		out[key] = bindings
	}
	return out
}

func inspectionBindings(src interp.Exports) interp.Exports {
	out := make(interp.Exports)
	for key, symbols := range src {
		if key == "." {
			out[key] = symbols
			continue
		}
		pkg := path.Dir(key)
		if strings.HasPrefix(pkg, "github.com/traefik/yaegi/") {
			continue
		}
		bindings := make(map[string]reflect.Value, len(symbols))
		for name, symbol := range symbols {
			if pkg == "os/exec" && name == "Cmd" {
				continue
			}
			if pkg == "text/scanner" && name == "Scanner" {
				symbol = reflect.ValueOf((*inspectionScanner)(nil))
			} else if pkg == "go/parser" {
				switch name {
				case "ParseFile":
					symbol = reflect.ValueOf(inspectionParseFile)
				case "ParseExprFrom":
					symbol = reflect.ValueOf(inspectionParseExprFrom)
				case "ParseDir":
					symbol = reflect.ValueOf(inspectionParseDir)
				}
			}
			if symbol.Kind() != reflect.Func && !inspectionSymbolAllowed(pkg, symbol) {
				continue
			}
			if pkg == "os" {
				switch name {
				case "Stdin":
					symbol = reflect.ValueOf(strings.NewReader(""))
				case "Stdout", "Stderr":
					symbol = reflect.ValueOf(io.Discard)
				case "Process":
					symbol = reflect.ValueOf((*inspectionProcess)(nil))
				}
			}
			if symbol.Kind() == reflect.Func && !inspectionCallAllowed(pkg, name) {
				symbol = reflect.MakeFunc(symbol.Type(), func([]reflect.Value) []reflect.Value {
					panic(inspectionDenied(pkg + "." + name))
				})
			}
			bindings[name] = symbol
		}
		out[key] = bindings
	}
	return out
}

type inspectionProcess struct {
	Pid int
}

func (p *inspectionProcess) Kill() error {
	panic(inspectionDenied("os.Process.Kill"))
}

func (p *inspectionProcess) Release() error {
	panic(inspectionDenied("os.Process.Release"))
}

func (p *inspectionProcess) Signal(sig os.Signal) error {
	panic(inspectionDenied("os.Process.Signal"))
}

func (p *inspectionProcess) Wait() (*os.ProcessState, error) {
	panic(inspectionDenied("os.Process.Wait"))
}

func (p *inspectionProcess) WithHandle(f func(uintptr)) error {
	panic(inspectionDenied("os.Process.WithHandle"))
}

func inspectionYaegiConstant(symbol reflect.Value) bool {
	if !symbol.IsValid() {
		return false
	}
	t := symbol.Type()
	if t.Kind() != reflect.Ptr {
		return false
	}
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t.PkgPath() != "go/constant" {
		return false
	}
	name := t.Name()
	return name != "" && name[0] >= 'a' && name[0] <= 'z'
}

func inspectionSymbolAllowed(pkg string, symbol reflect.Value) bool {
	if inspectionYaegiConstant(symbol) {
		return true
	}
	switch symbol.Kind() {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128,
		reflect.String:
		return true
	}
	if !inspectionPackageAllowed(pkg) {
		return false
	}
	return !inspectionTypeTouchesPackage(symbol.Type(), "reflect", make(map[reflect.Type]bool))
}

func inspectionTypeTouchesPackage(t reflect.Type, pkg string, seen map[reflect.Type]bool) bool {
	if t == nil {
		return false
	}
	if t.PkgPath() == pkg {
		return true
	}
	if seen[t] {
		return false
	}
	seen[t] = true
	switch t.Kind() {
	case reflect.Ptr, reflect.Slice, reflect.Array, reflect.Map, reflect.Chan:
		return inspectionTypeTouchesPackage(t.Elem(), pkg, seen)
	case reflect.Func:
		for i := 0; i < t.NumIn(); i++ {
			if inspectionTypeTouchesPackage(t.In(i), pkg, seen) {
				return true
			}
		}
		for i := 0; i < t.NumOut(); i++ {
			if inspectionTypeTouchesPackage(t.Out(i), pkg, seen) {
				return true
			}
		}
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			field := t.Field(i)
			if field.IsExported() && inspectionTypeTouchesPackage(field.Type, pkg, seen) {
				return true
			}
		}
	}
	return false
}

type inspectionPackagePolicy struct {
	symbolsAllowed bool
	allCalls       bool
	allowedCalls   []string
	deniedCalls    []string
}

func (p inspectionPackagePolicy) allowsCall(name string) bool {
	if !p.symbolsAllowed {
		return false
	}
	switch {
	case p.allCalls:
		return true
	case len(p.allowedCalls) > 0:
		return slices.Contains(p.allowedCalls, name)
	case len(p.deniedCalls) > 0:
		return !slices.Contains(p.deniedCalls, name)
	default:
		return false
	}
}

var inspectionAllowAllPackage = inspectionPackagePolicy{symbolsAllowed: true, allCalls: true}

var inspectionPolicy = struct {
	packages map[string]inspectionPackagePolicy
	prefixes map[string]inspectionPackagePolicy
}{
	packages: map[string]inspectionPackagePolicy{
		"os": {
			symbolsAllowed: true,
			allowedCalls: []string{
				"ReadFile", "ReadDir", "Readlink", "Stat", "Lstat", "Getwd", "TempDir",
				"IsExist", "IsNotExist", "IsPathSeparator", "IsPermission", "IsTimeout", "SameFile",
				"Getenv", "LookupEnv", "Expand", "ExpandEnv", "Environ", "Executable",
				"UserHomeDir", "UserConfigDir", "UserCacheDir",
			},
		},
		"os/exec": {
			symbolsAllowed: true,
			allowedCalls:   []string{"LookPath"},
		},
		"io/ioutil": {
			symbolsAllowed: true,
			allowedCalls:   []string{"ReadAll", "ReadFile", "ReadDir", "NopCloser"},
		},
		"runtime": {
			symbolsAllowed: true,
			allowedCalls:   []string{"NumCPU", "Version", "Caller", "FuncForPC"},
		},
		"mime": {
			symbolsAllowed: true,
			deniedCalls:    []string{"AddExtensionType"},
		},
		"net/textproto": {
			symbolsAllowed: true,
			deniedCalls:    []string{"Dial", "NewConn"},
		},
		"go/ast": {
			symbolsAllowed: true,
			deniedCalls:    []string{"Print"},
		},
		"go/format": {
			symbolsAllowed: true,
			deniedCalls:    []string{"Node"},
		},
		"bufio":                inspectionAllowAllPackage,
		"bytes":                inspectionAllowAllPackage,
		"cmp":                  inspectionAllowAllPackage,
		"context":              inspectionAllowAllPackage,
		"debug/elf":            inspectionAllowAllPackage,
		"errors":               inspectionAllowAllPackage,
		"fmt":                  inspectionAllowAllPackage,
		"html":                 inspectionAllowAllPackage,
		"io":                   inspectionAllowAllPackage,
		"io/fs":                inspectionAllowAllPackage,
		"maps":                 inspectionAllowAllPackage,
		"mime/quotedprintable": inspectionAllowAllPackage,
		"net/mail":             inspectionAllowAllPackage,
		"net/netip":            inspectionAllowAllPackage,
		"net/url":              inspectionAllowAllPackage,
		"path":                 inspectionAllowAllPackage,
		"path/filepath":        inspectionAllowAllPackage,
		"regexp":               inspectionAllowAllPackage,
		"regexp/syntax":        inspectionAllowAllPackage,
		"slices":               inspectionAllowAllPackage,
		"sort":                 inspectionAllowAllPackage,
		"strconv":              inspectionAllowAllPackage,
		"strings":              inspectionAllowAllPackage,
		"sync":                 inspectionAllowAllPackage,
		"sync/atomic":          inspectionAllowAllPackage,
		"text/scanner":         inspectionAllowAllPackage,
		"text/tabwriter":       inspectionAllowAllPackage,
		"time":                 inspectionAllowAllPackage,
		"unicode":              inspectionAllowAllPackage,
		"unicode/utf8":         inspectionAllowAllPackage,
		"unicode/utf16":        inspectionAllowAllPackage,
		"go/build/constraint":  inspectionAllowAllPackage,
		"go/constant":          inspectionAllowAllPackage,
		"go/parser":            inspectionAllowAllPackage,
		"go/scanner":           inspectionAllowAllPackage,
		"go/token":             inspectionAllowAllPackage,
		"go/version":           inspectionAllowAllPackage,
		"crypto/tls":           {},
	},
	prefixes: map[string]inspectionPackagePolicy{
		"compress":  inspectionAllowAllPackage,
		"container": inspectionAllowAllPackage,
		"encoding":  inspectionAllowAllPackage,
		"hash":      inspectionAllowAllPackage,
		"math":      inspectionAllowAllPackage,
		"image":     inspectionAllowAllPackage,
		"crypto":    inspectionAllowAllPackage,
	},
}

func inspectionPolicyFor(pkg string) (inspectionPackagePolicy, bool) {
	if policy, ok := inspectionPolicy.packages[pkg]; ok {
		return policy, true
	}
	root, _, _ := strings.Cut(pkg, "/")
	policy, ok := inspectionPolicy.prefixes[root]
	return policy, ok
}

func inspectionPackageAllowed(pkg string) bool {
	policy, ok := inspectionPolicyFor(pkg)
	return ok && policy.symbolsAllowed
}

func inspectionCallAllowed(pkg, name string) bool {
	policy, ok := inspectionPolicyFor(pkg)
	return ok && policy.allowsCall(name)
}
