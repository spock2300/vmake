package buildscript

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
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
	_, err := LoadBuildScript(Source{Name: "demo", Dir: dir, Origin: api.SourceLocal})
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
			_, err := LoadBuildScript(Source{Name: "demo", Dir: dir, Origin: api.SourceLocal})
			if err == nil || !regexp.MustCompile(`build\.go:3:[0-9]+: .*File\.Chdir.*ctx\.RunIn`).MatchString(err.Error()) {
				t.Fatalf("unsafe selector: %v", err)
			}
		})
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"build.go":         `package main; import _ "demo/helper"`,
		"helper/unsafe.go": `package helper; import raw "syscall"; func Exit() { raw.Exit(0) }`,
	})
	src := Source{Name: "demo", Dir: dir, Origin: api.SourceLocal}
	src.Script.ModulePath, src.Script.ModuleRoot = "demo", dir
	for _, unsupported := range []string{"flag", "testing"} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"build.go": fmt.Sprintf("package main\nimport (_ %q; \"github.com/spock2300/vmake/pkg/api\")\nfunc Main(p *api.Package) {}", unsupported),
		})
		_, err := LoadBuildScript(Source{Name: "demo", Dir: dir, Origin: api.SourceLocal})
		if err == nil || !strings.Contains(err.Error(), unsupported) || !strings.Contains(err.Error(), "not supported") || !strings.Contains(err.Error(), "build.go:2:") {
			t.Errorf("%s import: %v", unsupported, err)
		}
	}
	for _, load := range []func(*Source, ScriptTrustChecker) (*api.Package, error){LoadBuildScriptWithTrustMeta, InspectBuildScript} {
		_, err := load(&src, nil)
		if err == nil || !strings.Contains(err.Error(), `import "syscall" is not supported`) || !strings.Contains(err.Error(), "unsafe.go") || !strings.Contains(err.Error(), "os/exec") {
			t.Errorf("helper import: %v", err)
		}
	}
}
