package buildscript

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestScriptRuntimeBindings(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"build.go": `package main
import ("context"; "os"; "os/exec"; "github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package) {
	wd, _ := os.Getwd()
	if exec.Command("tool").Dir != wd || exec.CommandContext(context.Background(), "tool").Dir != wd { panic("wrong exec dir") }
	os.Exit(1)
}`})
	_, err := LoadBuildScript(&Source{Name: "demo", Dir: dir, Remote: false}, nil)
	var scriptErr *api.BuildScriptError
	if !errors.As(err, &scriptErr) || scriptErr.Package != "demo" || !strings.Contains(err.Error(), "os.Exit(1)") {
		t.Fatalf("Main: %v", err)
	}
}

func TestScriptProcessControlRejectedBeforeEval(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for name, fragment := range map[string]string{
		"parameter":  `func bad(f *files.File) { f.Chdir() }`,
		"assignment": `func bad() { var f *files.File; f, _ = files.Open("."); f.Chdir() }`,
		"field":      `func bad(x struct{ Dir *files.File }) { x.Dir.Chdir() }`,
		"alias":      `type Handle = files.File; func bad(f *Handle) { _ = f.Chdir }`,
		"method":     `var bad = (*files.File).Chdir`,
		"embedded":   `type Handle struct{ *files.File }; func bad(f Handle) { f.Chdir() }`,
		"shadow":     `func bad(files *files.File) { files.Chdir() }`,
		"interface":  `func bad(f interface{ Chdir() error }) { f.Chdir() }`,
		"other file": `func bad() { openDirectory().Chdir() }`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"build.go": "package main\nimport files \"os\"\n" + fragment,
				"other.go": `package main; import files "os"; func openDirectory() *files.File { return files.Stdin }`,
			})
			_, err := LoadBuildScript(&Source{Name: "demo", Dir: dir, Remote: false}, nil)
			if err == nil || !regexp.MustCompile(`build\.go:3:[0-9]+: .*File\.Chdir.*ActionContext\.Cmd`).MatchString(err.Error()) {
				t.Fatalf("unsafe selector: %v", err)
			}
		})
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"build.go":         `package main; import _ "demo/helper"`,
		"helper/unsafe.go": `package helper; import raw "syscall"; func Exit() { raw.Exit(0) }`,
	})
	src := Source{Name: "demo", Dir: dir, Remote: false}
	src.Script.ModulePath, src.Script.ModuleRoot = "demo", dir
	for _, unsupported := range []string{"flag", "testing"} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"build.go": fmt.Sprintf("package main\nimport (_ %q; \"github.com/spock2300/vmake/pkg/api\")\nfunc Main(p *api.Package) {}", unsupported),
		})
		_, err := LoadBuildScript(&Source{Name: "demo", Dir: dir, Remote: false}, nil)
		if err == nil || !strings.Contains(err.Error(), unsupported) || !strings.Contains(err.Error(), "not supported") || !strings.Contains(err.Error(), "build.go:2:") {
			t.Errorf("%s import: %v", unsupported, err)
		}
	}
	for _, load := range []func(*Source, ScriptTrustChecker) (*api.Package, error){LoadBuildScript, InspectBuildScript} {
		_, err := load(&src, nil)
		if err == nil || !strings.Contains(err.Error(), `import "syscall" is not supported`) || !strings.Contains(err.Error(), "unsafe.go") || !strings.Contains(err.Error(), "os/exec") {
			t.Errorf("helper import: %v", err)
		}
	}
}

func TestReadOnlyHTTPWrappersMatchStandardSemantics(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"build.go": `package main
import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/build/constraint"
	"go/constant"
	"go/format"
	"go/version"
	"html"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/http"
	"net/http/cookiejar"
	"net/mail"
	"net/netip"
	"net/textproto"
	"net/url"
	"regexp/syntax"
	"strings"
	"text/scanner"
	"text/tabwriter"
	htmltemplate "html/template"
	texttemplate "text/template"
	"github.com/spock2300/vmake/pkg/api"
)
type concreteRT struct{}
func (concreteRT) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 201, Header: http.Header{"X-RT": []string{req.Method}}}, nil
}
type concreteJar struct{}
func (concreteJar) Cookies(u *url.URL) []*http.Cookie { return []*http.Cookie{{Name: "jar", Value: u.Path}} }
func (concreteJar) SetCookies(u *url.URL, cookies []*http.Cookie) {}
func goVersionCompare() int { return version.Compare("go1.24", "go1.25") }
func constantExact() string { return constant.MakeString("abc").ExactString() }
func Main(p *api.Package) {
	h := http.Header{}
	h.Set("content-type", "application/json")
	h.Add("x-test", "one")
	h.Add("X-Test", "two")
	cloned := h.Clone()
	h.Del("content-type")
	h.Set("content-type", "text/plain")
	hv := strings.Join(h.Values("x-test"), ",")
	cloneGet := cloned.Get("Content-Type")
	afterDel := h.Get("Content-Type")
	hd := http.Header{"A": []string{"1"}}
	hd.Del("a")
	delEmpty := hd.Get("A")

	req := &http.Request{Header: http.Header{}}
	req.SetBasicAuth("user", "pa:ss")
	bu, bp, bok := req.BasicAuth()
	head := req.Header.Get("authorization")
	lower := &http.Request{Header: http.Header{"Authorization": []string{"basic dXNlcjpwYXNz"}}}
	lu, lp, lok := lower.BasicAuth()
	bad := &http.Request{Header: http.Header{"Authorization": []string{"Bearer xx"}}}
	_, _, badok := bad.BasicAuth()

	creq := &http.Request{Header: http.Header{}}
	creq.AddCookie(&http.Cookie{Name: "session", Value: "abc", Path: "/", Secure: true, HttpOnly: true})
	cookie, cerr := creq.Cookie("session")
	_, missingErr := creq.Cookie("missing")
	cookies := creq.Cookies()
	cookieStr := cookie.String()
	cookieValid := cookie.Valid() == nil
	cookieValidStr := (&http.Cookie{Name: "k", Value: "v", MaxAge: 60, SameSite: http.SameSiteLaxMode}).String()
	invalidCookieErr := (&http.Cookie{Name: "bad name", Value: "v"}).Valid() != nil

	resp := &http.Response{Header: http.Header{}}
	resp.Header.Add("Set-Cookie", "sid=xyz; Path=/; HttpOnly")
	rc := resp.Cookies()

	formReq := &http.Request{
		Method: "POST",
		Header: http.Header{"Content-Type": []string{"application/x-www-form-urlencoded"}},
		Body: io.NopCloser(strings.NewReader("a=body&b=two")),
		URL: &url.URL{RawQuery: "a=query&q=qv"},
	}
	fv := formReq.FormValue("a")
	pv := formReq.PostFormValue("a")
	qv := formReq.FormValue("q")

	m := "--B\r\nContent-Disposition: form-data; name=\"field\"\r\n\r\nvalue1\r\n--B--\r\n"
	mreq := &http.Request{
		Method: "POST",
		Header: http.Header{"Content-Type": []string{"multipart/form-data; boundary=B"}},
		Body: io.NopCloser(strings.NewReader(m)),
	}
	mfv := mreq.FormValue("field")

	pf := &http.Request{
		Method: "POST",
		Header: http.Header{"Content-Type": []string{"application/x-www-form-urlencoded"}},
		Body: io.NopCloser(strings.NewReader("x=1")),
		URL: &url.URL{RawQuery: "y=2"},
	}
	pfErr := pf.ParseForm()
	pfv := pf.Form.Get("x") + "," + pf.Form.Get("y")

	cloneReq := &http.Request{Method: "GET", Header: http.Header{"X-Test": []string{"orig"}}, URL: &url.URL{Path: "/orig"}}
	clonedReq := cloneReq.Clone(context.Background())
	clonedReq.Header.Set("X-Test", "clone")
	clonedReq.URL.Path = "/clone"
	withReq := cloneReq.WithContext(context.Background())
	withReq.Header.Set("X-Test", "shared")
	clonePanics := func(fn func()) (panicked bool) {
		defer func() { panicked = recover() != nil }()
		fn()
		return false
	}
	cloneNilPanic := clonePanics(func() { _ = cloneReq.Clone(nil) })
	withNilPanic := clonePanics(func() { _ = cloneReq.WithContext(nil) })

	const methodGet = http.MethodGet
	statusOK := http.StatusOK
	textEsc := texttemplate.HTMLEscapeString("<x&>")
	htmlEsc := htmltemplate.HTMLEscapeString("<x&>")
	textEscaper := texttemplate.HTMLEscaper("<x&>")
	htmlEscaper := htmltemplate.HTMLEscaper("<x&>")
	tmpl := texttemplate.New("sample")
	tmplName := tmpl.Name()
	htmlType := htmltemplate.HTML("<b>safe</b>")
	var rt http.RoundTripper = concreteRT{}
	_ = rt
	var jar http.CookieJar = concreteJar{}
	_ = jar
	var nilRT http.RoundTripper
	var nilJar http.CookieJar
	var transportRT http.RoundTripper = &http.Transport{DisableKeepAlives: true, MaxIdleConns: 3}
	_ = transportRT
	var defaultRT http.RoundTripper = http.DefaultTransport
	_ = defaultRT
	transportConcrete := &http.Transport{DisableKeepAlives: true, MaxIdleConns: 4}
	stdJar, stdJarErr := cookiejar.New(nil)
	stdJarURL, _ := url.Parse("https://example.com/dir")
	stdJar.SetCookies(stdJarURL, []*http.Cookie{{Name: "sid", Value: "abc", Path: "/", Domain: "example.com", HttpOnly: true}})
	stdJarCookies := stdJar.Cookies(stdJarURL)
	var stdJarIface http.CookieJar = stdJar
	stdJarIfaceCookies := stdJarIface.Cookies(stdJarURL)
	rtConcrete := concreteRT{}
	rtResp, _ := rtConcrete.RoundTrip(&http.Request{Method: "PROPFIND"})
	jarConcrete := concreteJar{}
	jarCookies := jarConcrete.Cookies(&url.URL{Path: "/jar"})
	var ec htmltemplate.ErrorCode = htmltemplate.OK
	htmlErr := (&htmltemplate.Error{ErrorCode: htmltemplate.ErrNoSuchTemplate, Name: "n", Line: 2, Description: "d"}).Error()
	execErr := texttemplate.ExecError{Name: "x", Err: errors.New("boom")}.Error()

	var escaped bytes.Buffer
	texttemplate.HTMLEscape(&escaped, []byte("<x&>"))
	texttemplate.JSEscape(&escaped, []byte("a'b"))
	htmltemplate.HTMLEscape(&escaped, []byte("<y>"))
	htmltemplate.JSEscape(&escaped, []byte("c\"d"))
	fmtMedia, _, fmtErr := mime.ParseMediaType(mime.FormatMediaType("text/plain", map[string]string{"charset": "utf-8"}))
	addr, _ := netip.ParseAddr("127.0.0.1")
	mailAddr, _ := mail.ParseAddress("Alice <alice@example.com>")
	constraintExpr, _ := constraint.Parse("//go:build linux")
	formatted, _ := format.Source([]byte("package p\nvar x=1+2\n"))
	parsedRegexp, _ := syntax.Parse("a+", syntax.Perl)
	var tb bytes.Buffer
	tw := tabwriter.NewWriter(&tb, 0, 0, 1, ' ', 0)
	fmt.Fprintln(tw, "a\tb")
	tw.Flush()
	var qp bytes.Buffer
	qw := quotedprintable.NewWriter(&qp)
	qw.Write([]byte("a=b"))
	qw.Close()
	var sc scanner.Scanner
	sc.Init(strings.NewReader("abc"))
	scTok := scanner.TokenString(sc.Scan())
	parsedReq, parsedReqErr := http.ReadRequest(bufio.NewReader(strings.NewReader("GET /x HTTP/1.1\r\nHost: example.com\r\n\r\n")))
	parsedResp, parsedRespErr := http.ReadResponse(bufio.NewReader(strings.NewReader("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")), parsedReq)
	httpVer, _, _ := http.ParseHTTPVersion("HTTP/1.1")
	httpTime, _ := http.ParseTime("Mon, 02 Jan 2006 15:04:05 GMT")

	desc := fmt.Sprintf("hdr=%s/%s/%s/%s/%s/%s; auth=%s/%s/%v/%s/%s/%v/%v/%v/%v; cookie=%s/%s/%v/%v/%s/%v/%s/%v; resp=%d/%s/%v; form=%s/%s/%s/%s/%s/%v/%s; clone=%s/%s/%s/%s/%v/%v; const=%s/%d; tpl=%s/%s/%s/%s/%s/%s/%v/%v",
		cloneGet, afterDel, hv, h.Get("X-Test"), delEmpty, strings.Join(cloned.Values("x-test"), ","),
		bu, bp, bok, head, lu, lok, badok, lu == "user" && lp == "pass", bu == "user" && bp == "pa:ss",
		cookie.Name, cookie.Value, cerr == nil, cookieValid, cookieValidStr, invalidCookieErr, cookie.String(), missingErr != nil,
		len(rc), rc[0].Name, rc[0].HttpOnly,
		fv, pv, qv, mfv, pfv, pfErr == nil, cookies[0].String(),
		cloneReq.Header.Get("X-Test"), clonedReq.Header.Get("X-Test"), cloneReq.URL.Path, clonedReq.URL.Path, cloneNilPanic, withNilPanic,
		methodGet, statusOK,
		tmplName, textEsc, htmlEsc, textEscaper, htmlEscaper, string(htmlType), rt != nil, jar != nil)
	sysParts := []string{
		html.EscapeString("<z>"), fmtMedia, fmt.Sprint(fmtErr == nil), addr.String(), mailAddr.String(),
		textproto.CanonicalMIMEHeaderKey("content-type"), constraintExpr.String(), fmt.Sprint(goVersionCompare()),
		string(formatted), parsedRegexp.String(), constantExact(), escaped.String(), tb.String(), qp.String(), scTok,
		http.StatusText(201), fmt.Sprint(httpVer, "/", http.DetectContentType([]byte("<html>")), "/", httpTime.Year()),
		parsedReq.Method, parsedReq.Host, fmt.Sprint(parsedReqErr == nil), fmt.Sprint(parsedResp.StatusCode, "/", parsedRespErr == nil),
		htmlErr, execErr, fmt.Sprint(ec == htmltemplate.OK),
		fmt.Sprint(rtResp.StatusCode, "/", rtResp.Header.Get("X-RT"), "/", jarCookies[0].Name, "/",
			jarCookies[0].Value, "/", nilRT == nil, "/", nilJar == nil, "/", transportConcrete.DisableKeepAlives,
			"/", transportConcrete.MaxIdleConns, "/", stdJarErr == nil, "/", len(stdJarCookies),
			"/", len(stdJarIfaceCookies), "/", defaultRT != nil),
	}
	desc += "; sys=" + strings.Join(sysParts, "|")
	p.SetDescription(desc)
}`})
	src := Source{Name: "demo", Dir: dir, Path: filepath.Join(dir, "build.go"), Remote: false}
	normal, err := LoadBuildScript(&src, nil)
	if err != nil {
		t.Fatalf("LoadBuildScript: %v", err)
	}
	readOnly, err := InspectBuildScript(&src, nil)
	if err != nil {
		t.Fatalf("InspectBuildScript: %v", err)
	}
	if api.BindPackageDescription(readOnly) != api.BindPackageDescription(normal) {
		t.Fatalf("read-only HTTP semantics differ from standard Go:\nread-only: %s\nnormal:    %s", api.BindPackageDescription(readOnly), api.BindPackageDescription(normal))
	}
}

func TestInspectScriptRejectsReadOnlyViolations(t *testing.T) {
	for name, tc := range map[string]struct {
		imports string
		body    string
	}{
		"write":             {`"os"`, `_ = os.WriteFile("side-effect", []byte("changed"), 0644)`},
		"mkdir":             {`"os"`, `_ = os.Mkdir("side-effect", 0755)`},
		"exec":              {`"os/exec"`, `_ = exec.Command("true").Run()`},
		"http":              {`"net/http"`, `_, _ = http.Get("http://127.0.0.1:1")`},
		"textproto-dial":    {`"net/textproto"`, `_, _ = textproto.Dial("tcp", "127.0.0.1:1")`},
		"textproto-newconn": {`"net/textproto"`, `_ = textproto.NewConn(nil)`},
		"mime-mutate":       {`"mime"`, `mime.AddExtensionType(".x", "application/x-test")`},
		"http-multipart": {`"io"; "net/http"; "strings"`, `body := "--B\r\nContent-Disposition: form-data; name=\"f\"; filename=\"a.bin\"\r\nContent-Type: application/octet-stream\r\n\r\nAAAA\r\n--B--\r\n"
		req := &http.Request{Method: "POST", Header: http.Header{"Content-Type": []string{"multipart/form-data; boundary=B"}}, Body: io.NopCloser(strings.NewReader(body))}
		if err := req.ParseMultipartForm(1); err != nil { panic(err) }`},
		"http-transport-roundtrip": {`"net/http"`, `var rt http.RoundTripper = &http.Transport{}
		_, _ = rt.RoundTrip(&http.Request{Method: "GET"})`},
		"http-default-transport-roundtrip": {`"net/http"`, `_, _ = http.DefaultTransport.RoundTrip(&http.Request{Method: "GET"})`},
		"http-request-write": {`"bytes"; "net/http"`, `req := &http.Request{}
		_ = req.Write(&bytes.Buffer{})`},
		"http-request-write-proxy": {`"bytes"; "net/http"`, `req := &http.Request{}
		_ = req.WriteProxy(&bytes.Buffer{})`},
		"http-response-write": {`"bytes"; "net/http"`, `resp := &http.Response{}
		_ = resp.Write(&bytes.Buffer{})`},
		"http-header-write": {`"bytes"; "net/http"`, `h := http.Header{}
		_ = h.Write(&bytes.Buffer{})`},
		"template-execute": {`"bytes"; "text/template"`, `var t template.Template
		_ = t.Execute(&bytes.Buffer{}, nil)`},
		"template-parsefiles": {`"text/template"`, `var t template.Template
		_, _ = t.ParseFiles("build.go")`},
		"os-chdir":           {`"os"`, `_ = os.Chdir("..")`},
		"file-chdir":         {`"os"`, `f, err := os.Open("build.go"); if err == nil { _ = f.Chdir(".") }`},
		"os-exit":            {`"os"`, `os.Exit(0)`},
		"syscall":            {`"syscall"`, `syscall.Exit(0)`},
		"reflect":            {`"os"; "reflect"`, `v := reflect.ValueOf(&os.File{}).MethodByName("Chdir"); _ = v.Call(nil)`},
		"stdin-chdir":        {`"os"`, `_ = os.Stdin.Chdir()`},
		"env-write":          {`"os"`, `_ = os.Setenv("VMAKE_READ_ONLY_TEST", "mutated")`},
		"log":                {`"log"`, `log.Print("should not print")`},
		"logger-fatal":       {`"log"`, `var l log.Logger; l.Fatal("boom")`},
		"zero-action-run":    {``, `var x api.ActionContext; x.Run("sh", "-c", "echo ZERO > side-effect")`},
		"zero-clean-run":     {``, `var x api.CleanContext; x.Run("sh", "-c", "echo ZERO > side-effect")`},
		"zero-action-make":   {``, `var x api.ActionContext; x.Make()`},
		"zero-action-cmd":    {``, `var x api.ActionContext; x.Cmd("sh", "-c", "echo ZERO > side-effect").Run()`},
		"zero-build-write":   {``, `var x api.BuildContext; _ = x.WriteBuildFile("side-effect", "changed")`},
		"zero-build-genfile": {``, `var x api.BuildContext; _ = x.GenerateFile("side-effect", func() ([]byte, error) { return []byte("changed"), nil })`},
		"api-copy":           {`"fmt"`, `_ = api.CopyFile("build.go", fmt.Sprint("side-effect"))`},
		"api-copy-dir":       {``, `_ = api.CopyDir("build.go", "side-effect")`},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"build.go": fmt.Sprintf(`package main
import (
	%s
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	%s
}`, tc.imports, tc.body),
			})
			src := Source{Name: "demo", Dir: dir, Path: filepath.Join(dir, "build.go"), Remote: false}
			_, err := InspectBuildScript(&src, nil)
			if err == nil || !strings.Contains(err.Error(), "read-only inspection") {
				t.Fatalf("InspectBuildScript error = %v, want read-only inspection rejection", err)
			}
			if _, statErr := os.Stat(filepath.Join(dir, "side-effect")); !os.IsNotExist(statErr) {
				t.Fatalf("read-only script created side-effect: %v", statErr)
			}
		})
	}
}

func TestInspectScriptRejectsHostTempWrites(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"build.go": `package main
import (
	"io"
	"net/http"
	"strings"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	body := "--B\r\nContent-Disposition: form-data; name=\"f\"; filename=\"a.bin\"\r\nContent-Type: application/octet-stream\r\n\r\n" + strings.Repeat("A", 64) + "\r\n--B--\r\n"
	req := &http.Request{
		Method: "POST",
		Header: http.Header{"Content-Type": []string{"multipart/form-data; boundary=B"}},
		Body: io.NopCloser(strings.NewReader(body)),
	}
	if err := req.ParseMultipartForm(1); err != nil { panic(err) }
}`,
	})
	src := Source{Name: "demo", Dir: dir, Path: filepath.Join(dir, "build.go"), Remote: false}
	_, err := InspectBuildScript(&src, nil)
	if err == nil || !strings.Contains(err.Error(), "read-only inspection") {
		t.Fatalf("InspectBuildScript error = %v, want read-only inspection rejection", err)
	}
	entries, err := os.ReadDir(tmp)
	if err != nil || len(entries) != 0 {
		t.Fatalf("TMPDIR changed during read-only inspection: %v %v", entries, err)
	}
}

func TestInspectScriptProcessMethodsDenied(t *testing.T) {
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("sleep not available")
	}
	for _, tc := range []struct {
		name string
		body string
	}{
		{"kill", `proc := &os.Process{Pid: %d}; _ = proc.Kill()`},
		{"signal", `proc := &os.Process{Pid: %d}; _ = proc.Signal(os.Kill)`},
		{"wait", `proc := &os.Process{Pid: %d}; _, _ = proc.Wait()`},
		{"release", `proc := &os.Process{Pid: %d}; _ = proc.Release()`},
		{"withHandle", `proc := &os.Process{Pid: %d}; _ = proc.WithHandle(func(h uintptr) {})`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dummy := exec.Command("sleep", "300")
			if err := dummy.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = dummy.Process.Kill()
				_ = dummy.Wait()
			}()
			dir := t.TempDir()
			body := fmt.Sprintf(tc.body, dummy.Process.Pid)
			writeFiles(t, dir, map[string]string{
				"build.go": fmt.Sprintf(`package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	%s
}`, body),
			})
			src := Source{Name: "demo", Dir: dir, Path: filepath.Join(dir, "build.go"), Remote: false}
			_, err := InspectBuildScript(&src, nil)
			if err == nil || !strings.Contains(err.Error(), "read-only inspection") {
				t.Fatalf("InspectBuildScript error = %v, want read-only inspection rejection", err)
			}
			if err := dummy.Process.Signal(syscall.Signal(0)); err != nil {
				t.Fatalf("dummy process was signalled/killed: %v", err)
			}
		})
	}
}

func TestInspectScriptAllowsReadsDeclarationsAndRelativeIO(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VMAKE_READ_ONLY_TEST", "env-value")
	writeFiles(t, dir, map[string]string{
		"setting.txt": "board-a",
		"build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		raw, err := os.ReadFile("setting.txt")
		if err != nil { panic(err) }
		wd, err := os.Getwd()
		if err != nil { panic(err) }
		c.Option("board").SetType(api.OptionString).SetDefault(string(raw))
		c.Option("dir").SetType(api.OptionString).SetDefault(filepath.Base(wd))
		c.Option("wd").SetType(api.OptionString).SetDefault(wd)
		c.Option("env").SetType(api.OptionString).SetDefault(os.Getenv("VMAKE_READ_ONLY_TEST"))
		c.SetCompilerIndependent(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		if ctx.BuildPath() == "" { panic("missing build dir") }
		if api.HostExeName("app") == "" || api.TargetFilename(api.TargetBinary, "app", "linux") != "app" || !api.MatchPatterns([]string{"*.h"}, "a.h") { panic("pure api failed") }
		ctx.Target("app").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext) error {
			if act.BuildDir() == "" { panic("missing build dir") }
			return nil
		})
	})
}`,
	})
	before, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	src := Source{Name: "demo", Dir: dir, Path: filepath.Join(dir, "build.go"), Remote: false}
	pkg, err := InspectBuildScript(&src, nil)
	if err != nil {
		t.Fatalf("InspectBuildScript: %v", err)
	}
	cfg, err := api.BindEvalConfig(pkg, "//demo", dir)
	if err != nil {
		t.Fatalf("BindEvalConfig: %v", err)
	}
	if cfg.Options["board"].Default() != "board-a" || cfg.Options["dir"].Default() != filepath.Base(dir) ||
		cfg.Options["wd"].Default() != dir || cfg.Options["env"].Default() != "env-value" || !cfg.CompilerIndependent {
		t.Fatalf("config = board:%v dir:%v wd:%v env:%v independent:%v",
			cfg.Options["board"].Default(), cfg.Options["dir"].Default(), cfg.Options["wd"].Default(), cfg.Options["env"].Default(), cfg.CompilerIndependent)
	}
	res, err := api.BindEvalBuild(api.BindBuildInput{
		WorkDir: dir,
		Facts:   testBuildFacts(t, pkg, "//demo", dir),
	})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	if res.Targets["app"] == nil {
		t.Fatalf("targets = %v", res.Targets)
	}
	if after, err := os.Getwd(); err != nil || after != before {
		t.Fatalf("process cwd changed from %q to %q: %v", before, after, err)
	}
}
