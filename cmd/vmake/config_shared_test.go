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

func TestConfigSharedScopeCLISetUnsetMaskAndSingleUnitReject(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//boot","//app","//firmware"]}`,
		"common/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("Cross-unit signing policy")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("algo").SetDefault("none").SetValues("none", "ecdsa", "ed25519")
		ctx.Option("tag").SetDefault("v1")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("common").SetKind(api.TargetVoid)
	})
}
`,
		"boot/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//common")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("rescue").SetType(api.OptionBool).SetDefault(false)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("boot").SetKind(api.TargetVoid)
	})
}
`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//common")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("feature").SetType(api.OptionBool).SetDefault(false)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}
`,
		"firmware/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//common")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("pack_ver").SetDefault("1.0.0")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("pack").SetKind(api.TargetVoid)
	})
}
`,
		"configs/single.json": `{
  "version": "1",
  "root": "//app",
  "entries": {}
}
`,
		"configs/base.json": `{
  "version": "1",
  "shared": {
    "global": {
      "options": {
        "optimization": "2"
      }
    },
    "entries": {
      "//common": {
        "options": {
          "algo": "ecdsa"
        }
      }
    }
  },
  "units": {
    "boot": { "root": "//boot", "install": false },
    "app": { "root": "//app", "install": false },
    "firmware": { "root": "//firmware", "install": true }
  }
}
`,
		"configs/child.json": `{
  "version": "1",
  "extends": "base",
  "units": {
    "boot": {},
    "app": {},
    "firmware": {}
  }
}
`,
		"configs/standalone.json": `{
  "version": "1",
  "units": {
    "boot": { "root": "//boot", "install": false },
    "app": { "root": "//app", "install": false },
    "firmware": { "root": "//firmware", "install": true }
  }
}
`,
	})

	env := []string{"HOME=" + state}

	_, stderr, code := runCLI(t, dir, state, env, "config", "-c", "single", "--set", "@shared:optimization=s")
	if code == 0 || !strings.Contains(stderr, "single-unit") {
		t.Fatalf("expected single-unit rejection for @shared:, code=%d stderr=%s", code, stderr)
	}

	baseBefore, err := os.ReadFile(filepath.Join(dir, "configs/base.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, stderr, code = runCLI(t, dir, state, env,
		"config", "-c", "child",
		"--set", "@shared:assertions=off",
		"--set", "@shared://common:tag=v2",
		"--unset", "@shared://common:algo",
		"--unset", "@shared:optimization",
	)
	if code != 0 {
		t.Fatalf("config @shared: modify on child failed (code=%d): %s", code, stderr)
	}

	baseAfter, err := os.ReadFile(filepath.Join(dir, "configs/base.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(baseBefore) != string(baseAfter) {
		t.Fatalf("base.json was modified!\nbefore:\n%s\nafter:\n%s", baseBefore, baseAfter)
	}

	childRaw, err := os.ReadFile(filepath.Join(dir, "configs/child.json"))
	if err != nil {
		t.Fatal(err)
	}
	var childParsed map[string]any
	if err := json.Unmarshal(childRaw, &childParsed); err != nil {
		t.Fatalf("parse child.json: %v", err)
	}
	sharedObj, ok := childParsed["shared"].(map[string]any)
	if !ok {
		t.Fatalf("child.json missing shared object:\n%s", childRaw)
	}
	sharedGlobalOpts := sharedObj["global"].(map[string]any)["options"].(map[string]any)
	if sharedGlobalOpts["assertions"] != "off" {
		t.Fatalf("shared assertions = %v, want off", sharedGlobalOpts["assertions"])
	}
	if val, exists := sharedGlobalOpts["optimization"]; !exists || val != nil {
		t.Fatalf("shared optimization = %v (exists=%v), want explicit null mask", val, exists)
	}
	sharedCommonOpts := sharedObj["entries"].(map[string]any)["//common"].(map[string]any)["options"].(map[string]any)
	if sharedCommonOpts["tag"] != "v2" {
		t.Fatalf("shared //common:tag = %v, want v2", sharedCommonOpts["tag"])
	}
	if val, exists := sharedCommonOpts["algo"]; !exists || val != nil {
		t.Fatalf("shared //common:algo = %v (exists=%v), want explicit null mask", val, exists)
	}

	resolved, _, err := config.LoadResolvedProjectWithOverride(dir, "child")
	if err != nil {
		t.Fatalf("LoadResolvedProjectWithOverride: %v", err)
	}
	for _, uName := range []string{"boot", "app", "firmware"} {
		uCfg := resolved.UnitMap[uName].Config
		if uCfg.Global.Options["assertions"] != "off" {
			t.Fatalf("unit %s assertions = %v, want off", uName, uCfg.Global.Options["assertions"])
		}
		if _, hasOpt := uCfg.Global.Options["optimization"]; hasOpt {
			t.Fatalf("unit %s optimization should be cleared by shared null mask", uName)
		}
		if uCfg.Entries["//common"].Options["tag"] != "v2" {
			t.Fatalf("unit %s //common:tag = %v, want v2", uName, uCfg.Entries["//common"].Options["tag"])
		}
		if _, hasAlgo := uCfg.Entries["//common"].Options["algo"]; hasAlgo {
			t.Fatalf("unit %s //common:algo should be cleared by shared null mask", uName)
		}
	}

	_, stderr, code = runCLI(t, dir, state, env, "config", "-c", "standalone", "--set", "@shared://common:algo=ed25519")
	if code != 0 {
		t.Fatalf("standalone @shared: set failed (code=%d): %s", code, stderr)
	}
	_, stderr, code = runCLI(t, dir, state, env, "config", "-c", "standalone", "--unset", "@shared://common:algo")
	if code != 0 {
		t.Fatalf("standalone @shared: unset failed (code=%d): %s", code, stderr)
	}
	standaloneRaw, err := os.ReadFile(filepath.Join(dir, "configs/standalone.json"))
	if err != nil {
		t.Fatal(err)
	}
	var standaloneParsed map[string]any
	if err := json.Unmarshal(standaloneRaw, &standaloneParsed); err != nil {
		t.Fatal(err)
	}
	if _, hasShared := standaloneParsed["shared"]; hasShared {
		t.Fatalf("empty shared section must be omitted after unset, got:\n%s", standaloneRaw)
	}

	_, stderr, code = runCLI(t, dir, state, env, "config", "-c", "standalone", "--set", "@firmware://app:feature=true")
	if code == 0 || !strings.Contains(stderr, "not reachable") {
		t.Fatalf("expected unreachable cross-unit package rejection on @firmware://app:feature, code=%d stderr=%s", code, stderr)
	}
}

func TestWorkbenchSharedScopeIsolationLiveBadgesSearchAndProfileManager(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)
	t.Setenv("HOME", state)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//a_boot","//app","//firmware"]}`,
		"common/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("Shared cryptographic policy")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetCompilerIndependent(true)
		ctx.Option("algo").SetDefault("none").SetValues("none", "ecdsa", "ed25519").SetDescription("Signature verification algorithm")
		ctx.Option("mode").SetDefault("normal").SetValues("normal", "boot")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("common").SetKind(api.TargetVoid)
	})
}
`,
		"gate/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("Per-unit feature gate switchboard")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("extra").SetType(api.OptionBool).SetDefault(false)
	})
	p.AddRequiresIf(api.Enabled("extra"), "//opt_leaf")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("gate").SetKind(api.TargetVoid)
	})
}
`,
		"zero_base/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("Zero-option shared header base")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("zero_base").SetKind(api.TargetVoid)
	})
}
`,
		"opt_leaf/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("Inactive conditional module")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("depth").SetDefault(4)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("opt_leaf").SetKind(api.TargetVoid)
	})
}
`,
		"app_ui/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("Graphical dashboard widget")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("theme").SetDefault("dark").SetValues("dark", "light")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("ui").SetKind(api.TargetVoid)
	})
}
`,
		"a_boot/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("First-stage bootloader")
	p.AddRequires("//common", "//zero_base", "//gate")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("rescue").SetType(api.OptionBool).SetDefault(false).SetDescription("Enable serial rescue mode")
	})
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		ctx.SetDefault("//common", "mode", "boot")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("boot").SetKind(api.TargetVoid).AddOutputs(ctx.BuildPath("boot.bin"))
	})
}
`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("Main application firmware")
	p.AddRequires("//common", "//zero_base", "//gate", "//app_ui")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("ota").SetType(api.OptionBool).SetDefault(false).SetDescription("Enable bootloader and OTA")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").
			SetKind(api.TargetVoid).
			AddOutputs(ctx.BuildPath("app.bin")).
			SetMeta("ota", ctx.Bool("ota"))
	})
}
`,
		"firmware/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("Firmware image packager")
	p.AddRequires("//common")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetCompilerIndependent(true)
		ctx.Option("pack_ver").SetDefault("1.0.0").SetDescription("Packaged firmware version")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		t := ctx.Target("bundle").SetKind(api.TargetVoid).SetInstall(true).AddOutputs(ctx.BuildPath("bundle.bin"))
		_ = t.UseTargetOutput("@app://app:app")
		if ctx.TargetMetaBool("@app://app:app", "ota") {
			_ = t.UseTargetOutput("@a_boot://a_boot:boot")
		}
	})
}
`,
		"configs/default.json": `{
  "version": "1",
  "description": "Default unified profile",
  "units": {
    "a_boot": { "root": "//a_boot", "install": false },
    "app": { "root": "//app", "install": false },
    "firmware": { "root": "//firmware", "install": true }
  }
}
`,
		"configs/alt.json": `{
  "version": "1",
  "description": "Alternate profile",
  "units": {
    "a_boot": { "root": "//a_boot", "install": false },
    "app": { "root": "//app", "install": false, "entries": { "//app": { "options": { "ota": true } } } },
    "firmware": { "root": "//firmware", "install": true }
  }
}
`,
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

	m := tui.NewModel(cli.editorInput(ctx, ctx.Workspace().Workbench()))
	m.Update(tea.WindowSizeMsg{Width: 130, Height: 34})

	sendKeys := func(keys ...tea.KeyMsg) {
		for _, k := range keys {
			updated, _ := m.Update(k)
			m = *updated.(*tui.Model)
		}
	}
	runes := func(s string) tea.KeyMsg {
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
	plainView := func() string {
		return ansi.Strip(m.View())
	}

	if got := m.ActiveScopeName(); got != "firmware" {
		t.Fatalf("initial ActiveScopeName = %q, want delivery root 'firmware'", got)
	}
	v0 := plainView()
	if !strings.Contains(v0, "a_boot ○") {
		t.Fatalf("expected inactive badge 'a_boot ○' in top scope bar:\n%s", v0)
	}
	if !strings.Contains(v0, "delivery root") && !strings.Contains(v0, "交付根单元") {
		t.Fatalf("expected delivery root meta indicator on firmware scope:\n%s", v0)
	}
	if strings.Contains(v0, ":shared]") || strings.Contains(v0, ":共享]") {
		t.Fatalf("top bar must not expose [shared]/[共享] as a separate unit tab:\n%s", v0)
	}
	if strings.Contains(v0, "app_ui") {
		t.Fatalf("firmware scope leaked app-only package app_ui:\n%s", v0)
	}
	if strings.Contains(v0, "Global") || strings.Contains(v0, "全局") {
		t.Fatalf("compiler-independent firmware scope must omit Global node:\n%s", v0)
	}

	sendKeys(runes("3"))
	if got := m.ActiveScopeName(); got != "app" {
		t.Fatalf("after key '3' ActiveScopeName = %q, want app", got)
	}
	vApp := plainView()
	if !strings.Contains(vApp, "app_ui") || !strings.Contains(vApp, "gate") || !strings.Contains(vApp, "common") {
		t.Fatalf("app scope tree missing reachable app_ui/gate/common:\n%s", vApp)
	}
	if strings.Contains(vApp, "pack_ver") {
		t.Fatalf("app scope leaked firmware option:\n%s", vApp)
	}

	sendKeys(runes("2"))
	if got := m.ActiveScopeName(); got != "a_boot" {
		t.Fatalf("after key '2' ActiveScopeName = %q, want a_boot", got)
	}
	vBoot := plainView()
	if !strings.Contains(strings.ToLower(vBoot), "skip") && !strings.Contains(vBoot, "跳过") {
		t.Fatalf("inactive unit a_boot missing skipped-in-build banner:\n%s", vBoot)
	}
	if strings.Contains(vBoot, "app_ui") {
		t.Fatalf("a_boot scope leaked app-only package app_ui:\n%s", vBoot)
	}

	sendKeys(runes("1"))
	if got := m.ActiveScopeName(); got != "firmware" {
		t.Fatalf("after key '1' ActiveScopeName = %q, want firmware", got)
	}

	// Key '4' must be a no-op since only 3 real units exist
	sendKeys(runes("4"))
	if got := m.ActiveScopeName(); got != "firmware" {
		t.Fatalf("key '4' switched away from firmware to %q", got)
	}

	// Select //common in [firmware] and inspect detail overlay (?) for shared policy provenance & live unit list
	sendKeys(tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyTab}, runes("?"))
	vDetail := plainView()
	if !strings.Contains(vDetail, "a_boot") || !strings.Contains(vDetail, "app") || !strings.Contains(vDetail, "firmware") {
		t.Fatalf("shared policy option detail for //common:algo missing live unit names:\n%s", vDetail)
	}
	sendKeys(tea.KeyMsg{Type: tea.KeyEsc}, tea.KeyMsg{Type: tea.KeyTab})

	sendKeys(runes("/"), runes("pack_ver"), tea.KeyMsg{Type: tea.KeyEnter})
	if got := m.ActiveScopeName(); got != "firmware" {
		t.Fatalf("cross-scope search for 'pack_ver' landed on scope %q, want firmware", got)
	}
	if !strings.Contains(plainView(), "pack_ver") {
		t.Fatalf("cross-scope search did not select //firmware with pack_ver:\n%s", plainView())
	}

	sendKeys(runes("/"), runes("Main application"), tea.KeyMsg{Type: tea.KeyEnter})
	if got := m.ActiveScopeName(); got != "app" {
		t.Fatalf("cross-scope search by package description landed on %q, want app", got)
	}

	sendKeys(tea.KeyMsg{Type: tea.KeyTab}, tea.KeyMsg{Type: tea.KeySpace}, tea.KeyMsg{Type: tea.KeyTab})
	vAfterOTA := plainView()
	if !strings.Contains(vAfterOTA, "a_boot ●") {
		t.Fatalf("toggling //app:ota=true did not live-refresh 'a_boot ●' badge in top bar:\n%s", vAfterOTA)
	}

	// Edit shared policy option //common:algo in [app] and save via Ctrl+S
	sendKeys(runes("/"), runes("Signature verification"), tea.KeyMsg{Type: tea.KeyEnter})
	sendKeys(tea.KeyMsg{Type: tea.KeyEnter})
	sendKeys(tea.KeyMsg{Type: tea.KeyTab}, tea.KeyMsg{Type: tea.KeyRight}, tea.KeyMsg{Type: tea.KeyCtrlS})

	savedRaw, err := os.ReadFile(filepath.Join(dir, "configs/default.json"))
	if err != nil {
		t.Fatal(err)
	}
	var savedCfg config.ConfigFile
	if err := json.Unmarshal(savedRaw, &savedCfg); err != nil {
		t.Fatalf("unmarshal saved default.json: %v\n%s", err, savedRaw)
	}
	if savedCfg.Units["app"] == nil || savedCfg.Units["app"].Entries["//app"] == nil || savedCfg.Units["app"].Entries["//app"].Options["ota"] != true {
		t.Fatalf("saved default.json missing @app //app:ota=true:\n%s", savedRaw)
	}
	if savedCfg.Shared == nil || savedCfg.Shared.Entries["//common"] == nil || savedCfg.Shared.Entries["//common"].Options["algo"] != "ecdsa" {
		t.Fatalf("saved default.json missing @shared //common:algo=ecdsa:\n%s", savedRaw)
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

	m := tui.NewModel(cli.editorInput(ctx, ctx.Workspace().Workbench()))
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	sendKeys := func(keys ...tea.KeyMsg) {
		for _, k := range keys {
			updated, _ := m.Update(k)
			m = *updated.(*tui.Model)
		}
	}
	plainView := func() string { return ansi.Strip(m.View()) }

	// Select //app in tree (Global -> 本地 -> app), Tab to options, toggle a_bad_combo=true, Ctrl+S.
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

	// Dismiss error overlay, enable b_companion=true AND c_ext_git=true (unmaterialized SetGit), then Ctrl+S.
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

	// CLI `vmake config --unset` into an invalid OnBuild combination must also fail without writing to disk.
	_, stderr, code := runCLI(t, dir, state, nil, "config", "--unset", "@app://app:b_companion")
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

	// CLI `vmake config --set` / `--unset` to a valid combination must succeed and persist cleanly.
	_, stderr, code = runCLI(t, dir, state, nil, "config", "--set", "@app://app:a_bad_combo=false", "--unset", "@app://app:b_companion")
	if code != 0 {
		t.Fatalf("expected CLI vmake config valid combo to succeed (code=%d): %s", code, stderr)
	}
}
