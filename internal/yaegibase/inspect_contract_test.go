package yaegibase

import (
	"context"
	"errors"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"text/scanner"
	texttemplate "text/template"

	"github.com/traefik/yaegi/stdlib"

	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestInspectionPolicyAllowlistEquivalent(t *testing.T) {
	for key, symbols := range stdlib.Symbols {
		if key == "." {
			continue
		}
		pkg := key[:strings.LastIndex(key, "/")]
		if strings.HasPrefix(pkg, "github.com/traefik/yaegi/") {
			continue
		}
		if got, want := inspectionPackageAllowed(pkg), referenceInspectionPackageAllowed(pkg); got != want {
			t.Errorf("inspectionPackageAllowed(%q) = %v, want %v", pkg, got, want)
		}
		for name := range symbols {
			if got, want := inspectionCallAllowed(pkg, name), referenceInspectionCallAllowed(pkg, name); got != want {
				t.Errorf("inspectionCallAllowed(%q, %q) = %v, want %v", pkg, name, got, want)
			}
		}
	}
	for _, test := range []struct {
		pkg   string
		name  string
		allow bool
	}{
		{"os", "ReadFile", true},
		{"os", "WriteFile", false},
		{"os", "Process", false},
		{"os/exec", "LookPath", true},
		{"os/exec", "Command", false},
		{"os/exec", "Cmd", false},
		{"io/ioutil", "NopCloser", true},
		{"io/ioutil", "WriteFile", false},
		{"github.com/spock2300/vmake/pkg/api", "CopyFile", false},
		{"github.com/spock2300/vmake/pkg/api", "NewBuildContext", false},
		{"github.com/spock2300/vmake/pkg/api", "AnyOtherSymbol", true},
		{"github.com/spock2300/vmake/pkg/toolchain", "Install", false},
		{"github.com/spock2300/vmake/pkg/toolchain", "GetManager", false},
		{"github.com/spock2300/vmake/pkg/toolchain", "NewManager", true},
		{"runtime", "NumCPU", true},
		{"runtime", "GOMAXPROCS", false},
		{"mime", "AddExtensionType", false},
		{"mime", "TypeByExtension", true},
		{"net/textproto", "Dial", false},
		{"net/textproto", "NewConn", false},
		{"net/textproto", "CanonicalMIMEHeaderKey", true},
		{"go/ast", "Print", false},
		{"go/ast", "Inspect", true},
		{"go/format", "Node", false},
		{"go/format", "Source", true},
		{"crypto/sha256", "New", true},
		{"crypto/tls", "Dial", false},
		{"compress/gzip", "NewReader", true},
		{"container/list", "New", true},
		{"encoding/json", "Unmarshal", true},
		{"hash/crc32", "ChecksumIEEE", true},
		{"math/big", "NewInt", true},
		{"image/png", "Decode", true},
		{"net/http", "Get", false},
		{"reflect", "ValueOf", false},
		{"syscall", "Exec", false},
		{"unknown/package", "Anything", false},
	} {
		if got := inspectionCallAllowed(test.pkg, test.name); got != test.allow {
			t.Errorf("inspectionCallAllowed(%q, %q) = %v, want %v", test.pkg, test.name, got, test.allow)
		}
	}
	for pkg, want := range map[string]bool{
		"os": true, "os/exec": true, "io/ioutil": true,
		"github.com/spock2300/vmake/pkg/api": true, "github.com/spock2300/vmake/pkg/toolchain": true,
		"runtime": true, "go/ast": true, "go/format": true, "go/build/constraint": true,
		"crypto/tls": false, "net/http": false, "reflect": false, "syscall": false,
		"compression": false, "mathx": false,
	} {
		if got := inspectionPackageAllowed(pkg); got != want {
			t.Errorf("inspectionPackageAllowed(%q) = %v, want %v", pkg, got, want)
		}
	}
}

func referenceInspectionPackageAllowed(pkg string) bool {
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

func referenceInspectionCallAllowed(pkg, name string) bool {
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

func TestInspectionPolicyTableConsistency(t *testing.T) {
	check := func(scope string, pkg string, policy inspectionPackagePolicy) {
		if policy.allCalls && (len(policy.allowedCalls) > 0 || len(policy.deniedCalls) > 0) {
			t.Errorf("%s %q mixes allCalls with explicit call lists", scope, pkg)
		}
		if len(policy.allowedCalls) > 0 && len(policy.deniedCalls) > 0 {
			t.Errorf("%s %q mixes allowed and denied call lists", scope, pkg)
		}
		if !policy.symbolsAllowed && (policy.allCalls || len(policy.allowedCalls) > 0 || len(policy.deniedCalls) > 0) {
			t.Errorf("%s %q denies symbols but configures calls", scope, pkg)
		}
		if len(policy.allowedCalls) > 0 && !policy.symbolsAllowed {
			t.Errorf("%s %q allows calls without symbols", scope, pkg)
		}
	}
	for pkg, policy := range inspectionPolicy.packages {
		check("package", pkg, policy)
	}
	for prefix, policy := range inspectionPolicy.prefixes {
		check("prefix", prefix, policy)
		if !policy.allCalls || !policy.symbolsAllowed {
			t.Errorf("prefix %q must allow all symbols and calls", prefix)
		}
	}
	for key, symbols := range stdlib.Symbols {
		if key == "." {
			continue
		}
		pkg := key[:strings.LastIndex(key, "/")]
		if strings.HasPrefix(pkg, "github.com/traefik/yaegi/") {
			continue
		}
		for name, symbol := range symbols {
			if symbol.Kind() == reflect.Func && inspectionCallAllowed(pkg, name) && !inspectionPackageAllowed(pkg) {
				t.Errorf("function %s.%s allowed while package %q is denied", pkg, name, pkg)
			}
			if symbol.Kind() != reflect.Func && !symbol.IsValid() {
				t.Errorf("invalid symbol %s.%s", pkg, name)
			}
		}
	}
	for pkg, policy := range inspectionPolicy.packages {
		if !policy.symbolsAllowed {
			continue
		}
		for _, name := range policy.allowedCalls {
			if !inspectionCallAllowed(pkg, name) || !inspectionPackageAllowed(pkg) {
				t.Errorf("explicit allow %s.%s not reflected by policy", pkg, name)
			}
		}
		for _, name := range policy.deniedCalls {
			if inspectionCallAllowed(pkg, name) {
				t.Errorf("explicit deny %s.%s not reflected by policy", pkg, name)
			}
		}
	}
	if inspectionCallAllowed("crypto/tls", "Dial") || inspectionPackageAllowed("crypto/tls") {
		t.Error("crypto/tls must remain denied")
	}
}

type inspectionErasedSlots struct {
	in  map[int]bool
	out map[int]bool
}

type inspectionTypeContract struct {
	name          string
	shadow        reflect.Type
	host          reflect.Type
	deniedMethods []string
	deniedFields  []string
	erasedMethods map[string]inspectionErasedSlots
	erasedFields  map[string]bool
}

func TestInspectionShadowTypeContracts(t *testing.T) {
	baseMapping := inspectionContractMapping()
	textMapping := cloneInspectionMapping(baseMapping)
	textMapping[reflect.TypeFor[*inspectionTemplate]()] = reflect.TypeFor[*texttemplate.Template]()
	htmlMapping := cloneInspectionMapping(baseMapping)
	htmlMapping[reflect.TypeFor[*inspectionTemplate]()] = reflect.TypeFor[*template.Template]()

	contracts := []inspectionTypeContract{
		{name: "os.Process", shadow: reflect.TypeFor[*inspectionProcess](), host: reflect.TypeFor[*os.Process]()},
		{
			name:          "os/exec.Cmd",
			shadow:        reflect.TypeFor[*inspectionCmd](),
			host:          reflect.TypeFor[*exec.Cmd](),
			deniedFields:  []string{"ExtraFiles", "SysProcAttr", "ProcessState", "Err", "Cancel", "WaitDelay"},
			erasedFields:  nil,
			erasedMethods: nil,
		},
		{name: "text/scanner.Scanner", shadow: reflect.TypeFor[*inspectionScanner](), host: reflect.TypeFor[*scanner.Scanner]()},
		{name: "toolchain.Manager", shadow: reflect.TypeFor[*inspectionManager](), host: reflect.TypeFor[*toolchain.Manager]()},
		{name: "net/http.Header", shadow: reflect.TypeOf(inspectionHeader(nil)), host: reflect.TypeFor[http.Header]()},
		{name: "net/http.SameSite", shadow: reflect.TypeOf(inspectionSameSite(0)), host: reflect.TypeFor[http.SameSite]()},
		{name: "net/http.Cookie", shadow: reflect.TypeFor[*inspectionCookie](), host: reflect.TypeFor[*http.Cookie]()},
		{
			name:   "net/http.Request",
			shadow: reflect.TypeFor[*inspectionRequest](),
			host:   reflect.TypeFor[*http.Request](),
			erasedFields: map[string]bool{
				"MultipartForm": true,
				"TLS":           true,
			},
			erasedMethods: map[string]inspectionErasedSlots{
				"FormFile":        {out: map[int]bool{0: true, 1: true}},
				"MultipartReader": {out: map[int]bool{0: true}},
			},
		},
		{
			name:         "net/http.Response",
			shadow:       reflect.TypeFor[*inspectionResponse](),
			host:         reflect.TypeFor[*http.Response](),
			erasedFields: map[string]bool{"TLS": true},
		},
		{
			name:   "net/http.Client",
			shadow: reflect.TypeFor[*inspectionClient](),
			host:   reflect.TypeFor[*http.Client](),
			erasedFields: map[string]bool{
				"Transport":     true,
				"CheckRedirect": true,
				"Jar":           true,
			},
		},
		{
			name:   "net/http.Transport",
			shadow: reflect.TypeFor[*inspectionTransport](),
			host:   reflect.TypeFor[*http.Transport](),
			erasedFields: map[string]bool{
				"Proxy":                  true,
				"OnProxyConnectResponse": true,
				"DialContext":            true,
				"Dial":                   true,
				"DialTLSContext":         true,
				"DialTLS":                true,
				"TLSClientConfig":        true,
				"TLSNextProto":           true,
				"GetProxyConnectHeader":  true,
				"HTTP2":                  true,
				"Protocols":              true,
			},
			erasedMethods: map[string]inspectionErasedSlots{
				"NewClientConn": {out: map[int]bool{0: true}},
			},
		},
		{name: "net/http.RoundTripper", shadow: reflect.TypeOf((*inspectionRoundTripper)(nil)).Elem(), host: reflect.TypeFor[http.RoundTripper]()},
		{name: "net/http.CookieJar", shadow: reflect.TypeOf((*inspectionCookieJar)(nil)).Elem(), host: reflect.TypeFor[http.CookieJar]()},
		{name: "cookiejar.PublicSuffixList", shadow: reflect.TypeOf((*inspectionPublicSuffixList)(nil)).Elem(), host: reflect.TypeFor[cookiejar.PublicSuffixList]()},
		{name: "cookiejar.Options", shadow: reflect.TypeFor[*inspectionCookieOptions](), host: reflect.TypeFor[*cookiejar.Options]()},
		{name: "cookiejar.Jar", shadow: reflect.TypeFor[*inspectionJar](), host: reflect.TypeFor[*cookiejar.Jar]()},
		{
			name:          "text/template.Template",
			shadow:        reflect.TypeFor[*inspectionTemplate](),
			host:          reflect.TypeFor[*texttemplate.Template](),
			deniedMethods: []string{"Copy", "ErrorContext"},
			erasedFields:  map[string]bool{"Tree": true},
			erasedMethods: map[string]inspectionErasedSlots{
				"AddParseTree": {in: map[int]bool{1: true}},
			},
		},
		{
			name:         "html/template.Template",
			shadow:       reflect.TypeFor[*inspectionTemplate](),
			host:         reflect.TypeFor[*template.Template](),
			erasedFields: map[string]bool{"Tree": true},
			erasedMethods: map[string]inspectionErasedSlots{
				"AddParseTree": {in: map[int]bool{1: true}},
			},
		},
		{name: "template.FuncMap", shadow: reflect.TypeOf(inspectionFuncMap(nil)), host: reflect.TypeFor[texttemplate.FuncMap]()},
		{name: "template.ExecError", shadow: reflect.TypeFor[inspectionExecError](), host: reflect.TypeFor[texttemplate.ExecError]()},
		{name: "html/template.ErrorCode", shadow: reflect.TypeOf(inspectionErrorCode(0)), host: reflect.TypeFor[template.ErrorCode]()},
		{
			name:         "html/template.Error",
			shadow:       reflect.TypeFor[*inspectionTemplateError](),
			host:         reflect.TypeFor[*template.Error](),
			erasedFields: map[string]bool{"Node": true},
		},
		{name: "html/template.HTML", shadow: reflect.TypeOf(inspectionHTML("")), host: reflect.TypeFor[template.HTML]()},
		{name: "html/template.HTMLAttr", shadow: reflect.TypeOf(inspectionHTMLAttr("")), host: reflect.TypeFor[template.HTMLAttr]()},
		{name: "html/template.CSS", shadow: reflect.TypeOf(inspectionCSS("")), host: reflect.TypeFor[template.CSS]()},
		{name: "html/template.JS", shadow: reflect.TypeOf(inspectionJS("")), host: reflect.TypeFor[template.JS]()},
		{name: "html/template.JSStr", shadow: reflect.TypeOf(inspectionJSStr("")), host: reflect.TypeFor[template.JSStr]()},
		{name: "html/template.URL", shadow: reflect.TypeOf(inspectionURL("")), host: reflect.TypeFor[template.URL]()},
		{name: "html/template.Srcset", shadow: reflect.TypeOf(inspectionSrcset("")), host: reflect.TypeFor[template.Srcset]()},
		{name: "log.Logger", shadow: reflect.TypeFor[*inspectionLogger](), host: reflect.TypeFor[*log.Logger]()},
	}
	for _, contract := range contracts {
		t.Run(contract.name, func(t *testing.T) {
			mapping := baseMapping
			if contract.name == "text/template.Template" {
				mapping = textMapping
			} else if contract.name == "html/template.Template" {
				mapping = htmlMapping
			}
			checkInspectionTypeContract(t, contract, mapping)
		})
	}
}

func cloneInspectionMapping(in map[reflect.Type]reflect.Type) map[reflect.Type]reflect.Type {
	out := make(map[reflect.Type]reflect.Type, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func inspectionContractMapping() map[reflect.Type]reflect.Type {
	return map[reflect.Type]reflect.Type{
		reflect.TypeFor[*inspectionProcess]():                     reflect.TypeFor[*os.Process](),
		reflect.TypeFor[*inspectionCmd]():                         reflect.TypeFor[*exec.Cmd](),
		reflect.TypeFor[*inspectionScanner]():                     reflect.TypeFor[*scanner.Scanner](),
		reflect.TypeFor[*inspectionManager]():                     reflect.TypeFor[*toolchain.Manager](),
		reflect.TypeOf(inspectionHeader(nil)):                     reflect.TypeFor[http.Header](),
		reflect.TypeOf(inspectionSameSite(0)):                     reflect.TypeFor[http.SameSite](),
		reflect.TypeFor[*inspectionCookie]():                      reflect.TypeFor[*http.Cookie](),
		reflect.TypeFor[*inspectionRequest]():                     reflect.TypeFor[*http.Request](),
		reflect.TypeFor[*inspectionResponse]():                    reflect.TypeFor[*http.Response](),
		reflect.TypeFor[*inspectionClient]():                      reflect.TypeFor[*http.Client](),
		reflect.TypeFor[*inspectionTransport]():                   reflect.TypeFor[*http.Transport](),
		reflect.TypeOf((*inspectionRoundTripper)(nil)).Elem():     reflect.TypeFor[http.RoundTripper](),
		reflect.TypeOf((*inspectionCookieJar)(nil)).Elem():        reflect.TypeFor[http.CookieJar](),
		reflect.TypeOf((*inspectionPublicSuffixList)(nil)).Elem(): reflect.TypeFor[cookiejar.PublicSuffixList](),
		reflect.TypeFor[*inspectionCookieOptions]():               reflect.TypeFor[*cookiejar.Options](),
		reflect.TypeFor[*inspectionJar]():                         reflect.TypeFor[*cookiejar.Jar](),
		reflect.TypeOf(inspectionFuncMap(nil)):                    reflect.TypeFor[texttemplate.FuncMap](),
		reflect.TypeFor[inspectionExecError]():                    reflect.TypeFor[texttemplate.ExecError](),
		reflect.TypeOf(inspectionErrorCode(0)):                    reflect.TypeFor[template.ErrorCode](),
		reflect.TypeFor[*inspectionTemplateError]():               reflect.TypeFor[*template.Error](),
		reflect.TypeOf(inspectionHTML("")):                        reflect.TypeFor[template.HTML](),
		reflect.TypeOf(inspectionHTMLAttr("")):                    reflect.TypeFor[template.HTMLAttr](),
		reflect.TypeOf(inspectionCSS("")):                         reflect.TypeFor[template.CSS](),
		reflect.TypeOf(inspectionJS("")):                          reflect.TypeFor[template.JS](),
		reflect.TypeOf(inspectionJSStr("")):                       reflect.TypeFor[template.JSStr](),
		reflect.TypeOf(inspectionURL("")):                         reflect.TypeFor[template.URL](),
		reflect.TypeOf(inspectionSrcset("")):                      reflect.TypeFor[template.Srcset](),
		reflect.TypeFor[*inspectionLogger]():                      reflect.TypeFor[*log.Logger](),
	}
}

func checkInspectionTypeContract(t *testing.T, contract inspectionTypeContract, mapping map[reflect.Type]reflect.Type) {
	t.Helper()
	if !inspectionTypesMatch(contract.shadow, contract.host, mapping, false) {
		t.Fatalf("%s shadow type %v does not map to host type %v", contract.name, contract.shadow, contract.host)
	}
	deniedMethods := make(map[string]bool, len(contract.deniedMethods))
	for _, name := range contract.deniedMethods {
		deniedMethods[name] = true
	}
	deniedFields := make(map[string]bool, len(contract.deniedFields))
	for _, name := range contract.deniedFields {
		deniedFields[name] = true
	}
	shadowInterface := contract.shadow.Kind() == reflect.Interface
	hostInterface := contract.host.Kind() == reflect.Interface
	for i := 0; i < contract.shadow.NumMethod(); i++ {
		shadowMethod := contract.shadow.Method(i)
		hostMethod, ok := contract.host.MethodByName(shadowMethod.Name)
		if !ok {
			t.Errorf("%s exposes extra method %s", contract.name, shadowMethod.Name)
			continue
		}
		erased := contract.erasedMethods[shadowMethod.Name]
		checkInspectionMethodSignature(t, contract.name, shadowMethod.Name, shadowMethod, hostMethod, shadowInterface, hostInterface, mapping, erased)
	}
	for i := 0; i < contract.host.NumMethod(); i++ {
		hostMethod := contract.host.Method(i)
		if _, ok := contract.shadow.MethodByName(hostMethod.Name); ok {
			continue
		}
		if !deniedMethods[hostMethod.Name] {
			t.Errorf("%s missing host method %s (must be explicitly denied or implemented)", contract.name, hostMethod.Name)
		}
	}
	for name := range deniedMethods {
		if _, ok := contract.shadow.MethodByName(name); ok {
			t.Errorf("%s exposes denied method %s", contract.name, name)
		}
	}
	if contract.shadow.Kind() == reflect.Ptr {
		contract.shadow = contract.shadow.Elem()
	}
	if contract.host.Kind() == reflect.Ptr {
		contract.host = contract.host.Elem()
	}
	if contract.shadow.Kind() != reflect.Struct || contract.host.Kind() != reflect.Struct {
		return
	}
	shadowFields := inspectionExportedFields(contract.shadow)
	hostFields := inspectionExportedFields(contract.host)
	for name, hostType := range hostFields {
		if deniedFields[name] {
			if _, ok := shadowFields[name]; ok {
				t.Errorf("%s exposes denied field %s", contract.name, name)
			}
			continue
		}
		shadowType, ok := shadowFields[name]
		if !ok {
			t.Errorf("%s missing host field %s (%v)", contract.name, name, hostType)
			continue
		}
		if !inspectionTypesMatch(shadowType, hostType, mapping, contract.erasedFields[name]) {
			t.Errorf("%s field %s type = %v, want host-compatible %v", contract.name, name, shadowType, hostType)
		}
	}
	for name, shadowType := range shadowFields {
		if _, ok := hostFields[name]; !ok {
			t.Errorf("%s exposes extra field %s (%v)", contract.name, name, shadowType)
		}
	}
	for name := range deniedFields {
		if _, ok := shadowFields[name]; ok {
			t.Errorf("%s exposes denied field %s", contract.name, name)
		}
	}
}

func inspectionExportedFields(t reflect.Type) map[string]reflect.Type {
	fields := make(map[string]reflect.Type)
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if field.IsExported() {
			fields[field.Name] = field.Type
		}
	}
	return fields
}

func checkInspectionMethodSignature(t *testing.T, typeName, methodName string, shadowMethod, hostMethod reflect.Method, shadowInterface, hostInterface bool, mapping map[reflect.Type]reflect.Type, erased inspectionErasedSlots) {
	t.Helper()
	shadowParams, shadowResults, shadowVariadic := inspectionMethodSignature(shadowMethod, shadowInterface)
	hostParams, hostResults, hostVariadic := inspectionMethodSignature(hostMethod, hostInterface)
	if shadowVariadic != hostVariadic || len(shadowParams) != len(hostParams) || len(shadowResults) != len(hostResults) {
		t.Errorf("%s.%s signature shape mismatch: shadow=%v host=%v", typeName, methodName, shadowMethod.Type, hostMethod.Type)
		return
	}
	for i := range shadowParams {
		if !inspectionTypesMatch(shadowParams[i], hostParams[i], mapping, erased.in[i]) {
			t.Errorf("%s.%s parameter %d type = %v, want host-compatible %v", typeName, methodName, i, shadowParams[i], hostParams[i])
		}
	}
	for i := range shadowResults {
		if !inspectionTypesMatch(shadowResults[i], hostResults[i], mapping, erased.out[i]) {
			t.Errorf("%s.%s result %d type = %v, want host-compatible %v", typeName, methodName, i, shadowResults[i], hostResults[i])
		}
	}
}

func inspectionMethodSignature(method reflect.Method, isInterface bool) ([]reflect.Type, []reflect.Type, bool) {
	start := 1
	if isInterface {
		start = 0
	}
	params := make([]reflect.Type, 0, method.Type.NumIn()-start)
	for i := start; i < method.Type.NumIn(); i++ {
		params = append(params, method.Type.In(i))
	}
	results := make([]reflect.Type, 0, method.Type.NumOut())
	for i := 0; i < method.Type.NumOut(); i++ {
		results = append(results, method.Type.Out(i))
	}
	return params, results, method.Type.IsVariadic()
}

func inspectionTypesMatch(shadow, host reflect.Type, mapping map[reflect.Type]reflect.Type, wildcard bool) bool {
	if shadow == nil || host == nil {
		return shadow == host
	}
	if wildcard && shadow.Kind() == reflect.Interface && shadow.NumMethod() == 0 {
		return true
	}
	if hostType, ok := mapping[shadow]; ok {
		return host == hostType
	}
	if shadow == host {
		return true
	}
	if shadow.Kind() != host.Kind() {
		return false
	}
	switch shadow.Kind() {
	case reflect.Ptr:
		return inspectionTypesMatch(shadow.Elem(), host.Elem(), mapping, false)
	case reflect.Slice:
		return inspectionTypesMatch(shadow.Elem(), host.Elem(), mapping, false)
	case reflect.Array:
		return shadow.Len() == host.Len() && inspectionTypesMatch(shadow.Elem(), host.Elem(), mapping, false)
	case reflect.Map:
		return inspectionTypesMatch(shadow.Key(), host.Key(), mapping, false) && inspectionTypesMatch(shadow.Elem(), host.Elem(), mapping, false)
	case reflect.Chan:
		return shadow.ChanDir() == host.ChanDir() && inspectionTypesMatch(shadow.Elem(), host.Elem(), mapping, false)
	case reflect.Func:
		if shadow.IsVariadic() != host.IsVariadic() || shadow.NumIn() != host.NumIn() || shadow.NumOut() != host.NumOut() {
			return false
		}
		for i := 0; i < shadow.NumIn(); i++ {
			if !inspectionTypesMatch(shadow.In(i), host.In(i), mapping, false) {
				return false
			}
		}
		for i := 0; i < shadow.NumOut(); i++ {
			if !inspectionTypesMatch(shadow.Out(i), host.Out(i), mapping, false) {
				return false
			}
		}
		return true
	case reflect.Interface:
		if shadow.NumMethod() != host.NumMethod() {
			return false
		}
		for i := 0; i < shadow.NumMethod(); i++ {
			shadowMethod := shadow.Method(i)
			hostMethod, ok := host.MethodByName(shadowMethod.Name)
			if !ok {
				return false
			}
			params, results, variadic := inspectionMethodSignature(shadowMethod, true)
			hostParams, hostResults, hostVariadic := inspectionMethodSignature(hostMethod, true)
			if variadic != hostVariadic || len(params) != len(hostParams) || len(results) != len(hostResults) {
				return false
			}
			for j := range params {
				if !inspectionTypesMatch(params[j], hostParams[j], mapping, false) {
					return false
				}
			}
			for j := range results {
				if !inspectionTypesMatch(results[j], hostResults[j], mapping, false) {
					return false
				}
			}
		}
		return true
	default:
		return shadow.PkgPath() == host.PkgPath() && shadow.Name() == host.Name()
	}
}

func TestInspectionHTTPTemplateHostAPIContract(t *testing.T) {
	httpBindings := inspectionHTTPBindings()
	for name, want := range map[string]reflect.Type{
		"Header":    reflect.TypeFor[*inspectionHeader](),
		"Request":   reflect.TypeFor[*inspectionRequest](),
		"Response":  reflect.TypeFor[*inspectionResponse](),
		"Client":    reflect.TypeFor[*inspectionClient](),
		"Transport": reflect.TypeFor[*inspectionTransport](),
		"Cookie":    reflect.TypeFor[*inspectionCookie](),
	} {
		got, ok := httpBindings[name]
		if !ok || got.Type() != want {
			t.Errorf("http binding %s type = %v, want %v", name, got.Type(), want)
		}
	}
	for _, pkg := range []string{"text/template", "html/template"} {
		bindings := inspectionTemplateBindings(pkg)
		if got := bindings["Template"].Type(); got != reflect.TypeFor[*inspectionTemplate]() {
			t.Errorf("%s Template binding type = %v", pkg, got)
		}
		if got := bindings["FuncMap"].Type(); got != reflect.TypeFor[*inspectionFuncMap]() {
			t.Errorf("%s FuncMap binding type = %v", pkg, got)
		}
	}

	header := inspectionHeader{"X-Test": {"one"}}
	header.Set("content-type", "application/json")
	header.Add("X-Test", "two")
	hostHeader := http.Header{"X-Test": {"one"}}
	hostHeader.Set("content-type", "application/json")
	hostHeader.Add("X-Test", "two")
	if !reflect.DeepEqual(map[string][]string(header), map[string][]string(hostHeader)) {
		t.Errorf("Header semantics differ: %v vs %v", header, hostHeader)
	}
	if got := header.Clone(); reflect.TypeOf(got) != reflect.TypeOf(inspectionHeader(nil)) || got.Get("Content-Type") != "application/json" {
		t.Errorf("Header.Clone mismatch: %v", got)
	}

	cookie := &inspectionCookie{Name: "session", Value: "abc", Path: "/", Secure: true, HttpOnly: true, SameSite: inspectionSameSiteLaxMode}
	hostCookie := &http.Cookie{Name: "session", Value: "abc", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode}
	if cookie.String() != hostCookie.String() || (cookie.Valid() == nil) != (hostCookie.Valid() == nil) {
		t.Errorf("Cookie semantics differ: %q/%v vs %q/%v", cookie.String(), cookie.Valid(), hostCookie.String(), hostCookie.Valid())
	}
	parsedCookie, err := inspectionParseSetCookie(hostCookie.String())
	if err != nil || parsedCookie.Name != cookie.Name || parsedCookie.Value != cookie.Value {
		t.Errorf("ParseSetCookie mismatch: %+v %v", parsedCookie, err)
	}

	req, err := inspectionNewRequest("GET", "https://example.com/path?q=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Test", "orig")
	clone := req.Clone(context.Background())
	clone.Header.Set("X-Test", "clone")
	if req.Header.Get("X-Test") != "orig" || clone.Header.Get("X-Test") != "clone" {
		t.Errorf("Request.Clone header isolation failed: req=%q clone=%q", req.Header.Get("X-Test"), clone.Header.Get("X-Test"))
	}
	with := req.WithContext(context.Background())
	with.Header.Set("X-Test", "shared")
	if req.Header.Get("X-Test") != "shared" {
		t.Error("Request.WithContext did not share header")
	}
	req.AddCookie(&inspectionCookie{Name: "sid", Value: "abc"})
	gotCookie, err := req.Cookie("sid")
	if err != nil || gotCookie == nil || gotCookie.Value != "abc" {
		t.Errorf("Request.Cookie mismatch: %+v %v", gotCookie, err)
	}

	resp := &inspectionResponse{Header: inspectionHeader{"Set-Cookie": {"sid=xyz; Path=/; HttpOnly"}}}
	respCookies := resp.Cookies()
	if len(respCookies) != 1 || respCookies[0].Name != "sid" || respCookies[0].Value != "xyz" || !respCookies[0].HttpOnly {
		t.Errorf("Response.Cookies mismatch: %+v", respCookies)
	}
	if _, err := (&inspectionResponse{}).Location(); !errors.Is(err, http.ErrNoLocation) {
		t.Errorf("Response.Location missing ErrNoLocation: %v", err)
	}

	textTmpl := inspectionTemplateWrap(texttemplate.New("sample"))
	htmlTmpl := inspectionTemplateWrap(template.New("sample"))
	if textTmpl.Name() != "sample" || htmlTmpl.Name() != "sample" {
		t.Errorf("Template.Name mismatch: %q %q", textTmpl.Name(), htmlTmpl.Name())
	}
	textClone, err := textTmpl.Clone()
	if err != nil || textClone.Name() != "sample" {
		t.Errorf("Template.Clone mismatch: %+v %v", textClone, err)
	}
	for _, test := range []struct {
		pkg  string
		name string
		got  string
		want string
	}{
		{"text/template", "HTMLEscapeString", inspectionTemplateBindings("text/template")["HTMLEscapeString"].Interface().(func(string) string)("<x&>"), texttemplate.HTMLEscapeString("<x&>")},
		{"html/template", "HTMLEscapeString", inspectionTemplateBindings("html/template")["HTMLEscapeString"].Interface().(func(string) string)("<x&>"), template.HTMLEscapeString("<x&>")},
		{"text/template", "JSEscapeString", inspectionTemplateBindings("text/template")["JSEscapeString"].Interface().(func(string) string)("a'b"), texttemplate.JSEscapeString("a'b")},
		{"html/template", "JSEscapeString", inspectionTemplateBindings("html/template")["JSEscapeString"].Interface().(func(string) string)("a'b"), template.JSEscapeString("a'b")},
	} {
		if test.got != test.want {
			t.Errorf("%s.%s = %q, want %q", test.pkg, test.name, test.got, test.want)
		}
	}

	denied := map[string]func(){
		"Request.Write":              func() { _ = req.Write(io.Discard) },
		"Request.WriteProxy":         func() { _ = req.WriteProxy(io.Discard) },
		"Request.ParseMultipartForm": func() { _ = req.ParseMultipartForm(1) },
		"Response.Write":             func() { _ = resp.Write(io.Discard) },
		"Client.Get":                 func() { _, _ = (&inspectionClient{}).Get("https://example.com") },
		"Transport.RoundTrip":        func() { _, _ = (&inspectionTransport{}).RoundTrip(req) },
		"Template.Execute":           func() { _ = textTmpl.Execute(io.Discard, nil) },
		"Template.ExecuteTemplate":   func() { _ = textTmpl.ExecuteTemplate(io.Discard, "sample", nil) },
		"Template.Parse":             func() { _, _ = textTmpl.Parse("{{.}}") },
		"Template.ParseFiles":        func() { _, _ = textTmpl.ParseFiles("x") },
		"Template.ParseGlob":         func() { _, _ = textTmpl.ParseGlob("*") },
		"Template.AddParseTree":      func() { _, _ = textTmpl.AddParseTree("x", nil) },
		"Logger.Print":               func() { (&inspectionLogger{}).Print("x") },
		"Logger.SetOutput":           func() { (&inspectionLogger{}).SetOutput(io.Discard) },
		"Cmd.Run":                    func() { _ = (&inspectionCmd{}).Run() },
		"Cmd.Start":                  func() { _ = (&inspectionCmd{}).Start() },
	}
	for name, call := range denied {
		t.Run(name, func(t *testing.T) {
			defer func() {
				r := recover()
				if r == nil {
					t.Fatalf("%s did not panic", name)
				}
				err, ok := r.(error)
				if !ok || !errors.Is(err, ErrReadOnlyInspection) {
					t.Fatalf("%s panic = %v, want read-only inspection", name, r)
				}
			}()
			call()
		})
	}
}
