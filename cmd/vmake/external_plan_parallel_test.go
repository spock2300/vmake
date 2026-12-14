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

func TestIndependentTargetsBuildInParallel(t *testing.T) {
	root := canonicalTempDir(t)
	state := canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":           `{"roots":["//"]}`,
		"configs/default.json": `{"version":"1","entries":{}}`,
		"build.go": fmt.Sprintf(`package main
import (
	"fmt"
	"os"
	"path/filepath"
	"time"
	"github.com/spock2300/vmake/pkg/api"
)
func waitFor(ctx *api.BuildContext, mine, other string) error {
	if err := os.WriteFile(filepath.Join(%q, mine), []byte("started"), 0644); err != nil { return err }
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(%q, other)); err == nil { return nil }
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("independent target %%s did not start in parallel", mine)
}
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("a").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error { return waitFor(ctx, "a.started", "b.started") })
		ctx.Target("b").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error { return waitFor(ctx, "b.started", "a.started") })
	})
}
`, state, state),
	})
	out, stderr, code := runCLI(t, root, state, nil, "build", "-j", "2")
	if code != 0 {
		t.Fatalf("parallel build failed code=%d stdout=%s stderr=%s", code, out, stderr)
	}
}
