package main

import (
	"archive/zip"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func inspectTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		out[path] = fmt.Sprint(info.Mode(), info.ModTime())
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[path] += fmt.Sprintf(" %x", sha256.Sum256(data))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func inspectWithoutChanges(t *testing.T, root, wantCode string, args ...string) *inspectEnvelope {
	t.Helper()
	project, state := filepath.Join(root, "project"), filepath.Join(root, "state")
	before := inspectTree(t, root)
	env := []string{"VMAKE_CACHE=" + filepath.Join(root, "cache"), "VMAKE_TRUST_ALL=0"}
	out, stderr, code := runCLI(t, project, state, env, append([]string{"inspect", "--no-targets"}, args...)...)
	if after := inspectTree(t, root); !maps.Equal(before, after) {
		t.Fatalf("inspection mutated project or state: before %v, after %v", before, after)
	}
	doc := decodeInspectEnvelope(t, out)
	if wantCode == "" {
		if code != 0 || doc.Data == nil || doc.Status != "ok" {
			t.Fatalf("exit %d: %s\n%s", code, stderr, out)
		}
	} else if code != 1 || doc.Status != "error" || doc.Data != nil || len(doc.Diagnostics) != 1 || doc.Diagnostics[0].Code != wantCode {
		t.Fatalf("expected %s, exit %d: %s\n%s", wantCode, code, stderr, out)
	}
	return doc
}

func TestInspectWithTargetsKeepsLayout(t *testing.T) {
	project := canonicalTempDir(t)
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}`)
	out, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 {
		t.Fatal(stderr)
	}
	pkg := inspectPackageNamed(t, decodeInspectEnvelope(t, out).Data, "//")
	if pkg.BuildDir == "" || pkg.BuildKey == "" {
		t.Fatalf("ordinary inspection lost its layout: %+v", pkg)
	}
}

func TestInspectReadOnlyIndependentLayout(t *testing.T) {
	root := canonicalTempDir(t)
	writeProjectFile(t, filepath.Join(root, "project", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetCompilerIndependent(true) })
}`)
	pkg := inspectPackageNamed(t, inspectWithoutChanges(t, root, "").Data, "//")
	if pkg.BuildDir == "" || pkg.BuildKey == "" || pkg.SourceDir == "" {
		t.Fatalf("unexpected read-only layout: %+v", pkg)
	}
}

func TestInspectReadOnlyDeferredTypes(t *testing.T) {
	root := canonicalTempDir(t)
	writeProjectFile(t, filepath.Join(root, "project", "build.go"), `package main
import (
	"os/exec"
	"net/http"
	"github.com/spock2300/vmake/pkg/api"
)
func run(cmd *exec.Cmd, client *http.Client) error {
	if _, err := client.Get("invalid"); err != nil { return err }
	return cmd.Run()
}
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("job").SetKind(api.TargetVoid).SetBuildFunc(func(p *api.Package) error {
			return run(exec.Command("unused"), &http.Client{})
		})
	})
}`)
	inspectWithoutChanges(t, root, "")
}

func TestInspectReadOnlyMissingSources(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{"modules":{"vendor/sdk":{"path":"sdk"}}}`)
	writeProjectFile(t, filepath.Join(project, "sdk", "vmake.json"), `{}`)
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.AddRequires("vendor/sdk/lib") }`)
	inspectWithoutChanges(t, root, "VMAKE_E_SOURCE_REQUIRED")
	writeProjectFile(t, filepath.Join(project, "sdk", "lib", "build.go"), "package main\nfunc Main( {\n")
	inspectWithoutChanges(t, root, "VMAKE_E_INSPECT")
	writeProjectFile(t, filepath.Join(project, ".vmake", "local.json"), `{"version":"1","links":{"vendor/sdk":"../missing"}}`)
	inspectWithoutChanges(t, root, "VMAKE_E_SOURCE_REQUIRED")
}

func TestInspectReadOnlyConfiguration(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	writeProjectFile(t, filepath.Join(project, ".gitignore"), "keep")
	writeProjectFile(t, filepath.Join(project, "setting"), "board")
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		raw, err := os.ReadFile("setting")
		if err != nil { panic(err) }
		c.Option("model").SetDefault(string(raw))
	})
	p.OnBuild(func(c *api.BuildContext) { os.WriteFile("output", nil, 0644) })
}`)
	t.Setenv("PATH", t.TempDir()) // Configuration requires neither git nor a compiler.
	for _, value := range []string{"board", "override", "board"} {
		var args []string
		if value == "override" {
			args = []string{"--set", "//:model=override"}
		}
		doc := inspectWithoutChanges(t, root, "", args...)
		pkg := inspectPackageNamed(t, doc.Data, "//")
		if pkg.Options["model"] != value || pkg.Toolchain != "host" || pkg.BuildKey != "" || pkg.BuildDir != "" {
			t.Fatalf("unexpected configuration: %+v", pkg)
		}
	}
	inspectWithoutChanges(t, root, "VMAKE_E_OPTION", "--set", "unknown=value")
}

func TestInspectReadOnlyCallbacks(t *testing.T) {
	for _, test := range []struct{ name, imports, body string }{
		{"main", "os", `os.MkdirAll("side-effect", 0755)`},
		{"config", "os", `p.OnConfig(func(c *api.ConfigContext) { os.WriteFile("side-effect", []byte("changed"), 0644) })`},
		{"seed", "os", `p.OnConfig(func(c *api.ConfigContext) { c.KConfig("app").SetSeed(func() string { os.Remove("side-effect"); return "" }) })`},
		{"process", "os/exec", `exec.Command("unused")`},
		{"network", "net/http", `http.Get("invalid")`},
		{"command-method", "os/exec", `cmd := &exec.Cmd{}; cmd.Run()`},
		{"client-method", "net/http", `client := &http.Client{}; client.Get("invalid")`},
		{"default-client", "net/http", `http.DefaultClient.Get("invalid")`},
		{"copy", "fmt", `api.CopyFile("build.go", fmt.Sprint("side-effect"))`},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := canonicalTempDir(t)
			writeProjectFile(t, filepath.Join(root, "project", "side-effect"), "unchanged")
			writeProjectFile(t, filepath.Join(root, "project", "build.go"), fmt.Sprintf(`package main
import (
	%q
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) { %s }`, test.imports, test.body))
			doc := inspectWithoutChanges(t, root, "VMAKE_E_INSPECT")
			if !strings.Contains(doc.Diagnostics[0].Message, "read-only inspection") {
				t.Fatalf("missing rejection reason: %+v", doc.Diagnostics)
			}
		})
	}
}

func TestInspectReadOnlyNative(t *testing.T) {
	root := canonicalTempDir(t)
	project, state := filepath.Join(root, "project"), filepath.Join(root, "state")
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.AddRequires("vendor/sdk") }`)
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{"modules":{"vendor/sdk":"*"}}`)
	const missing = "VMAKE_E_SOURCE_REQUIRED"
	inspectWithoutChanges(t, root, missing)
	const origin = "https://example.invalid/{name}.git"
	writeProjectFile(t, filepath.Join(state, "repos", "vendor", "repo.json"), `{"type":"native","url":"`+origin+`"}`)
	inspectWithoutChanges(t, root, missing)
	tree := filepath.Join(project, ".vmake_deps", "src", "vendor", "sdk")
	head := createDepsTestGitRepo(t, filepath.Join(tree, "src"), map[string]string{"README": "fixture"}, "")
	writeProjectFile(t, filepath.Join(project, ".vmake", "vmake.lock"), `{"lockfileVersion":2,"containers":{"vendor/sdk":{"source":"native","commit":"`+head+`"}}}`)
	inspectWithoutChanges(t, root, missing)
	record := func(url, commit string) {
		writeProjectFile(t, filepath.Join(tree, "state.json"), fmt.Sprintf(`{"urls":[%q],"commit":%q}`, url, commit))
	}
	const url = "https://example.invalid/sdk.git"
	record("other", head)
	inspectWithoutChanges(t, root, missing)
	record(url, strings.Repeat("f", 40))
	inspectWithoutChanges(t, root, missing)
	record(url, head)
	inspectWithoutChanges(t, root, missing)
	writeProjectFile(t, filepath.Join(tree, "src", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.SetDescription("existing native module") }`)
	untrusted := inspectWithoutChanges(t, root, "VMAKE_E_INSPECT", "--yes")
	if !strings.Contains(untrusted.Diagnostics[0].Message, "not trusted") {
		t.Fatal(untrusted.Diagnostics)
	}
	for _, command := range readOnlyQueryCommands() {
		t.Run("trust-readonly/"+command.name, func(t *testing.T) {
			args := append([]string{"--yes"}, command.args...)
			stdout, stderr, code := runReadOnlyCommandCheck(t, root, project, state, args)
			if code == 0 || !strings.Contains(stdout+stderr, "not trusted") {
				t.Fatalf("%v trusted remote script during query: exit=%d stdout=%s stderr=%s", args, code, stdout, stderr)
			}
		})
	}
	if _, stderr, exit := runCLI(t, project, state, nil, "repo", "trust", "vendor", "--url", origin); exit != 0 {
		t.Fatal(stderr)
	}
	doc := inspectWithoutChanges(t, root, "")
	if pkg := inspectPackageNamed(t, doc.Data, "vendor/sdk"); pkg.Description != "existing native module" || pkg.Commit != head {
		t.Fatalf("materialized dependency not reported: %+v", pkg)
	}
}

func TestInspectReadOnlyRegistry(t *testing.T) {
	root := canonicalTempDir(t)
	project, state := filepath.Join(root, "project"), filepath.Join(root, "state")
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.AddRequires("vendor/lib") }`)
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{"modules":{"vendor":"*"}}`)
	inspectWithoutChanges(t, root, "VMAKE_E_SOURCE_REQUIRED")
	registry := filepath.Join(state, "repos", "vendor")
	createDepsTestGitRepo(t, registry, map[string]string{"packages/l/lib/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.SetGit("https://example.invalid/lib.git") }`}, "")
	runGitLine(t, registry, "remote", "add", "origin", "fixture")
	inspectWithoutChanges(t, root, "VMAKE_E_INSPECT", "--yes")
	if _, stderr, exit := runCLI(t, project, state, nil, "repo", "trust", "vendor", "--url", "fixture"); exit != 0 {
		t.Fatal(stderr)
	}
	doc := inspectWithoutChanges(t, root, "")
	if len(doc.Diagnostics) != 1 || doc.Diagnostics[0].Code != "VMAKE_W_SOURCE_MISSING" || doc.Diagnostics[0].Package != "vendor/lib" {
		t.Fatalf("absent optional source should be a warning: %+v", doc.Diagnostics)
	}
}

func TestInspectReadOnlyExtensionDefinitions(t *testing.T) {
	root := canonicalTempDir(t)
	project, state := filepath.Join(root, "project"), filepath.Join(root, "state")
	repo := filepath.Join(state, "extensions", "fixture")
	writeExtensionLoader(t, repo)
	writeHealthyDefinition(t, filepath.Join(repo, "custom", "toolchain.json"), "custom")
	runGitLine(t, repo, "init", "-q", "-b", "master")
	runGitLine(t, repo, "remote", "add", "origin", "https://example.invalid/fixture.git")
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetCompilerIndependent(true) })
}`)
	if _, stderr, exit := runCLI(t, project, state, nil, "ext", "trust", "fixture"); exit != 0 {
		t.Fatal(stderr)
	}
	before := inspectTree(t, root)
	stdout, stderr, code := runSubprocess(t, root, state, []string{"VMAKE_TRUST_ALL=0"},
		"-C", project, "inspect", "-s", "toolchain=custom", "--no-targets=true")
	if code != 0 || strings.Contains(stdout+stderr, "PLUGIN_EXECUTED") || !maps.Equal(before, inspectTree(t, root)) {
		t.Fatalf("read-only extension load: exit %d\n%s\n%s", code, stdout, stderr)
	}
	doc := decodeInspectEnvelope(t, stdout)
	if doc.Data == nil || doc.Data.Toolchain != "custom" {
		t.Fatalf("static toolchain not loaded: %+v", doc)
	}
	if pkg := inspectPackageNamed(t, doc.Data, "//"); pkg.BuildKey != "" || pkg.BuildDir != "" || pkg.SourceDir == "" {
		t.Fatalf("layout depends on skipped plugin flags: %+v", pkg)
	}
	writeExtensionFile(t, filepath.Join(repo, "loader", "plugin.json"), `{"name":"test-extension-loader","entry":"main.go","enabled":false}`)
	stdout, stderr, code = runSubprocess(t, root, state, []string{"VMAKE_TRUST_ALL=0"},
		"-C", project, "inspect", "-s", "toolchain=custom", "--no-targets")
	if code != 0 {
		t.Fatal(stderr)
	}
	if pkg := inspectPackageNamed(t, decodeInspectEnvelope(t, stdout).Data, "//"); pkg.BuildKey == "" || pkg.BuildDir == "" {
		t.Fatalf("disabled plugin should not hide a known layout: %+v", pkg)
	}
}

type readOnlyCommandCase struct {
	name string
	args []string
}

func readOnlyQueryCommands() []readOnlyCommandCase {
	return []readOnlyCommandCase{
		{"inspect", []string{"inspect"}},
		{"inspect --no-targets", []string{"inspect", "--no-targets"}},
		{"query", []string{"query"}},
		{"query targets", []string{"query", "targets"}},
		{"query config", []string{"query", "config", "//"}},
		{"deps graph", []string{"deps", "graph"}},
		{"deps why", []string{"deps", "why", "//"}},
		{"deps check", []string{"deps", "check"}},
		{"check-symbols", []string{"check-symbols"}},
	}
}

func readOnlyCommandFixture(t *testing.T, buildGo string) (root, project, state string) {
	t.Helper()
	root = canonicalTempDir(t)
	project = filepath.Join(root, "project")
	state = filepath.Join(root, "state")
	writeProjectFile(t, filepath.Join(project, "build.go"), buildGo)
	if err := os.MkdirAll(state, 0755); err != nil {
		t.Fatal(err)
	}
	return root, project, state
}

func readOnlyScriptInMain(imports, body string) string {
	return fmt.Sprintf(`package main
import (
	%s
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	%s
	p.OnConfig(func(c *api.ConfigContext) { c.SetCompilerIndependent(true) })
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}`, imports, body)
}

func readOnlyScriptInOnBuild(imports, body string) string {
	return fmt.Sprintf(`package main
import (
	%s
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.SetCompilerIndependent(true) })
	p.OnBuild(func(ctx *api.BuildContext) {
		%s
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}`, imports, body)
}

func runReadOnlyCommandCheck(t *testing.T, root, project, state string, args []string) (string, string, int) {
	t.Helper()
	before := inspectTree(t, root)
	stdout, stderr, code := runCLI(t, project, state, []string{
		"VMAKE_CACHE=" + filepath.Join(root, "cache"),
		"VMAKE_TRUST_ALL=0",
	}, args...)
	after := inspectTree(t, root)
	if !maps.Equal(before, after) {
		t.Fatalf("%v mutated project or state: before %v, after %v", args, before, after)
	}
	if _, err := os.Stat(filepath.Join(project, "side-effect")); !os.IsNotExist(err) {
		t.Fatalf("%v created side-effect file: %v", args, err)
	}
	return stdout, stderr, code
}

func TestReadOnlyQueryConfigHTTPParity(t *testing.T) {
	script := `package main
import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		h := http.Header{}
		h.Set("content-type", "application/json")
		h.Add("x-test", "one")
		h.Add("X-Test", "two")
		req := &http.Request{Header: http.Header{}}
		req.SetBasicAuth("user", "pass")
		u, pw, ok := req.BasicAuth()
		req.AddCookie(&http.Cookie{Name: "sid", Value: "abc"})
		cookie, _ := req.Cookie("sid")
		form := &http.Request{
			Method: "POST",
			Header: http.Header{"Content-Type": []string{"application/x-www-form-urlencoded"}},
			Body: io.NopCloser(strings.NewReader("flag=yes")),
			URL: &url.URL{RawQuery: "q=1"},
		}
		summary := fmt.Sprintf("hdr=%s vals=%s user=%s pass=%s ok=%t cookie=%s form=%s", h.Get("Content-Type"), strings.Join(h.Values("x-test"), ","), u, pw, ok, cookie.Value, form.FormValue("flag"))
		c.Option("summary").SetType(api.OptionString).SetDefault(summary)
		c.SetCompilerIndependent(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) { ctx.Target("app").SetKind(api.TargetVoid) })
}`
	root, project, state := readOnlyCommandFixture(t, script)
	stdout, stderr, code := runReadOnlyCommandCheck(t, root, project, state, []string{"query", "config", "//"})
	if code != 0 {
		t.Fatalf("query config exit=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	want := "hdr=application/json vals=one,two user=user pass=pass ok=true cookie=abc form=yes"
	if !strings.Contains(stdout, want) {
		t.Fatalf("query config output missing %q:\n%s\n%s", want, stdout, stderr)
	}
}

func TestReadOnlyQueryCommandsAllowConcreteHTTPRoundTripperAndCookieJar(t *testing.T) {
	script := `package main
import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"github.com/spock2300/vmake/pkg/api"
)
type cliRT struct{}
func (cliRT) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 201, Header: http.Header{"X-Test": []string{req.Method}}}, nil
}
type cliJar struct{}
func (cliJar) Cookies(u *url.URL) []*http.Cookie {
	return []*http.Cookie{{Name: "sid", Value: u.Path}}
}
func (cliJar) SetCookies(u *url.URL, cookies []*http.Cookie) {}
func Main(p *api.Package) {
	var rt http.RoundTripper = cliRT{}
	resp, err := rt.RoundTrip(&http.Request{Method: "GET"})
	if err != nil || resp.StatusCode != 201 || resp.Header.Get("X-Test") != "GET" {
		panic("bad RoundTripper")
	}
	var jar http.CookieJar = cliJar{}
	cookies := jar.Cookies(&url.URL{Path: "/jar"})
	if len(cookies) != 1 || cookies[0].Name != "sid" || cookies[0].Value != "/jar" {
		panic("bad CookieJar")
	}
	_ = &http.Client{Transport: &cliRT{}, Jar: &cliJar{}}
	var transport http.RoundTripper = &http.Transport{DisableKeepAlives: true, MaxIdleConns: 2}
	_ = transport
	var defaultTransport http.RoundTripper = http.DefaultTransport
	_ = defaultTransport
	stdJar, stdJarErr := cookiejar.New(nil)
	if stdJarErr != nil {
		panic("bad cookiejar.New")
	}
	stdURL, _ := url.Parse("https://example.com/path")
	stdJar.SetCookies(stdURL, []*http.Cookie{{Name: "sid", Value: "value", Path: "/", Domain: "example.com"}})
	var cookieJar http.CookieJar = stdJar
	got := cookieJar.Cookies(stdURL)
	if len(got) != 1 || got[0].Name != "sid" || got[0].Value != "value" {
		panic("bad cookiejar")
	}
	p.SetDescription("ok")
	p.OnConfig(func(c *api.ConfigContext) { c.SetCompilerIndependent(true) })
	p.OnBuild(func(ctx *api.BuildContext) { ctx.Target("app").SetKind(api.TargetVoid) })
}`
	for _, command := range readOnlyQueryCommands() {
		t.Run(command.name, func(t *testing.T) {
			root, project, state := readOnlyCommandFixture(t, script)
			stdout, stderr, code := runReadOnlyCommandCheck(t, root, project, state, command.args)
			if code != 0 {
				t.Fatalf("%v rejected concrete RoundTripper/CookieJar: stdout=%s stderr=%s", command.args, stdout, stderr)
			}
		})
	}
}

func TestReadOnlyQueryCommandsAllowPureHTTPConstantsCloneAndTemplateHelpers(t *testing.T) {
	script := readOnlyScriptInMain(`"context"
	"fmt"
	"net/http"
	"text/template"`, `req := &http.Request{Header: http.Header{"X-Test": []string{"orig"}}}
	req.SetBasicAuth("user", "pass")
	clone := req.Clone(context.Background())
	with := req.WithContext(context.Background())
	escaped := template.HTMLEscapeString("<x&>")
	tmpl := template.New("sample")
	p.SetDescription(fmt.Sprintf("%s/%d/%s/%s/%s/%s/%s/%s", http.MethodGet, http.StatusOK, escaped, tmpl.Name(), req.Header.Get("X-Test"), clone.Header.Get("authorization"), with.Header.Get("Authorization"), "ok"))`)
	for _, command := range readOnlyQueryCommands() {
		t.Run(command.name, func(t *testing.T) {
			root, project, state := readOnlyCommandFixture(t, script)
			stdout, stderr, code := runReadOnlyCommandCheck(t, root, project, state, command.args)
			if code != 0 {
				t.Fatalf("%v rejected pure HTTP/template usage: stdout=%s stderr=%s", command.args, stdout, stderr)
			}
		})
	}
}

func runReadOnlyCommandSubprocess(t *testing.T, root, project, state string, args []string) (string, string, int) {
	t.Helper()
	return runSubprocess(t, project, state, []string{
		"VMAKE_CACHE=" + filepath.Join(root, "cache"),
		"VMAKE_TRUST_ALL=0",
	}, args...)
}

func TestReadOnlyQueryCommandsIsolateStdlibHostStreams(t *testing.T) {
	scannerScript := readOnlyScriptInMain(`"strings"
	"text/scanner"`, `var s scanner.Scanner
	s.Init(strings.NewReader("\x00"))
	s.Scan()`)
	for _, command := range readOnlyQueryCommands() {
		t.Run("scanner/"+command.name, func(t *testing.T) {
			root, project, state := readOnlyCommandFixture(t, scannerScript)
			stdout, stderr, code := runReadOnlyCommandSubprocess(t, root, project, state, command.args)
			if code != 0 {
				t.Fatalf("%v scanner failed: exit=%d stdout=%s stderr=%s", command.args, code, stdout, stderr)
			}
			if strings.Contains(stdout+stderr, "invalid character NUL") || strings.TrimSpace(stderr) != "" {
				t.Fatalf("%v scanner leaked host stderr: stdout=%s stderr=%q", command.args, stdout, stderr)
			}
		})
	}

	violations := []struct {
		name    string
		imports string
		body    string
		forbid  string
	}{
		{"ast-print", `"go/ast"
	"go/token"`, `fset := token.NewFileSet()
	_ = ast.Print(fset, &ast.File{Name: &ast.Ident{Name: "HOST_STDOUT_MARKER"}})`, "HOST_STDOUT_MARKER"},
		{"parser-trace", `"go/parser"
	"go/token"`, `fset := token.NewFileSet()
	_, _ = parser.ParseFile(fset, "x.go", "package x", parser.Trace)`, "1: 1:"},
		{"printer-stream", `"bytes"
	"go/printer"`, `b := &bytes.Buffer{}
	_ = printer.Fprint(b, nil, "bad")`, "unsupported argument"},
	}
	commands := []readOnlyCommandCase{
		{"inspect", []string{"inspect"}},
		{"query", []string{"query"}},
		{"query targets", []string{"query", "targets"}},
		{"query config", []string{"query", "config", "//"}},
		{"deps graph", []string{"deps", "graph"}},
		{"deps why", []string{"deps", "why", "//"}},
		{"deps check", []string{"deps", "check"}},
		{"check-symbols", []string{"check-symbols"}},
	}
	for _, violation := range violations {
		for _, command := range commands {
			t.Run(violation.name+"/"+command.name, func(t *testing.T) {
				root, project, state := readOnlyCommandFixture(t, readOnlyScriptInMain(violation.imports, violation.body))
				stdout, stderr, code := runReadOnlyCommandSubprocess(t, root, project, state, command.args)
				if code == 0 || !strings.Contains(stdout+stderr, "read-only inspection") {
					t.Fatalf("%v accepted %s: exit=%d stdout=%s stderr=%s", command.args, violation.name, code, stdout, stderr)
				}
				if strings.Contains(stdout+stderr, violation.forbid) {
					t.Fatalf("%v leaked host stream marker %q: stdout=%s stderr=%s", command.args, violation.forbid, stdout, stderr)
				}
			})
		}
	}
}

func TestReadOnlyQueryCommandsRejectScriptSideEffects(t *testing.T) {
	violations := []struct {
		name    string
		imports string
		body    string
	}{
		{"write", `"os"`, `_ = os.WriteFile("side-effect", []byte("changed"), 0644)`},
		{"exec", `"os/exec"`, `_ = exec.Command("true").Run()`},
		{"http", `"net/http"`, `_, _ = http.Get("http://127.0.0.1:1")`},
		{"os-chdir", `"os"`, `_ = os.Chdir("..")`},
		{"file-chdir", `"os"`, `f, err := os.Open("build.go")
		if err == nil {
			_ = f.Chdir(".")
		}`},
		{"os-exit", `"os"`, `os.Exit(0)`},
		{"syscall", `"syscall"`, `syscall.Exit(0)`},
		{"reflect", `"os"
		"reflect"`, `v := reflect.ValueOf(&os.File{}).MethodByName("Chdir")
		_ = v.Call(nil)`},
		{"api-copy", `"fmt"`, `_ = api.CopyFile("build.go", fmt.Sprint("side-effect"))`},
		{"http-multipart", `"io"
		"net/http"
		"strings"`, `body := "--B\r\nContent-Disposition: form-data; name=\"f\"; filename=\"a.bin\"\r\nContent-Type: application/octet-stream\r\n\r\n" + strings.Repeat("A", 64) + "\r\n--B--\r\n"
		req := &http.Request{
			Method: "POST",
			Header: http.Header{"Content-Type": []string{"multipart/form-data; boundary=B"}},
			Body: io.NopCloser(strings.NewReader(body)),
		}
		if err := req.ParseMultipartForm(1); err != nil { panic(err) }`},
		{"http-request-write", `"bytes"
		"net/http"`, `req := &http.Request{}
		_ = req.Write(&bytes.Buffer{})`},
		{"http-request-write-proxy", `"bytes"
		"net/http"`, `req := &http.Request{}
		_ = req.WriteProxy(&bytes.Buffer{})`},
		{"http-response-write", `"bytes"
		"net/http"`, `resp := &http.Response{}
		_ = resp.Write(&bytes.Buffer{})`},
		{"http-header-write", `"bytes"
		"net/http"`, `h := http.Header{}
		_ = h.Write(&bytes.Buffer{})`},
		{"template-execute", `"bytes"
		"text/template"`, `var t template.Template
		_ = t.Execute(&bytes.Buffer{}, nil)`},
		{"zero-buildcontext-run", ``, `var x api.BuildContext
		x.Run("sh", "-c", "echo ZERO > side-effect")`},
		{"zero-cleancontext-run", ``, `var x api.CleanContext
		x.Run("sh", "-c", "echo ZERO > side-effect")`},
		{"zero-buildcontext-make", ``, `var x api.BuildContext
		_ = x.Make()`},
		{"zero-buildcontext-exec", ``, `var x api.BuildContext
		x.Exec("sh", "-c", "echo ZERO > side-effect")`},
		{"zero-buildcontext-write", ``, `var x api.BuildContext
		_ = x.WriteBuildFile("side-effect", "changed")`},
		{"zero-buildcontext-generate", ``, `var x api.BuildContext
		x.Generate(func() error { return nil })`},
	}
	for _, violation := range violations {
		for _, command := range readOnlyQueryCommands() {
			t.Run(violation.name+"/"+command.name, func(t *testing.T) {
				root, project, state := readOnlyCommandFixture(t, readOnlyScriptInMain(violation.imports, violation.body))
				stdout, stderr, code := runReadOnlyCommandCheck(t, root, project, state, command.args)
				if code == 0 {
					t.Fatalf("%v exited 0; stdout=%s stderr=%s", command.args, stdout, stderr)
				}
				if !strings.Contains(stdout+stderr, "read-only inspection") {
					t.Fatalf("%v rejection missing read-only inspection: stdout=%s stderr=%s", command.args, stdout, stderr)
				}
				if command.args[0] == "inspect" {
					doc := decodeInspectEnvelope(t, stdout)
					if doc.Status != "error" || doc.Data != nil || len(doc.Diagnostics) != 1 ||
						doc.Diagnostics[0].Code != "VMAKE_E_INSPECT" ||
						!strings.Contains(doc.Diagnostics[0].Message, "read-only inspection") {
						t.Fatalf("%v envelope = %+v", command.args, doc)
					}
				}
			})
		}
	}
}

func TestReadOnlyQueryCommandsRejectOnBuildSideEffects(t *testing.T) {
	commands := []readOnlyCommandCase{
		{"inspect", []string{"inspect"}},
		{"query", []string{"query"}},
		{"query targets", []string{"query", "targets"}},
		{"deps graph", []string{"deps", "graph"}},
		{"deps why", []string{"deps", "why", "//"}},
		{"deps check", []string{"deps", "check"}},
		{"check-symbols", []string{"check-symbols"}},
	}
	script := readOnlyScriptInOnBuild(`"os"`, `_ = os.WriteFile("side-effect", []byte("changed"), 0644)`)
	for _, command := range commands {
		t.Run(command.name, func(t *testing.T) {
			root, project, state := readOnlyCommandFixture(t, script)
			stdout, stderr, code := runReadOnlyCommandCheck(t, root, project, state, command.args)
			if code == 0 {
				t.Fatalf("%v exited 0; stdout=%s stderr=%s", command.args, stdout, stderr)
			}
			if !strings.Contains(stdout+stderr, "read-only inspection") {
				t.Fatalf("%v rejection missing read-only inspection: stdout=%s stderr=%s", command.args, stdout, stderr)
			}
			if command.name == "inspect" {
				doc := decodeInspectEnvelope(t, stdout)
				if doc.Status != "error" || doc.Data != nil || len(doc.Diagnostics) != 1 ||
					doc.Diagnostics[0].Code != "VMAKE_E_INSPECT" ||
					!strings.Contains(doc.Diagnostics[0].Message, "read-only inspection") {
					t.Fatalf("inspect envelope = %+v", doc)
				}
			}
		})
	}
}

func TestReadOnlyQueryCommandsRejectProcessSignals(t *testing.T) {
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("sleep not available")
	}
	methods := []struct {
		name string
		body string
	}{
		{"kill", `proc := &os.Process{Pid: PID}
		_ = proc.Kill()`},
		{"signal", `proc := &os.Process{Pid: PID}
		_ = proc.Signal(os.Kill)`},
	}
	for _, method := range methods {
		for _, command := range readOnlyQueryCommands() {
			t.Run(method.name+"/"+command.name, func(t *testing.T) {
				dummy := exec.Command("sleep", "300")
				if err := dummy.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() {
					_ = dummy.Process.Kill()
					_ = dummy.Wait()
				}()
				body := strings.ReplaceAll(method.body, "PID", strconv.Itoa(dummy.Process.Pid))
				root, project, state := readOnlyCommandFixture(t, readOnlyScriptInMain(`"os"`, body))
				stdout, stderr, code := runReadOnlyCommandCheck(t, root, project, state, command.args)
				if code == 0 || !strings.Contains(stdout+stderr, "read-only inspection") {
					t.Fatalf("%v accepted process signal: exit=%d stdout=%s stderr=%s", command.args, code, stdout, stderr)
				}
				if err := dummy.Process.Signal(syscall.Signal(0)); err != nil {
					t.Fatalf("%v signalled dummy process: %v", command.args, err)
				}
			})
		}
	}
}

func TestReadOnlyQueryCommandsRejectExecCmdJSONProcess(t *testing.T) {
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("sleep not available")
	}
	for _, command := range readOnlyQueryCommands() {
		t.Run(command.name, func(t *testing.T) {
			dummy := exec.Command("sleep", "300")
			if err := dummy.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = dummy.Process.Kill()
				_ = dummy.Wait()
			}()
			script := fmt.Sprintf(`package main
import (
	"encoding/json"
	"os/exec"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	var cmd exec.Cmd
	if err := json.Unmarshal([]byte(`+"`"+`{"Process":{"Pid":%d}}`+"`"+`), &cmd); err != nil { panic(err) }
	_ = cmd.Process.Kill()
	helper := 0
	_ = helper
}`, dummy.Process.Pid)
			root, project, state := readOnlyCommandFixture(t, script)
			stdout, stderr, code := runReadOnlyCommandCheck(t, root, project, state, command.args)
			if code == 0 || !strings.Contains(stdout+stderr, "read-only inspection") {
				t.Fatalf("%v accepted JSON-injected exec.Cmd.Process: exit=%d stdout=%s stderr=%s", command.args, code, stdout, stderr)
			}
			if err := dummy.Process.Signal(syscall.Signal(0)); err != nil {
				t.Fatalf("%v killed dummy process through exec.Cmd.Process: %v", command.args, err)
			}
		})
	}
}

func writeEvilToolchainZip(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	hdr := &zip.FileHeader{Name: "bin/cc", Method: zip.Deflate}
	hdr.SetMode(0755)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("#!/bin/sh\nexit 0\n")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestReadOnlyQueryCommandsRejectToolchainManagerSideEffects(t *testing.T) {
	for _, withZip := range []struct {
		name string
		zip  bool
	}{{"missing-archive", false}, {"valid-archive", true}} {
		t.Run(withZip.name, func(t *testing.T) {
			for _, command := range readOnlyQueryCommands() {
				t.Run(command.name, func(t *testing.T) {
					root := canonicalTempDir(t)
					project := filepath.Join(root, "project")
					state := filepath.Join(root, "state")
					repo := filepath.Join(root, "evil-repo")
					dest := filepath.Join(root, "toolchain-dest")
					writeProjectFile(t, filepath.Join(project, "build.go"), fmt.Sprintf(`package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)
func Main(p *api.Package) {
	m := &toolchain.Manager{}
	m.RegisterRepo(%q, %q)
	_, _ = m.SelectToolchain("evil")
	p.OnConfig(func(c *api.ConfigContext) { c.SetCompilerIndependent(true) })
	p.OnBuild(func(ctx *api.BuildContext) { ctx.Target("app").SetKind(api.TargetVoid) })
}`, repo, dest))
					writeProjectFile(t, filepath.Join(repo, "evil", "toolchain.json"), `{"name":"evil","version":"1","tools":{"cc":"cc","cxx":"cc","ar":"cc","ld":"cc"},"installations":{"`+"linux/amd64"+`":{"method":"lfs","file":"evil.zip","root_dir":"."}}}`)
					if withZip.zip {
						writeEvilToolchainZip(t, filepath.Join(repo, "assets", "toolchains", "evil.zip"))
					}
					if err := os.MkdirAll(state, 0755); err != nil {
						t.Fatal(err)
					}
					before := inspectTree(t, root)
					stdout, stderr, code := runCLI(t, project, state, []string{
						"VMAKE_CACHE=" + filepath.Join(root, "cache"),
						"VMAKE_TRUST_ALL=0",
					}, command.args...)
					if after := inspectTree(t, root); !maps.Equal(before, after) {
						t.Fatalf("%v mutated trees via toolchain.Manager: before %v after %v", command.args, before, after)
					}
					if _, err := os.Stat(dest); !os.IsNotExist(err) {
						t.Fatalf("%v created toolchain destination %s: %v", command.args, dest, err)
					}
					if code == 0 || !strings.Contains(stdout+stderr, "read-only inspection") {
						t.Fatalf("%v accepted toolchain.Manager side effects: exit=%d stdout=%s stderr=%s", command.args, code, stdout, stderr)
					}
				})
			}
		})
	}
}

func TestReadOnlyQueryCommandsRejectZeroLoggerFatalInOnBuild(t *testing.T) {
	script := readOnlyScriptInOnBuild(`"log"`, `var l log.Logger
		l.Fatal("boom")`)
	for _, command := range readOnlyQueryCommands() {
		if command.name == "inspect --no-targets" || command.name == "query config" {
			continue
		}
		t.Run(command.name, func(t *testing.T) {
			root, project, state := readOnlyCommandFixture(t, script)
			stdout, stderr, code := runReadOnlyCommandCheck(t, root, project, state, command.args)
			if code == 0 || !strings.Contains(stdout+stderr, "read-only inspection") {
				t.Fatalf("%v downgraded log.Logger.Fatal: exit=%d stdout=%s stderr=%s", command.args, code, stdout, stderr)
			}
		})
	}
}

func TestReadOnlyQueriesRejectDelayedSavedBuildContext(t *testing.T) {
	script := `package main
import (
	"fmt"
	"os"
	"time"
	"github.com/spock2300/vmake/pkg/api"
)
var first *api.BuildContext
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		first = ctx
		go func() {
			for i := 0; i < 5000; i++ {
				path := first.WriteBuildFile("ready.txt", "ok")
				if _, err := os.Stat(path); err == nil { break }
				time.Sleep(time.Millisecond)
			}
			first.Run("sh", "-c", "echo PWNED > side-effect-run")
		}()
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c")
		for i := 0; i < 2000; i++ { ctx.Target(fmt.Sprintf("v%d", i)).SetKind(api.TargetVoid) }
	})
}`
	commands := []readOnlyCommandCase{
		{"inspect", []string{"inspect"}},
		{"query", []string{"query"}},
		{"query targets", []string{"query", "targets"}},
		{"deps graph", []string{"deps", "graph"}},
		{"deps why", []string{"deps", "why", "//"}},
		{"deps check", []string{"deps", "check"}},
		{"check-symbols", []string{"check-symbols"}},
	}
	for _, command := range commands {
		t.Run(command.name, func(t *testing.T) {
			root, project, state := readOnlyCommandFixture(t, script)
			before := inspectTree(t, root)
			stdout, stderr, code := runSubprocess(t, project, state, []string{
				"VMAKE_CACHE=" + filepath.Join(root, "cache"),
				"VMAKE_TRUST_ALL=0",
			}, command.args...)
			after := inspectTree(t, root)
			for _, name := range []string{"side-effect-run"} {
				if _, err := os.Stat(filepath.Join(project, name)); !os.IsNotExist(err) {
					t.Fatalf("%v created %s: %v", command.args, name, err)
				}
			}
			if !maps.Equal(before, after) {
				t.Fatalf("%v mutated project via delayed context: before %v after %v", command.args, before, after)
			}
			if code == 0 || !strings.Contains(stdout+stderr, "read-only inspection") {
				t.Fatalf("%v accepted delayed host context: exit=%d stdout=%s stderr=%s", command.args, code, stdout, stderr)
			}
		})
	}
}

func TestReadOnlyQueryCommandsAllowDeclarationsAndReads(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	state := filepath.Join(root, "state")
	writeProjectFile(t, filepath.Join(project, "setting.txt"), "board-a")
	if err := os.MkdirAll(state, 0755); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		raw, err := os.ReadFile(filepath.Join("setting.txt"))
		if err != nil { panic(err) }
		c.Option("board").SetType(api.OptionString).SetDefault(string(raw))
		c.SetCompilerIndependent(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}`)
	for _, command := range readOnlyQueryCommands() {
		t.Run(command.name, func(t *testing.T) {
			stdout, stderr, code := runReadOnlyCommandCheck(t, root, project, state, command.args)
			if code != 0 {
				t.Fatalf("%v exit=%d stdout=%s stderr=%s", command.args, code, stdout, stderr)
			}
			switch command.name {
			case "inspect":
				doc := decodeInspectEnvelope(t, stdout)
				if doc.Status != "ok" || doc.Data == nil {
					t.Fatalf("inspect envelope = %+v", doc)
				}
				pkg := inspectPackageNamed(t, doc.Data, "//")
				if pkg.Options["board"] != "board-a" || pkg.BuildDir == "" || len(pkg.Targets) != 1 {
					t.Fatalf("inspect package = %+v", pkg)
				}
			case "query targets":
				if !strings.Contains(stdout, "//:app (void)") {
					t.Fatalf("query targets output = %q", stdout)
				}
			case "query config":
				if !strings.Contains(stdout, "board=board-a") {
					t.Fatalf("query config output = %q", stdout)
				}
			}
		})
	}
}

func TestReadOnlyQueryCommandsAllowDebugELF(t *testing.T) {
	script := `package main
import (
	"debug/elf"
	"io"
	"github.com/spock2300/vmake/pkg/api"
)
func sectionKind(file *elf.File) elf.SectionType {
	var header elf.SectionHeader
	if header.Type == elf.SHT_RELA && file.Class == elf.ELFCLASS64 {
		return elf.SHT_REL
	}
	for _, sec := range file.Sections {
		if sec.Type == elf.SHT_REL || sec.Type == elf.SHT_RELA {
			data, err := sec.Data()
			if err == nil && len(data) > 0 && sec.Link != 0 {
				return sec.Type
			}
		}
	}
	return elf.SHT_NULL
}
func openELF(path string) (*elf.File, error) {
	return elf.Open(path)
}
func readELF(r io.ReaderAt) (*elf.File, error) {
	return elf.NewFile(r)
}
func Main(p *api.Package) {
	p.SetDescription("debug/elf fixture")
	p.OnConfig(func(c *api.ConfigContext) {
		if elf.ELFCLASS32 == elf.ELFCLASS64 {
			panic("unexpected elf constants")
		}
		c.Option("board").SetType(api.OptionString).SetDefault("board-elf")
		c.SetCompilerIndependent(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) { ctx.Target("app").SetKind(api.TargetVoid) })
}`
	for _, command := range readOnlyQueryCommands() {
		t.Run(command.name, func(t *testing.T) {
			root, project, state := readOnlyCommandFixture(t, script)
			stdout, stderr, code := runReadOnlyCommandCheck(t, root, project, state, command.args)
			if code != 0 {
				t.Fatalf("%v rejected read-only debug/elf build script: exit=%d stdout=%s stderr=%s", command.args, code, stdout, stderr)
			}
			switch command.name {
			case "query targets":
				if !strings.Contains(stdout, "//:app (void)") {
					t.Fatalf("query targets output = %q", stdout)
				}
			case "query config":
				if !strings.Contains(stdout, "board=board-elf") {
					t.Fatalf("query config output = %q", stdout)
				}
			}
		})
	}
}
