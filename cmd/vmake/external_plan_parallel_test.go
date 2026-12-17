package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestHostFactsAndPerUnitKConfigArtifacts(t *testing.T) {
	root := canonicalTempDir(t)
	state := canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json": `{"roots":["//alpha","//beta"]}`,
		"configs/default.json": `{
			"version":"1",
			"units":{
				"alpha":{"root":"//alpha","entries":{"//alpha":{"options":{"flavor":"alpha_flavor"},"kconfig":"CONFIG_MODE=\"alpha\"\n"}}},
				"beta":{"root":"//beta","entries":{"//beta":{"options":{"flavor":"beta_flavor"},"kconfig":"CONFIG_MODE=\"beta\"\n"}}}
			}
		}`,
	})
	for _, unit := range []string{"alpha", "beta"} {
		writeCLIFiles(t, root, map[string]string{
			unit + "/Kconfig": "config MODE\n    string \"Mode\"\n    default \"seed\"\n",
			unit + "/build.go": fmt.Sprintf(`package main
import (
	"fmt"
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("flavor").SetDefault("plain")
		c.KConfig("cfg").SetRoot(".").SetBuildConfigPath("kconfig/config.txt").SetSeed(func() string { return "CONFIG_MODE=\"seed\"\n" })
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("report.txt")
		ctx.Target("report").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(out).SetBuildFunc(func(pkg *api.Package) error {
			mode := ""
			if result, ok := ctx.KConfigResult("cfg"); ok {
				mode = result.Values["MODE"]
			}
			body := fmt.Sprintf("profile=%%s\nroot=%%s\nsource=%%s\ncompiler=%%s\nflavor=%%s\nflavor_source=%%s\nmode=%%s\n", ctx.ActiveProfile(), ctx.ProjectRoot(), ctx.SourceDir(), ctx.CC(), ctx.String("flavor"), ctx.OptionSource("flavor"), mode)
			return os.WriteFile(out, []byte(body), 0644)
		})
	})
}
`),
		})
	}

	out, stderr, code := runCLI(t, root, state, nil, "build")
	if code != 0 {
		t.Fatalf("multi-unit build failed code=%d stdout=%s stderr=%s", code, out, stderr)
	}
	for _, unit := range []string{"alpha", "beta"} {
		reports, err := filepath.Glob(filepath.Join(root, unit, "build", "*", "report.txt"))
		if err != nil || len(reports) != 1 {
			t.Fatalf("%s reports = %v err=%v", unit, reports, err)
		}
		report, err := os.ReadFile(reports[0])
		if err != nil {
			t.Fatal(err)
		}
		text := string(report)
		for _, want := range []string{"profile=default", "root=" + root, "flavor=" + unit + "_flavor", "flavor_source=unit", "mode=" + unit} {
			if !containsLine(text, want) {
				t.Fatalf("%s report missing %q:\n%s", unit, want, text)
			}
		}
		artifacts, err := filepath.Glob(filepath.Join(root, unit, "build", "*", "kconfig", "config.txt"))
		if err != nil || len(artifacts) != 1 {
			t.Fatalf("%s kconfig artifacts = %v err=%v", unit, artifacts, err)
		}
		content, err := os.ReadFile(artifacts[0])
		if err != nil || !containsLine(string(content), fmt.Sprintf("CONFIG_MODE=\"%s\"", unit)) {
			t.Fatalf("%s kconfig artifact = %q err=%v", unit, content, err)
		}
		if _, err := os.Stat(filepath.Join(root, unit, ".config")); !os.IsNotExist(err) {
			t.Fatalf("%s source checkout gained .config: %v", unit, err)
		}
	}
}

func containsLine(text, line string) bool {
	for i := 0; i+len(line) <= len(text); i++ {
		if text[i:i+len(line)] == line && (i == 0 || text[i-1] == '\n') && (i+len(line) == len(text) || text[i+len(line)] == '\n') {
			return true
		}
	}
	return false
}

func TestTargetsUsePackageWorkingDirectory(t *testing.T) {
	root := canonicalTempDir(t)
	state := canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":   `{"roots":["//lib"]}`,
		"who":          "root",
		"lib/who":      "lib",
		"lib/logo.bin": "logo",
		"lib/build.go": `package main
import (
	"fmt"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func check(want string) {
	actual, err := filepath.Abs(".")
	if err != nil || actual != want { panic(fmt.Sprintf("cwd=%s, want %s: %v", actual, want, err)) }
}
func Main(p *api.Package) {
	check(p.RecipeDir())
	p.OnPackage(func(pkg *api.Package) { check(pkg.RecipeDir()) })
	p.OnConfig(func(c *api.ConfigContext) { check(c.RecipeDir()) })
	p.OnBuild(func(ctx *api.BuildContext) {
		check(ctx.SourceDir())
		ctx.Generate(func() error { return api.CopyFile("who", ctx.BuildPath("generated.txt")) })
		ctx.Target("shared").SetKind(api.TargetVoid).AddBinHeader("logo.bin")
		ctx.Target("a").SetKind(api.TargetVoid).AddBinHeader("logo.bin").SetBuildFunc(func(pkg *api.Package) error {
			return api.CopyFile("who",ctx.BuildPath("first"))
		})
		ctx.Target("b").SetKind(api.TargetVoid).AddDeps("a").SetBuildFunc(func(pkg *api.Package) error {
			check(ctx.SourceDir())
			return api.CopyFile(ctx.BuildPath("first"),ctx.BuildPath("second"))
		})
	})
}
`,
	})
	out, stderr, code := runCLI(t, root, state, nil, "build", "-j", "2")
	if code != 0 {
		t.Fatalf("build failed code=%d stdout=%s stderr=%s", code, out, stderr)
	}
	for _, name := range []string{"generated.txt", "second"} {
		paths, err := filepath.Glob(filepath.Join(root, "lib", "build", "*", name))
		if err != nil || len(paths) != 1 {
			t.Fatalf("%s: paths=%v err=%v", name, paths, err)
		}
		if data, err := os.ReadFile(paths[0]); err != nil || string(data) != "lib" {
			t.Fatalf("%s = %q: %v", name, data, err)
		}
	}
}
