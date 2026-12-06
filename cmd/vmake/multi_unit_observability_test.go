package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMultiUnitObservabilityConfigCheckAndTest(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//boot","//app"]}`,
		"boot/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("boot.bin")
		ctx.Target("boot").
			SetKind(api.TargetVoid).
			AddInputs("build.go").
			AddOutputs(out).
			SetBuildFunc(func(p *api.Package) error {
				if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
					return err
				}
				return os.WriteFile(out, []byte("BOOT"), 0644)
			})
	})
}
`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("app_test").
			SetKind(api.TargetBinary).
			SetTest(true).
			AddFiles("test_main.c")
		t.UseTargetOutput("@boot://boot:boot")
	})
}
`,
		"app/test_main.c": `#include <stdio.h>
int main(void) { printf("PASS_UNIT_TEST\n"); return 0; }
`,
		"configs/default.json": `{
  "version": "1",
  "units": {
    "boot": { "root": "//boot", "install": false },
    "app":  { "root": "//app" }
  }
}
`,
		"configs/dead_shared.json": `{
  "version": "1",
  "global": {
    "options": {
      "nonexistent_shared_opt": "abc"
    }
  },
  "units": {
    "boot": { "root": "//boot" },
    "app":  { "root": "//app" }
  }
}
`,
	})

	// 1. vmake inspect reports units[] in topological order (boot, app) with unitDeps
	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "inspect")
	if code != 0 {
		t.Fatalf("inspect failed (code=%d): stdout=%s stderr=%s", code, stdout, stderr)
	}
	var env struct {
		Status string `json:"status"`
		Data   struct {
			Units []struct {
				Name      string   `json:"name"`
				DependsOn []string `json:"dependsOn"`
				Packages  []struct {
					Name    string `json:"name"`
					Targets []struct {
						Name     string `json:"name"`
						UnitDeps []struct {
							Unit    string `json:"unit"`
							Package string `json:"package"`
							Target  string `json:"target"`
						} `json:"unitDeps"`
					} `json:"targets"`
				} `json:"packages"`
			} `json:"units"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("parse inspect JSON: %v\n%s", err, stdout)
	}
	if env.Status != "ok" || len(env.Data.Units) != 2 || env.Data.Units[0].Name != "boot" || env.Data.Units[1].Name != "app" {
		t.Fatalf("unexpected inspect units: %+v", env.Data.Units)
	}
	if len(env.Data.Units[1].DependsOn) != 1 || env.Data.Units[1].DependsOn[0] != "boot" {
		t.Fatalf("app dependsOn = %v, want [boot]", env.Data.Units[1].DependsOn)
	}

	// 2. inspect --unit boot filters to boot only
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "inspect", "--unit", "boot")
	if code != 0 {
		t.Fatalf("inspect --unit boot failed: %s %s", stdout, stderr)
	}
	env.Data.Units = nil
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Data.Units) != 1 || env.Data.Units[0].Name != "boot" {
		t.Fatalf("inspect --unit boot units = %+v, want [boot]", env.Data.Units)
	}

	// 3. query targets prefixes with @<unit>:
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "query", "targets")
	if code != 0 || !strings.Contains(stdout, "@boot://boot:boot") || !strings.Contains(stdout, "@app://app:app_test") {
		t.Fatalf("query targets unexpected: code=%d out=%s err=%s", code, stdout, stderr)
	}

	// 4. config check passes on default.json and rejects dead shared option on dead_shared.json
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "config", "check", "-c", "default")
	if code != 0 {
		t.Fatalf("config check default failed: code=%d out=%s err=%s", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "config", "check", "-c", "dead_shared")
	if code == 0 || !strings.Contains(stdout+stderr, "top-level global") {
		t.Fatalf("config check dead_shared should reject top-level global: code=%d out=%s err=%s", code, stdout, stderr)
	}

	// 5. deps check passes on default.json
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "deps", "check")
	if code != 0 {
		t.Fatalf("deps check failed: code=%d out=%s err=%s", code, stdout, stderr)
	}

	// 6. vmake test runs native test target in app unit and records unit in vmake-test.json
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "test")
	if code != 0 {
		t.Fatalf("vmake test failed: code=%d out=%s err=%s", code, stdout, stderr)
	}
	testRepBytes, err := os.ReadFile(filepath.Join(dir, "build", "vmake-test.json"))
	if err != nil {
		t.Fatalf("read vmake-test.json: %v", err)
	}
	var testRep struct {
		Status string `json:"status"`
		Tests  []struct {
			Unit   string `json:"unit"`
			Name   string `json:"name"`
			Passed bool   `json:"passed"`
		} `json:"tests"`
	}
	if err := json.Unmarshal(testRepBytes, &testRep); err != nil {
		t.Fatalf("parse vmake-test.json: %v", err)
	}
	if testRep.Status != "succeeded" || len(testRep.Tests) != 1 || testRep.Tests[0].Unit != "app" || !testRep.Tests[0].Passed {
		t.Fatalf("unexpected vmake-test.json: %+v", testRep)
	}

	writeCLIFiles(t, dir, map[string]string{
		"c_a/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		_ = ctx.TargetOutput("@ub://c_b:b")
		ctx.Target("a").SetKind(api.TargetVoid).AddOutputs(ctx.BuildPath("a.out"))
	})
}
`,
		"c_b/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		_ = ctx.TargetOutput("@ua://c_a:a")
		ctx.Target("b").SetKind(api.TargetVoid).AddOutputs(ctx.BuildPath("b.out"))
	})
}
`,
		"configs/cycle.json": `{"version":"1","units":{"ua":{"root":"//c_a"},"ub":{"root":"//c_b"}}}`,
	})
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "inspect", "-c", "cycle")
	if code == 0 || !strings.Contains(stdout+stderr, "circular build unit dependency") {
		t.Fatalf("inspect should fail on cross-unit cycle, code=%d out=%s err=%s", code, stdout, stderr)
	}
}

func TestMultiUnitInspectAndDepsCheckPreserveUnfilteredTemplateGraph(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//boot","//app"]}`,
		"chip_a/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetChipProfile(api.ChipProfile{Name: "chip_a"})
}
`,
		"chip_b/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetChipProfile(api.ChipProfile{Name: "chip_b"})
}
`,
		"board_default/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires(ctx.Select(api.ChipOptionName, map[string]string{
			"chip_a": "//chip_a",
			"chip_b": "//chip_b",
		}))
	})
}
`,
		"board_unit/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires(ctx.Select(api.ChipOptionName, map[string]string{
			"chip_a": "//chip_a",
			"chip_b": "//chip_b",
		}))
	})
}
`,
		"boot/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption(api.ChipOptionName).SetDefault("chip_a").SetValues("chip_a", "chip_b")
		ctx.Option("board").SetDefault("board_default").SetValues("board_default", "board_unit")
	})
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires(ctx.Select("board", map[string]string{
			"board_default": "//board_default",
			"board_unit":    "//board_unit",
		}))
	})
}
`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption(api.ChipOptionName).SetDefault("chip_a").SetValues("chip_a", "chip_b")
		ctx.Option("board").SetDefault("board_default").SetValues("board_default", "board_unit")
	})
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires(ctx.Select("board", map[string]string{
			"board_default": "//board_default",
			"board_unit":    "//board_unit",
		}))
	})
}
`,
		"configs/default.json": `{
  "version": "1",
  "units": {
    "boot": { "root": "//boot", "global": { "options": { "chip": "chip_a" } }, "entries": { "//boot": { "options": { "board": "board_unit" } } } },
    "app":  { "root": "//app",  "global": { "options": { "chip": "chip_a" } }, "entries": { "//app":  { "options": { "board": "board_unit" } } } }
  }
}
`,
	})

	for _, args := range [][]string{
		{"deps", "check"},
		{"inspect", "--no-targets"},
		{"query", "targets"},
	} {
		stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, args...)
		if code != 0 {
			t.Fatalf("vmake %s failed (code=%d): stdout=%s stderr=%s", strings.Join(args, " "), code, stdout, stderr)
		}
	}
}
