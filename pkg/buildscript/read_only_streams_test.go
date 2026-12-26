package buildscript

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func captureHostStreams(t *testing.T, fn func()) (result string) {
	t.Helper()
	var captured bytes.Buffer
	oldOut, oldErr := os.Stdout, os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = w, w
	done := make(chan struct{})
	go func() {
		_, _ = captured.ReadFrom(r)
		close(done)
	}()
	defer func() {
		os.Stdout, os.Stderr = oldOut, oldErr
		_ = w.Close()
		<-done
		_ = r.Close()
		result = captured.String()
	}()
	fn()
	return ""
}

func inspectStreamScript(t *testing.T, imports, body string) (string, string, error) {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"build.go": `package main
import (
	` + imports + `
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	` + body + `
	p.SetDescription("ok")
	p.OnConfig(func(c *api.ConfigContext) { c.SetCompilerIndependent(true) })
	p.OnBuild(func(ctx *api.BuildContext) { ctx.Target("app").SetKind(api.TargetVoid) })
}`})
	src := Source{Name: "demo", Dir: dir, Remote: false}
	var pkg *api.Package
	var err error
	output := captureHostStreams(t, func() {
		pkg, err = InspectBuildScript(&src, nil)
	})
	desc := ""
	if pkg != nil {
		desc = api.BindPackageDescription(pkg)
	}
	return desc, output, err
}

func TestReadOnlyStdlibScalarStreamIsolation(t *testing.T) {
	desc, output, err := inspectStreamScript(t, `"strings"
	"text/scanner"`, `var s scanner.Scanner
	s.Init(strings.NewReader("\x00"))
	s.Scan()`)
	if err != nil {
		t.Fatalf("read-only scanner: %v", err)
	}
	if desc != "ok" {
		t.Fatalf("description = %q", desc)
	}
	if output != "" {
		t.Fatalf("read-only scanner leaked host stream output: %q", output)
	}

	desc, output, err = inspectStreamScript(t, `"strings"
	"text/scanner"`, `var s scanner.Scanner
	var msg string
	s.Init(strings.NewReader("\x00"))
	s.Error = func(_ *scanner.Scanner, m string) { msg = m }
	s.Scan()
	if !strings.Contains(msg, "invalid character NUL") || s.ErrorCount != 1 {
		panic("custom Error callback was not invoked correctly")
	}`)
	if err != nil {
		t.Fatalf("read-only scanner Error callback: %v", err)
	}
	if desc != "ok" || output != "" {
		t.Fatalf("custom scanner callback: desc=%q output=%q", desc, output)
	}
}

func TestReadOnlyStdlibGoToolingStreamIsolation(t *testing.T) {
	cases := []struct {
		name    string
		imports string
		body    string
		forbid  string
	}{
		{
			name: "ast-print",
			imports: `"go/ast"
	"go/token"`,
			body: `fset := token.NewFileSet()
	_ = ast.Print(fset, &ast.File{Name: &ast.Ident{Name: "HOST_STDOUT_MARKER"}})`,
			forbid: "HOST_STDOUT_MARKER",
		},
		{
			name: "parser-trace",
			imports: `"go/parser"
	"go/token"`,
			body: `fset := token.NewFileSet()
	_, _ = parser.ParseFile(fset, "x.go", "package x", parser.Trace)`,
			forbid: "1: 1:",
		},
		{
			name: "printer-default-stream",
			imports: `"bytes"
	"go/printer"`,
			body: `b := &bytes.Buffer{}
	_ = printer.Fprint(b, nil, "bad")`,
			forbid: "unsupported argument",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, output, err := inspectStreamScript(t, tc.imports, tc.body)
			if err == nil || !strings.Contains(err.Error(), "read-only inspection") {
				t.Fatalf("expected read-only rejection, err=%v output=%q", err, output)
			}
			if strings.Contains(output, tc.forbid) {
				t.Fatalf("read-only script leaked host stream marker %q: %q", tc.forbid, output)
			}
		})
	}
}
