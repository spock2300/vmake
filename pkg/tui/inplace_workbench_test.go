package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/pipeline"
)

func TestFourStateTreeDirectToggleFilterAndLazyUnwiredExports(t *testing.T) {
	dir := t.TempDir()
	sdkDir := filepath.Join(dir, "vendor_sdk")

	files := map[string]string{
		filepath.Join(sdkDir, "vmake.json"): `{
  "exports": {
    "core": "//core",
    "net": "//net",
    "tls": "//tls",
    "can": "//can",
    "web": "//web",
    "fatfs": "//fatfs",
    "usb": "//usb",
    "bt_le": "//bt_le",
    "bt_dual": "//bt_dual",
    "driver/panel_a": "//driver/panel_a",
    "driver/unselected": "//driver/unselected",
    "tests/internal_suite": { "target": "//tests/internal_suite", "catalog": false }
  }
}`,
		filepath.Join(sdkDir, "core/build.go"): `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("Core HAL contract")
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("tick_hz").SetDefault(1000)
	})
}`,
		filepath.Join(sdkDir, "net/build.go"): `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("Lightweight TCP/IP stack")
	p.AddRequires("//tls")
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("mtu").SetDefault(1500)
	})
}`,
		filepath.Join(sdkDir, "tls/build.go"): `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("TLS transport helper")
}`,
		filepath.Join(sdkDir, "can/build.go"): `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("CAN FD bus stack")
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("canopen").SetDefault(false).SetDescription("Enable CANopen")
	})
}`,
		filepath.Join(sdkDir, "web/build.go"): `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("Embedded web client")
}`,
		filepath.Join(sdkDir, "fatfs/build.go"): `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("FAT filesystem")
}`,
		filepath.Join(sdkDir, "usb/build.go"): `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("USB stack")
}`,
		filepath.Join(sdkDir, "tests/internal_suite/build.go"): `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("Internal target test suite")
}`,
		filepath.Join(sdkDir, "bt_le/build.go"): `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("BLE-only stack")
}`,
		filepath.Join(sdkDir, "bt_dual/build.go"): `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("Dual-mode BT stack")
}`,
		filepath.Join(sdkDir, "driver/panel_a/build.go"): `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("MIPI DSI panel driver")
	p.SetUsageHint("Wire in board/<chip>/<board>/build.go and instantiate panel config in board C.")
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("lanes").SetDefault(4).SetDescription("MIPI data lanes")
	})
}`,
		filepath.Join(sdkDir, "driver/unselected/build.go"): `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(c *api.ConfigContext) {
		panic("unselected unwired export must not be eagerly evaluated")
	})
}`,
		filepath.Join(dir, "vmake.json"): `{
  "roots": ["//app"],
  "modules": {
    "ext/sdk": { "path": "vendor_sdk" }
  }
}`,
		filepath.Join(dir, "app/build.go"): `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.SetDescription("Main demo application")
	p.AddRequires("ext/sdk/core")
	p.OnConfig(func(c *api.ConfigContext) {
		c.Option("net").SetDefault(true)
		c.Option("bus").SetDefault(false)
		c.Option("http").SetDefault(false)
		c.Option("socket").SetDefault(false)
		c.Option("fatfs").SetDefault(false)
		c.Option("usb").SetDefault(false)
		c.Option("bt_stack").SetDefault("le").SetValues("le", "dual")
	})
	p.AddRequiresIf(api.Enabled("net"), "ext/sdk/net")
	p.AddRequiresIf(api.Enabled("bus"), "ext/sdk/can")
	p.AddRequiresIf(api.Any(api.Enabled("http"), api.Enabled("socket")), "ext/sdk/web")
	p.AddRequiresIf(api.Any(api.Enabled("fatfs"), api.Enabled("usb")), "ext/sdk/fatfs")
	p.AddRequiresIf(api.Enabled("usb"), "ext/sdk/usb")
	p.AddRequiresBy("bt_stack", api.Case("le", "ext/sdk/bt_le"), api.Case("dual", "ext/sdk/bt_dual"))
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid)
	})
}`,
		filepath.Join(dir, "configs/default.json"): `{"version":"1","root":"//app"}`,
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}

	r, cfgPath, err := config.LoadResolvedProjectWithOverride(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	paths := &pipeline.Paths{
		ProjectDir: dir,
		DepsDir:    filepath.Join(dir, ".vmake_deps"),
		CacheDir:   t.TempDir(),
		ReposDir:   t.TempDir(),
		LockPath:   filepath.Join(dir, ".vmake", "vmake.lock"),
	}
	ws, err := pipeline.LoadWorkspace(t.Context(), pipeline.ResolveParams{
		WorkDir:        dir,
		ConfigPath:     cfgPath,
		Config:         r.Units[0].Config,
		ResolvedConfig: r,
		Paths:          paths,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ctx := ws.RootContext()
	if err := pipeline.ApplyConfigured(ctx); err != nil {
		t.Fatal(err)
	}

	m := NewModel(Input{
		Workbench: ws.Workbench(),
		WorkDir:   dir,
		Save: func(result *ConfigResult) error {
			return pipeline.CommitConfig(ctx, result.Session, config.PublishFile)
		},
	})
	m.language = languageEnglish
	m.Update(tea.WindowSizeMsg{Width: 130, Height: 34})

	treeTxt := stripAnsi(m.layout().treeContent)

	if strings.Contains(treeTxt, "Inactive") {
		t.Fatalf("must not render bottom Inactive group:\n%s", treeTxt)
	}
	if strings.Contains(treeTxt, "internal_suite") || strings.Contains(treeTxt, "tests") {
		t.Fatalf("catalog:false export must not appear as unwired catalog node:\n%s", treeTxt)
	}
	for _, want := range []string{"● app", "● core", "[x] net", "[ ] can", "[ ] web", "▸ driver (2)"} {
		if !strings.Contains(treeTxt, want) {
			t.Fatalf("tree missing %q:\n%s", want, treeTxt)
		}
	}
	if strings.Contains(treeTxt, "panel_a") {
		t.Fatalf("all-unwired subdir 'driver' should be collapsed by default:\n%s", treeTxt)
	}

	m.Update(keyRunes("f"))
	wiredTree := stripAnsi(m.layout().treeContent)
	if strings.Contains(wiredTree, "driver") || !strings.Contains(wiredTree, "[ ] can") {
		t.Fatalf("wired filter should hide unwired 'driver' and keep '[ ] can':\n%s", wiredTree)
	}
	m.Update(keyRunes("f"))
	activeTree := stripAnsi(m.layout().treeContent)
	if strings.Contains(activeTree, "can") || strings.Contains(activeTree, "web") || strings.Contains(activeTree, "driver") {
		t.Fatalf("active filter should hide inactive & unwired packages:\n%s", activeTree)
	}
	if !strings.Contains(activeTree, "● core") || !strings.Contains(activeTree, "[x] net") {
		t.Fatalf("active filter should keep ● core and [x] net:\n%s", activeTree)
	}
	m.Update(keyRunes("f"))

	if !m.jumpToMatch("ext/sdk/core", "") {
		t.Fatal("failed to jump to ext/sdk/core")
	}
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	if m.sess().HasChanges() || m.modalKind() != modalNormal {
		t.Fatalf("Space on mandatory package mutated draft or opened modal: kind=%v changes=%v", m.modalKind(), m.sess().Changes())
	}
	if v := stripAnsi(m.View()); !strings.Contains(strings.ToLower(v), "cannot be disabled") && !strings.Contains(strings.ToLower(v), "unconditional") {
		t.Fatalf("Space on mandatory package missing status notice:\n%s", v)
	}

	if !m.jumpToMatch("ext/sdk/can", "") {
		t.Fatal("failed to jump to ext/sdk/can")
	}
	vCanInactive := stripAnsi(m.View())
	if !strings.Contains(vCanInactive, "Enable this module") || !strings.Contains(vCanInactive, "canopen") {
		t.Fatalf("inactive package right pane missing top Enable row or preconfig options:\n%s", vCanInactive)
	}
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	if !m.isActivePkg("ext/sdk/can") || m.selectedPkg != "ext/sdk/can" || m.focusArea != 0 {
		t.Fatalf("Space on unique optional package failed direct toggle: active=%v selected=%q focus=%d", m.isActivePkg("ext/sdk/can"), m.selectedPkg, m.focusArea)
	}
	if !strings.Contains(stripAnsi(m.layout().treeContent), "[x] can") {
		t.Fatalf("tree did not flip to '[x] can':\n%s", stripAnsi(m.layout().treeContent))
	}

	m.Update(keyRunes("U"))
	if m.isActivePkg("ext/sdk/can") || m.sess().HasChanges() {
		t.Fatalf("Undo ('U') did not revert direct toggle: active=%v changes=%v", m.isActivePkg("ext/sdk/can"), m.sess().Changes())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	if !m.isActivePkg("ext/sdk/can") {
		t.Fatalf("Space on right-pane Enable row did not enable ext/sdk/can")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})

	if !m.jumpToMatch("ext/sdk/web", "") {
		t.Fatal("failed to jump to ext/sdk/web")
	}
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	if m.modalKind() != modalGuide || m.guide.trial == nil || len(m.guide.trial.analysis.Suggestions) != 2 {
		t.Fatalf("Space on ambiguous package should open 2-candidate guide modal, got kind=%v trial=%+v", m.modalKind(), m.guide.trial)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	if !m.jumpToMatch("ext/sdk/tls", "") {
		t.Fatal("failed to jump to ext/sdk/tls")
	}
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	if m.modalKind() != modalGuide || m.guide.trial == nil || !m.isActivePkg("ext/sdk/tls") {
		t.Fatalf("Space on package with collateral parent removal should open confirmation modal, got kind=%v active=%v", m.modalKind(), m.isActivePkg("ext/sdk/tls"))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if !m.jumpToMatch("ext/sdk/net", "") {
		t.Fatal("failed to jump to ext/sdk/net")
	}
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	if m.isActivePkg("ext/sdk/net") || m.isActivePkg("ext/sdk/tls") || m.modalKind() != modalNormal {
		t.Fatalf("Space on single-caller [x] net should directly disable net+tls in place, got net=%v tls=%v kind=%v", m.isActivePkg("ext/sdk/net"), m.isActivePkg("ext/sdk/tls"), m.modalKind())
	}
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	if !m.isActivePkg("ext/sdk/net") {
		t.Fatal("Space did not re-enable ext/sdk/net")
	}

	if !m.jumpToMatch("ext/sdk/bt_dual", "") {
		t.Fatal("failed to jump to ext/sdk/bt_dual")
	}
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	if m.modalKind() != modalGuide || m.guide.trial == nil || !m.isActivePkg("ext/sdk/bt_le") || m.isActivePkg("ext/sdk/bt_dual") {
		t.Fatalf("Space on mutually exclusive sibling must open impact confirmation modal, got kind=%v le=%v dual=%v", m.modalKind(), m.isActivePkg("ext/sdk/bt_le"), m.isActivePkg("ext/sdk/bt_dual"))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	if !m.jumpToMatch("ext/sdk/fatfs", "") {
		t.Fatal("failed to jump to ext/sdk/fatfs")
	}
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	if m.modalKind() != modalNormal || !m.isActivePkg("ext/sdk/fatfs") || m.isActivePkg("ext/sdk/usb") {
		t.Fatalf("Space on Any(fatfs, usb) should directly toggle unique self-only path fatfs=true without modal: kind=%v fatfs=%v usb=%v", m.modalKind(), m.isActivePkg("ext/sdk/fatfs"), m.isActivePkg("ext/sdk/usb"))
	}

	if !m.jumpToMatch("ext/sdk/driver/panel_a", "") {
		t.Fatal("failed to jump to unwired ext/sdk/driver/panel_a")
	}
	if !strings.Contains(stripAnsi(m.layout().treeContent), "◌ panel_a") {
		t.Fatalf("expected '◌ panel_a' in expanded driver tree:\n%s", stripAnsi(m.layout().treeContent))
	}
	vUnwired := stripAnsi(m.View())
	for _, want := range []string{"MIPI DSI panel driver", "Wire in board/<chip>/<board>/build.go", `p.AddRequires("ext/sdk/driver/panel_a")`, "lanes"} {
		if !strings.Contains(vUnwired, want) {
			t.Fatalf("unwired package preview missing %q:\n%s", want, vUnwired)
		}
	}
	changesBefore := len(m.sess().Changes())
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.sess().Changes()) != changesBefore {
		t.Fatalf("unwired exported package allowed config edits: %v", m.sess().Changes())
	}
}
