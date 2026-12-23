package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildreport"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/resolver"
)

func runInspectCommand(t *testing.T, projectDir string, args ...string) (string, string, int) {
	t.Helper()
	return runInspectCommandWithState(t, projectDir, canonicalTempDir(t), args...)
}

func runInspectCommandWithState(t *testing.T, projectDir, vmakeDir string, args ...string) (string, string, int) {
	t.Helper()
	return runCLI(t, projectDir, vmakeDir, []string{
		"VMAKE_CACHE=" + canonicalTempDir(t),
		"VMAKE_TRUST_ALL=1",
	}, args...)
}

func decodeInspectEnvelope(t *testing.T, stdout string) *inspectEnvelope {
	t.Helper()
	var envelope inspectEnvelope
	if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, stdout)
	}
	return &envelope
}

func inspectPackageNamed(t *testing.T, data *inspectData, name string) *inspectPackage {
	t.Helper()
	for i := range data.Packages {
		if data.Packages[i].Name == name {
			return &data.Packages[i]
		}
	}
	t.Fatalf("package %q missing from inspect model", name)
	return nil
}

func inspectTargetNamed(t *testing.T, pkg *inspectPackage, name string) *inspectTarget {
	t.Helper()
	for i := range pkg.Targets {
		if pkg.Targets[i].Name == name {
			return &pkg.Targets[i]
		}
	}
	t.Fatalf("target %q missing from package %q", name, pkg.Name)
	return nil
}

func writeInspectProject(t *testing.T, dir string) string {
	t.Helper()
	project := filepath.Join(dir, "proj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("with_dep").
			SetType(api.OptionBool).
			SetDefault(true).
			SetDescription("Link the dependency")
		ctx.Option("retries").
			SetType(api.OptionInt).
			SetDefault(3)
		ctx.Option("label").
			SetType(api.OptionString).
			SetDefault("default")
	})
	p.AddRequiresIf(api.Enabled("with_dep"), "//dep")
	p.OnBuild(func(ctx *api.BuildContext) {
		target := ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("src/*.c").
			AddIncludes("include").
			AddPublicIncludes("include").
			AddDefines("APP_DEFINE=1")
		if ctx.When("with_dep", true) {
			target.AddDeps("//dep:deplib")
		}
		ctx.Target("docs").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error { return nil })
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), "int main(void) { return 0; }\n")
	writeExtensionFile(t, filepath.Join(project, "include", "app.h"), "#define APP 1\n")
	writeExtensionFile(t, filepath.Join(project, "dep", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("dep_mode").
			SetType(api.OptionChoice).
			SetValues("fast", "slow").
			SetDefault("fast")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("deplib").
			SetKind(api.TargetStatic).
			AddFiles("src/*.c").
			AddPublicIncludes("include")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "dep", "src", "lib.c"), "int dep(void);\nint dep(void) { return 1; }\n")
	writeExtensionFile(t, filepath.Join(project, "dep", "include", "dep.h"), "#define DEP 1\n")
	return project
}

func TestInspectNoTargetsSkipsDeclaration(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "proj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		panic("OnBuild must not run with --no-targets")
	})
}
`)

	stdout, stderr, code := runInspectCommand(t, project, "inspect", "--no-targets")
	if code != 0 {
		t.Fatalf("inspect --no-targets exit = %d, stderr = %q", code, stderr)
	}
	if stderr != "" {
		t.Fatalf("inspect --no-targets stderr = %q, want none", stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	if len(envelope.Diagnostics) != 0 {
		t.Fatalf("diagnostics = %+v, want none", envelope.Diagnostics)
	}
	root := inspectPackageNamed(t, envelope.Data, "//")
	if len(root.Targets) != 0 {
		t.Fatalf("targets = %+v, want none", root.Targets)
	}
}

func writeQueryMissingSourceProject(t *testing.T) string {
	t.Helper()
	project := filepath.Join(t.TempDir(), "proj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
    p.AddRequires("//lib")
    p.OnBuild(func(ctx *api.BuildContext) {
        ctx.Target("app").SetKind(api.TargetBinary).AddDeps("//lib:lib")
    })
}
`)
	writeExtensionFile(t, filepath.Join(project, "lib", "build.go"), `package main
import (
    "os"
    "path/filepath"
    "github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
    p.OnPackage(func(p *api.Package) {
        p.SetGit("https://example.invalid/lib.git")
        p.AddVersion("1.0.0", "v1.0.0")
    })
    p.OnBuild(func(ctx *api.BuildContext) {
        if ctx.BuildDir() == "" {
            return
        }
        if _, err := os.ReadFile(filepath.Join(ctx.SourceDir(), "lib.c")); err != nil {
            panic(err)
        }
        ctx.Target("lib").SetKind(api.TargetStatic).AddFiles(filepath.Join(ctx.SourceDir(), "*.c"))
    })
}
`)
	return project
}

func TestInspectNoTargetsReportsMissingSources(t *testing.T) {
	project := writeQueryMissingSourceProject(t)
	stdout, stderr, code := runInspectCommand(t, project, "inspect", "--no-targets")
	if code != 0 {
		t.Fatalf("inspect --no-targets exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	found := false
	for _, diagnostic := range envelope.Diagnostics {
		if diagnostic.Code == "VMAKE_W_SOURCE_MISSING" && diagnostic.Package == "//lib" {
			found = true
		}
	}
	if !found {
		t.Fatalf("diagnostics = %+v, want VMAKE_W_SOURCE_MISSING for //lib", envelope.Diagnostics)
	}
	lib := inspectPackageNamed(t, envelope.Data, "//lib")
	if len(lib.Targets) != 0 {
		t.Fatalf("targets = %+v, want none", lib.Targets)
	}
	if !strings.Contains(stderr, "Warning: package //lib source is not materialized") {
		t.Fatalf("stderr = %q, want source-missing warning", stderr)
	}
}

func TestInspectLocalOptionShadowsGlobalName(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "proj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//lib")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddDeps("//lib:lib")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "lib", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("mode").SetType(api.OptionChoice).SetValues("a", "b").SetDefault("a")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("lib").SetKind(api.TargetStatic)
	})
}
`)

	stdout, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 {
		t.Fatalf("inspect exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	lib := inspectPackageNamed(t, envelope.Data, "//lib")
	if got := lib.Options["mode"]; got != "a" {
		t.Fatalf("lib option mode = %v, want local default a", got)
	}
	if def := lib.OptionDefs["mode"].Default; def != "a" {
		t.Fatalf("lib optionDefs mode default = %v, want a", def)
	}
}

func TestInspectGlobalOptionRequiresGlobalScopeEvenForDefault(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "proj")
	writeExtensionFile(t, filepath.Join(project, "configs", "default.json"), `{
		"version": "1",
		"global": {"options": {"board": "custom"}},
		"entries": {"//": {"options": {"board": "evb"}}}
	}`)
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("board").SetDefault("evb").SetValues("evb", "custom")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary)
	})
}
`)

	stdout, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 1 || !strings.Contains(stderr, "entries.//.options.board: option is global") {
		t.Fatalf("misplaced global: inspect exit = %d, stderr = %q", code, stderr)
	}
	writeExtensionFile(t, filepath.Join(project, "configs", "default.json"), `{"version":"1","global":{"options":{"board":"custom"}}}`)
	stdout, stderr, code = runInspectCommand(t, project, "inspect")
	if code != 0 {
		t.Fatalf("inspect exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	app := inspectPackageNamed(t, envelope.Data, "//")
	if got := app.Options["board"]; got != "custom" {
		t.Fatalf("board = %v, want global value custom", got)
	}
}

func TestInspectProjectModel(t *testing.T) {
	project := writeInspectProject(t, canonicalTempDir(t))

	stdout, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 {
		t.Fatalf("inspect exit = %d, stderr = %s", code, stderr)
	}
	if stderr != "" {
		t.Fatalf("successful inspect wrote stderr: %q", stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.SchemaVersion != inspectSchemaVersion || envelope.Command != "inspect" || envelope.Status != "ok" {
		t.Fatalf("envelope = %+v", envelope)
	}
	if envelope.Data == nil {
		t.Fatal("successful inspect has no data")
	}
	if envelope.Diagnostics == nil || len(envelope.Diagnostics) != 0 {
		t.Fatalf("diagnostics = %#v, want []", envelope.Diagnostics)
	}
	data := envelope.Data
	if data.Root != project || data.ConfigFile != "configs/default.json" || data.Optimization != "0" || !data.DebugInfo || !data.Assertions || data.Toolchain != "host" {
		t.Fatalf("data header = %+v", data)
	}
	if want := filepath.Join(project, "build", "compile_commands.json"); data.CompileDatabase != want {
		t.Errorf("compileDatabase = %q, want %q", data.CompileDatabase, want)
	}
	if want := filepath.Join(project, "build", "vmake-build.json"); data.BuildReport != want {
		t.Errorf("buildReport = %q, want %q", data.BuildReport, want)
	}
	if want := filepath.Join(project, "install"); data.InstallPrefix != want {
		t.Errorf("installPrefix = %q, want %q", data.InstallPrefix, want)
	}
	if want := filepath.Join(project, "install", "manifest.json"); data.InstallManifest != want {
		t.Errorf("installManifest = %q, want %q", data.InstallManifest, want)
	}
	if !slices.Equal(data.Roots, []string{"//"}) {
		t.Errorf("roots = %v", data.Roots)
	}
	if len(data.Containers) != 1 || data.Containers[0].ID != "//" || data.Containers[0].Kind != "local" {
		t.Errorf("containers = %+v", data.Containers)
	}
	if data.ToolchainInfo == nil || data.ToolchainInfo.Name != "host" || data.ToolchainInfo.CC == "" {
		t.Errorf("toolchainInfo = %+v", data.ToolchainInfo)
	}
	projectPkg := inspectPackageNamed(t, data, "//")
	if projectPkg.Platform == nil || projectPkg.Platform.TargetOS != runtime.GOOS || projectPkg.Platform.TargetTriple != "" {
		t.Errorf("proj platform = %+v, want os=%q triple=\"\"", projectPkg.Platform, runtime.GOOS)
	}
	if data.Global["optimization"] != "0" || data.Global["debug_info"] != "on" || data.Global["assertions"] != "on" || data.Global["toolchain"] != "host" {
		t.Errorf("global = %v", data.Global)
	}
	if data.Overrides != nil {
		t.Errorf("unexpected overrides: %v", data.Overrides)
	}
	if data.GlobalCFlags != nil || data.GlobalCxxFlags != nil || data.GlobalLdFlags != nil ||
		data.GlobalLinks != nil || data.GlobalDefines != nil {
		t.Errorf("empty global flag arrays = %v/%v/%v/%v/%v, want omitted",
			data.GlobalCFlags, data.GlobalCxxFlags, data.GlobalLdFlags, data.GlobalLinks, data.GlobalDefines)
	}
	for _, key := range []string{"globalCFlags", "globalCxxFlags", "globalLdFlags", "globalLinks", "globalDefines"} {
		if strings.Contains(stdout, `"`+key+`"`) {
			t.Errorf("inspect emitted %q for a project without global flags", key)
		}
	}
	if got := inspectEdgePairs(data.Graph); !slices.Equal(got, [][2]string{{"//", "//dep"}}) {
		t.Errorf("graph = %v", got)
	}

	proj := inspectPackageNamed(t, data, "//")
	if !proj.Needed || proj.Kind != "local" || proj.Container != "//" || proj.Path != "." || proj.Toolchain != "host" {
		t.Errorf("root package = %+v", proj)
	}
	if !slices.Equal(proj.Deps, []string{"//dep"}) {
		t.Errorf("root deps = %v", proj.Deps)
	}
	if proj.Options["with_dep"] != true || proj.Options["retries"] != float64(3) || proj.Options["label"] != "default" {
		t.Errorf("root options = %v", proj.Options)
	}
	app := inspectTargetNamed(t, proj, "app")
	if app.Kind != "binary" || !app.Default || app.Test || app.Output != "app" {
		t.Errorf("app target = %+v", app)
	}
	if app.InstallPath != "bin/app" {
		t.Errorf("app installPath = %q, want bin/app", app.InstallPath)
	}
	if app.Installs != nil {
		t.Errorf("app installs = %+v, want none", app.Installs)
	}
	if !slices.Equal(app.Files, []string{"src/*.c"}) || !slices.Equal(app.Includes, []string{"include"}) ||
		!slices.Equal(app.PublicIncludes, []string{"include"}) || !slices.Equal(app.Defines, []string{"APP_DEFINE=1"}) ||
		!slices.Equal(app.Deps, []string{"//dep:deplib"}) {
		t.Errorf("app target fields = %+v", app)
	}
	docs := inspectTargetNamed(t, proj, "docs")
	if docs.Kind != "void" || docs.Output != "" || docs.Files != nil || docs.InstallPath != "" {
		t.Errorf("docs target = %+v", docs)
	}

	dep := inspectPackageNamed(t, data, "//dep")
	if !dep.Needed || dep.Kind != "local" || dep.Container != "//" || dep.Path != "dep" || dep.Toolchain != "host" {
		t.Errorf("dep package = %+v", dep)
	}
	if dep.Options["dep_mode"] != "fast" {
		t.Errorf("dep options = %v", dep.Options)
	}
	deplib := inspectTargetNamed(t, dep, "deplib")
	if deplib.Kind != "static" || deplib.Output != "libdeplib.a" || !slices.Equal(deplib.PublicIncludes, []string{"include"}) {
		t.Errorf("deplib target = %+v", deplib)
	}
	if deplib.InstallPath != "lib/libdeplib.a" {
		t.Errorf("deplib installPath = %q, want lib/libdeplib.a", deplib.InstallPath)
	}

	again, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("second inspect exit = %d, stderr = %q", code, stderr)
	}
	if again != stdout {
		t.Fatal("consecutive inspect runs are not byte-identical")
	}
	for _, dir := range []string{"build", "install"} {
		if _, err := os.Stat(filepath.Join(project, dir)); !os.IsNotExist(err) {
			t.Fatalf("inspect created %s: %v", dir, err)
		}
	}
}

func TestInspectTargetFlags(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "proj")
	writeProject := func(extraCFlag string) {
		t.Helper()
		writeExtensionFile(t, filepath.Join(project, "build.go"), fmt.Sprintf(`package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("turbo").SetType(api.OptionBool).SetDefault(true).
			SetOnApply(func(ctx *api.ConfigContext, val any) {
				ctx.AddGlobalCFlags("-DGLOBAL_TURBO")
			})
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).
			AddFiles("src/main.c").
			AddCFlags("-Wall", "-Wextra").
			AddIncludes("include").
			AddCxxFlags("-std=c++20").
			AddCFlags(%q).
			AddLdFlags("-Wl,--gc-sections", "-lm").
			AddDefines("APP_FLAGS=1")
		ctx.Target("plain").SetKind(api.TargetObject).AddFiles("src/plain.c")
		ctx.Target("linkonly").SetKind(api.TargetBinary).AddLdFlags("-nostdlib")
	})
}
`, extraCFlag))
	}
	writeProject("-Werror")
	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), "int main(void) { return 0; }\n")
	writeExtensionFile(t, filepath.Join(project, "src", "plain.c"), "int plain(void) { return 0; }\n")

	stdout, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("inspect exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	proj := inspectPackageNamed(t, envelope.Data, "//")
	app := inspectTargetNamed(t, proj, "app")
	if want := []string{"-Wall", "-Wextra", "-Werror"}; !slices.Equal(app.CFlags, want) {
		t.Errorf("app cFlags = %v, want %v", app.CFlags, want)
	}
	if want := []string{"-std=c++20"}; !slices.Equal(app.CxxFlags, want) {
		t.Errorf("app cxxFlags = %v, want %v", app.CxxFlags, want)
	}
	if want := []string{"-Wl,--gc-sections", "-lm"}; !slices.Equal(app.LdFlags, want) {
		t.Errorf("app ldFlags = %v, want %v", app.LdFlags, want)
	}
	plain := inspectTargetNamed(t, proj, "plain")
	if plain.CFlags != nil || plain.CxxFlags != nil || plain.LdFlags != nil {
		t.Errorf("plain flag fields = %v/%v/%v, want omitted", plain.CFlags, plain.CxxFlags, plain.LdFlags)
	}
	linkonly := inspectTargetNamed(t, proj, "linkonly")
	if linkonly.CFlags != nil || linkonly.CxxFlags != nil || !slices.Equal(linkonly.LdFlags, []string{"-nostdlib"}) {
		t.Errorf("linkonly flag fields = %v/%v/%v, want only ldFlags", linkonly.CFlags, linkonly.CxxFlags, linkonly.LdFlags)
	}
	for _, target := range []*inspectTarget{app, plain, linkonly} {
		for _, flag := range slices.Concat(target.CFlags, target.CxxFlags, target.LdFlags) {
			if flag == "-DGLOBAL_TURBO" {
				t.Errorf("%s flags contain the merged global flag %q", target.Name, flag)
			}
		}
	}
	if strings.Contains(stdout, `"cFlags": []`) || strings.Contains(stdout, `"cxxFlags": []`) || strings.Contains(stdout, `"ldFlags": []`) {
		t.Fatalf("inspect emitted an empty flag array:\n%s", stdout)
	}

	again, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("second inspect exit = %d, stderr = %q", code, stderr)
	}
	if again != stdout {
		t.Fatal("target flag lists are not deterministic")
	}

	writeProject("-Wpedantic")
	changed, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("inspect after flag edit exit = %d, stderr = %q", code, stderr)
	}
	if changed == stdout {
		t.Fatal("an AddCFlags edit did not change the inspect document")
	}
	app = inspectTargetNamed(t, inspectPackageNamed(t, decodeInspectEnvelope(t, changed).Data, "//"), "app")
	if want := []string{"-Wall", "-Wextra", "-Wpedantic"}; !slices.Equal(app.CFlags, want) {
		t.Fatalf("app cFlags after edit = %v, want %v", app.CFlags, want)
	}
}

func TestInspectGlobalFlags(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "proj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("with_extra").SetType(api.OptionBool).SetDefault(false)
		ctx.Option("turbo").SetType(api.OptionBool).SetDefault(true).
			SetOnApply(func(ctx *api.ConfigContext, _ any) {
				ctx.AddGlobalCFlags("-DTURBO")
			})
		ctx.GlobalOption("a_board").SetType(api.OptionString).SetDefault("evb")
		ctx.GlobalOption("z_feature").SetType(api.OptionBool).SetDefault(true)
		ctx.AddGlobalCFlags("-DROOT_GLOBAL", "-DROOT_GLOBAL")
		ctx.AddGlobalCxxFlags("-std=c++20")
		ctx.AddGlobalLdFlags("-Wl,--gc-sections")
		ctx.AddGlobalLinks("-lm")
	})
	p.AddRequires("//dep")
	p.AddRequiresIf(api.Enabled("with_extra"), "//extra")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).
			AddFiles("src/main.c").
			AddDeps("//dep:deplib")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), "int main(void) { return 0; }\n")
	writeExtensionFile(t, filepath.Join(project, "dep", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("dep_turbo").SetType(api.OptionBool).SetDefault(true).
			SetOnApply(func(ctx *api.ConfigContext, _ any) {
				ctx.AddGlobalCFlags("-DDEP_APPLY")
			})
		ctx.AddGlobalCFlags("-DDEP_GLOBAL")
		ctx.AddGlobalLdFlags("-ldep")
		ctx.AddGlobalLinks("-ldep")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("deplib").SetKind(api.TargetStatic).AddFiles("src/lib.c")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "dep", "src", "lib.c"), "int dep(void) { return 0; }\n")
	writeExtensionFile(t, filepath.Join(project, "extra", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.AddGlobalCFlags("-DEXTRA_GLOBAL")
		ctx.AddGlobalCxxFlags("-DEXTRA_CXX")
		ctx.AddGlobalLdFlags("-DEXTRA_LD")
		ctx.AddGlobalLinks("-lextra")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("extralib").SetKind(api.TargetStatic).AddFiles("src/extra.c")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "extra", "src", "extra.c"), "int extra(void) { return 0; }\n")

	stdout, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("inspect exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	data := envelope.Data
	if want := []string{"-DDEP_GLOBAL", "-DDEP_APPLY", "-DROOT_GLOBAL", "-DROOT_GLOBAL", "-DTURBO"}; !slices.Equal(data.GlobalCFlags, want) {
		t.Errorf("globalCFlags = %v, want %v", data.GlobalCFlags, want)
	}
	if want := []string{"-std=c++20"}; !slices.Equal(data.GlobalCxxFlags, want) {
		t.Errorf("globalCxxFlags = %v, want %v", data.GlobalCxxFlags, want)
	}
	if want := []string{"-ldep", "-Wl,--gc-sections"}; !slices.Equal(data.GlobalLdFlags, want) {
		t.Errorf("globalLdFlags = %v, want %v", data.GlobalLdFlags, want)
	}
	if want := []string{"-ldep", "-lm"}; !slices.Equal(data.GlobalLinks, want) {
		t.Errorf("globalLinks = %v, want %v", data.GlobalLinks, want)
	}
	if want := []string{`CONFIG_A_BOARD="evb"`, "CONFIG_Z_FEATURE=1"}; !slices.Equal(data.GlobalDefines, want) {
		t.Errorf("globalDefines = %v, want %v", data.GlobalDefines, want)
	}
	for _, array := range [][]string{data.GlobalCFlags, data.GlobalCxxFlags, data.GlobalLdFlags, data.GlobalLinks} {
		for _, flag := range array {
			if strings.Contains(flag, "EXTRA") {
				t.Errorf("unneeded package flag %q leaked into global flags", flag)
			}
		}
	}
	extra := inspectPackageNamed(t, data, "//extra")
	if extra.Needed {
		t.Errorf("package //extra is needed despite with_extra=false")
	}
	if extra.Targets != nil {
		t.Errorf("unneeded package //extra declared targets: %+v", extra.Targets)
	}
	if strings.Contains(stdout, `"globalCFlags": []`) || strings.Contains(stdout, `"globalCxxFlags": []`) ||
		strings.Contains(stdout, `"globalLdFlags": []`) || strings.Contains(stdout, `"globalLinks": []`) ||
		strings.Contains(stdout, `"globalDefines": []`) {
		t.Fatalf("inspect emitted an empty global flag array:\n%s", stdout)
	}

	again, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("second inspect exit = %d, stderr = %q", code, stderr)
	}
	if again != stdout {
		t.Fatal("global flag lists are not deterministic")
	}
}

func TestInspectBuildStateAndPackageDirs(t *testing.T) {
	project := writeInspectProject(t, canonicalTempDir(t))

	checkAbsent := func(t *testing.T) *inspectData {
		t.Helper()
		stdout, stderr, code := runInspectCommand(t, project, "inspect")
		if code != 0 {
			t.Fatalf("inspect exit = %d, stderr = %q", code, stderr)
		}
		envelope := decodeInspectEnvelope(t, stdout)
		if envelope.Status != "ok" || envelope.Data == nil {
			t.Fatalf("envelope = %+v", envelope)
		}
		if len(envelope.Diagnostics) != 0 {
			t.Fatalf("diagnostics = %+v, want none", envelope.Diagnostics)
		}
		data := envelope.Data
		if data.CompileDatabasePresent || data.BuildReportPresent {
			t.Fatalf("build state present before a build: db=%v report=%v",
				data.CompileDatabasePresent, data.BuildReportPresent)
		}
		for _, want := range []struct {
			pkg  string
			base string
		}{{"//", project}, {"//dep", filepath.Join(project, "dep")}} {
			pkg := inspectPackageNamed(t, data, want.pkg)
			if !pkg.Needed || pkg.BuildDir == "" || !filepath.IsAbs(pkg.BuildDir) {
				t.Fatalf("%s buildDir = %q (needed %v)", want.pkg, pkg.BuildDir, pkg.Needed)
			}
			if !strings.HasPrefix(pkg.BuildDir, filepath.Join(want.base, "build")+string(filepath.Separator)) {
				t.Fatalf("%s buildDir = %q, want a path under %s", want.pkg, pkg.BuildDir, filepath.Join(want.base, "build"))
			}
			if pkg.BuildKey == "" || build.KeyDir(pkg.BuildKey) != filepath.Base(pkg.BuildDir) {
				t.Fatalf("%s buildKey = %q, buildDir = %q", want.pkg, pkg.BuildKey, pkg.BuildDir)
			}
			if _, err := os.Stat(pkg.BuildDir); !os.IsNotExist(err) {
				t.Fatalf("inspect materialized %s build dir %s: %v", want.pkg, pkg.BuildDir, err)
			}
		}
		return data
	}
	checkAbsent(t)

	if _, stderr, code := runInspectCommand(t, project, "build"); code != 0 {
		t.Fatalf("build exit = %d, stderr = %q", code, stderr)
	}

	stdout, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("inspect after build exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	if len(envelope.Diagnostics) != 0 {
		t.Fatalf("diagnostics = %+v, want none", envelope.Diagnostics)
	}
	data := envelope.Data
	if !data.CompileDatabasePresent || !data.BuildReportPresent {
		t.Fatalf("presence after build: db=%v report=%v", data.CompileDatabasePresent, data.BuildReportPresent)
	}
	for _, name := range []string{"//", "//dep"} {
		pkg := inspectPackageNamed(t, data, name)
		if pkg.BuildDir == "" || pkg.BuildKey == "" {
			t.Fatalf("%s buildDir/buildKey missing after build: %+v", name, pkg)
		}
		info, err := os.Stat(pkg.BuildDir)
		if err != nil || !info.IsDir() {
			t.Fatalf("%s buildDir %q is not a directory: %v", name, pkg.BuildDir, err)
		}
	}

	again, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("second inspect exit = %d, stderr = %q", code, stderr)
	}
	if again != stdout {
		t.Fatal("consecutive inspect runs after a build are not byte-identical")
	}

	stdout, stderr, code = runInspectCommand(t, project, "inspect", "--set", "//:with_dep=false")
	if code != 0 || stderr != "" {
		t.Fatalf("hypothetical inspect exit = %d, stderr = %q", code, stderr)
	}
	data = decodeInspectEnvelope(t, stdout).Data
	if dep := inspectPackageNamed(t, data, "//dep"); dep.Needed || dep.BuildDir != "" || dep.BuildKey != "" {
		t.Fatalf("pruned package kept build fields: %+v", dep)
	}

	if stdout, stderr, code := runInspectCommand(t, project, "clean"); code != 0 {
		t.Fatalf("clean exit = %d, stderr = %q\n%s", code, stderr, stdout)
	}
	data = checkAbsent(t)
	for _, name := range []string{"//", "//dep"} {
		pkg := inspectPackageNamed(t, data, name)
		if _, err := os.Stat(pkg.BuildDir); !os.IsNotExist(err) {
			t.Fatalf("%s build dir survived clean: %q", name, pkg.BuildDir)
		}
	}
}

func TestInspectTargetFlagsFirmwareSample(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".work", "arena", "project"))
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		t.Skipf("firmware sample project %s unavailable", root)
	}
	stdout, stderr, code := runInspectCommand(t, root, "inspect", "--set", "toolchain=host")
	if code != 0 {
		t.Fatalf("inspect exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	var gpu *inspectTarget
	for i := range envelope.Data.Packages {
		pkg := &envelope.Data.Packages[i]
		for j := range pkg.Targets {
			target := &pkg.Targets[j]
			for _, flag := range slices.Concat(target.CFlags, target.CxxFlags, target.LdFlags) {
				if flag == "-DCONFIG_GRAPHICS_ACCEL" || flag == "-DCONFIG_FIRMWARE_LVGL" {
					t.Fatalf("%s:%s flags contain the sample's merged global flag %q", pkg.Name, target.Name, flag)
				}
			}
		}
		if pkg.Name == "py32-gpu" {
			for j := range pkg.Targets {
				if pkg.Targets[j].Name == "py32-gpu" {
					gpu = &pkg.Targets[j]
				}
			}
		}
	}
	if gpu == nil || len(gpu.CFlags) == 0 {
		t.Skip("firmware sample has no flag-bearing py32-gpu target")
	}
	for _, want := range []string{"-fshort-enums", "-fshort-wchar"} {
		if !slices.Contains(gpu.CFlags, want) {
			t.Fatalf("py32-gpu cFlags = %v, missing declared flag %q", gpu.CFlags, want)
		}
	}
	for _, toolchainDefault := range []string{"-Wstrict-prototypes", "-fstack-protector-strong"} {
		if slices.Contains(gpu.CFlags, toolchainDefault) {
			t.Fatalf("py32-gpu cFlags = %v, contains host toolchain default %q", gpu.CFlags, toolchainDefault)
		}
	}
}

func writeInspectStdoutProject(t *testing.T) string {
	t.Helper()
	project := filepath.Join(canonicalTempDir(t), "proj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import (
	"fmt"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		fmt.Println("INSPECT_ONCONFIG_STDOUT")
		ctx.Option("gate").SetType(api.OptionBool).SetDefault(true)
	})
	fmt.Println("INSPECT_ONREQUIRE_STDOUT")
	p.OnBuild(func(ctx *api.BuildContext) {
		fmt.Println("INSPECT_ONBUILD_STDOUT")
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("src/*.c")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), "int main(void) { return 0; }\n")
	return project
}

func TestInspectInstallPlan(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "proj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnInstall(func(ctx *api.InstallContext) {
		ctx.AddInstalls("oninstall.conf", "etc/oninstall.conf")
		panic("OnInstall must not run during inspect")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.AddInstalls("config/app.conf", "etc/app.conf")
		ctx.AddInstalls("docs/readme.txt", "share/doc/readme.txt")
		ctx.Target("app").SetKind(api.TargetBinary).SetInstallDir("sbin")
		ctx.Target("lib").SetKind(api.TargetStatic)
		ctx.Target("void").SetKind(api.TargetVoid)
		ctx.Target("obj").SetKind(api.TargetObject)
		ctx.Target("off").SetKind(api.TargetBinary).SetInstall(false)
		ctx.Target("tests").SetKind(api.TargetBinary).SetTest(true)
		ctx.Target("fw").SetKind(api.TargetBinary).
			AddPostLinkOutputs("{output}.hex", "{output}.bin")
	})
}
`)

	stdout, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 {
		t.Fatalf("inspect exit = %d, stderr = %q", code, stderr)
	}
	if stderr != "" {
		t.Fatalf("successful inspect wrote stderr: %q", stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	data := envelope.Data
	if want := filepath.Join(project, "install"); data.InstallPrefix != want {
		t.Errorf("installPrefix = %q, want %q", data.InstallPrefix, want)
	}
	if want := filepath.Join(project, "install", "manifest.json"); data.InstallManifest != want {
		t.Errorf("installManifest = %q, want %q", data.InstallManifest, want)
	}
	proj := inspectPackageNamed(t, data, "//")
	wantInstalls := []inspectInstall{
		{Source: "config/app.conf", Dest: "etc/app.conf"},
		{Source: "docs/readme.txt", Dest: "share/doc/readme.txt"},
	}
	for _, test := range []struct {
		target      string
		installPath string
	}{
		{"app", "sbin/app"},
		{"lib", "lib/liblib.a"},
		{"void", ""},
		{"obj", ""},
		{"off", ""},
		{"tests", ""},
		{"fw", "bin/fw"},
	} {
		target := inspectTargetNamed(t, proj, test.target)
		if target.InstallPath != test.installPath {
			t.Errorf("%s installPath = %q, want %q", test.target, target.InstallPath, test.installPath)
		}
		if !slices.Equal(target.Installs, wantInstalls) {
			t.Errorf("%s installs = %+v, want the package-level entries", test.target, target.Installs)
		}
	}
	fw := inspectTargetNamed(t, proj, "fw")
	if !slices.Equal(fw.PostLinkOutputs, []string{"{output}.hex", "{output}.bin"}) {
		t.Errorf("fw postLinkOutputs = %v", fw.PostLinkOutputs)
	}
	if strings.Contains(stdout, "oninstall.conf") {
		t.Fatalf("inspect executed OnInstall:\n%s", stdout)
	}
	for _, dir := range []string{"build", "install"} {
		if _, err := os.Stat(filepath.Join(project, dir)); !os.IsNotExist(err) {
			t.Fatalf("inspect created %s: %v", dir, err)
		}
	}

	again, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("second inspect exit = %d, stderr = %q", code, stderr)
	}
	if again != stdout {
		t.Fatal("consecutive inspect runs are not byte-identical")
	}
}

func TestInspectSuppressesBuildscriptStdout(t *testing.T) {
	project := writeInspectStdoutProject(t)

	stdout, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	if strings.Contains(stdout, "INSPECT_") {
		t.Fatalf("buildscript stdout leaked into the JSON document:\n%s", stdout)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	if len(envelope.Data.Roots) != 1 || envelope.Data.Roots[0] != "//" {
		t.Fatalf("roots = %v", envelope.Data.Roots)
	}

	stdout, stderr, code = runInspectCommand(t, project, "inspect", "--set", "//:gate=maybe")
	if code != 1 {
		t.Fatalf("invalid --set exit = %d, want 1 (stderr %q)", code, stderr)
	}
	if strings.Contains(stdout, "INSPECT_") {
		t.Fatalf("buildscript stdout leaked into the error envelope:\n%s", stdout)
	}
	envelope = decodeInspectEnvelope(t, stdout)
	if envelope.Status != "error" || envelope.Data != nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	if len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].Code != "VMAKE_E_OPTION" {
		t.Fatalf("diagnostics = %+v", envelope.Diagnostics)
	}
	if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "Error: ") {
		t.Fatalf("stderr = %q, want one human error line", stderr)
	}

	t.Run("configure_failure", func(t *testing.T) {
		broken := filepath.Join(canonicalTempDir(t), "broken")
		writeExtensionFile(t, filepath.Join(broken, "build.go"), `package main

import (
	"fmt"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		fmt.Println("INSPECT_BROKEN_STDOUT")
		panic("configure failure")
	})
}
`)
		stdout, stderr, code := runInspectCommand(t, broken, "inspect")
		if code != 1 {
			t.Fatalf("exit = %d, want 1 (stderr %q)", code, stderr)
		}
		if strings.Contains(stdout, "INSPECT_") {
			t.Fatalf("buildscript stdout leaked into the error envelope:\n%s", stdout)
		}
		envelope := decodeInspectEnvelope(t, stdout)
		if envelope.Status != "error" || envelope.Data != nil {
			t.Fatalf("envelope = %+v", envelope)
		}
		if len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].Code != "VMAKE_E_INSPECT" {
			t.Fatalf("diagnostics = %+v", envelope.Diagnostics)
		}
		if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "Error: ") {
			t.Fatalf("stderr = %q, want one human error line", stderr)
		}
	})
}

func TestInspectSetOverridesAreHypothetical(t *testing.T) {
	project := writeInspectProject(t, canonicalTempDir(t))
	configPath := filepath.Join(project, "configs", "default.json")

	stdout, stderr, code := runInspectCommand(t, project, "inspect", "--set", "//:with_dep=false")
	if code != 0 || stderr != "" {
		t.Fatalf("override inspect exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("override envelope = %+v", envelope)
	}
	data := envelope.Data
	if data.Overrides["//:with_dep"] != false {
		t.Errorf("overrides = %v", data.Overrides)
	}
	proj := inspectPackageNamed(t, data, "//")
	if proj.Options["with_dep"] != false {
		t.Errorf("effective with_dep = %v", proj.Options["with_dep"])
	}
	dep := inspectPackageNamed(t, data, "//dep")
	if dep.Needed || dep.Targets != nil {
		t.Errorf("dep should not be needed: %+v", dep)
	}
	if len(data.Graph) != 0 {
		t.Errorf("graph = %v, want empty", data.Graph)
	}
	if _, err := os.Stat(configPath); !os.IsNotExist(err) {
		t.Fatalf("%s was written by inspect --set: %v", configPath, err)
	}

	stdout, stderr, code = runInspectCommand(t, project, "inspect", "--set", "//dep:dep_mode=slow")
	if code != 0 || stderr != "" {
		t.Fatalf("choice override exit = %d, stderr = %q", code, stderr)
	}
	data = decodeInspectEnvelope(t, stdout).Data
	if data.Overrides["//dep:dep_mode"] != "slow" {
		t.Errorf("overrides = %v", data.Overrides)
	}
	if got := inspectPackageNamed(t, data, "//dep").Options["dep_mode"]; got != "slow" {
		t.Errorf("effective dep_mode = %v", got)
	}

	stdout, stderr, code = runInspectCommand(t, project, "inspect", "--set", "optimization=2", "--set", "debug_info=off")
	if code != 0 || stderr != "" {
		t.Fatalf("global override exit = %d, stderr = %q", code, stderr)
	}
	data = decodeInspectEnvelope(t, stdout).Data
	if data.Optimization != "2" || data.DebugInfo || data.Global["optimization"] != "2" || data.Overrides["optimization"] != "2" {
		t.Errorf("global override not applied: optimization=%q debugInfo=%v global=%v overrides=%v", data.Optimization, data.DebugInfo, data.Global, data.Overrides)
	}
	if _, err := os.Stat(configPath); !os.IsNotExist(err) {
		t.Fatalf("%s was written by inspect --set: %v", configPath, err)
	}
}

func TestInspectSetTypedCoercion(t *testing.T) {
	project := writeInspectProject(t, canonicalTempDir(t))
	configPath := filepath.Join(project, "configs", "default.json")

	for _, raw := range []string{"42", "true", "on", "false", ""} {
		t.Run("string_"+raw, func(t *testing.T) {
			stdout, stderr, code := runInspectCommand(t, project, "inspect", "--set", "//:label="+raw)
			if code != 0 || stderr != "" {
				t.Fatalf("exit = %d, stderr = %q", code, stderr)
			}
			data := decodeInspectEnvelope(t, stdout).Data
			if data.Overrides["//:label"] != raw {
				t.Errorf("overrides = %#v, want string %q", data.Overrides, raw)
			}
			if got := inspectPackageNamed(t, data, "//").Options["label"]; got != raw {
				t.Errorf("effective label = %#v, want string %q", got, raw)
			}
		})
	}

	for _, test := range []struct {
		raw  string
		want bool
	}{
		{"true", true}, {"false", false},
		{"on", true}, {"off", false},
		{"1", true}, {"0", false},
	} {
		t.Run("bool_"+test.raw, func(t *testing.T) {
			stdout, stderr, code := runInspectCommand(t, project, "inspect", "--set", "//:with_dep="+test.raw)
			if code != 0 || stderr != "" {
				t.Fatalf("exit = %d, stderr = %q", code, stderr)
			}
			data := decodeInspectEnvelope(t, stdout).Data
			if data.Overrides["//:with_dep"] != test.want {
				t.Errorf("overrides = %#v, want bool %v", data.Overrides, test.want)
			}
			if got := inspectPackageNamed(t, data, "//").Options["with_dep"]; got != test.want {
				t.Errorf("effective with_dep = %#v, want bool %v", got, test.want)
			}
		})
	}

	stdout, stderr, code := runInspectCommand(t, project, "inspect", "--set", "//:retries=42")
	if code != 0 || stderr != "" {
		t.Fatalf("int override exit = %d, stderr = %q", code, stderr)
	}
	data := decodeInspectEnvelope(t, stdout).Data
	if data.Overrides["//:retries"] != float64(42) {
		t.Errorf("overrides = %#v, want number 42", data.Overrides)
	}
	if got := inspectPackageNamed(t, data, "//").Options["retries"]; got != float64(42) {
		t.Errorf("effective retries = %#v, want number 42", got)
	}

	first, stderr, code := runInspectCommand(t, project, "inspect", "--set", "//:label=42")
	if code != 0 || stderr != "" {
		t.Fatalf("first typed run exit = %d, stderr = %q", code, stderr)
	}
	again, stderr, code := runInspectCommand(t, project, "inspect", "--set", "//:label=42")
	if code != 0 || stderr != "" {
		t.Fatalf("second typed run exit = %d, stderr = %q", code, stderr)
	}
	if again != first {
		t.Fatal("consecutive inspect --set runs are not byte-identical")
	}
	if _, err := os.Stat(configPath); !os.IsNotExist(err) {
		t.Fatalf("%s was written by inspect --set: %v", configPath, err)
	}
	for _, dir := range []string{"build", "install"} {
		if _, err := os.Stat(filepath.Join(project, dir)); !os.IsNotExist(err) {
			t.Fatalf("inspect --set created %s: %v", dir, err)
		}
	}
}

func TestInspectSetErrors(t *testing.T) {
	project := writeInspectProject(t, canonicalTempDir(t))
	configPath := filepath.Join(project, "configs", "default.json")
	for _, test := range []struct {
		name string
		args []string
	}{
		{"syntax", []string{"--set", "//:with_dep"}},
		{"unknown_package", []string{"--set", "//nope:x=1"}},
		{"unknown_option", []string{"--set", "//:nope=1"}},
		{"unknown_global", []string{"--set", "nope=1"}},
		{"wrong_type", []string{"--set", "//:with_dep=maybe"}},
		{"wrong_type_string", []string{"--set", "//:retries=quick"}},
		{"invalid_choice", []string{"--set", "//dep:dep_mode=warp"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, code := runInspectCommand(t, project, append([]string{"inspect"}, test.args...)...)
			if code != 1 {
				t.Fatalf("exit = %d, want 1 (stderr %q)", code, stderr)
			}
			envelope := decodeInspectEnvelope(t, stdout)
			if envelope.Status != "error" || envelope.Data != nil {
				t.Fatalf("envelope = %+v", envelope)
			}
			if len(envelope.Diagnostics) != 1 {
				t.Fatalf("diagnostics = %+v", envelope.Diagnostics)
			}
			diagnostic := envelope.Diagnostics[0]
			if diagnostic.Severity != "error" || diagnostic.Code != "VMAKE_E_OPTION" || diagnostic.Message == "" {
				t.Fatalf("diagnostic = %+v", diagnostic)
			}
			if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "Error: ") {
				t.Fatalf("stderr = %q, want one human error line", stderr)
			}
			if _, err := os.Stat(configPath); !os.IsNotExist(err) {
				t.Fatalf("%s was written by an invalid --set: %v", configPath, err)
			}
		})
	}
}

func TestInspectSetInvalidBoolValue(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "proj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("gate").
			SetType(api.OptionBool).
			SetDefault(true).
			SetOnApply(func(ctx *api.ConfigContext, val any) {
				if !ctx.Bool("gate") {
					return
				}
			})
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}
`)
	stdout, stderr, code := runInspectCommand(t, project, "inspect", "--set", "//:gate=maybe")
	if code != 1 {
		t.Fatalf("exit = %d, want 1 (stderr %q)", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "error" || envelope.Data != nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	if len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].Code != "VMAKE_E_OPTION" || envelope.Diagnostics[0].Severity != "error" {
		t.Fatalf("diagnostics = %+v", envelope.Diagnostics)
	}
	if !strings.Contains(envelope.Diagnostics[0].Message, "invalid bool value") {
		t.Fatalf("diagnostic = %+v, want an invalid bool value message", envelope.Diagnostics[0])
	}
	if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "Error: ") || strings.Contains(stderr, "panic:") {
		t.Fatalf("stderr = %q, want one human error line", stderr)
	}
}

func TestInspectScriptErrorEnvelope(t *testing.T) {
	for _, test := range []struct {
		name   string
		script string
	}{
		{"load", "package main\n\nfunc Main(p *api.Package) {\n"},
		{"configure", `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) { panic("configure failure") })
}
`},
	} {
		t.Run(test.name, func(t *testing.T) {
			project := filepath.Join(canonicalTempDir(t), "broken")
			writeExtensionFile(t, filepath.Join(project, "build.go"), test.script)
			stdout, stderr, code := runInspectCommand(t, project, "inspect")
			if code != 1 {
				t.Fatalf("exit = %d, want 1 (stderr %q)", code, stderr)
			}
			envelope := decodeInspectEnvelope(t, stdout)
			if envelope.Status != "error" || envelope.Data != nil {
				t.Fatalf("envelope = %+v", envelope)
			}
			if len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].Code != "VMAKE_E_INSPECT" || envelope.Diagnostics[0].Severity != "error" {
				t.Fatalf("diagnostics = %+v", envelope.Diagnostics)
			}
			lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
			if len(lines) == 0 || strings.Count(stderr, "Error: ") != 1 || !strings.HasPrefix(lines[len(lines)-1], "Error: ") {
				t.Fatalf("stderr = %q, want one human error line", stderr)
			}
		})
	}
}

func TestInspectTargetDeclarationWarning(t *testing.T) {
	dir := canonicalTempDir(t)
	project := filepath.Join(dir, "proj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//broken")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid).AddDeps("//broken:*")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "broken", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) { panic("declaration failure") })
}
`)
	stdout, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr %q)", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	if len(envelope.Diagnostics) != 1 {
		t.Fatalf("diagnostics = %+v, want the declaration warning", envelope.Diagnostics)
	}
	diagnostic := envelope.Diagnostics[0]
	if diagnostic.Severity != "warning" || diagnostic.Code != "VMAKE_W_TARGET_DECLARE" ||
		!strings.Contains(diagnostic.Message, "//broken") || diagnostic.Fix == "" {
		t.Fatalf("diagnostic = %+v", diagnostic)
	}
	broken := inspectPackageNamed(t, envelope.Data, "//broken")
	if !broken.Needed || broken.Targets != nil {
		t.Fatalf("broken package = %+v", broken)
	}
	if stderr != "Warning: "+diagnostic.Message+"\n" {
		t.Fatalf("stderr = %q, want the per-package warning", stderr)
	}
}

func TestInspectSourceMissingWarning(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "proj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//lib")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary)
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "lib", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnPackage(func(p *api.Package) {
		p.SetGit("https://example.invalid/lib.git")
		p.AddVersion("1.0.0", "v1.0.0")
	})
}
`)
	checkWarning := func(t *testing.T) {
		t.Helper()
		stdout, stderr, code := runInspectCommand(t, project, "inspect")
		if code != 0 {
			t.Fatalf("inspect exit = %d, stderr = %q", code, stderr)
		}
		envelope := decodeInspectEnvelope(t, stdout)
		if envelope.Status != "ok" || envelope.Data == nil {
			t.Fatalf("envelope = %+v", envelope)
		}
		if len(envelope.Diagnostics) != 1 {
			t.Fatalf("diagnostics = %+v", envelope.Diagnostics)
		}
		diagnostic := envelope.Diagnostics[0]
		if diagnostic.Severity != "warning" || diagnostic.Code != "VMAKE_W_SOURCE_MISSING" || diagnostic.Package != "//lib" {
			t.Fatalf("diagnostic = %+v", diagnostic)
		}
		for _, want := range []string{"package //lib", "https://example.invalid/lib.git", "version 1.0.0"} {
			if !strings.Contains(diagnostic.Message, want) {
				t.Errorf("diagnostic message %q missing %q", diagnostic.Message, want)
			}
		}
		if stderr != "Warning: "+diagnostic.Message+"\n" {
			t.Fatalf("stderr = %q, want one warning line", stderr)
		}
		lib := inspectPackageNamed(t, envelope.Data, "//lib")
		if !lib.Needed || lib.SourcePresent {
			t.Fatalf("lib package = %+v", lib)
		}
		if proj := inspectPackageNamed(t, envelope.Data, "//"); !proj.SourcePresent {
			t.Fatalf("plain local package sourcePresent = false")
		}
	}

	libSrcDir := repo.NewSourceStore(filepath.Join(project, ".vmake_deps"), "").SourceDir("//lib")
	checkWarning(t)
	if err := os.MkdirAll(libSrcDir, 0755); err != nil {
		t.Fatal(err)
	}
	checkWarning(t)

	writeExtensionFile(t, filepath.Join(libSrcDir, "lib.c"), "int lib(void) { return 1; }\n")
	stdout, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("materialized inspect exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if len(envelope.Diagnostics) != 0 {
		t.Fatalf("diagnostics = %+v, want none", envelope.Diagnostics)
	}
	if lib := inspectPackageNamed(t, envelope.Data, "//lib"); !lib.SourcePresent {
		t.Fatalf("populated lib source reported as absent")
	}
}

func TestInspectSourceMissingWarningRemoteRegistry(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	state := canonicalTempDir(t)
	repoDir := filepath.Join(state, "repos", "official")
	writeExtensionFile(t, filepath.Join(repoDir, "packages", "d", "demo", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnPackage(func(p *api.Package) {
		p.SetGit("https://example.invalid/demo.git")
		p.AddVersion("1.0.0", "v1.0.0")
	})
}
`)
	runGitLine(t, repoDir, "init", "-q")
	runGitLine(t, repoDir, "config", "user.email", "test@example.com")
	runGitLine(t, repoDir, "config", "user.name", "test")
	runGitLine(t, repoDir, "add", "-A")
	runGitLine(t, repoDir, "commit", "-q", "-m", "registry")

	project := filepath.Join(canonicalTempDir(t), "proj")
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{"modules":{"official":"*"}}`)
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("official/demo")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddDeps("official/demo:*")
	})
}
`)
	stdout, stderr, code := runInspectCommandWithState(t, project, state, "inspect")
	if code != 0 {
		t.Fatalf("inspect exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	if len(envelope.Diagnostics) != 1 {
		t.Fatalf("diagnostics = %+v", envelope.Diagnostics)
	}
	diagnostic := envelope.Diagnostics[0]
	if diagnostic.Severity != "warning" || diagnostic.Code != "VMAKE_W_SOURCE_MISSING" || diagnostic.Package != "official/demo" {
		t.Fatalf("diagnostic = %+v", diagnostic)
	}
	for _, want := range []string{"package official/demo", "https://example.invalid/demo.git", "version 1.0.0"} {
		if !strings.Contains(diagnostic.Message, want) {
			t.Errorf("diagnostic message %q missing %q", diagnostic.Message, want)
		}
	}
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "WARNING: VMAKE_TRUST_ALL=1 bypasses repository trust; test/CI only") || lines[1] != "Warning: "+diagnostic.Message {
		t.Fatalf("stderr = %q, want trust-all warning and one diagnostic warning line", stderr)
	}
	demo := inspectPackageNamed(t, envelope.Data, "official/demo")
	if !demo.Needed || demo.SourcePresent || demo.Container != "official" {
		t.Fatalf("remote package = %+v", demo)
	}
	if _, err := os.Stat(filepath.Join(project, ".vmake_deps")); !os.IsNotExist(err) {
		t.Fatalf("inspect materialized the remote source tree: %v", err)
	}
}

func TestInspectExpectedSourceDirectories(t *testing.T) {
	deps := canonicalTempDir(t)
	res := resolver.NewResolver(nil, deps)
	ctx := &RuntimeContext{Paths: &pipeline.Paths{DepsDir: deps}, Resolver: res, DepGraph: res.Graph()}
	remoteNode := func(name, container, rel string, kind resolver.SourceKind, dir string) *resolver.PackageNode {
		src := buildscript.NewSource(name, filepath.Join(dir, "build.go"), dir, api.SourceRemote)
		src.Container = container
		src.RelPath = rel
		return resolver.NewPackageNode(name, container, rel, kind, src, api.NewPackage())
	}

	store := repo.NewSourceStore(deps, "")
	registry := remoteNode("official/demo", "official", "demo", resolver.SourceKindRegistry, filepath.Join(deps, "wrapper"))
	registryDir := store.SourceDir("official/demo")
	if got := pipeline.ExpectedPackageSourceDir(ctx, "official/demo", registry); got != registryDir {
		t.Fatalf("registry source dir = %q, want %q", got, registryDir)
	}
	if pipeline.IsPackageSourcePresent(ctx, "official/demo", registry) {
		t.Fatal("absent registry tree reported present")
	}
	if err := os.MkdirAll(registryDir, 0755); err != nil {
		t.Fatal(err)
	}
	if pipeline.IsPackageSourcePresent(ctx, "official/demo", registry) {
		t.Fatal("empty registry tree reported present")
	}
	writeExtensionFile(t, filepath.Join(registryDir, "payload.c"), "int demo(void) { return 0; }\n")
	if !pipeline.IsPackageSourcePresent(ctx, "official/demo", registry) {
		t.Fatal("populated registry tree reported absent")
	}

	memberDir := filepath.Join(store.SourceDir("native/root"), "member")
	member := remoteNode("native/root/member", "native/root", "member", resolver.SourceKindNative, memberDir)
	if got := pipeline.ExpectedPackageSourceDir(ctx, "native/root/member", member); got != memberDir {
		t.Fatalf("shared native member dir = %q, want %q", got, memberDir)
	}
	writeExtensionFile(t, filepath.Join(memberDir, "build.go"), "package main\n")
	if !pipeline.IsPackageSourcePresent(ctx, "native/root/member", member) {
		t.Fatal("shared native member tree reported absent")
	}
	member.Pkg.SetGit("https://example.invalid/member.git")
	wantThirdParty := store.SourceDir("native/root/member")
	if got := pipeline.ExpectedPackageSourceDir(ctx, "native/root/member", member); got != wantThirdParty {
		t.Fatalf("own-git native member dir = %q, want %q", got, wantThirdParty)
	}
	if pipeline.IsPackageSourcePresent(ctx, "native/root/member", member) {
		t.Fatal("own-git native member tree reported present before materialization")
	}

	localDir := filepath.Join(canonicalTempDir(t), "lib")
	if err := os.MkdirAll(localDir, 0755); err != nil {
		t.Fatal(err)
	}
	localSrc := buildscript.NewSource("//lib", filepath.Join(localDir, "build.go"), localDir, api.SourceLocal)
	localSrc.Container = api.LocalContainerID
	localSrc.RelPath = "lib"
	local := resolver.NewPackageNode("//lib", api.LocalContainerID, "lib", resolver.SourceKindLocal, localSrc, api.NewPackage())
	local.Pkg.SetGit("https://example.invalid/lib.git")
	if got, want := pipeline.ExpectedPackageSourceDir(ctx, "//lib", local), store.SourceDir("//lib"); got != want {
		t.Fatalf("local SetGit source dir = %q, want %q", got, want)
	}
	if pipeline.IsPackageSourcePresent(ctx, "//lib", local) {
		t.Fatal("absent local SetGit tree reported present")
	}

	plainDir := filepath.Join(canonicalTempDir(t), "plain")
	writeExtensionFile(t, filepath.Join(plainDir, "build.go"), "package main\n")
	plainSrc := buildscript.NewSource("//plain", filepath.Join(plainDir, "build.go"), plainDir, api.SourceLocal)
	plainSrc.Container = api.LocalContainerID
	plainSrc.RelPath = "plain"
	plain := resolver.NewPackageNode("//plain", api.LocalContainerID, "plain", resolver.SourceKindLocal, plainSrc, api.NewPackage())
	if got := pipeline.ExpectedPackageSourceDir(ctx, "//plain", plain); got != plainDir {
		t.Fatalf("plain local source dir = %q, want %q", got, plainDir)
	}
	if !pipeline.IsPackageSourcePresent(ctx, "//plain", plain) {
		t.Fatal("plain local package dir reported absent")
	}
}

func checkInspectWarnings(t *testing.T, envelope *inspectEnvelope, stderr string) {
	t.Helper()
	if len(envelope.Diagnostics) == 0 {
		if stderr != "" {
			t.Fatalf("inspect wrote stderr without diagnostics: %q", stderr)
		}
		return
	}
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if len(lines) != len(envelope.Diagnostics) {
		t.Fatalf("stderr = %q, want one warning line per diagnostic", stderr)
	}
	for i, diagnostic := range envelope.Diagnostics {
		if diagnostic.Severity != "warning" {
			t.Fatalf("diagnostic = %+v, want warning", diagnostic)
		}
		if want := "Warning: " + diagnostic.Message; lines[i] != want {
			t.Fatalf("stderr line %d = %q, want %q", i, lines[i], want)
		}
	}
}

func TestInspectFixtures(t *testing.T) {
	fixtures := []string{
		filepath.Join("..", "..", "test_data", "01_simple_c"),
		filepath.Join("..", "..", "test_data", "03_multi_target"),
		filepath.Join("..", "..", "test_data", "04_multi_module"),
	}
	if runtime.GOOS == "linux" {
		fixtures = append(fixtures, filepath.Join("..", "..", "test_linux", "17_firmware"))
	}
	for _, fixture := range fixtures {
		root, err := filepath.Abs(fixture)
		if err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			t.Skipf("fixture %s unavailable", root)
		}
		t.Run(filepath.Base(root), func(t *testing.T) {
			before, err := os.ReadFile(filepath.Join(root, "configs", "default.json"))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			stdout, stderr, code := runInspectCommand(t, root, "inspect")
			if code != 0 {
				t.Fatalf("inspect exit = %d, stderr = %q", code, stderr)
			}
			envelope := decodeInspectEnvelope(t, stdout)
			if envelope.SchemaVersion != 1 || envelope.Command != "inspect" || envelope.Status != "ok" || envelope.Data == nil {
				t.Fatalf("envelope = %+v", envelope)
			}
			checkInspectWarnings(t, envelope, stderr)
			data := envelope.Data
			if data.Root != root || data.Optimization == "" || data.Toolchain == "" || data.CompileDatabase == "" || data.BuildReport == "" {
				t.Fatalf("data header = %+v", data)
			}
			if len(data.Packages) == 0 || len(data.Roots) == 0 {
				t.Fatalf("empty model: roots=%v packages=%d", data.Roots, len(data.Packages))
			}
			for _, pkg := range data.Packages {
				if pkg.Name == "" || pkg.Kind == "" || pkg.SourceDir == "" || pkg.Deps == nil {
					t.Fatalf("incomplete package entry: %+v", pkg)
				}
				for _, target := range pkg.Targets {
					if target.Name == "" || target.Kind == "" {
						t.Fatalf("incomplete target entry: %+v", target)
					}
				}
			}
			if data.ToolchainInfo == nil || data.ToolchainInfo.Name == "" || data.ToolchainInfo.CC == "" {
				t.Fatalf("toolchainInfo = %+v", data.ToolchainInfo)
			}
			if data.Global == nil || data.Graph == nil {
				t.Fatalf("global = %v, graph = %v", data.Global, data.Graph)
			}
			again, stderr, code := runInspectCommand(t, root, "inspect")
			if code != 0 {
				t.Fatalf("second inspect exit = %d, stderr = %q", code, stderr)
			}
			if again != stdout {
				t.Fatal("consecutive inspect runs are not byte-identical")
			}
			checkInspectWarnings(t, decodeInspectEnvelope(t, again), stderr)
			after, err := os.ReadFile(filepath.Join(root, "configs", "default.json"))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("inspect modified configs/default.json")
			}
		})
	}
}

func TestInspectCommandRegistration(t *testing.T) {
	app := testApp(t)
	cmd, _, err := app.root.Find([]string{"inspect"})
	if err != nil {
		t.Fatalf("inspect not registered: %v", err)
	}
	if cmd.Name() != "inspect" {
		t.Fatalf("command = %q", cmd.Name())
	}
	if cmd.Flags().Lookup("set") == nil {
		t.Fatal("inspect has no --set flag")
	}
	ref := generateCLIRef(app.root)
	if !strings.Contains(ref, "vmake inspect") || !strings.Contains(ref, "--set <value>") {
		t.Fatalf("CLI reference missing inspect:\n%s", ref)
	}
}

func TestInspectSkipsTargetDeclarationForMissingSource(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "proj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//lib")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddDeps("//lib:lib")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "lib", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnPackage(func(p *api.Package) {
		p.SetGit("https://example.invalid/lib.git")
		p.AddVersion("1.0.0", "v1.0.0")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		panic("declaration failure")
	})
}
`)

	stdout, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 {
		t.Fatalf("inspect exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	if len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].Code != "VMAKE_W_SOURCE_MISSING" {
		t.Fatalf("diagnostics = %+v, want only the source-missing warning", envelope.Diagnostics)
	}
	lib := inspectPackageNamed(t, envelope.Data, "//lib")
	if !lib.Needed || lib.SourcePresent || lib.Targets != nil {
		t.Fatalf("lib package = %+v, want needed missing source without targets", lib)
	}
	if strings.Contains(stderr, "panic") || strings.Contains(stderr, "VMAKE_W_TARGET_DECLARE") {
		t.Fatalf("stderr = %q, want only the source warning", stderr)
	}
	if stderr != "Warning: "+envelope.Diagnostics[0].Message+"\n" {
		t.Fatalf("stderr = %q, want one warning line", stderr)
	}
	proj := inspectPackageNamed(t, envelope.Data, "//")
	if targets := proj.Targets; len(targets) != 1 || targets[0].Name != "app" {
		t.Fatalf("proj targets = %+v, want app declared for its present source", targets)
	}
}

func TestInspectReportsBuildAndTestStateSeparately(t *testing.T) {
	project := writeTestCommandProject(t, passingTestSource)
	if stdout, stderr, code := runBuildCommand(t, project, "build"); code != 0 {
		t.Fatalf("build exit = %d, stderr = %q\n%s", code, stderr, stdout)
	}
	if stdout, stderr, code := runBuildCommand(t, project, "test"); code != 0 {
		t.Fatalf("test exit = %d, stderr = %q\n%s", code, stderr, stdout)
	}

	stdout, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("inspect exit = %d, stderr = %q", code, stderr)
	}
	data := decodeInspectEnvelope(t, stdout).Data
	if data == nil {
		t.Fatal("inspect returned no data")
	}
	if !data.BuildReportPresent {
		t.Fatal("buildReportPresent = false")
	}
	if data.TestReport != buildreport.TestReportPath(project) || !data.TestReportPresent {
		t.Fatalf("test report missing: path=%q present=%v", data.TestReport, data.TestReportPresent)
	}

	if stdout, stderr, code := runInspectCommand(t, project, "clean"); code != 0 {
		t.Fatalf("clean exit = %d, stderr = %q\n%s", code, stderr, stdout)
	}
	stdout, stderr, code = runInspectCommand(t, project, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("inspect after clean exit = %d, stderr = %q", code, stderr)
	}
	data = decodeInspectEnvelope(t, stdout).Data
	if data == nil {
		t.Fatal("inspect after clean returned no data")
	}
	if data.BuildReportPresent || data.TestReportPresent {
		t.Fatalf("reports survived clean: build=%v test=%v", data.BuildReportPresent, data.TestReportPresent)
	}
}

func TestInspectTargetFieldsUseRequiresAndOptionDefs(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "proj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//dep_a", "//dep_b")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("board").SetValues("evb", "mini").SetDefault("evb").SetDescription("Target board")
		ctx.Option("baud").SetType(api.OptionInt).SetDefault(115200).SetDescription("UART baudrate").SetGroup("UART")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("gen").
			SetKind(api.TargetVoid).
			AddInputs("schema.idl").
			AddOutputs("gen.h").
			SetBuildFunc(func(pkg *api.Package) error { return nil })
		ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("src/main.c").
			AddPublicDefines("PUB_DEF=1").
			AddPublicCFlags("-fpub-c").
			AddPublicCxxFlags("-fpub-cxx").
			AddPublicLdFlags("-Wl,--pub").
			AddPublicLinks("m").
			SetLinkerScript("board.ld").
			SetKeepGlobalSymbols("keep.syms").
			UseRequires().
			AddDeps("gen")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), "int main(void) { return 0; }\n")
	for _, dep := range []string{"dep_a", "dep_b"} {
		writeExtensionFile(t, filepath.Join(project, dep, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("lib").SetKind(api.TargetStatic).AddFiles("lib.c")
	})
}
`)
		writeExtensionFile(t, filepath.Join(project, dep, "lib.c"), "int "+dep+"(void) { return 1; }\n")
	}

	stdout, stderr, code := runInspectCommand(t, project, "inspect", "-s", "board=mini")
	if code != 0 || stderr != "" {
		t.Fatalf("inspect exit = %d, stderr = %q\n%s", code, stderr, stdout)
	}
	if strings.Contains(stdout, `"languages"`) {
		t.Fatalf("inspect JSON still contains removed languages field:\n%s", stdout)
	}
	data := decodeInspectEnvelope(t, stdout).Data
	if data == nil {
		t.Fatal("inspect returned nil data")
	}
	boardDef, ok := data.GlobalOptionDefs["board"]
	if !ok || boardDef.Type != "choice" || boardDef.Default != "evb" || boardDef.Description != "Target board" ||
		!slices.Equal(boardDef.Values, []string{"evb", "mini"}) || boardDef.Group != api.GroupGlobal {
		t.Fatalf("globalOptionDefs[board] = %+v", boardDef)
	}
	pkg := inspectPackageNamed(t, data, "//")
	baudDef, ok := pkg.OptionDefs["baud"]
	if !ok || baudDef.Type != "int" || baudDef.Default != float64(115200) || baudDef.Description != "UART baudrate" || baudDef.Group != "UART" {
		t.Fatalf("pkg.OptionDefs[baud] = %+v", baudDef)
	}
	app := inspectTargetNamed(t, pkg, "app")
	if !slices.Equal(app.PublicDefines, []string{"PUB_DEF=1"}) ||
		!slices.Equal(app.PublicCFlags, []string{"-fpub-c"}) ||
		!slices.Equal(app.PublicCxxFlags, []string{"-fpub-cxx"}) ||
		!slices.Equal(app.PublicLdFlags, []string{"-Wl,--pub"}) ||
		!slices.Equal(app.PublicLinks, []string{"m"}) ||
		app.LinkerScript != "board.ld" ||
		app.KeepGlobalSymbols != "keep.syms" {
		t.Fatalf("app target fields = %+v", app)
	}
	if !slices.Equal(app.Deps, []string{"//dep_a:*", "//dep_b:*", "gen"}) {
		t.Fatalf("app.Deps = %v, want [//dep_a:* //dep_b:* gen]", app.Deps)
	}
	gen := inspectTargetNamed(t, pkg, "gen")
	if !slices.Equal(gen.Inputs, []string{"schema.idl"}) || !slices.Equal(gen.Outputs, []string{"gen.h"}) {
		t.Fatalf("gen target inputs/outputs = %+v", gen)
	}
}

func TestInspectExposesPackageDirSrcDirAndInternalOption(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "proj")
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{"roots": ["//"]}`)
	writeExtensionFile(t, filepath.Join(project, "sub", "v.c"), "int v(void) { return 1; }\n")
	writeExtensionFile(t, filepath.Join(project, "sub", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("secret").SetType(api.OptionBool).SetDefault(false).SetInternal(true)
		ctx.Option("tune").SetDefault(16).SetAdvanced(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("vlib").SetKind(api.TargetStatic).AddFiles("v.c")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//sub")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid).UseRequires()
	})
}
`)

	stdout, stderr, code := runInspectCommand(t, project, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("inspect exit = %d, stderr = %q\n%s", code, stderr, stdout)
	}
	data := decodeInspectEnvelope(t, stdout).Data
	if data == nil {
		t.Fatal("inspect returned nil data")
	}
	vp := inspectPackageNamed(t, data, "//sub")
	wantDir := filepath.Join(project, "sub")
	if filepath.Clean(vp.PackageDir) != filepath.Clean(wantDir) {
		t.Errorf("packageDir = %q, want %q", vp.PackageDir, wantDir)
	}
	if filepath.Clean(vp.SrcDir) != filepath.Clean(wantDir) {
		t.Errorf("srcDir = %q, want %q", vp.SrcDir, wantDir)
	}
	secretDef, ok := vp.OptionDefs["secret"]
	if !ok || !secretDef.Internal {
		t.Errorf("optionDefs[secret] = %+v, want Internal=true", secretDef)
	}
	tuneDef, ok := vp.OptionDefs["tune"]
	if !ok || !tuneDef.Advanced || tuneDef.Internal {
		t.Errorf("optionDefs[tune] = %+v, want Advanced=true Internal=false", tuneDef)
	}
}

func TestInspectAdditiveFieldsContainersHostAndTargets(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "proj")
	vmakeDir := canonicalTempDir(t)

	writeCLIFiles(t, project, map[string]string{
		"mods/purehelper/vmake.json": `{
			"script": {
				"module": "purehelper",
				"root": ".",
				"exports": ["lib"]
			}
		}`,
		"mods/purehelper/lib/lib.go": `package lib
func Tag() string { return "PURE" }
`,
		"mods/dualmod/vmake.json": `{
			"script": {
				"module": "dualmod",
				"root": ".",
				"exports": ["helper"]
			},
			"exports": {
				"core": "//core"
			}
		}`,
		"mods/dualmod/helper/helper.go": `package helper
func Suffix() string { return "DUAL" }
`,
		"mods/dualmod/core/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("core").SetKind(api.TargetStatic).AddFiles("core.c")
	})
}
`,
		"mods/dualmod/core/core.c": `int core_fn(void) { return 1; }
`,
		"vmake.json": `{
			"roots": ["//"],
			"modules": {
				"acme/purehelper": {"path": "./mods/purehelper"},
				"acme/dualmod": {"path": "./mods/dualmod"}
			},
			"script": {
				"module": "projmod",
				"imports": ["acme/purehelper", "acme/dualmod"]
			}
		}`,
		"tool/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath(api.HostExeName("packer"))
		ctx.Target("packer").
			SetKind(api.TargetVoid).
			AddNamedOutput("exe", out)
	})
}
`,
		"src/main.c": `int main(void) { return 0; }
`,
		"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"purehelper/lib"
	"dualmod/helper"
)
func Main(p *api.Package) {
	p.AddRequires("//tool", "acme/dualmod/core")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("fw").
			SetKind(api.TargetBinary).
			AddFiles("src/main.c").
			AddDeps("acme/dualmod/core:core")

		pkgOut := ctx.BuildPath("out", "fw.pkg")
		metaOut := ctx.BuildPath("out", "fw.meta")
		pack := ctx.Target("pack").
			SetKind(api.TargetVoid).
			SetInstall(true).
			SetInstallDir("artifacts").
			AddNamedOutput("pkg", pkgOut).
			AddNamedOutput("meta", metaOut).
			AddActionInput("tag", lib.Tag()+"_"+helper.Suffix()).
			AddActionInput("signed", true)
		toolPath := pack.UseTargetOutput("//tool:packer", "exe")
		fwPath := pack.UseTargetOutput("fw")
		pack.AddActionInput("tool", toolPath)
		pack.AddActionInput("fw", fwPath)
	})
}
`,
	})

	stdout, stderr, code := runInspectCommandWithState(t, project, vmakeDir, "inspect")
	if code != 0 || stderr != "" {
		t.Fatalf("inspect failed (code=%d) stderr=%q\n%s", code, stderr, stdout)
	}
	env := decodeInspectEnvelope(t, stdout)
	if env.SchemaVersion != 1 {
		t.Fatalf("schemaVersion = %d, want 1", env.SchemaVersion)
	}
	data := env.Data
	if data == nil {
		t.Fatal("nil inspect data")
	}

	// Verify containers[].scriptModule and usages
	containersByID := make(map[string]inspectContainer, len(data.Containers))
	for _, c := range data.Containers {
		containersByID[c.ID] = c
	}
	if c, ok := containersByID["acme/purehelper"]; !ok {
		t.Fatalf("missing container acme/purehelper in %+v", data.Containers)
	} else {
		if c.ScriptModule != "purehelper" {
			t.Errorf("acme/purehelper scriptModule = %q, want purehelper", c.ScriptModule)
		}
		if !slices.Equal(c.Usages, []string{"scripts"}) {
			t.Errorf("acme/purehelper usages = %v, want [scripts]", c.Usages)
		}
	}
	if c, ok := containersByID["acme/dualmod"]; !ok {
		t.Fatalf("missing container acme/dualmod in %+v", data.Containers)
	} else {
		if c.ScriptModule != "dualmod" {
			t.Errorf("acme/dualmod scriptModule = %q, want dualmod", c.ScriptModule)
		}
		if !slices.Equal(c.Usages, []string{"packages", "scripts"}) {
			t.Errorf("acme/dualmod usages = %v, want [packages scripts]", c.Usages)
		}
	}
	if c, ok := containersByID["//"]; !ok {
		t.Fatalf("missing container // in %+v", data.Containers)
	} else {
		if c.ScriptModule != "projmod" {
			t.Errorf("// scriptModule = %q, want projmod", c.ScriptModule)
		}
		if !slices.Equal(c.Usages, []string{"packages"}) {
			t.Errorf("// usages = %v, want [packages]", c.Usages)
		}
	}

	// Verify host package fields
	toolPkg := inspectPackageNamed(t, data, "//tool")
	if !toolPkg.Host {
		t.Errorf("//tool host = false, want true")
	}
	if toolPkg.Toolchain != "host" {
		t.Errorf("//tool toolchain = %q, want host", toolPkg.Toolchain)
	}
	if toolPkg.Platform == nil || toolPkg.Platform.TargetOS != runtime.GOOS || toolPkg.Platform.TargetTriple != "" {
		t.Errorf("//tool platform = %+v, want TargetOS=%s TargetTriple=\"\"", toolPkg.Platform, runtime.GOOS)
	}
	rootPkg := inspectPackageNamed(t, data, "//")
	if rootPkg.Host {
		t.Errorf("// host = true, want false")
	}

	// Verify target namedOutputs, actionInputs, installPaths, and dry-run tokens
	pack := inspectTargetNamed(t, rootPkg, "pack")
	if len(pack.Outputs) != 2 {
		t.Errorf("pack.Outputs = %v, want 2 outputs", pack.Outputs)
	}
	if pack.NamedOutputs["pkg"] == "" || pack.NamedOutputs["meta"] == "" {
		t.Errorf("pack.NamedOutputs = %+v, want pkg and meta", pack.NamedOutputs)
	}
	if pack.ActionInputs["tag"] != "PURE_DUAL" || pack.ActionInputs["signed"] != true {
		t.Errorf("pack.ActionInputs = %+v", pack.ActionInputs)
	}
	if pack.ActionInputs["tool"] != "$target_output(//tool:packer#exe)" {
		t.Errorf("pack.ActionInputs[tool] = %v, want $target_output(//tool:packer#exe)", pack.ActionInputs["tool"])
	}
	if pack.ActionInputs["fw"] != "$target_output(//:fw)" {
		t.Errorf("pack.ActionInputs[fw] = %v, want $target_output(//:fw)", pack.ActionInputs["fw"])
	}
	if !slices.Contains(pack.Inputs, "$target_output(//tool:packer#exe)") || !slices.Contains(pack.Inputs, "$target_output(//:fw)") {
		t.Errorf("pack.Inputs = %v, expected $target_output tokens", pack.Inputs)
	}
	wantInstallPaths := []string{"artifacts/fw.meta", "artifacts/fw.pkg"}
	if !slices.Equal(pack.InstallPaths, wantInstallPaths) {
		t.Errorf("pack.InstallPaths = %v, want %v", pack.InstallPaths, wantInstallPaths)
	}
}

func TestInspectAlwaysEmitsAxesFields(t *testing.T) {
	project := writeInspectProject(t, canonicalTempDir(t))

	stdout, stderr, code := runInspectCommand(t, project, "inspect", "--set", "debug_info=off", "--set", "assertions=off")
	if code != 0 || stderr != "" {
		t.Fatalf("inspect exit = %d, stderr = %q", code, stderr)
	}
	for _, key := range []string{"optimization", "debugInfo", "assertions", "toolchain"} {
		if !strings.Contains(stdout, `"`+key+`":`) {
			t.Errorf("inspect output dropped the always-present %q field:\n%s", key, stdout)
		}
	}
}

func TestInspectExposesOptionProvenanceRangeShowIfAndRejectRules(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "prov_proj")
	writeCLIFiles(t, project, map[string]string{
		"vmake.json": `{"roots":["//app"]}`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//fs", "//policy")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("http").SetDefault(false)
	})
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		if ctx.Bool("http") {
			ctx.SetDefault("//fs", "readonly", true)
		}
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}
`,
		"fs/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("volumes").SetDefault(1).SetRange(1, 8)
		ctx.Option("lfn").SetDefault(true)
		ctx.Option("exfat").SetDefault(true).SetShowIf(api.Enabled("lfn"))
		ctx.Option("readonly").SetDefault(false)
		ctx.Option("mkfs").SetDefault(false)
		ctx.RejectIf(api.All(api.Enabled("readonly"), api.Enabled("mkfs")), "mkfs cannot be combined with readonly")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("fs").SetKind(api.TargetVoid)
	})
}
`,
		"policy/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetCompilerIndependent(true)
		ctx.Option("slot").SetDefault("a").SetValues("a", "b")
	})
}
`,
		"configs/default.json": `{
  "version": "1",
  "shared": {
    "entries": {
      "//policy": { "options": { "slot": "b" } }
    }
  },
  "units": {
    "app": {
      "root": "//app",
      "entries": {
        "//app": { "options": { "http": true } }
      }
    }
  }
}`,
	})

	stdout, stderr, code := runInspectCommand(t, project, "inspect", "--no-targets", "-s", "@app://fs:volumes=4")
	if code != 0 || stderr != "" {
		t.Fatalf("inspect --no-targets failed: code=%d stderr=%q stdout=%s", code, stderr, stdout)
	}
	env := decodeInspectEnvelope(t, stdout)
	if env.Status != "ok" || env.Data == nil || len(env.Data.Units) != 1 {
		t.Fatalf("unexpected envelope: %+v", env)
	}
	unitData := inspectData{Packages: env.Data.Units[0].Packages}
	fsPkg := inspectPackageNamed(t, &unitData, "//fs")
	volDef := fsPkg.OptionDefs["volumes"]
	if volDef.Min == nil || *volDef.Min != 1 || volDef.Max == nil || *volDef.Max != 8 {
		t.Fatalf("volumes min/max = (%v, %v), want (1, 8)", volDef.Min, volDef.Max)
	}
	exfatDef := fsPkg.OptionDefs["exfat"]
	if exfatDef.ShowIf == nil || exfatDef.ShowIf.Op != "eq" || exfatDef.ShowIf.Option != "lfn" {
		t.Fatalf("exfat showIf = %+v, want eq lfn", exfatDef.ShowIf)
	}
	if len(fsPkg.RejectRules) != 1 || fsPkg.RejectRules[0].Reason != "mkfs cannot be combined with readonly" {
		t.Fatalf("rejectRules = %+v", fsPkg.RejectRules)
	}
	if fsPkg.DerivedFrom["readonly"] != "//app" {
		t.Fatalf("derivedFrom = %+v, want readonly -> //app", fsPkg.DerivedFrom)
	}
	if fsPkg.ExplicitScope["volumes"] != "cli" {
		t.Fatalf("explicitScope[volumes] = %q, want cli", fsPkg.ExplicitScope["volumes"])
	}

	appPkg := inspectPackageNamed(t, &unitData, "//app")
	if appPkg.ExplicitScope["http"] != "unit" {
		t.Fatalf("app explicitScope = %+v, want http -> unit", appPkg.ExplicitScope)
	}
	policyPkg := inspectPackageNamed(t, &unitData, "//policy")
	if policyPkg.ExplicitScope["slot"] != "shared" {
		t.Fatalf("policy explicitScope = %+v, want slot -> shared", policyPkg.ExplicitScope)
	}

	_, stderrRange, codeRange := runInspectCommand(t, project, "inspect", "--no-targets", "-s", "@app://fs:volumes=99")
	if codeRange == 0 || !strings.Contains(stderrRange, "out of range [1, 8]") {
		t.Fatalf("expected out of range error, code=%d stderr=%q", codeRange, stderrRange)
	}
	_, stderrReject, codeReject := runInspectCommand(t, project, "inspect", "--no-targets", "-s", "@app://fs:mkfs=true")
	if codeReject == 0 || !strings.Contains(stderrReject, "//fs: mkfs cannot be combined with readonly") {
		t.Fatalf("expected RejectIf error, code=%d stderr=%q", codeReject, stderrReject)
	}

	bcastOut, bcastErr, bcastCode := runInspectCommand(t, project, "inspect", "--no-targets", "-s", "//fs:volumes=6")
	if bcastCode != 0 || bcastErr != "" {
		t.Fatalf("broadcast inspect failed: code=%d stderr=%q", bcastCode, bcastErr)
	}
	bcastEnv := decodeInspectEnvelope(t, bcastOut)
	bcastFS := inspectPackageNamed(t, &inspectData{Packages: bcastEnv.Data.Units[0].Packages}, "//fs")
	if bcastFS.ExplicitScope["volumes"] != "cli" {
		t.Fatalf("broadcast explicitScope[volumes] = %q, want cli", bcastFS.ExplicitScope["volumes"])
	}

	writeCLIFiles(t, project, map[string]string{
		"configs/base.json": `{"version":"1","root":"//app","entries":{"//policy":{"options":{"slot":"a"}}}}`,
		"configs/default.json": `{
  "version": "1",
  "shared": {
    "entries": {
      "//policy": { "options": { "slot": "b" } }
    }
  },
  "units": {
    "app": {
      "extends": "base",
      "entries": {
        "//app": { "options": { "http": true } }
      }
    }
  }
}`,
	})
	extOut, extErr, extCode := runInspectCommand(t, project, "inspect", "--no-targets", "-s", "@shared://policy:slot=b")
	if extCode != 0 || extErr != "" {
		t.Fatalf("extends inspect failed: code=%d stderr=%q", extCode, extErr)
	}
	extEnv := decodeInspectEnvelope(t, extOut)
	extPolicy := inspectPackageNamed(t, &inspectData{Packages: extEnv.Data.Units[0].Packages}, "//policy")
	if extPolicy.ExplicitScope["slot"] != "unit" {
		t.Fatalf("extends explicitScope[slot] = %q, want unit (extends overrides -s @shared:)", extPolicy.ExplicitScope["slot"])
	}
}
