package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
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
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetChipProfile(api.ChipProfile{Name: "chip_a"})
	})
}
`,
		"chip_b/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetChipProfile(api.ChipProfile{Name: "chip_b"})
	})
}
`,
		"board_default/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption(api.ChipOptionName).SetDefault("chip_a").SetValues("chip_a", "chip_b")
	})
	p.AddRequiresBy(api.ChipOptionName, api.Cases(map[string]string{
			"chip_a": "//chip_a",
			"chip_b": "//chip_b",
		})...)
}
`,
		"board_unit/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption(api.ChipOptionName).SetDefault("chip_a").SetValues("chip_a", "chip_b")
	})
	p.AddRequiresBy(api.ChipOptionName, api.Cases(map[string]string{
			"chip_a": "//chip_a",
			"chip_b": "//chip_b",
		})...)
}
`,
		"boot/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption(api.ChipOptionName).SetDefault("chip_a").SetValues("chip_a", "chip_b")
		ctx.Option("board").SetDefault("board_default").SetValues("board_default", "board_unit")
	})
	p.AddRequiresBy("board", api.Cases(map[string]string{
			"board_default": "//board_default",
			"board_unit":    "//board_unit",
		})...)
}
`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption(api.ChipOptionName).SetDefault("chip_a").SetValues("chip_a", "chip_b")
		ctx.Option("board").SetDefault("board_default").SetValues("board_default", "board_unit")
	})
	p.AddRequiresBy("board", api.Cases(map[string]string{
			"board_default": "//board_default",
			"board_unit":    "//board_unit",
		})...)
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

func TestMultiUnitOptionalOutputMetaAndSharedConfigE2E(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//zzz_app","//boot","//aaa_fw"]}`,
		"common/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("algo").SetType(api.OptionString).SetDefault("none")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("common").SetKind(api.TargetVoid).SetMeta("algo", ctx.String("algo"))
	})
}
`,
		"boot/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.AddRequires("//common")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("boot_only").SetType(api.OptionInt).SetDefault(1)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("boot.bin")
		ctx.Target("boot").
			SetKind(api.TargetVoid).
			SetMeta("rtos", false).
			SetMeta("algo", ctx.TargetMetaString("//common:common", "algo")).
			AddInputs("build.go").
			AddNamedOutput("boot", out).
			SetBuildFunc(func(p *api.Package) error {
				if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
					return err
				}
				return os.WriteFile(out, []byte("BOOT"), 0644)
			})
	})
}
`,
		"zzz_app/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.AddRequires("//common")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("with_romfs").SetType(api.OptionBool).SetDefault(false)
		ctx.Option("diagnostics").SetType(api.OptionBool).SetDefault(false)
		ctx.Option("app_only").SetType(api.OptionBool).SetDefault(false)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("app.bin")
		romfsOut := ctx.BuildPath("romfs.bin")
		withRomfs := ctx.Bool("with_romfs")
		t := ctx.Target("app").
			SetKind(api.TargetVoid).
			SetMeta("diagnostics", ctx.Bool("diagnostics")).
			SetMeta("board", "k137").
			SetMeta("slot", 2).
			SetMeta("algo", ctx.TargetMetaString("//common:common", "algo")).
			AddInputs("build.go").
			AddNamedOutput("app", out).
			SetBuildFunc(func(p *api.Package) error {
				if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
					return err
				}
				if err := os.WriteFile(out, []byte("APP"), 0644); err != nil {
					return err
				}
				if withRomfs {
					return os.WriteFile(romfsOut, []byte("ROMFS"), 0644)
				}
				return nil
			})
		if withRomfs {
			t.AddNamedOutput("romfs", romfsOut)
		}
	})
}
`,
		"aaa_fw/build.go": `package main
import (
	"fmt"
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("fw.txt")
		fw := ctx.Target("fw").SetKind(api.TargetVoid)
		appBin := fw.UseTargetOutput("@zzz_app://zzz_app:app", "app")
		bootBin := fw.UseTargetOutput("@boot://boot:boot", "boot")
		romfsBin := fw.UseOptionalTargetOutput("@zzz_app://zzz_app:app", "romfs")
		diag := ctx.TargetMetaBool("@zzz_app://zzz_app:app", "diagnostics")
		board := ctx.TargetMetaString("@zzz_app://zzz_app:app", "board")
		slot := ctx.TargetMetaInt("@zzz_app://zzz_app:app", "slot")
		appAlgo := ctx.TargetMetaString("@zzz_app://zzz_app:app", "algo")
		bootAlgo := ctx.TargetMetaString("@boot://boot:boot", "algo")
		bootRTOS := ctx.TargetMetaBool("@boot://boot:boot", "rtos")
		fw.SetMeta("has_romfs", romfsBin != "").
			SetMeta("app_algo", appAlgo).
			SetMeta("boot_algo", bootAlgo).
			AddInputs("build.go").
			AddOutputs(out).
			AddActionInput("summary", fmt.Sprintf("%v|%s|%d|%v|%s|%s|%v", diag, board, slot, romfsBin != "", appAlgo, bootAlgo, bootRTOS)).
			SetBuildFunc(func(p *api.Package) error {
				if _, err := os.Stat(appBin); err != nil {
					return err
				}
				if _, err := os.Stat(bootBin); err != nil {
					return err
				}
				if romfsBin != "" {
					if _, err := os.Stat(romfsBin); err != nil {
						return err
					}
				}
				if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
					return err
				}
				line := fmt.Sprintf("diag=%v board=%s slot=%d romfs=%v appAlgo=%s bootAlgo=%s bootRTOS=%v\n", diag, board, slot, romfsBin != "", appAlgo, bootAlgo, bootRTOS)
				return os.WriteFile(out, []byte(line), 0644)
			})
		ctx.AddInstalls(out, "fw.txt")
	})
}
`,
		"configs/app_base.json": `{
  "version": "1",
  "root": "//zzz_app",
  "entries": {
    "//common": { "options": { "algo": "ext-algo" } }
  }
}
`,
		"configs/default.json": `{
  "version": "1",
  "shared": {
    "entries": {
      "//common": { "options": { "algo": "shared-algo" } },
      "//zzz_app": { "options": { "app_only": true, "diagnostics": true } },
      "//boot": { "options": { "boot_only": 7 } }
    }
  },
  "units": {
    "boot": { "root": "//boot", "install": false },
    "zzz_app": { "extends": "app_base", "install": false },
    "aaa_fw": { "root": "//aaa_fw" }
  }
}
`,
	})

	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "config", "check")
	if code != 0 {
		t.Fatalf("config check failed (code=%d): out=%s err=%s", code, stdout, stderr)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "deps", "check")
	if code != 0 {
		t.Fatalf("deps check failed (code=%d): out=%s err=%s", code, stdout, stderr)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "inspect")
	if code != 0 {
		t.Fatalf("inspect failed (code=%d): out=%s err=%s", code, stdout, stderr)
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
						Name     string         `json:"name"`
						Meta     map[string]any `json:"meta"`
						UnitDeps []struct {
							Unit       string `json:"unit"`
							OutputName string `json:"outputName"`
						} `json:"unitDeps"`
					} `json:"targets"`
				} `json:"packages"`
			} `json:"units"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("parse inspect JSON: %v\n%s", err, stdout)
	}
	if len(env.Data.Units) != 3 || env.Data.Units[2].Name != "aaa_fw" {
		t.Fatalf("expected aaa_fw last in topo order, got %+v", env.Data.Units)
	}
	fwTarget := env.Data.Units[2].Packages[0].Targets[0]
	if fwTarget.Meta["has_romfs"] != false || fwTarget.Meta["app_algo"] != "ext-algo" || fwTarget.Meta["boot_algo"] != "shared-algo" {
		t.Fatalf("unexpected fw meta: %+v", fwTarget.Meta)
	}
	for _, ud := range fwTarget.UnitDeps {
		if ud.OutputName == "romfs" {
			t.Fatalf("expected no romfs unitDep when optional output absent, got %+v", fwTarget.UnitDeps)
		}
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "build", "-i")
	if code != 0 {
		t.Fatalf("build (no romfs) failed (code=%d): out=%s err=%s", code, stdout, stderr)
	}
	fwBytes, err := os.ReadFile(filepath.Join(dir, "install", "fw.txt"))
	if err != nil {
		t.Fatalf("read install/fw.txt: %v", err)
	}
	want1 := "diag=true board=k137 slot=2 romfs=false appAlgo=ext-algo bootAlgo=shared-algo bootRTOS=false\n"
	if string(fwBytes) != want1 {
		t.Fatalf("install/fw.txt = %q, want %q", string(fwBytes), want1)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "build", "-i",
		"-s", "@zzz_app://zzz_app:with_romfs=true",
		"-s", "@boot://common:algo=cli-algo",
	)
	if code != 0 {
		t.Fatalf("build (with romfs + -s) failed (code=%d): out=%s err=%s", code, stdout, stderr)
	}
	fwBytes, err = os.ReadFile(filepath.Join(dir, "install", "fw.txt"))
	if err != nil {
		t.Fatalf("read install/fw.txt: %v", err)
	}
	want2 := "diag=true board=k137 slot=2 romfs=true appAlgo=ext-algo bootAlgo=cli-algo bootRTOS=false\n"
	if string(fwBytes) != want2 {
		t.Fatalf("install/fw.txt = %q, want %q", string(fwBytes), want2)
	}

	writeCLIFiles(t, dir, map[string]string{
		"bad_fw/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		_ = ctx.TargetMetaBool("@zzz_app://zzz_app:does_not_exist", "diagnostics")
		ctx.Target("bad_fw").SetKind(api.TargetVoid)
	})
}
`,
		"configs/bad_meta.json": `{"version":"1","units":{"zzz_app":{"root":"//zzz_app"},"bad_fw":{"root":"//bad_fw"}}}`,
	})
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "config", "check", "-c", "bad_meta")
	if code == 0 || !strings.Contains(stdout+stderr, "does_not_exist") {
		t.Fatalf("expected config check failure for unknown target ref, code=%d out=%s err=%s", code, stdout, stderr)
	}
}

func TestMultiUnitOptionalOutputMissingDoesNotLeakUnitDep(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//prod","//cons"]}`,
		"prod/build.go": `package main
import ("os";"path/filepath";"github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("prod").SetKind(api.TargetVoid).SetBuildFunc(func(p *api.Package) error {
			return os.WriteFile(filepath.Join(ctx.SourceDir(),"ran"),[]byte("prod"),0644)
		})
	})
}
`,
		"cons/build.go": `package main
import ("os";"path/filepath";"github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		c := ctx.Target("cons").SetKind(api.TargetVoid)
		if c.UseOptionalTargetOutput("@prod://prod:prod", "missing")!="" || len(c.Inputs())!=0 {panic("optional output leaked")}
		c.SetBuildFunc(func(p *api.Package)error{return os.WriteFile(filepath.Join(ctx.SourceDir(),"ran"),[]byte("cons"),0644)})
	})
}
`,
		"configs/default.json": `{"version":"1","units":{"prod":{"root":"//prod","install":false},"cons":{"root":"//cons"}}}`,
	})

	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "inspect")
	if code != 0 {
		t.Fatalf("inspect failed (code=%d): out=%s err=%s", code, stdout, stderr)
	}
	var env struct {
		Data struct {
			Units []struct {
				Name      string   `json:"name"`
				DependsOn []string `json:"dependsOn"`
			} `json:"units"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("parse inspect JSON: %v\n%s", err, stdout)
	}
	for _, u := range env.Data.Units {
		if u.Name == "cons" && len(u.DependsOn) != 0 {
			t.Fatalf("expected no unit dependency when optional output is absent, got %v", u.DependsOn)
		}
	}
	for _, args := range [][]string{{"inspect", "--unit", "cons"}, {"build", "--unit", "cons"}, {"build"}, {"build", "--unit", "prod"}} {
		stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, args...)
		if code != 0 {
			t.Errorf("%v exit %d: %s", args, code, stderr)
			continue
		}
		if args[0] == "inspect" {
			if err := json.Unmarshal([]byte(stdout), &env); err != nil || len(env.Data.Units) != 1 || env.Data.Units[0].Name != "cons" || len(env.Data.Units[0].DependsOn) != 0 {
				t.Fatal(stdout, err)
			}
			continue
		}
		wantProd := slices.Equal(args, []string{"build", "--unit", "prod"})
		for _, pkg := range []string{"prod", "cons"} {
			path := filepath.Join(dir, pkg, "ran")
			data, err := os.ReadFile(path)
			wantRan := (pkg == "prod" && wantProd) || (pkg == "cons" && !wantProd)
			if !wantRan {
				if !os.IsNotExist(err) {
					t.Errorf("%v: excluded unit %s ran: %v %s", args, pkg, err, data)
				}
				continue
			}
			if err != nil || string(data) != pkg {
				t.Errorf("%v: %s %q %v", args, pkg, data, err)
			} else {
				os.Remove(path)
			}
		}
	}
}

func TestFilteredOptionalOutputUsesSharedKConfig(t *testing.T) {
	for name, cfg := range map[string]string{
		"consumer":        `{"units":{"prod":{"root":"//","entries":{"//":{"options":{"producer":true}}}},"cons":{"root":"//","entries":{"//":{"kconfig":"CONFIG_OUTPUT=y\n"}}}}}`,
		"producerSibling": `{"units":{"prod":{"roots":["//","//flags"],"entries":{"//":{"options":{"producer":true}},"//flags":{"kconfig":"CONFIG_OUTPUT=y\n"}}},"cons":{"root":"//"}}}`,
		"patchedSibling":  `{"units":{"prod":{"roots":["//","//flags"],"entries":{"//":{"options":{"producer":true}},"//flags":{"kconfig":"CONFIG_OUTPUT=n\n"}}},"cons":{"root":"//"}}}`,
	} {
		t.Run(name, func(t *testing.T) { verifySharedOutput(t, cfg) })
	}
}

func verifySharedOutput(t *testing.T, cfg string) {
	dir, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, dir, map[string]string{
		"build.go": `package main
import ("github.com/spock2300/vmake/pkg/api";"os";"path/filepath")
func Main(p *api.Package){
 p.OnConfig(func(c *api.ConfigContext){ c.Option("producer").SetDefault(false); c.KConfig("features").SetRoot(".") })
 p.OnBuild(func(c *api.BuildContext){
  t:=c.Target("image").SetKind(api.TargetVoid)
  if c.Bool("producer") {
   k,ok:=c.KConfigResult("features");if ok&&k.Values["OUTPUT"]=="y" {
    path:=filepath.Join(c.SourceDir(),"ran");t.AddInputs(filepath.Join(c.SourceDir(),"Kconfig")).AddNamedOutput("artifact",path).SetBuildFunc(func(p *api.Package)error{return os.WriteFile(path,[]byte("built"),0644)})
   }
  } else if t.UseOptionalTargetOutput("@prod://:image","artifact")!="" {path:=filepath.Join(c.SourceDir(),"consumed");t.AddOutputs(path).SetBuildFunc(func(p *api.Package)error{return os.WriteFile(path,[]byte("used"),0644)})}
 })
}`,
		"Kconfig":              "config OUTPUT\n    bool \"Output\"\n    default n\n",
		".config":              "# CONFIG_OUTPUT is not set\n",
		"configs/default.json": cfg, "flags/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package){p.OnConfig(func(c *api.ConfigContext){c.KConfig("flags").SetSrcDir("..").SetKConfigPatches(map[string]string{"CONFIG_OUTPUT":"CONFIG_OUTPUT=y"})})}`})
	for _, args := range [][]string{{"inspect"}, {"inspect", "--unit", "cons"}, {"build", "--unit", "cons"}} {
		cmd := args[0]
		out, stderr, code := runCLI(t, dir, state, nil, args...)
		if code != 0 {
			t.Fatalf("%s %d: %s %s", cmd, code, stderr, out)
		}
		if cmd == "inspect" {
			units := decodeInspectEnvelope(t, out).Data.Units
			if len(units) != 2 {
				t.Error("stale disk hid producer")
			}
			for _, u := range units {
				if u.Name == "cons" && strings.Join(u.DependsOn, ",") != "prod" {
					t.Errorf("%v: missing edge to prod", args)
				}
			}
			continue
		}
		if data, err := os.ReadFile(filepath.Join(dir, "ran")); err != nil || string(data) != "built" {
			t.Fatalf("missing producer: %q %v", data, err)
		}
	}
}

func TestFilteredOptionalOutputErrors(t *testing.T) {
	for _, tc := range []struct{ name, ref, producer, consumer, want string }{
		{"unit", "@unknown://prod:p", "", "", "unknown build unit"},
		{"package", "@prod://other:p", "", "", "is not active"},
		{"target", "@prod://prod:unknown", "", "", "not found"},
		{"direction", "@prod://prod:p", "", `p.OnConfig(func(c *api.ConfigContext){c.SetHostPackage(true)})`, "cannot depend on non-host"},
		{"test", "@prod://prod:p", `t.SetTest(true)`, "", "cannot reference test target"},
		{"cycle", "@prod://prod:p", `t.UseOptionalTargetOutput("@cons://cons:c","missing")`, "", "circular build unit dependency"},
		{"declaration", "@prod://prod:p", `t.UseTargetOutput(":p","invalid")`, "", "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, state := canonicalTempDir(t), canonicalTempDir(t)
			const pre = `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package){
`
			writeCLIFiles(t, dir, map[string]string{
				"vmake.json":           `{"roots":["//prod","//cons"]}`,
				"configs/default.json": `{"units":{"prod":{"root":"//prod"},"cons":{"root":"//cons"}}}`,
				"prod/build.go":        pre + `p.OnBuild(func(c *api.BuildContext){t:=c.Target("p").SetKind(api.TargetVoid);_ = t;` + tc.producer + `})}`,
				"cons/build.go": pre + tc.consumer + `
p.OnBuild(func(c *api.BuildContext){c.Target("c").SetKind(api.TargetVoid).UseOptionalTargetOutput("` + tc.ref + `","missing")})}`,
			})
			for _, cmd := range []string{"inspect", "build"} {
				out, stderr, code := runCLI(t, dir, state, nil, cmd, "--unit", "cons")
				if cmd == "build" && code == 0 || !strings.Contains(out+stderr, tc.want) {
					t.Errorf("%s exit %d: %s", cmd, code, out+stderr)
				}
			}
		})
	}
}

func TestMultiUnitTargetMetaEnforcesHostAndTestBoundaries(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//target_app","//host_reader","//test_reader"]}`,
		"target_app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid).SetMeta("flag", true)
		ctx.Target("app_test").SetKind(api.TargetVoid).SetTest(true).SetMeta("secret", true)
	})
}
`,
		"host_reader/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		_ = ctx.TargetMetaBool("@target://target_app:app", "flag")
		ctx.Target("reader").SetKind(api.TargetVoid)
	})
}
`,
		"test_reader/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		_ = ctx.TargetMetaBool("@target://target_app:app_test", "secret")
		ctx.Target("reader").SetKind(api.TargetVoid)
	})
}
`,
		"configs/host_err.json": `{"version":"1","units":{"target":{"root":"//target_app","install":false},"reader":{"root":"//host_reader"}}}`,
		"configs/test_err.json": `{"version":"1","units":{"target":{"root":"//target_app","install":false},"reader":{"root":"//test_reader"}}}`,
	})

	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "config", "check", "-c", "host_err")
	if code == 0 || !strings.Contains(stdout+stderr, "cannot depend on non-host target") {
		t.Fatalf("expected host direction error for TargetMetaBool, code=%d out=%s err=%s", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "config", "check", "-c", "test_err")
	if code == 0 || !strings.Contains(stdout+stderr, "cannot reference test target") {
		t.Fatalf("expected test target error for TargetMetaBool, code=%d out=%s err=%s", code, stdout, stderr)
	}
}

func TestUnitSelectionWithoutTargetDeclaration(t *testing.T) {
	project, state := canonicalTempDir(t), t.TempDir()
	writeCLIFiles(t, project, map[string]string{
		"configs/default.json": `{"units":{
			"app":{"root":"//","entries":{"//":{"options":{"other":"firmware"}}}},
			"firmware":{"root":"//","entries":{"//":{"options":{"other":"app"}}}}
		}}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) { ctx.Option("other").SetType(api.OptionString) })
	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("image").SetKind(api.TargetBinary)
		t.UseTargetOutput("@" + ctx.String("other") + "://:image")
	})
}`,
	})
	stdout, stderr, code := runCLI(t, project, state, nil, "inspect", "--unit", "firmware")
	if code == 0 || !strings.Contains(stdout+stderr, "circular build unit dependency") {
		t.Fatalf("inspect with declarations did not detect the cycle: %d\n%s\n%s", code, stdout, stderr)
	}
	for _, args := range [][]string{{"inspect", "--no-targets", "--unit", "firmware"}, {"query", "config", "@firmware://"}} {
		stdout, stderr, code := runCLI(t, project, state, nil, args...)
		if code != 0 {
			t.Errorf("%v followed a target edge: exit %d\n%s\n%s", args, code, stdout, stderr)
		}
		if code == 0 && args[0] == "inspect" {
			if units := decodeInspectEnvelope(t, stdout).Data.Units; len(units) != 1 || units[0].Name != "firmware" {
				t.Errorf("%v: expected only firmware", args)
			}
		}
	}
}

func TestMultiUnitQueryConfigAndDepsCheckWithOverrides(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//boot","//app"]}`,
		"boot/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("baud").SetType(api.OptionInt).SetDefault(115200)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("boot").SetKind(api.TargetVoid).AddOutputs(ctx.BuildPath("boot.bin"))
	})
}
`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("mode").SetType(api.OptionChoice).SetDefault("normal").SetValues("normal", "fast")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid).UseTargetOutput("@boot://boot:boot")
	})
}
`,
		"configs/default.json": `{
  "version": "1",
  "units": {
    "boot": { "root": "//boot", "entries": { "//boot": { "options": { "baud": 921600 } } } },
    "app":  { "root": "//app",  "entries": { "//app":  { "options": { "mode": "fast" } } } }
  }
}`,
	})

	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "query", "config", "@boot://boot")
	if code != 0 || !strings.Contains(stdout, "@boot:\n") || !strings.Contains(stdout, "baud=921600") {
		t.Fatalf("query config @boot://boot failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "query", "config", "//app")
	if code != 0 || !strings.Contains(stdout, "@app:\n") || strings.Contains(stdout, "@boot:") || !strings.Contains(stdout, "mode=fast") {
		t.Fatalf("query config //app should include only @app: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "query", "config", "//app", "--unit", "boot")
	if code == 0 || !strings.Contains(stderr, "not found") {
		t.Fatalf("query config //app --unit boot should fail when unit excludes package: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "query", "config", "//app", "--unit", "app", "-s", "@app://app:mode=normal")
	if code != 0 || !strings.Contains(stdout, "@app:\n") || strings.Contains(stdout, "@boot:") || !strings.Contains(stdout, "mode=normal") {
		t.Fatalf("query config --unit app -s failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Multi-unit deps check honors -s overrides (invalid override rejected instead of ignored)
	_, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "deps", "check", "-s", "@app://app:mode=bogus")
	if code != 2 || !strings.Contains(stderr, `unit "app": //app:mode: invalid choice (available: normal, fast)`) || strings.Contains(stderr, "bogus") {
		t.Fatalf("deps check should reject invalid -s override on multi-unit config: code=%d stderr=%q", code, stderr)
	}
}

func TestMultiUnitDepsStatusIsolatedUnitDefaults(t *testing.T) {
	dir := canonicalTempDir(t)
	state := filepath.Join(t.TempDir(), "state")

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//boot","//app"]}`,
		"board/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("runtime").SetType(api.OptionChoice).SetDefault("rtos").SetValues("rtos", "bare_metal")
	})
}
`,
		"boot/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//board")
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		ctx.SetDefault("//board", "runtime", "bare_metal")
	})
}
`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//board")
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		ctx.SetDefault("//board", "runtime", "rtos")
	})
}
`,
		"configs/default.json": `{
  "version": "1",
  "units": {
    "boot": { "root": "//boot" },
    "app":  { "root": "//app" }
  }
}`,
	})

	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "deps", "status")
	if code != 0 {
		t.Fatalf("deps status on multi-unit config with per-unit OnConfigureDeps defaults failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}
