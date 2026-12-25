package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/tui"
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
		"@unit:[pkg:]option=value", "@unit:[pkg:]option",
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
	_, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state},
		"config", "-c", "child", "--set", "@shared:assertions=off",
	)
	if code == 0 || !strings.Contains(stderr, "@shared: has been retired") {
		t.Fatalf("expected @shared: rejection, code=%d stderr=%s", code, stderr)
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

func TestWorkbenchSaveBlocksOnBuildDeclarationErrorAndAllowsUnmaterializedSetGit(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	origJSON := `{"version":"1","units":{"app":{"root":"//app","install":true}}}` + "\n"
	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//app"]}`,
		"thirdparty/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnPackage(func(p *api.Package) {
		p.SetGit("file:///nonexistent/unmaterialized.git")
		p.AddVersion("1.0.0", "0123456789abcdef0123456789abcdef01234567")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("tp").SetKind(api.TargetObject).AddFiles("missing.c")
	})
}
`,
		"app/src/main.c": `int main(void) { return 0; }`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("a_bad_combo").SetDefault(false).SetDescription("Enable combo option")
		ctx.Option("b_companion").SetDefault(false).SetDescription("Companion prerequisite")
		ctx.Option("c_ext_git").SetDefault(false).SetDescription("Enable unmaterialized SetGit dep")
	})
	p.AddRequiresIf(api.Enabled("c_ext_git"), "//thirdparty")
	p.OnBuild(func(ctx *api.BuildContext) {
		if ctx.Bool("a_bad_combo") && !ctx.Bool("b_companion") {
			panic("app: a_bad_combo=true requires b_companion=true")
		}
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("src/main.c")
	})
}
`,
		"configs/default.json": origJSON,
	})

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
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	sendKeys := func(keys ...tea.KeyMsg) {
		for _, k := range keys {
			updated, _ := m.Update(k)
			m = *updated.(*tui.Model)
		}
	}
	plainView := func() string { return ansi.Strip(m.View()) }

	sendKeys(tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyTab}, tea.KeyMsg{Type: tea.KeySpace}, tea.KeyMsg{Type: tea.KeyCtrlS})
	vFail := plainView()
	if !strings.Contains(vFail, "a_bad_combo=true requires b_companion=true") {
		t.Fatalf("expected Ctrl+S to block with OnBuild panic message, got:\n%s", vFail)
	}
	onDiskAfterFail, err := os.ReadFile(filepath.Join(dir, "configs/default.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(onDiskAfterFail) != origJSON {
		t.Fatalf("invalid config must not be written to disk, got:\n%s", onDiskAfterFail)
	}

	sendKeys(
		tea.KeyMsg{Type: tea.KeyEsc},
		tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeySpace},
		tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeySpace},
		tea.KeyMsg{Type: tea.KeyCtrlS},
	)
	savedRaw, err := os.ReadFile(filepath.Join(dir, "configs/default.json"))
	if err != nil {
		t.Fatal(err)
	}
	var savedCfg config.ConfigFile
	if err := json.Unmarshal(savedRaw, &savedCfg); err != nil {
		t.Fatalf("unmarshal saved default.json: %v\n%s", err, savedRaw)
	}
	opts := savedCfg.Units["app"].Entries["//app"].Options
	if opts["a_bad_combo"] != true || opts["b_companion"] != true || opts["c_ext_git"] != true {
		t.Fatalf("expected valid draft with unmaterialized SetGit dep to save cleanly, got:\n%s", savedRaw)
	}
	closeProject(ctx)
	_ = cli.session.close()

	_, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "config", "--unset", "@app://app:b_companion")
	if code == 0 || !strings.Contains(stderr, "a_bad_combo=true requires b_companion=true") {
		t.Fatalf("expected CLI vmake config --unset into invalid combo to fail, code=%d stderr=%s", code, stderr)
	}
	afterCLIFail, err := os.ReadFile(filepath.Join(dir, "configs/default.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(afterCLIFail) != string(savedRaw) {
		t.Fatalf("failed CLI vmake config modified default.json!\nbefore:\n%s\nafter:\n%s", savedRaw, afterCLIFail)
	}

	_, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "config", "--set", "@app://app:a_bad_combo=false", "--unset", "@app://app:b_companion")
	if code != 0 {
		t.Fatalf("expected CLI vmake config valid combo to succeed (code=%d): %s", code, stderr)
	}
}
