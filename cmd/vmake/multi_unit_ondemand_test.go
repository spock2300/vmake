package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/spock2300/vmake/pkg/tui"
)

func TestMultiUnitOnDemandDeliveryClosureInspectCheckAndClean(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//firmware"]}`,
		"shared_cfg/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetCompilerIndependent(true)
		ctx.Option("mode").SetDefault("direct").SetValues("direct", "ota")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("cfg").SetKind(api.TargetVoid).SetInstall(false)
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
	p.AddRequires("//shared_cfg")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("rescue").SetDefault(false)
	})
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		if os.Getenv("FAIL_IF_BOOT_CONFIGURED") == "1" {
			panic("boot OnConfigureDeps must not run lazily when unreferenced")
		}
	})
	p.OnClean(func(ctx *api.CleanContext) {
		marker := filepath.Join(ctx.RecipeDir(), "..", "boot_cleaned.txt")
		_ = os.WriteFile(marker, []byte("CLEANED"), 0644)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		if ctx.String("//shared_cfg:mode") == "direct" {
			panic("boot OnBuild must not execute when mode=direct lacks boot slot")
		}
		out := ctx.BuildPath("boot.bin")
		builtMarker := filepath.Join(ctx.RecipeDir(), "..", "boot_built.txt")
		ctx.Target("boot").
			SetKind(api.TargetVoid).
			AddInputs("build.go").
			AddOutputs(out).
			SetBuildFunc(func(act *api.ActionContext) error {
				if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
					return err
				}
				_ = os.WriteFile(builtMarker, []byte("BUILT"), 0644)
				return os.WriteFile(out, []byte("BOOT_IMG"), 0644)
			})
	})
}
`,
		"app/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.AddRequires("//shared_cfg")
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("app.bin")
		t := ctx.Target("app").
			SetKind(api.TargetVoid).
			AddInputs("build.go").
			AddOutputs(out).
			SetMeta("ota", ctx.String("//shared_cfg:mode") == "ota").
			SetBuildFunc(func(act *api.ActionContext) error {
				if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
					return err
				}
				return os.WriteFile(out, []byte("APP_IMG"), 0644)
			})
		_ = t
	})
}
`,
		"firmware/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetCompilerIndependent(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		otaVal, _ := ctx.TargetMeta("@app://app:app", "ota")
		ota, _ := otaVal.(bool)
		out := ctx.BuildPath("firmware.img")
		t := ctx.Target("bundle").
			SetKind(api.TargetVoid).
			SetInstall(true).
			SetInstallDir("bin").
			AddInputs("build.go").
			AddOutputs(out)
		appBin := t.UseTargetOutput("@app://app:app")
		bootBin := ""
		if ota {
			bootBin = t.UseTargetOutput("@boot://boot:boot")
		}
		t.SetBuildFunc(func(act *api.ActionContext) error {
			ab, err := os.ReadFile(appBin)
			if err != nil {
				return err
			}
			payload := string(ab)
			if bootBin != "" {
				bb, err := os.ReadFile(bootBin)
				if err != nil {
					return err
				}
				payload = string(bb) + "+" + payload
			}
			return os.WriteFile(out, []byte(payload), 0644)
		})
	})
}
`,
		"configs/default.json": `{
  "version": "1",
  "units": {
    "boot":     { "roots": ["//boot"], "install": false, "entries": { "//boot": { "options": { "rescue": true } } } },
    "app":      { "roots": ["//app"], "install": false, "entries": { "//shared_cfg": { "options": { "mode": "direct" } } } },
    "firmware": { "roots": ["//firmware"], "install": true }
  }
}
`,
		"configs/bad_inactive_opt.json": `{
  "version": "1",
  "units": {
    "boot":     { "roots": ["//boot"], "install": false, "entries": { "//boot": { "options": { "typo_opt": true } } } },
    "app":      { "roots": ["//app"], "install": false, "entries": { "//shared_cfg": { "options": { "mode": "direct" } } } },
    "firmware": { "roots": ["//firmware"], "install": true }
  }
}
`,
		"configs/no_delivery.json": `{
  "version": "1",
  "units": {
    "boot": { "roots": ["//boot"], "install": false },
    "app":  { "roots": ["//app"], "install": false }
  }
}
`,
	})

	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "config", "check", "-c", "default")
	if code != 0 {
		t.Fatalf("config check default failed (code=%d):\nout=%s\nerr=%s", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "config", "check", "-c", "bad_inactive_opt")
	if code == 0 || !strings.Contains(stdout+stderr, "typo_opt") {
		t.Fatalf("config check bad_inactive_opt should catch unknown option on inactive unit: code=%d out=%s err=%s", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "config", "check", "-c", "no_delivery")
	if code == 0 || !strings.Contains(stdout+stderr, "delivery unit") {
		t.Fatalf("config check no_delivery should reject missing delivery unit: code=%d out=%s err=%s", code, stdout, stderr)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state, "FAIL_IF_BOOT_CONFIGURED=1"}, "inspect")
	if code != 0 {
		t.Fatalf("inspect direct failed (code=%d):\nout=%s\nerr=%s", code, stdout, stderr)
	}
	var insp struct {
		Status string `json:"status"`
		Data   struct {
			InactiveUnits []string `json:"inactiveUnits"`
			Units         []struct {
				Name    string `json:"name"`
				Install bool   `json:"install"`
			} `json:"units"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &insp); err != nil {
		t.Fatalf("unmarshal inspect: %v\n%s", err, stdout)
	}
	var gotUnits []string
	for _, u := range insp.Data.Units {
		gotUnits = append(gotUnits, u.Name)
	}
	if !slices.Equal(gotUnits, []string{"app", "firmware"}) {
		t.Fatalf("direct inspect units = %v, want [app firmware]", gotUnits)
	}
	if !slices.Equal(insp.Data.InactiveUnits, []string{"boot"}) {
		t.Fatalf("direct inspect inactiveUnits = %v, want [boot]", insp.Data.InactiveUnits)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "inspect", "--no-targets")
	if code != 0 {
		t.Fatalf("inspect --no-targets failed: code=%d out=%s err=%s", code, stdout, stderr)
	}
	insp.Data.Units = nil
	insp.Data.InactiveUnits = nil
	if err := json.Unmarshal([]byte(stdout), &insp); err != nil {
		t.Fatal(err)
	}
	gotUnits = nil
	for _, u := range insp.Data.Units {
		gotUnits = append(gotUnits, u.Name)
	}
	if !slices.Equal(gotUnits, []string{"app", "boot", "firmware"}) {
		t.Fatalf("inspect --no-targets units = %v, want [app boot firmware]", gotUnits)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state, "FAIL_IF_BOOT_CONFIGURED=1"}, "build", "-i")
	if code != 0 {
		t.Fatalf("direct build -i failed (code=%d):\nout=%s\nerr=%s", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "boot_built.txt")); !os.IsNotExist(err) {
		t.Fatalf("inactive boot unit must not build in direct mode")
	}
	imgBytes, err := os.ReadFile(filepath.Join(dir, "install", "bin", "firmware.img"))
	if err != nil || string(imgBytes) != "APP_IMG" {
		t.Fatalf("installed direct firmware.img = %q, err=%v; want APP_IMG", string(imgBytes), err)
	}
	repBytes, err := os.ReadFile(filepath.Join(dir, "build", "vmake-build.json"))
	if err != nil {
		t.Fatalf("read vmake-build.json: %v", err)
	}
	var buildRep struct {
		Units []struct {
			Name string `json:"name"`
		} `json:"units"`
	}
	if err := json.Unmarshal(repBytes, &buildRep); err != nil {
		t.Fatal(err)
	}
	var repUnitNames []string
	for _, u := range buildRep.Units {
		repUnitNames = append(repUnitNames, u.Name)
	}
	if !slices.Equal(repUnitNames, []string{"app", "firmware"}) {
		t.Fatalf("direct build report units = %v, want [app firmware]", repUnitNames)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "build", "-i", "-s", "//shared_cfg:mode=ota")
	if code != 0 {
		t.Fatalf("ota build -i failed (code=%d):\nout=%s\nerr=%s", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "boot_built.txt")); err != nil {
		t.Fatalf("boot unit should have built when mode=ota: %v", err)
	}
	imgBytes, err = os.ReadFile(filepath.Join(dir, "install", "bin", "firmware.img"))
	if err != nil || string(imgBytes) != "BOOT_IMG+APP_IMG" {
		t.Fatalf("installed ota firmware.img = %q, err=%v; want BOOT_IMG+APP_IMG", string(imgBytes), err)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "clean")
	if code != 0 {
		t.Fatalf("clean failed (code=%d):\nout=%s\nerr=%s", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "boot_cleaned.txt")); err != nil {
		t.Fatalf("clean without --unit must also clean declared inactive unit boot: %v", err)
	}

	_ = os.Remove(filepath.Join(dir, "boot_built.txt"))
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "build", "--unit", "boot", "-s", "//shared_cfg:mode=ota")
	if code != 0 {
		t.Fatalf("standalone --unit boot build failed (code=%d):\nout=%s\nerr=%s", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "boot_built.txt")); err != nil {
		t.Fatalf("explicit --unit boot should have built boot: %v", err)
	}
}

func TestMultiUnitRootTopDownRequireUnitAndCrossUnitSetDefault(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//firmware"]}`,
		"boot/build.go": `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("rescue").SetDefault(false)
	})
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		if os.Getenv("FAIL_IF_BOOT_CONFIGURED") == "1" {
			panic("boot OnConfigureDeps must not run when firmware does not RequireUnit(boot)")
		}
		if os.Getenv("TEST_UNIT_CYCLE") == "1" {
			ctx.RequireUnit("firmware")
		}
		if os.Getenv("TEST_CROSS_CONFLICT") == "1" {
			ctx.RequireUnit("app")
			ctx.SetDefault("@app://sys", "ota", false)
		}
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("boot.bin")
		ctx.Target("boot").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(out).
			SetBuildFunc(func(act *api.ActionContext) error {
				if err := os.MkdirAll(act.BuildDir(), 0755); err != nil {
					return err
				}
				return os.WriteFile(out, []byte("BOOT"), 0644)
			})
	})
}
`,
		"sys/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("ota").SetDefault(false).SetDescription("Enable runtime OTA library")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("sys").SetKind(api.TargetVoid)
	})
}
`,
		"app/build.go": `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.AddRequires("//sys")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("ota_client").SetDefault(false)
	})
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		if ctx.Bool("ota_client") && !ctx.IsExplicit("//sys", "ota") {
			ctx.SetDefault("//sys", "ota", true)
		}
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("app.bin")
		payload := "APP_DIRECT"
		if ctx.Bool("//sys:ota") {
			payload = "APP_OTA"
		}
		ctx.Target("app").SetKind(api.TargetVoid).AddInputs("build.go").AddOutputs(out).
			SetBuildFunc(func(act *api.ActionContext) error {
				if err := os.MkdirAll(act.BuildDir(), 0755); err != nil {
					return err
				}
				return os.WriteFile(out, []byte(payload), 0644)
			})
	})
}
`,
		"firmware/build.go": `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetCompilerIndependent(true)
		ctx.Option("bootloader").SetValues("none", "bundled", "prebuilt").SetDefault("none").SetDescription("Bootloader mode")
		ctx.Option("ota").SetDefault(true).SetShowIf(api.Ne("bootloader", "none")).SetDescription("Enable OTA packaging")
		ctx.When(api.Eq("bootloader", "bundled"), func(ctx *api.ConfigContext) {
			ctx.RequireUnit("boot")
		})
	})
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		if os.Getenv("TEST_MISSING_REQUIRE") == "1" {
			ctx.SetDefault("@app://sys", "ota", true)
			return
		}
		if os.Getenv("TEST_UNIT_CYCLE") == "1" {
			ctx.RequireUnit("app", "boot")
			return
		}
		ctx.RequireUnit("app")
		if ctx.HasOption("@boot://boot", "rescue") && !ctx.IsExplicit("@boot://boot", "rescue") {
			ctx.SetDefault("@boot://boot", "rescue", true)
		}
		staged := ctx.String("bootloader") != "none"
		if staged && ctx.Bool("ota") {
			if ctx.HasOption("@app://sys", "ota") && !ctx.IsExplicit("@app://sys", "ota") {
				ctx.SetDefault("@app://sys", "ota", true)
			}
		}
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("firmware.img")
		t := ctx.Target("bundle").SetKind(api.TargetVoid).SetInstall(true).SetInstallDir("bin").
			AddInputs("build.go").AddOutputs(out)
		appBin := t.UseTargetOutput("@app://app:app")
		bootBin := ""
		if ctx.String("bootloader") == "bundled" {
			bootBin = t.UseTargetOutput("@boot://boot:boot")
		}
		t.SetBuildFunc(func(act *api.ActionContext) error {
			ab, err := os.ReadFile(appBin)
			if err != nil {
				return err
			}
			payload := string(ab)
			if bootBin != "" {
				bb, err := os.ReadFile(bootBin)
				if err != nil {
					return err
				}
				payload = string(bb) + "+" + payload
			}
			return os.WriteFile(out, []byte(payload), 0644)
		})
	})
}
`,
		"configs/default.json": `{
  "version": "1",
  "units": {
    "boot":     { "roots": ["//boot"], "install": false },
    "app":      { "roots": ["//app"], "install": false },
    "firmware": { "roots": ["//firmware"], "install": true }
  }
}
`,
		"configs/two_unit.json": `{
  "version": "1",
  "units": {
    "app":      { "roots": ["//app"], "install": false },
    "firmware": { "roots": ["//firmware"], "install": true }
  }
}
`,
	})

	// 1. Missing RequireUnit, circular RequireUnit, conflicting cross-unit SetDefault, and matched missing unit must fail closed.
	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state, "TEST_MISSING_REQUIRE=1"}, "inspect", "--no-targets")
	if code == 0 || !strings.Contains(stdout+stderr, "RequireUnit") {
		t.Fatalf("expected fail-closed RequireUnit error, got code=%d out=%s err=%s", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state, "TEST_UNIT_CYCLE=1"}, "inspect", "--no-targets")
	if code == 0 || !strings.Contains(stdout+stderr, "circular build unit dependency") {
		t.Fatalf("expected fail-closed unit cycle error, got code=%d out=%s err=%s", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state, "TEST_CROSS_CONFLICT=1"}, "inspect", "--no-targets", "-s", "@firmware://firmware:bootloader=bundled")
	if code == 0 || !strings.Contains(stdout+stderr, "conflicting OnConfigureDeps default") {
		t.Fatalf("expected fail-closed cross-unit SetDefault conflict error, got code=%d out=%s err=%s", code, stdout, stderr)
	}
	// Lazy conditional RequireUnit validation: two_unit.json (no "boot" unit) succeeds when bootloader=none, fails closed when bootloader=bundled!
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "config", "check", "-c", "two_unit")
	if code != 0 {
		t.Fatalf("two_unit config check with unmatched RequireUnit should succeed: code=%d out=%s err=%s", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "inspect", "--no-targets", "-c", "two_unit", "-s", "@firmware://firmware:bootloader=bundled")
	if code == 0 || !strings.Contains(stdout+stderr, `unknown build unit "boot"`) {
		t.Fatalf("two_unit with matched RequireUnit(boot) must fail closed: code=%d out=%s err=%s", code, stdout, stderr)
	}

	// 2. Direct mode (--no-targets) must skip boot completely (FAIL_IF_BOOT_CONFIGURED=1), report inactiveUnits=[boot], and export unitRequires.
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state, "FAIL_IF_BOOT_CONFIGURED=1"}, "inspect", "--no-targets")
	if code != 0 {
		t.Fatalf("direct inspect --no-targets failed: code=%d\nout=%s\nerr=%s", code, stdout, stderr)
	}
	var insp struct {
		Data struct {
			InactiveUnits []string `json:"inactiveUnits"`
			Units         []struct {
				Name      string   `json:"name"`
				DependsOn []string `json:"dependsOn"`
				Packages  []struct {
					Name         string            `json:"name"`
					Options      map[string]any    `json:"options"`
					DerivedFrom  map[string]string `json:"derivedFrom"`
					UnitRequires []struct {
						Units []string `json:"units"`
					} `json:"unitRequires"`
				} `json:"packages"`
			} `json:"units"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &insp); err != nil {
		t.Fatalf("unmarshal direct inspect: %v\n%s", err, stdout)
	}
	if !slices.Equal(insp.Data.InactiveUnits, []string{"boot"}) {
		t.Fatalf("direct --no-targets inactiveUnits = %v, want [boot]", insp.Data.InactiveUnits)
	}
	var gotUnits []string
	foundUnitRequires := false
	for _, u := range insp.Data.Units {
		gotUnits = append(gotUnits, u.Name)
		if u.Name == "firmware" {
			if !slices.Equal(u.DependsOn, []string{"app"}) {
				t.Fatalf("direct firmware dependsOn = %v, want [app]", u.DependsOn)
			}
			for _, p := range u.Packages {
				if p.Name == "//firmware" && len(p.UnitRequires) == 1 && slices.Equal(p.UnitRequires[0].Units, []string{"boot"}) {
					foundUnitRequires = true
				}
			}
		}
	}
	if !foundUnitRequires {
		t.Fatalf("expected //firmware packages[].unitRequires=[{units:[boot]}] in inspect output:\n%s", stdout)
	}
	if !slices.Equal(gotUnits, []string{"app", "firmware"}) {
		t.Fatalf("direct --no-targets units = %v, want [app firmware]", gotUnits)
	}

	// 3. Top-down Bootloader+OTA mode (--no-targets -s @firmware://firmware:bootloader=bundled -s @app://app:ota_client=true)
	// must activate boot via declarative When+RequireUnit, derive @app //sys:ota=true, and preserve root provenance "@firmware://firmware".
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "inspect", "--no-targets",
		"-s", "@firmware://firmware:bootloader=bundled", "-s", "@app://app:ota_client=true")
	if code != 0 {
		t.Fatalf("ota inspect --no-targets failed: code=%d\nout=%s\nerr=%s", code, stdout, stderr)
	}
	insp.Data.InactiveUnits = nil
	insp.Data.Units = nil
	if err := json.Unmarshal([]byte(stdout), &insp); err != nil {
		t.Fatal(err)
	}
	if len(insp.Data.InactiveUnits) != 0 {
		t.Fatalf("ota --no-targets inactiveUnits = %v, want empty", insp.Data.InactiveUnits)
	}
	foundDerived := false
	for _, u := range insp.Data.Units {
		if u.Name == "firmware" && !slices.Equal(u.DependsOn, []string{"app", "boot"}) {
			t.Fatalf("ota firmware dependsOn = %v, want [app boot]", u.DependsOn)
		}
		if u.Name == "app" {
			for _, p := range u.Packages {
				if p.Name == "//sys" {
					if p.Options["ota"] != true || p.DerivedFrom["ota"] != "@firmware://firmware" {
						t.Fatalf("@app //sys options=%v derivedFrom=%v, want ota=true from @firmware://firmware", p.Options, p.DerivedFrom)
					}
					foundDerived = true
				}
			}
		}
	}
	if !foundDerived {
		t.Fatalf("missing //sys package in @app inspect output")
	}

	// 4. --unit app build must still receive @firmware's top-down derived //sys:ota=true!
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "build", "-i", "-s", "@firmware://firmware:bootloader=bundled")
	if code != 0 {
		t.Fatalf("ota full build failed: code=%d\nout=%s\nerr=%s", code, stdout, stderr)
	}
	imgBytes, err := os.ReadFile(filepath.Join(dir, "install", "bin", "firmware.img"))
	if err != nil || string(imgBytes) != "BOOT+APP_OTA" {
		t.Fatalf("ota firmware.img = %q, err=%v; want BOOT+APP_OTA", string(imgBytes), err)
	}
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "inspect", "--no-targets", "--unit", "app", "-s", "@firmware://firmware:bootloader=bundled")
	if code != 0 || !strings.Contains(stdout, `"@firmware://firmware"`) {
		t.Fatalf("inspect --unit app lost @firmware://firmware derivation: code=%d\nout=%s\nerr=%s", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "inspect", "--no-targets", "--unit", "boot")
	if code != 0 || !strings.Contains(stdout, `"rescue": true`) || !strings.Contains(stdout, `"@firmware://firmware"`) {
		t.Fatalf("inspect --unit boot while inactive lost @firmware://firmware seed: code=%d\nout=%s\nerr=%s", code, stdout, stderr)
	}

	// 5. Live TUI workbench: opens on [1:firmware], switching to [3:boot ○] shows white-box banner and pressing E enables [3:boot ●] + derives @app //sys:ota!
	cli := NewApp(os.Stdout, os.Stderr, runEnv{VmakeDir: state})
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(oldWD) }()
	ctx, err := cli.openProject(projectOptions{root: dir})
	if err != nil {
		t.Fatalf("openProject: %v", err)
	}
	defer closeProject(ctx)
	m := tui.NewModel(cli.editorInput(ctx, ctx.Workspace().InteractiveSession()))
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 42})
	if got := m.ActiveScopeName(); got != "firmware" {
		t.Fatalf("initial TUI scope = %q, want firmware", got)
	}
	// Switch directly to [3:boot ○], navigate down to //boot, and verify white-box banner + @firmware:firmware seed + 1-key E activation!
	for _, msg := range []tea.Msg{
		tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")},
		tea.KeyMsg{Type: tea.KeyDown},
		tea.KeyMsg{Type: tea.KeyDown},
	} {
		updated, _ := m.Update(msg)
		m = *updated.(*tui.Model)
	}
	if got := m.ActiveScopeName(); got != "boot" {
		t.Fatalf("TUI scope after '3' = %q, want boot", got)
	}
	vBootInactive := ansi.Strip(m.View())
	if !strings.Contains(vBootInactive, "boot ○") || !strings.Contains(vBootInactive, "@firmware") || !strings.Contains(vBootInactive, "firmware:bootloader = bundled") || !strings.Contains(vBootInactive, "@firmware:firmware") {
		t.Fatalf("expected white-box inactive banner and @firmware:firmware derived seed on [3:boot ○]:\n%s", vBootInactive)
	}
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("E")})
	m = *updated.(*tui.Model)
	vBootActive := ansi.Strip(m.View())
	if !strings.Contains(vBootActive, "boot ●") {
		t.Fatalf("expected 'boot ●' in scope bar after pressing E on [3:boot ○]:\n%s", vBootActive)
	}
	// Switch to [2:app] and verify live derived badge "@firmware:firmware" on //sys:ota
	for _, msg := range []tea.Msg{
		tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")},
		tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")},
		tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("runtime OTA")},
		tea.KeyMsg{Type: tea.KeyEnter},
	} {
		updated, _ = m.Update(msg)
		m = *updated.(*tui.Model)
	}
	vSys := ansi.Strip(m.View())
	if !strings.Contains(vSys, "@firmware:firmware") {
		t.Fatalf("expected live derived badge '@firmware:firmware' on //sys:ota in [app]:\n%s", vSys)
	}

	pureDir := canonicalTempDir(t)
	writeCLIFiles(t, pureDir, map[string]string{
		"vmake.json": `{"roots":["//firmware"]}`,
		"boot/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("boot").SetKind(api.TargetVoid)
	})
}
`,
		"firmware/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetCompilerIndependent(true)
		ctx.Option("use_boot").SetDefault(false)
		ctx.When(api.Enabled("use_boot"), func(ctx *api.ConfigContext) {
			ctx.RequireUnit("boot")
		})
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("bundle").SetKind(api.TargetVoid).SetInstall(true)
	})
}
`,
		"configs/default.json": `{
  "version": "1",
  "units": {
    "boot":     { "roots": ["//boot"], "install": false },
    "firmware": { "roots": ["//firmware"], "install": true }
  }
}
`,
	})
	stdout, stderr, code = runCLI(t, pureDir, state, []string{"HOME=" + state}, "inspect", "--no-targets")
	if code != 0 {
		t.Fatalf("pure conditional RequireUnit inspect --no-targets failed: code=%d out=%s err=%s", code, stdout, stderr)
	}
	insp.Data.InactiveUnits = nil
	insp.Data.Units = nil
	if err := json.Unmarshal([]byte(stdout), &insp); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(insp.Data.InactiveUnits, []string{"boot"}) || len(insp.Data.Units) != 1 || insp.Data.Units[0].Name != "firmware" {
		t.Fatalf("pure unmatched RequireUnit inspect --no-targets: units=%v inactive=%v, want [firmware] / [boot]", insp.Data.Units, insp.Data.InactiveUnits)
	}
}
