package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestKConfigConfigPathRejectsEscapes(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":           `{"roots":["//"]}`,
		"configs/default.json": `{"version":"1","entries":{}}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.KConfig("cfg").SetConfigPath("../outside.config")
	})
}
`,
	})
	out, stderr, code := runCLI(t, root, state, nil, "build")
	if code == 0 || !strings.Contains(out+stderr, "SrcDir") {
		t.Fatalf("escaping config path accepted: code=%d stdout=%s stderr=%s", code, out, stderr)
	}
}

func TestKConfigShellRequiresOptIn(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":           `{"roots":["//"]}`,
		"configs/default.json": `{"version":"1","entries":{}}`,
		"Kconfig":              "config SHELLVAL\n\tstring \"shell\"\n\tdefault '$(shell,printf hi)'\n",
		"build.go": `package main
import ("os"; "time"; "github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		c.KConfig("cfg").SetRoot(".").SetAllowShell(true).SetShellTimeout(2*time.Second)
	})
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("show").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext) error {
			r, ok := act.KConfigResult("cfg")
			if !ok { panic("missing KConfigResult") }
			return os.WriteFile(act.BuildPath("report"), []byte(r.Values["SHELLVAL"]), 0644)
		})
	})
}
`,
	})
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh fixture")
	}
	out, stderr, code := runCLI(t, root, state, nil, "build")
	if code != 0 {
		t.Fatalf("build with opted-in shell failed: %s%s", out, stderr)
	}
	reports, err := filepath.Glob(filepath.Join(root, "build", "*", "report"))
	if err != nil || len(reports) != 1 {
		t.Fatalf("reports=%v err=%v", reports, err)
	}
	data, err := os.ReadFile(reports[0])
	if err != nil || string(data) != "hi" {
		t.Fatalf("report = %q, %v", data, err)
	}
}

func TestKConfigShellDisabledByDefaultThroughCLI(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"vmake.json":           `{"roots":["//"]}`,
		"configs/default.json": `{"version":"1","entries":{}}`,
		"Kconfig":              "config SHELLVAL\n\tstring \"shell\"\n\tdefault '$(shell,printf hi)'\n",
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) { c.KConfig("cfg").SetRoot(".") })
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("show").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext) error { return nil })
	})
}
`,
	})
	out, stderr, code := runCLI(t, root, state, nil, "build")
	if code == 0 || !strings.Contains(out+stderr, "disabled by default") || !strings.Contains(out+stderr, "SetAllowShell") {
		t.Fatalf("disabled shell accepted: code=%d stdout=%s stderr=%s", code, out, stderr)
	}
}
