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
	"slices"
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
	typecheck := func(t *testing.T, src string) {
		t.Helper()
		file, err := parser.ParseFile(set, "build.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := checker.Check("main", set, []*ast.File{file}, nil); err != nil {
			t.Error(err)
		}
	}
	check := func(label, src string) {
		t.Run(label, func(t *testing.T) {
			typecheck(t, src)
			dir := canonicalTempDir(t)
			path := filepath.Join(dir, "build.go")
			writeExtensionFile(t, path, src)
			pkg, err := buildscript.LoadBuildScript(buildscript.Source{Name: "//", Dir: dir, Path: path, Remote: false})
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := api.BindEvalConfig(pkg, "//", dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(api.BindPackageRequires(pkg)) != 0 {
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
			if label == "examples/complete.md-1" {
				shared, lib, app := cfg.Options["shared_lib"], decl.Targets["mylib"], decl.Targets["myapp"]
				if shared == nil || shared.Default() != false || lib == nil || lib.Kind() != api.TargetStatic || !slices.Equal(lib.Deps(), []string{"core_obj", "utils_obj"}) || app == nil || !slices.Equal(app.Deps(), []string{"mylib"}) {
					t.Fatal("expected a static mylib built from core_obj and utils_obj, consumed by myapp")
				}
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
	codegen := read("test_data/07_subbuild_codegen/build.go")
	tools := read("test_data/07_subbuild_codegen/tools/build.go")
	check("07_subbuild_codegen", codegen)
	check("07_host_tool", tools)
	tinyexpr := read("test_data/07_subbuild_codegen/tools/tinyexpr/build.go")
	check("07_host_library", tinyexpr)
	docs := skillMarkdownFiles(t)
	blocks := skillGoFenceRE.FindAllStringSubmatch(docs["examples/subbuild.md"], -1)
	if len(blocks) != 2 {
		t.Fatal("expected both codegen scripts in examples/subbuild.md")
	}
	for label, files := range map[string]map[string]string{
		"fixture": {"build.go": codegen, "tools/build.go": tools, "tools/tinyexpr/build.go": tinyexpr, "vmake.json": read("test_data/07_subbuild_codegen/vmake.json")},
		"skill":   {"build.go": blocks[0][1], "tools/build.go": blocks[1][1]},
	} {
		t.Run("codegen declarations/"+label, func(t *testing.T) {
			dir := canonicalTempDir(t)
			writeCLIFiles(t, dir, files)
			out, stderr, code := runInspectCommand(t, dir, "inspect")
			if code != 0 {
				t.Fatalf("inspect: %s %s", out, stderr)
			}
			data := decodeInspectEnvelope(t, out).Data
			host := inspectPackageNamed(t, data, "//tools")
			if !host.Host || host.Options["magic"] != "42" || inspectTargetNamed(t, host, "codegen").Kind != "binary" {
				t.Fatalf("tool declaration: %+v", host)
			}
			if label == "fixture" && (!inspectPackageNamed(t, data, "//tools/tinyexpr").Host || !slices.Contains(host.Deps, "//tools/tinyexpr")) {
				t.Fatal("the code generator must link a host build of tinyexpr")
			}
			root := inspectPackageNamed(t, data, "//")
			gen := inspectTargetNamed(t, root, "gen")
			if !slices.Equal(gen.PrivateDeps, []string{"//tools:codegen"}) || len(gen.Deps) != 0 || len(gen.Inputs) != 1 || !strings.Contains(gen.Inputs[0], "//tools:codegen") || len(gen.Outputs) != 1 || filepath.Base(gen.Outputs[0]) != "generated.h" || !slices.Equal(inspectTargetNamed(t, root, "app").Deps, []string{"gen"}) {
				t.Fatalf("generated header binding: %+v", gen)
			}
		})
	}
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
			if name == "BUILD_SCRIPT_API.md" {
				reference := strings.ReplaceAll(src, "struct { ... }", "struct {}")
				if _, err := parser.ParseFile(set, "reference.go", "package api\n"+reference, parser.SkipObjectResolution); err == nil {
					continue
				}
			}
			t.Run(label, func(t *testing.T) {
				context := "BuildContext"
				if strings.HasPrefix(src, "ctx.Option(") || strings.HasPrefix(src, "ctx.GlobalOption(") || strings.HasPrefix(src, "ctx.SetDefaultVisibilityHidden(") || strings.HasPrefix(src, "ctx.KConfig(") || strings.HasPrefix(src, "ctx.When(api.") {
					context = "ConfigContext"
				}
				wrapped := exampleImports(src) + "func snippet(p *api.Package, ctx *api." + context + ", act *api.ActionContext, t, target *api.Target) {\n" + src + "\n}"
				if strings.HasPrefix(src, "t :=") {
					wrapped = exampleImports(src) + "func snippet(ctx *api.BuildContext, act *api.ActionContext) {\n" + src + "\n_=t\n}"
				}
				typecheck(t, wrapped)
			})
		}
	}
}
