package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/config"
)

func TestConfigHelpExplainsPersistentUnitEdits(t *testing.T) {
	state := canonicalTempDir(t)
	stdout, stderr, code := runCLI(t, state, state, []string{"HOME=" + state}, "config", "--help")
	if code != 0 {
		t.Fatalf("config --help failed (code=%d): %s", code, stderr)
	}
	for _, want := range []string{
		"write to the selected configuration file",
		"top-level units", "even with one entry",
		"@unit:[pkg:]option=value", "@unit:[pkg:]option", "@shared:[pkg:]option)",
		"vmake config explain <pkg>", "vmake inspect --no-targets", "build -i -s",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("config --help is missing %q", want)
		}
	}
}

func TestConfigLeafSafeMultiUnitSetUnsetAndDoctor(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//boot","//app"]}`,
		"boot/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("boot_mode").SetDefault("min").SetValues("min", "full")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("boot").SetKind(api.TargetVoid)
	})
}
`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("feature").SetType(api.OptionBool).SetDefault(false)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}
`,
		"configs/base.json": `{
  "version": "1",
  "units": {
    "boot": {
      "root": "//boot",
      "global": {
        "options": {
          "optimization": "s",
          "debug_info": "on"
        }
      }
    },
    "app": {
      "root": "//app",
      "global": {
        "options": {
          "optimization": "2",
          "debug_info": "on"
        }
      },
      "entries": {
        "//app": {
          "options": {
            "feature": true
          }
        }
      }
    }
  }
}
`,
		"configs/child.json": `{
  "version": "1",
  "extends": "base",
  "units": {
    "boot": {},
    "app": {}
  }
}
`,
		"configs/single.json": `{
  "version": "1",
  "root": "//app",
  "entries": {}
}
`,
	})

	baseBefore, err := os.ReadFile(filepath.Join(dir, "configs/base.json"))
	if err != nil {
		t.Fatal(err)
	}

	// 1. Single-unit rejects @default: and @boot:
	_, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "config", "-c", "single", "--set", "@default:optimization=2")
	if code == 0 || !strings.Contains(stderr, "single-unit") {
		t.Fatalf("expected single-unit rejection for @default:, code=%d stderr=%s", code, stderr)
	}

	_, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state},
		"config", "-c", "child", "--set", "assertions=off",
	)
	if code == 0 || !strings.Contains(stderr, "explicit @unit: prefix") {
		t.Fatalf("expected multi-unit unprefixed --set rejection, code=%d stderr=%s", code, stderr)
	}
	_, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state},
		"config", "-c", "child", "--unset", "debug_info",
	)
	if code == 0 || !strings.Contains(stderr, "explicit @unit: prefix") {
		t.Fatalf("expected multi-unit unprefixed --unset rejection, code=%d stderr=%s", code, stderr)
	}

	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state},
		"config", "-c", "child",
		"--set", "@app:assertions=off",
		"--set", "@boot://boot:boot_mode=full",
		"--unset", "@app://app:feature",
		"--unset", "@app:debug_info",
	)
	if code != 0 {
		t.Fatalf("config modify failed (code=%d): %s", code, stderr)
	}

	if n := strings.Count(stdout, "Applying configuration..."); n != 1 {
		t.Fatalf("config edit applied configuration %d times, want once: %s", n, stdout)
	}

	baseAfter, err := os.ReadFile(filepath.Join(dir, "configs/base.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(baseBefore) != string(baseAfter) {
		t.Fatalf("parent configs/base.json was modified!\nbefore:\n%s\nafter:\n%s", baseBefore, baseAfter)
	}

	childRaw, err := os.ReadFile(filepath.Join(dir, "configs/child.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(childRaw, &parsed); err != nil {
		t.Fatalf("parse child.json: %v", err)
	}
	appUnit := parsed["units"].(map[string]any)["app"].(map[string]any)
	appGOpts := appUnit["global"].(map[string]any)["options"].(map[string]any)
	if appGOpts["assertions"] != "off" {
		t.Fatalf("child app assertions = %v, want off", appGOpts["assertions"])
	}
	if val, exists := appGOpts["debug_info"]; !exists || val != nil {
		t.Fatalf("child app debug_info = %v (exists=%v), want explicit null mask", val, exists)
	}
	appEntry := appUnit["entries"].(map[string]any)["//app"].(map[string]any)["options"].(map[string]any)
	if val, exists := appEntry["feature"]; !exists || val != nil {
		t.Fatalf("child app //app:feature = %v (exists=%v), want explicit null mask", val, exists)
	}

	resolved, _, err := config.LoadResolvedProjectWithOverride(dir, "child")
	if err != nil {
		t.Fatalf("LoadResolvedProjectWithOverride: %v", err)
	}
	if _, hasDebug := resolved.UnitMap["app"].Config.Global.Options["debug_info"]; hasDebug {
		t.Fatal("app debug_info should be cleared by unit null mask")
	}
	if got := resolved.UnitMap["boot"].Config.Global.Options["debug_info"]; got != "on" {
		t.Fatalf("boot debug_info = %v, want on (unaffected by app unset)", got)
	}
	if _, hasFeature := resolved.UnitMap["app"].Config.Entries["//app"].Options["feature"]; hasFeature {
		t.Fatal("app //app:feature should be cleared by unit null mask")
	}
	if got := resolved.UnitMap["boot"].Config.Entries["//boot"].Options["boot_mode"]; got != "full" {
		t.Fatalf("boot //boot:boot_mode = %v, want full", got)
	}

	// 3. Doctor passes on valid multi-unit configs and fails on broken one
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "doctor")
	if code != 0 {
		t.Fatalf("doctor failed on valid multi-unit configs (code=%d): stdout=%s stderr=%s", code, stdout, stderr)
	}

	writeCLIFiles(t, dir, map[string]string{
		"configs/broken_cycle.json": `{"version":"1","extends":"broken_cycle","units":{"boot":{"root":"//boot"}}}`,
	})
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "doctor")
	if code == 0 || !strings.Contains(stdout+stderr, "circular config extends") {
		t.Fatalf("doctor should fail on circular extends, code=%d out=%s err=%s", code, stdout, stderr)
	}
}
