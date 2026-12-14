package main

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
)

func exampleImports(src string) string {
	header := "package main\nimport \"github.com/spock2300/vmake/pkg/api\"\n"
	for _, path := range []string{"path/filepath", "strings", "os", "fmt"} {
		if strings.Contains(src, filepath.Base(path)+".") {
			header += fmt.Sprintf("import %q\n", path)
		}
	}
	return header
}

func TestSkillBuildScriptExamples(t *testing.T) {
	set := token.NewFileSet()
	checker := types.Config{Importer: importer.ForCompiler(set, "source", nil)}
	check := func(label, src string) {
		t.Run(label, func(t *testing.T) {
			file, err := parser.ParseFile(set, "build.go", src, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := checker.Check("main", set, []*ast.File{file}, nil); err != nil {
				t.Error(err)
			}
			dir := canonicalTempDir(t)
			path := filepath.Join(dir, "build.go")
			writeExtensionFile(t, path, src)
			pkg, err := buildscript.LoadBuildScript(buildscript.Source{Name: "//", Dir: dir, Path: path, Origin: api.SourceLocal})
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := api.BindEvalConfig(pkg, "//", dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(pkg.GetRequires().Get()) != 0 {
				return
			}
			decl, err := api.BindEvalBuild(api.BindBuildInput{WorkDir: dir, Options: cfg.Options, Facts: api.BindPhaseFacts{
				Package: pkg, Name: "//", Phase: api.BindPhaseBuild, Platform: api.Platform{OS: runtime.GOOS}, Dirs: api.PkgDirs{SourceDir: dir},
			}})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(src, "ctx.Target(") && len(decl.Targets) == 0 {
				t.Fatal("no targets declared")
			}
		})
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	check("07_subbuild_codegen", read("test_data/07_subbuild_codegen/build.go"))
	docs := skillMarkdownFiles(t)
	docs["BUILD_SCRIPT_API.md"] = read("docs/BUILD_SCRIPT_API.md")
	for name, text := range docs {
		for i, block := range skillGoFenceRE.FindAllStringSubmatch(text, -1) {
			src := strings.TrimSpace(block[1])
			label := fmt.Sprintf("%s-%d", name, i+1)
			if strings.HasPrefix(src, "package main") {
				check(label, src)
				continue
			}
			if strings.HasPrefix(src, "func Main(") {
				check(label, exampleImports(src)+src)
				continue
			}
			if name == "BUILD_SCRIPT_API.md" && !strings.Contains(src, "\np.On") && !strings.Contains(src, "\nctx.Target(") && !strings.HasPrefix(src, "p.") && !strings.HasPrefix(src, "ctx.") {
				continue
			}
			t.Run(label, func(t *testing.T) {
				context := "BuildContext"
				if strings.HasPrefix(src, "ctx.Option(") || strings.HasPrefix(src, "ctx.GlobalOption(") || strings.HasPrefix(src, "ctx.SetDefaultVisibilityHidden(") || strings.HasPrefix(src, "ctx.KConfig(") {
					context = "ConfigContext"
				}
				wrapped := exampleImports(src) + "func snippet(p *api.Package, ctx *api." + context + ", t, target *api.Target) {\n" + src + "\n}"
				if strings.HasPrefix(src, "t :=") {
					wrapped = exampleImports(src) + "func snippet(ctx *api.BuildContext) {\n" + src + "\n_=t\n}"
				}
				file, err := parser.ParseFile(set, "fragment.go", wrapped, 0)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := checker.Check("main", set, []*ast.File{file}, nil); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
