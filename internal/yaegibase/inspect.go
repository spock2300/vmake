package yaegibase

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"reflect"
	"strings"
	"sync"

	"github.com/traefik/yaegi/interp"
	"github.com/traefik/yaegi/stdlib"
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
	for _, exports := range []interp.Exports{inspectionStdlib(), inspectionBindings(extra), bindings} {
		if err := i.Use(exports); err != nil {
			return nil, fmt.Errorf("yaegi read-only bindings: %w", err)
		}
	}
	return i, nil
}

var inspectionStdlib = sync.OnceValue(func() interp.Exports {
	return inspectionBindings(stdlib.Symbols)
})

var ErrReadOnlyInspection = errors.New("read-only inspection")

func inspectionDenied(name string) error {
	return fmt.Errorf("%s is unavailable during %w", name, ErrReadOnlyInspection)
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
			if pkg == "github.com/spock2300/vmake/pkg/toolchain" && name == "Manager" {
				symbol = reflect.ValueOf((*inspectionManager)(nil))
			} else if pkg == "text/scanner" && name == "Scanner" {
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

func inspectionPackageAllowed(pkg string) bool {
	switch pkg {
	case "os", "os/exec", "io/ioutil",
		"github.com/spock2300/vmake/pkg/api", "github.com/spock2300/vmake/pkg/toolchain",
		"runtime", "bufio", "bytes", "cmp", "context", "debug/elf", "errors", "fmt", "html", "io", "io/fs",
		"maps", "mime", "mime/quotedprintable", "net/mail", "net/netip", "net/textproto",
		"net/url", "path", "path/filepath", "regexp", "regexp/syntax", "slices", "sort",
		"strconv", "strings", "sync", "sync/atomic", "text/scanner", "text/tabwriter",
		"time", "unicode", "unicode/utf8", "unicode/utf16",
		"go/ast", "go/build/constraint", "go/constant", "go/format", "go/parser",
		"go/scanner", "go/token", "go/version":
		return true
	}
	switch strings.SplitN(pkg, "/", 2)[0] {
	case "compress", "container", "encoding", "hash", "math", "image":
		return true
	case "crypto":
		return pkg != "crypto/tls"
	}
	return false
}

func inspectionCallAllowed(pkg, name string) bool {
	switch pkg {
	case "os":
		switch name {
		case "ReadFile", "ReadDir", "Readlink", "Stat", "Lstat", "Getwd", "TempDir",
			"IsExist", "IsNotExist", "IsPathSeparator", "IsPermission", "IsTimeout", "SameFile",
			"Getenv", "LookupEnv", "Expand", "ExpandEnv", "Environ", "Executable",
			"UserHomeDir", "UserConfigDir", "UserCacheDir":
			return true
		}
	case "os/exec":
		return name == "LookPath"
	case "io/ioutil":
		return name == "ReadAll" || name == "ReadFile" || name == "ReadDir" || name == "NopCloser"
	case "github.com/spock2300/vmake/pkg/api":
		switch name {
		case "CopyDir", "CopyDirIfExists", "CopyDirWithFilter", "CopyFile", "WriteConfigHeader",
			"ApplyKConfigPatches", "NewBuildContext", "NewCleanContext", "YaegiSymbols":
			return false
		}
		return true
	case "github.com/spock2300/vmake/pkg/toolchain":
		return name != "Install" && name != "GetManager"
	case "runtime":
		return name == "NumCPU" || name == "Version" || name == "Caller" || name == "FuncForPC"
	case "mime":
		return name != "AddExtensionType"
	case "net/textproto":
		return name != "Dial" && name != "NewConn"
	case "bufio", "bytes", "cmp", "context", "debug/elf", "errors", "fmt", "html", "io", "io/fs", "maps",
		"mime/quotedprintable", "net/mail", "net/netip", "net/url", "path", "path/filepath",
		"regexp", "regexp/syntax", "slices", "sort", "strconv", "strings", "sync",
		"sync/atomic", "text/scanner", "text/tabwriter", "time", "unicode",
		"unicode/utf8", "unicode/utf16":
		return true
	case "go/ast":
		return name != "Print"
	case "go/format":
		return name != "Node"
	case "go/build/constraint", "go/constant", "go/parser", "go/scanner", "go/token", "go/version":
		return true
	}
	switch strings.SplitN(pkg, "/", 2)[0] {
	case "compress", "container", "encoding", "hash", "math", "image":
		return true
	case "crypto":
		return pkg != "crypto/tls"
	}
	return false
}
