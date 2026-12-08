package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
)

func buildMultiUnitTestModel(t *testing.T) (Model, *config.ConfigFile) {
	t.Helper()
	root := t.TempDir()
	basePath := filepath.Join(root, "configs", "base.json")
	childPath := filepath.Join(root, "configs", "child.json")
	if err := os.MkdirAll(filepath.Dir(basePath), 0755); err != nil {
		t.Fatal(err)
	}
	baseJSON := `{
  "version": "1",
  "units": {
    "boot": { "root": "//boot", "install": false, "global": { "options": { "optimization": "s" } } },
    "app":  { "root": "//app", "global": { "options": { "optimization": "2" } } }
  }
}`
	childJSON := `{
  "version": "1",
  "extends": "base",
  "units": {
    "boot": {},
    "app":  { "global": { "options": { "optimization": "0" } } }
  }
}`
	if err := os.WriteFile(basePath, []byte(baseJSON), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(childPath, []byte(childJSON), 0644); err != nil {
		t.Fatal(err)
	}
	leaf, err := config.Load(childPath)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := config.ResolveProjectConfig(root, childPath, leaf)
	if err != nil {
		t.Fatal(err)
	}

	optDef := (&api.Option{}).SetType(api.OptionChoice).SetValues("0", "2", "s").SetDefault("0")
	makeWB := func(cfg *config.ConfigFile, pkgName string) *config.Workbench {
		return &config.Workbench{
			Packages:      []buildscript.Source{{Name: pkgName, Path: filepath.Join(root, "build.go"), Dir: root}},
			GlobalOptions: map[string]*api.Option{"optimization": optDef},
			GlobalValues:  config.BuildGlobalValues(cfg),
			Options:       map[string]map[string]*api.Option{pkgName: {}},
			Values:        map[string]map[string]any{pkgName: {}},
			BaseConfig:    cfg.Clone(),
			ConfigFile:    "configs/child.json",
			FocusActive:   true,
			InitialPreview: config.Preview{
				Roots:          []string{pkgName},
				ActivePackages: map[string]bool{pkgName: true},
			},
		}
	}

	rootWB := makeWB(leaf, "//app")
	rootWB.MultiUnit = true
	rootWB.Resolved = resolved
	rootWB.Units = []*config.WorkbenchUnit{
		{
			Name:       "boot",
			Install:    false,
			Roots:      []string{"//boot"},
			Inherited:  resolved.UnitMap["boot"].Inherited,
			Workbench:  makeWB(resolved.UnitMap["boot"].Config, "//boot"),
			Provenance: resolved.UnitMap["boot"].Provenance,
		},
		{
			Name:       "app",
			Install:    true,
			Roots:      []string{"//app"},
			Inherited:  resolved.UnitMap["app"].Inherited,
			Workbench:  makeWB(resolved.UnitMap["app"].Config, "//app"),
			Provenance: resolved.UnitMap["app"].Provenance,
		},
	}

	m := NewModel(Input{Workbench: rootWB, WorkDir: root})
	m.language = languageEnglish
	m.width = 120
	m.height = 30
	return m, leaf
}

func TestMultiUnitTUIScopeSwitchingProvenanceAndLeafCommit(t *testing.T) {
	m, leaf := buildMultiUnitTestModel(t)

	if m.MultiUnitScopeCount() != 2 {
		t.Fatalf("MultiUnitScopeCount = %d, want 2 ([boot], [app])", m.MultiUnitScopeCount())
	}
	if m.ActiveScopeName() != "app" {
		t.Fatalf("initial ActiveScopeName = %q, want app", m.ActiveScopeName())
	}
	view0 := m.View()
	if strings.Contains(view0, "Shared") {
		t.Fatalf("scope bar must not contain Shared tab:\n%s", view0)
	}
	if !strings.Contains(view0, "[1:boot]") || !strings.Contains(view0, "[2:app]") {
		t.Fatalf("scope bar missing unit tabs in View:\n%s", view0)
	}
	if !strings.Contains(view0, "<>/1-9") {
		t.Fatalf("footer missing scope switch hint:\n%s", view0)
	}
	if badge := m.optionProvenanceBadge(GlobalPkgName, "optimization"); badge != "[unit]" {
		t.Fatalf("app optimization provenance = %q, want [unit]", badge)
	}

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'<'}})
	m = *updated.(*Model)
	if m.ActiveScopeName() != "boot" {
		t.Fatalf("ActiveScopeName after '<' = %q, want boot", m.ActiveScopeName())
	}
	if badge := m.optionProvenanceBadge(GlobalPkgName, "optimization"); badge != "[extends]" {
		t.Fatalf("boot optimization provenance = %q, want [extends]", badge)
	}
	if detail, hint := m.optionProvenanceDetail(GlobalPkgName, "optimization"); !strings.Contains(detail, "base") || hint != "" {
		t.Fatalf("boot optimization detail = (%q, %q), want extends 'base' and empty reset hint", detail, hint)
	}

	m.selectedPkg = GlobalPkgName
	m.resetOptionToDefault("optimization")
	if got := m.getValue("optimization"); got != "s" {
		t.Fatalf("single-stage R on inherited option must be no-op, got %v", got)
	}
	if m.hasAnyMultiUnitChanges() {
		t.Fatalf("single-stage R on inherited option must not mark modified")
	}

	s := m.layout()
	if len(s.scopeTabs) != 2 {
		t.Fatalf("scopeTabs count = %d, want 2", len(s.scopeTabs))
	}
	appTab := s.scopeTabs[1].rect
	updated, _ = m.handleMouse(tea.MouseMsg{X: appTab.x + 1, Y: appTab.y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m = *updated.(*Model)
	if m.ActiveScopeName() != "app" {
		t.Fatalf("ActiveScopeName after mouse click = %q, want app", m.ActiveScopeName())
	}

	m.selectedPkg = GlobalPkgName
	m.resetOptionToDefault("optimization")
	if got := m.getValue("optimization"); got != "2" {
		t.Fatalf("R on unit override optimization = %v, want inherited '2'", got)
	}
	if badge := m.optionProvenanceBadge(GlobalPkgName, "optimization"); badge != "[extends]" {
		t.Fatalf("after R, badge = %q, want [extends]", badge)
	}
	if got := m.totalModifiedCount(); got != 1 {
		t.Fatalf("totalModifiedCount = %d, want 1", got)
	}

	m.SwitchScope(0)
	m.focusArea = 0
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = *updated.(*Model)
	if !m.confirmQuit {
		t.Fatalf("Esc on unmodified scope should prompt confirmQuit when another scope has changes")
	}

	m.confirmQuit = false
	m.SwitchScope(1)
	m.setDescription("updated multi-unit desc")
	if got := m.totalModifiedCount(); got != 2 {
		t.Fatalf("totalModifiedCount with description edit = %d, want 2", got)
	}
	m.saved = true
	committed, err := m.result().Commit(leaf, nil, nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if committed.Description != "updated multi-unit desc" {
		t.Fatalf("committed Description = %q, want updated multi-unit desc", committed.Description)
	}
	if appUnit := committed.Units["app"]; appUnit != nil && appUnit.Global != nil {
		if _, exists := appUnit.Global.Options["optimization"]; exists {
			t.Fatalf("reverted unit override must be removed from leaf app unit, got %+v", appUnit.Global.Options)
		}
	}
}

func TestMultiUnitTUIPreviewUsesMergedExtendsAndIsolatesUnits(t *testing.T) {
	root := t.TempDir()
	skuPath := filepath.Join(root, "configs", "sku-k137.json")
	prodPath := filepath.Join(root, "configs", "product.json")
	if err := os.MkdirAll(filepath.Dir(skuPath), 0755); err != nil {
		t.Fatal(err)
	}
	skuJSON := `{
  "version": "1",
  "root": "//app",
  "entries": {
    "//app": { "options": { "board": "k137", "demo": true } }
  }
}`
	prodJSON := `{
  "version": "1",
  "units": {
    "app":  { "extends": "sku-k137", "install": false },
    "boot": { "root": "//boot", "install": true, "entries": { "//boot": { "options": { "board": "k137" } } } }
  }
}`
	if err := os.WriteFile(skuPath, []byte(skuJSON), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prodPath, []byte(prodJSON), 0644); err != nil {
		t.Fatal(err)
	}
	leaf, err := config.Load(prodPath)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := config.ResolveProjectConfig(root, prodPath, leaf)
	if err != nil {
		t.Fatal(err)
	}

	boardOpt := (&api.Option{}).SetType(api.OptionChoice).SetValues("evb", "k137").SetDefault("evb")
	demoOpt := (&api.Option{}).SetDefault(false)
	fpsOpt := (&api.Option{}).SetDefault(30)

	appPreview := func(cfg *config.ConfigFile) (config.Preview, bool) {
		board := "evb"
		demo := false
		if entry := cfg.Entries["//app"]; entry != nil {
			if v, ok := entry.Options["board"].(string); ok && v != "" {
				board = v
			}
			if v, ok := entry.Options["demo"].(bool); ok {
				demo = v
			}
		}
		active := map[string]bool{"//app": true}
		deps := []string{}
		if board == "k137" {
			active["//board/k137"] = true
			deps = append(deps, "//board/k137")
		} else {
			active["//board/evb"] = true
			deps = append(deps, "//board/evb")
		}
		derived := map[string]map[string]any{}
		if demo {
			active["//demos/lvgl"] = true
			deps = append(deps, "//demos/lvgl")
			derived["//demos/lvgl"] = map[string]any{"fps": 60}
		}
		return config.Preview{
			Roots:          []string{"//app"},
			ActivePackages: active,
			ActiveDeps:     map[string][]string{"//app": deps},
			DerivedOptions: derived,
		}, true
	}

	bootPreview := func(cfg *config.ConfigFile) (config.Preview, bool) {
		board := "evb"
		if entry := cfg.Entries["//boot"]; entry != nil {
			if v, ok := entry.Options["board"].(string); ok && v != "" {
				board = v
			}
		}
		active := map[string]bool{"//boot": true}
		deps := []string{}
		if board == "k137" {
			active["//board/k137"] = true
			deps = append(deps, "//board/k137")
		} else {
			active["//board/evb"] = true
			deps = append(deps, "//board/evb")
		}
		return config.Preview{
			Roots:          []string{"//boot"},
			ActivePackages: active,
			ActiveDeps:     map[string][]string{"//boot": deps},
		}, true
	}

	appCfg := resolved.UnitMap["app"].Config
	appInitPrev, _ := appPreview(appCfg)
	appWB := &config.Workbench{
		Packages: []buildscript.Source{
			{Name: "//app", Path: filepath.Join(root, "app", "build.go"), Dir: filepath.Join(root, "app")},
			{Name: "//board/evb", Path: filepath.Join(root, "board", "evb", "build.go"), Dir: filepath.Join(root, "board", "evb")},
			{Name: "//board/k137", Path: filepath.Join(root, "board", "k137", "build.go"), Dir: filepath.Join(root, "board", "k137")},
			{Name: "//demos/lvgl", Path: filepath.Join(root, "demos", "lvgl", "build.go"), Dir: filepath.Join(root, "demos", "lvgl")},
		},
		Deps: map[string][]string{
			"//app": {"//board/evb", "//board/k137", "//demos/lvgl"},
		},
		Options: map[string]map[string]*api.Option{
			"//app":        {"board": boardOpt, "demo": demoOpt},
			"//demos/lvgl": {"fps": fpsOpt},
		},
		Values: map[string]map[string]any{
			"//app":        config.GetEntry(appCfg, "//app").Options,
			"//demos/lvgl": {},
		},
		GlobalOptions:  map[string]*api.Option{},
		GlobalValues:   map[string]any{},
		BaseConfig:     appCfg.Clone(),
		FocusActive:    true,
		InitialPreview: appInitPrev,
		Preview:        appPreview,
	}

	bootCfg := resolved.UnitMap["boot"].Config
	bootInitPrev, _ := bootPreview(bootCfg)
	bootWB := &config.Workbench{
		Packages: []buildscript.Source{
			{Name: "//boot", Path: filepath.Join(root, "boot", "build.go"), Dir: filepath.Join(root, "boot")},
			{Name: "//board/evb", Path: filepath.Join(root, "board", "evb", "build.go"), Dir: filepath.Join(root, "board", "evb")},
			{Name: "//board/k137", Path: filepath.Join(root, "board", "k137", "build.go"), Dir: filepath.Join(root, "board", "k137")},
		},
		Deps: map[string][]string{
			"//boot": {"//board/evb", "//board/k137"},
		},
		Options: map[string]map[string]*api.Option{
			"//boot": {"board": boardOpt},
		},
		Values: map[string]map[string]any{
			"//boot": config.GetEntry(bootCfg, "//boot").Options,
		},
		GlobalOptions:  map[string]*api.Option{},
		GlobalValues:   map[string]any{},
		BaseConfig:     bootCfg.Clone(),
		FocusActive:    true,
		InitialPreview: bootInitPrev,
		Preview:        bootPreview,
	}

	rootWB := &config.Workbench{
		BaseConfig: leaf.Clone(),
		ConfigFile: "configs/product.json",
		MultiUnit:  true,
		Resolved:   resolved,
		Units: []*config.WorkbenchUnit{
			{
				Name:       "app",
				Install:    false,
				Roots:      []string{"//app"},
				Extends:    "sku-k137",
				Inherited:  resolved.UnitMap["app"].Inherited,
				Workbench:  appWB,
				Provenance: resolved.UnitMap["app"].Provenance,
			},
			{
				Name:       "boot",
				Install:    true,
				Roots:      []string{"//boot"},
				Inherited:  resolved.UnitMap["boot"].Inherited,
				Workbench:  bootWB,
				Provenance: resolved.UnitMap["boot"].Provenance,
			},
		},
	}

	m := NewModel(Input{Workbench: rootWB, WorkDir: root})
	m.language = languageEnglish
	m.width = 120
	m.height = 30

	// Initial scope is boot (install: true); verify its configured board is active.
	if m.ActiveScopeName() != "boot" {
		t.Fatalf("initial ActiveScopeName = %q, want boot", m.ActiveScopeName())
	}
	if !m.preview.ActivePackages["//board/k137"] || m.preview.ActivePackages["//board/evb"] {
		t.Fatalf("boot initial active boards = %v, want //board/k137 active", m.preview.ActivePackages)
	}

	findGroup := func(pkg string) string {
		for _, rootNode := range m.tree {
			var walk func(n *TreeNode) bool
			walk = func(n *TreeNode) bool {
				if !n.IsGroup && n.PkgName == pkg {
					return true
				}
				for _, ch := range n.Children {
					if walk(ch) {
						return true
					}
				}
				return false
			}
			if walk(rootNode) {
				return rootNode.PkgName
			}
		}
		return ""
	}

	// Switch to app scope and verify merged extends values drive active graph and tree immediately.
	m.SwitchScope(0)
	if !m.preview.ActivePackages["//board/k137"] || m.preview.ActivePackages["//board/evb"] {
		t.Fatalf("app initial active boards = %v, want //board/k137 active and //board/evb inactive", m.preview.ActivePackages)
	}
	if !m.preview.ActivePackages["//demos/lvgl"] {
		t.Fatalf("app initial active packages missing inherited //demos/lvgl: %v", m.preview.ActivePackages)
	}
	appDeps := strings.Join(m.preview.ActiveDeps["//app"], ",")
	if !strings.Contains(appDeps, "//board/k137") || !strings.Contains(appDeps, "//demos/lvgl") {
		t.Fatalf("app initial active deps = %v, want //board/k137 and //demos/lvgl", m.preview.ActiveDeps["//app"])
	}
	if g := findGroup("//board/k137"); g != LocalGroupPkgName {
		t.Fatalf("//board/k137 tree group = %q, want %q", g, LocalGroupPkgName)
	}
	if g := findGroup("//demos/lvgl"); g != LocalGroupPkgName {
		t.Fatalf("//demos/lvgl tree group = %q, want %q", g, LocalGroupPkgName)
	}
	if g := findGroup("//board/evb"); g != InactiveGroupPkgName {
		t.Fatalf("//board/evb tree group = %q, want %q", g, InactiveGroupPkgName)
	}

	// Toggle choice (board -> evb) and bool (demo -> false) in app unit.
	m.selectedPkg = "//app"
	m.setValue("board", "evb")
	if !m.preview.ActivePackages["//board/evb"] || m.preview.ActivePackages["//board/k137"] {
		t.Fatalf("app active boards after choice toggle = %v, want //board/evb active", m.preview.ActivePackages)
	}
	if g := findGroup("//board/evb"); g != LocalGroupPkgName {
		t.Fatalf("//board/evb tree group after toggle = %q, want %q", g, LocalGroupPkgName)
	}
	if g := findGroup("//board/k137"); g != InactiveGroupPkgName {
		t.Fatalf("//board/k137 tree group after toggle = %q, want %q", g, InactiveGroupPkgName)
	}
	m.setValue("demo", false)
	if m.preview.ActivePackages["//demos/lvgl"] {
		t.Fatalf("app active packages after demo=false should deactivate //demos/lvgl: %v", m.preview.ActivePackages)
	}
	if g := findGroup("//demos/lvgl"); g != InactiveGroupPkgName {
		t.Fatalf("//demos/lvgl tree group after demo=false = %q, want %q", g, InactiveGroupPkgName)
	}
	if strings.Contains(strings.Join(m.preview.ActiveDeps["//app"], ","), "//demos/lvgl") {
		t.Fatalf("app active deps after demo=false still has //demos/lvgl: %v", m.preview.ActiveDeps["//app"])
	}

	// Switch back to boot and confirm its active graph is unaffected.
	m.SwitchScope(1)
	if !m.preview.ActivePackages["//board/k137"] || m.preview.ActivePackages["//board/evb"] {
		t.Fatalf("boot active boards were polluted by app edits: %v", m.preview.ActivePackages)
	}

	// Saving still commits multi-unit leaf overrides.
	m.saved = true
	committed, err := m.result().Commit(leaf, nil, nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if !committed.IsMultiUnit() {
		t.Fatalf("committed config must remain multi-unit")
	}
	if got := committed.Units["app"].Entries["//app"].Options["board"]; got != "evb" {
		t.Fatalf("committed app board = %v, want evb", got)
	}
	if got := committed.Units["app"].Entries["//app"].Options["demo"]; got != false {
		t.Fatalf("committed app demo = %v, want false", got)
	}
}

func TestMultiUnitTUIUpstreamConsumerBadge(t *testing.T) {
	root := t.TempDir()
	prodPath := filepath.Join(root, "configs", "product.json")
	if err := os.MkdirAll(filepath.Dir(prodPath), 0755); err != nil {
		t.Fatal(err)
	}
	prodJSON := `{
  "version": "1",
  "units": {
    "app":      { "root": "//app", "install": false },
    "orphan":   { "root": "//orphan", "install": false },
    "firmware": { "root": "//firmware", "install": true }
  }
}`
	if err := os.WriteFile(prodPath, []byte(prodJSON), 0644); err != nil {
		t.Fatal(err)
	}
	leaf, err := config.Load(prodPath)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := config.ResolveProjectConfig(root, prodPath, leaf)
	if err != nil {
		t.Fatal(err)
	}

	makeWB := func(cfg *config.ConfigFile, pkgName string) *config.Workbench {
		return &config.Workbench{
			Packages:      []buildscript.Source{{Name: pkgName, Path: filepath.Join(root, "build.go"), Dir: root}},
			GlobalOptions: map[string]*api.Option{},
			GlobalValues:  map[string]any{},
			Options:       map[string]map[string]*api.Option{pkgName: {}},
			Values:        map[string]map[string]any{pkgName: {}},
			BaseConfig:    cfg.Clone(),
			ConfigFile:    "configs/product.json",
			FocusActive:   true,
			InitialPreview: config.Preview{
				Roots:          []string{pkgName},
				ActivePackages: map[string]bool{pkgName: true},
			},
		}
	}

	rootWB := makeWB(leaf, "//firmware")
	rootWB.MultiUnit = true
	rootWB.Resolved = resolved
	rootWB.Units = []*config.WorkbenchUnit{
		{
			Name:      "app",
			Install:   false,
			Roots:     []string{"//app"},
			Consumers: []string{"firmware"},
			Workbench: makeWB(resolved.UnitMap["app"].Config, "//app"),
		},
		{
			Name:      "orphan",
			Install:   false,
			Roots:     []string{"//orphan"},
			Workbench: makeWB(resolved.UnitMap["orphan"].Config, "//orphan"),
		},
		{
			Name:      "firmware",
			Install:   true,
			Roots:     []string{"//firmware"},
			Workbench: makeWB(resolved.UnitMap["firmware"].Config, "//firmware"),
		},
	}

	m := NewModel(Input{Workbench: rootWB, WorkDir: root})
	m.width = 120
	m.height = 30

	// Referenced install:false unit shows upstream consumer badge instead of no-install.
	m.SwitchScope(0)
	m.language = languageEnglish
	viewEN := m.View()
	if !strings.Contains(viewEN, "upstream → firmware") {
		t.Fatalf("EN view missing upstream consumer badge:\n%s", viewEN)
	}
	if strings.Contains(viewEN, "no-install") {
		t.Fatalf("EN view must not show no-install when referenced by downstream:\n%s", viewEN)
	}
	m.language = languageChinese
	viewZH := m.View()
	if !strings.Contains(viewZH, "上游单元 → firmware") {
		t.Fatalf("ZH view missing upstream consumer badge:\n%s", viewZH)
	}
	if strings.Contains(viewZH, "不安装") {
		t.Fatalf("ZH view must not show 不安装 when referenced by downstream:\n%s", viewZH)
	}

	// Unreferenced install:false unit still shows no-install / 不安装.
	m.SwitchScope(1)
	m.language = languageEnglish
	if v := m.View(); !strings.Contains(v, "no-install") {
		t.Fatalf("EN view missing no-install for unreferenced unit:\n%s", v)
	}
	m.language = languageChinese
	if v := m.View(); !strings.Contains(v, "不安装") {
		t.Fatalf("ZH view missing 不安装 for unreferenced unit:\n%s", v)
	}

	// install:true unit shows neither badge.
	m.SwitchScope(2)
	m.language = languageEnglish
	if v := m.View(); strings.Contains(v, "no-install") || strings.Contains(v, "upstream →") {
		t.Fatalf("EN view for install:true unit should not show non-install badge:\n%s", v)
	}
}

func TestMultiUnitSharedProvenanceAndCommitPreservesShared(t *testing.T) {
	root := t.TempDir()
	cfgPath := filepath.Join(root, "configs", "prod.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0755); err != nil {
		t.Fatal(err)
	}
	cfgJSON := `{
  "version": "1",
  "shared": {
    "entries": {
      "//common": { "options": { "algo": "ecdsa" } }
    }
  },
  "units": {
    "boot": { "root": "//boot", "install": false },
    "app":  { "root": "//app", "entries": { "//common": { "options": { "algo": "ed25519" } } } }
  }
}`
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0644); err != nil {
		t.Fatal(err)
	}
	leaf, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := config.ResolveProjectConfig(root, cfgPath, leaf)
	if err != nil {
		t.Fatal(err)
	}
	algoDef := (&api.Option{}).SetType(api.OptionChoice).SetValues("none", "ecdsa", "ed25519").SetDefault("none")
	makeWB := func(cfg *config.ConfigFile, pkgName string) *config.Workbench {
		vals := map[string]any{"algo": "none"}
		if e := cfg.Entries["//common"]; e != nil {
			if v, ok := e.Options["algo"]; ok {
				vals["algo"] = v
			}
		}
		return &config.Workbench{
			Packages: []buildscript.Source{
				{Name: pkgName, Path: filepath.Join(root, "build.go"), Dir: root},
				{Name: "//common", Path: filepath.Join(root, "common", "build.go"), Dir: filepath.Join(root, "common")},
			},
			GlobalOptions: map[string]*api.Option{},
			GlobalValues:  config.BuildGlobalValues(cfg),
			Options:       map[string]map[string]*api.Option{pkgName: {}, "//common": {"algo": algoDef}},
			Values:        map[string]map[string]any{pkgName: {}, "//common": vals},
			BaseConfig:    cfg.Clone(),
			ConfigFile:    "configs/prod.json",
			FocusActive:   true,
			InitialPreview: config.Preview{
				Roots:          []string{pkgName},
				ActivePackages: map[string]bool{pkgName: true, "//common": true},
			},
		}
	}
	rootWB := makeWB(leaf, "//app")
	rootWB.MultiUnit = true
	rootWB.Resolved = resolved
	rootWB.Units = []*config.WorkbenchUnit{
		{
			Name:       "boot",
			Install:    false,
			Roots:      []string{"//boot"},
			Inherited:  resolved.UnitMap["boot"].Inherited,
			Workbench:  makeWB(resolved.UnitMap["boot"].Config, "//boot"),
			Provenance: resolved.UnitMap["boot"].Provenance,
		},
		{
			Name:       "app",
			Install:    true,
			Roots:      []string{"//app"},
			Inherited:  resolved.UnitMap["app"].Inherited,
			Workbench:  makeWB(resolved.UnitMap["app"].Config, "//app"),
			Provenance: resolved.UnitMap["app"].Provenance,
		},
	}

	m := NewModel(Input{Workbench: rootWB, WorkDir: root})
	m.language = languageEnglish
	m.width = 120
	m.height = 30

	// boot inherits algo from shared.
	m.SwitchScope(0)
	if badge := m.optionProvenanceBadge("//common", "algo"); badge != "[shared]" {
		t.Fatalf("boot //common:algo provenance = %q, want [shared]", badge)
	}

	// app overrides algo; reverting removes leaf override and preserves shared.
	m.SwitchScope(1)
	if badge := m.optionProvenanceBadge("//common", "algo"); badge != "[unit]" {
		t.Fatalf("app //common:algo provenance = %q, want [unit]", badge)
	}
	m.selectedPkg = "//common"
	m.resetOptionToDefault("algo")
	if got := m.getValue("algo"); got != "ecdsa" {
		t.Fatalf("reverted algo = %v, want shared ecdsa", got)
	}
	m.saved = true
	committed, err := m.result().Commit(leaf, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if committed.Shared == nil || committed.Shared.Entries["//common"].Options["algo"] != "ecdsa" {
		t.Fatalf("expected shared section preserved, got %+v", committed.Shared)
	}
	if appUnit := committed.Units["app"]; appUnit != nil && appUnit.Entries["//common"] != nil {
		t.Fatalf("expected reverted unit override removed from app leaf, got %+v", appUnit.Entries["//common"])
	}
}
