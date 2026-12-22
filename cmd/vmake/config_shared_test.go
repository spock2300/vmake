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

	if got := m.ActiveScopeName(); got != "app" {
		t.Fatalf("initial ActiveScopeName = %q, want active unit 'app'", got)
	}
	v0 := plainView()
	if !strings.Contains(v0, "a_boot ○") {
		t.Fatalf("expected inactive badge 'a_boot ○' in top scope bar:\n%s", v0)
	}
	if !strings.Contains(v0, ":shared]") && !strings.Contains(v0, ":共享]") {
		t.Fatalf("expected [shared]/[共享] tab in top scope bar:\n%s", v0)
	}
	if !strings.Contains(v0, "│") {
		t.Fatalf("expected visual separator '│' between build units and shared scope in top bar:\n%s", v0)
	}

	if !strings.Contains(v0, "app_ui") || !strings.Contains(v0, "gate") {
		t.Fatalf("app scope tree missing reachable app_ui/gate:\n%s", v0)
	}
	if strings.Contains(v0, "common") {
		t.Fatalf("app scope must not duplicate shared-owned package //common:\n%s", v0)
	}
	if strings.Contains(v0, "pack_ver") {
		t.Fatalf("app scope leaked firmware option:\n%s", v0)
	}

	sendKeys(runes("1"))
	if got := m.ActiveScopeName(); got != "a_boot" {
		t.Fatalf("after key '1' ActiveScopeName = %q, want a_boot", got)
	}
	vBoot := plainView()
	if !strings.Contains(strings.ToLower(vBoot), "skip") && !strings.Contains(vBoot, "跳过") {
		t.Fatalf("inactive unit a_boot missing skipped-in-build banner:\n%s", vBoot)
	}
	if strings.Contains(vBoot, "app_ui") {
		t.Fatalf("a_boot scope leaked app-only package app_ui:\n%s", vBoot)
	}

	sendKeys(runes("3"))
	if got := m.ActiveScopeName(); got != "firmware" {
		t.Fatalf("after key '3' ActiveScopeName = %q, want firmware", got)
	}
	if strings.Contains(plainView(), "app_ui") {
		t.Fatalf("firmware scope leaked app-only package app_ui:\n%s", plainView())
	}

	sendKeys(runes("4"))
	if got := m.ActiveScopeName(); got != "shared" {
		t.Fatalf("after key '4' ActiveScopeName = %q, want shared", got)
	}

	sendKeys(tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyDown})
	vShared := plainView()
	if strings.Contains(vShared, "app_ui") {
		t.Fatalf("shared scope must exclude single-unit package app_ui:\n%s", vShared)
	}
	if strings.Contains(vShared, "zero_base") {
		t.Fatalf("shared scope must exclude zero-option package zero_base:\n%s", vShared)
	}
	if strings.Contains(vShared, "opt_leaf") {
		t.Fatalf("shared scope must exclude inactive conditional package opt_leaf:\n%s", vShared)
	}
	if strings.Contains(vShared, "gate") {
		t.Fatalf("shared scope must exclude conditional dependency switchboard //gate:\n%s", vShared)
	}
	if !strings.Contains(vShared, "Cross-Unit Impact") && !strings.Contains(vShared, "跨单元影响与覆盖关系") {
		t.Fatalf("shared scope must replace Dependencies DAG with Cross-Unit Impact & Overrides matrix:\n%s", vShared)
	}
	if strings.Contains(vShared, "Upstream (Depends On)") || strings.Contains(vShared, "上游 (本包依赖)") {
		t.Fatalf("shared scope must not render package Dependencies DAG:\n%s", vShared)
	}
	if !strings.Contains(vShared, "a_boot") || !strings.Contains(vShared, "firmware") {
		t.Fatalf("shared scope detail for //common missing absorbing unit names:\n%s", vShared)
	}
	if !strings.Contains(strings.ToLower(vShared), "derived") && !strings.Contains(vShared, "派生") {
		t.Fatalf("shared scope detail for //common missing derived-default override warning:\n%s", vShared)
	}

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

	defaultBefore, err := os.ReadFile(filepath.Join(dir, "configs/default.json"))
	if err != nil {
		t.Fatal(err)
	}
	sendKeys(runes("S"), tea.KeyMsg{Type: tea.KeyCtrlA}, tea.KeyMsg{Type: tea.KeyCtrlK}, runes("derived-ota"), tea.KeyMsg{Type: tea.KeyEnter})

	derivedRaw, err := os.ReadFile(filepath.Join(dir, "configs/derived-ota.json"))
	if err != nil {
		t.Fatalf("Save As did not create configs/derived-ota.json: %v\nView:\n%s", err, plainView())
	}
	if !strings.Contains(string(derivedRaw), `"ota": true`) {
		t.Fatalf("derived-ota.json missing draft edit ota=true:\n%s", derivedRaw)
	}
	defaultAfter, err := os.ReadFile(filepath.Join(dir, "configs/default.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(defaultBefore) != string(defaultAfter) {
		t.Fatalf("Save As mutated original configs/default.json!\nbefore:\n%s\nafter:\n%s", defaultBefore, defaultAfter)
	}
	localCfg, err := config.LoadLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if localCfg.Config != "configs/derived-ota.json" {
		t.Fatalf("Save As with switch did not update .vmake/local.json: got %q", localCfg.Config)
	}
	if !strings.Contains(plainView(), "derived-ota.json") {
		t.Fatalf("Save As did not hot-reload onto derived-ota.json:\n%s", plainView())
	}

	sendKeys(runes("D"), runes(" dirty"), tea.KeyMsg{Type: tea.KeyEnter})
	sendKeys(runes("P"))
	vProfiles := plainView()
	if !strings.Contains(vProfiles, "configs/alt.json") || !strings.Contains(vProfiles, "Alternate profile") {
		t.Fatalf("Profile switcher missing configs/alt.json and description:\n%s", vProfiles)
	}

	sendKeys(tea.KeyMsg{Type: tea.KeyHome}, tea.KeyMsg{Type: tea.KeyEnter})

	if !strings.Contains(plainView(), "Unsaved") && !strings.Contains(plainView(), "未保存") {
		t.Fatalf("Profile switcher with dirty draft did not prompt for unsaved changes:\n%s", plainView())
	}
	sendKeys(runes("n"))
	localCfg, err = config.LoadLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if localCfg.Config != "configs/alt.json" {
		t.Fatalf("Profile switcher did not update .vmake/local.json to configs/alt.json: got %q", localCfg.Config)
	}
	if !strings.Contains(plainView(), "alt.json") {
		t.Fatalf("Profile switcher did not hot-reload onto configs/alt.json:\n%s", plainView())
	}
}
