package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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
			SetBuildFunc(func(p *api.Package) error {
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
			SetBuildFunc(func(p *api.Package) error {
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
		ota := ctx.TargetMetaBool("@app://app:app", "ota")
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
		t.SetBuildFunc(func(p *api.Package) error {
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
  "shared": {
    "entries": {
      "//shared_cfg": { "options": { "mode": "direct" } }
    }
  },
  "units": {
    "boot":     { "root": "//boot", "install": false, "entries": { "//boot": { "options": { "rescue": true } } } },
    "app":      { "root": "//app", "install": false },
    "firmware": { "root": "//firmware", "install": true }
  }
}
`,
		"configs/bad_inactive_opt.json": `{
  "version": "1",
  "shared": {
    "entries": {
      "//shared_cfg": { "options": { "mode": "direct" } }
    }
  },
  "units": {
    "boot":     { "root": "//boot", "install": false, "entries": { "//boot": { "options": { "typo_opt": true } } } },
    "app":      { "root": "//app", "install": false },
    "firmware": { "root": "//firmware", "install": true }
  }
}
`,
		"configs/no_delivery.json": `{
  "version": "1",
  "units": {
    "boot": { "root": "//boot", "install": false },
    "app":  { "root": "//app", "install": false }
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
