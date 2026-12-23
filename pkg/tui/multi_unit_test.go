package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/api"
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
	makeScope := func(name string, pkgName string) config.WorkbenchScope {
		u := resolved.UnitMap[name]
		return config.WorkbenchScope{
			Name:        name,
			Install:     u.Install,
			Roots:       u.Roots,
			Extends:     u.Extends,
			Inherited:   u.Inherited,
			LeafConfig:  u.Leaf,
			FocusActive: true,
			InitialPreview: config.Preview{
				Roots:          []string{pkgName},
				ActivePackages: map[string]bool{pkgName: true},
			},
		}
	}

	rootWB := &config.Workbench{
		Packages: []config.WorkbenchPackage{
			{Name: "//boot"},
			{Name: "//app"},
		},
		GlobalOptions: map[string]*api.Option{"optimization": optDef},
		Options:       map[string]map[string]*api.Option{"//boot": {}, "//app": {}},
		ConfigFile:    "configs/child.json",
		MultiUnit:     true,
		Resolved:      resolved,
		LeafConfig:    leaf.Clone(),
		Scopes: []config.WorkbenchScope{
			makeScope("boot", "//boot"),
			makeScope("app", "//app"),
		},
	}

	m := NewModel(Input{Workbench: rootWB, WorkDir: root})
	m.language = languageEnglish
	m.width = 120
	m.height = 30
	return m, leaf
}

func TestDisabledScopeShowsReasonAndBlocksInput(t *testing.T) {
	for _, scopes := range [][]config.WorkbenchScope{nil, {{Name: "broken", DisabledReason: "private option"}}, {{Name: "broken", DisabledReason: "private option"}, {Name: "ok"}}} {
		m := NewModel(Input{Workbench: &config.Workbench{MultiUnit: true, Scopes: scopes}})
		m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
		if len(m.sess().Scopes()) != len(scopes) || strings.Contains(m.View(), "[1:default]") || len(scopes) > 0 && !strings.Contains(m.View(), "private option") {
			t.Fatalf("disabled: %s", m.View())
		}
		for _, key := range []tea.KeyMsg{{Type: tea.KeySpace}, {Type: tea.KeyEnter}, {Type: tea.KeyRunes, Runes: []rune{'D'}}, {Type: tea.KeyCtrlS}} {
			if _, cmd := m.Update(key); cmd != nil || m.saved || m.runningMenuconfig || m.sess().HasChanges() || m.descEditing {
				t.Fatalf("disabled handled %v", key)
			}
		}
		if len(scopes) > 1 {
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
			if m.ed().Name() != "ok" {
				t.Fatal("cannot leave disabled scope")
			}
		}
	}
}

func TestMenuconfigCompletionCapturesEachScope(t *testing.T) {
	m, _ := buildMultiUnitTestModel(t)
	dir := t.TempDir()
	for i, text := range []string{"CONFIG_BOOT=y\n", "CONFIG_APP=y\n"} {
		m.sess().SelectScope(i)
		m.ed().KConfigs = map[string][]*api.KConfigEntry{"//sdk": {(&api.KConfigEntry{}).SetSrcDir(dir).SetConfigPath(".config")}}
		if err := os.WriteFile(filepath.Join(dir, ".config"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		origin := m.ed()
		m.sess().SelectScope(1 - i)
		m.Update(menuconfigDone{unit: origin.Name(), pkgName: "//sdk", text: text})
		if got := origin.KConfigTextFor("//sdk"); got != text {
			t.Errorf("%s received %q", origin.Name(), got)
		}
	}
	out, err := m.result().Commit(nil)
	if err != nil {
		t.Fatal(err)
	}
	for unit, want := range map[string]string{"boot": "CONFIG_BOOT=y\n", "app": "CONFIG_APP=y\n"} {
		if e := out.Units[unit].Entries["//sdk"]; e == nil || e.KConfig != want {
			t.Errorf("%s committed %+v", unit, e)
		}
	}
}

func TestMenuconfigFailureIsNotAnEdit(t *testing.T) {
	m, _ := buildMultiUnitTestModel(t)
	m.ed().KConfigs = map[string][]*api.KConfigEntry{"//sdk": {(&api.KConfigEntry{}).SetSrcDir(t.TempDir()).SetConfigPath(".config")}}
	for _, err := range []error{os.ErrPermission, os.ErrNotExist} {
		m.Update(menuconfigDone{unit: m.ed().Name(), pkgName: "//sdk", err: err})
		if m.menuconfigErr == nil || m.sess().HasChanges() || m.totalModifiedCount() != 0 {
			t.Errorf("error=%v modified=%d dirty=%v", m.menuconfigErr, m.totalModifiedCount(), m.sess().HasChanges())
		}
		if _, err := m.result().Commit(nil); err == nil {
			t.Error("unresolved failure allowed save")
		}
		if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS}); cmd != nil || m.saved {
			t.Fatal("failed read exited the editor")
		}
	}
	path := filepath.Join(m.ed().KConfigs["//sdk"][0].SrcDir(), ".config")
	if err := os.WriteFile(path, []byte("CONFIG_RETRY=y\n"), 0600); err != nil {
		t.Fatal(err)
	}
	m.Update(menuconfigDone{unit: m.ed().Name(), pkgName: "//sdk", text: "CONFIG_RETRY=y\n"})
	if m.menuconfigErr != nil || m.totalModifiedCount() != 1 {
		t.Fatalf("retry: %v, %d", m.menuconfigErr, m.totalModifiedCount())
	}
}

func TestRepeatedRevertKeyDoesNotRepeatPreview(t *testing.T) {
	calls := 0
	m := NewModel(Input{Workbench: &config.Workbench{
		GlobalOptions: map[string]*api.Option{"flag": mkOpt("flag", api.OptionBool, false)},
		Scopes:        []config.WorkbenchScope{{GlobalValues: map[string]any{"flag": true}, Preview: func(*config.ConfigFile) (config.Preview, bool) { calls++; return config.Preview{}, true }}},
	}})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 25})
	m.selectedPkg, m.focusArea = GlobalPkgName, 1
	m.buildOptionItems()
	for range 2 {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	}
	if calls != 1 || m.ed().Get("", "flag") != false {
		t.Fatalf("2 revert keys: preview calls=%d, flag=%v", calls, m.ed().Get("", "flag"))
	}
}

func TestMultiUnitTUIScopeSwitchingProvenanceAndLeafCommit(t *testing.T) {
	m, _ := buildMultiUnitTestModel(t)

	if m.MultiUnitScopeCount() != 2 {
		t.Fatalf("MultiUnitScopeCount = %d, want 2 ([boot], [app])", m.MultiUnitScopeCount())
	}
	if m.ActiveScopeName() != "boot" {
		t.Fatalf("initial ActiveScopeName = %q, want boot", m.ActiveScopeName())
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
	if badge := m.optionProvenanceBadge(GlobalPkgName, "optimization"); badge != "[extends]" {
		t.Fatalf("boot optimization provenance = %q, want [extends]", badge)
	}
	if detail, hint := m.optionProvenanceDetail(GlobalPkgName, "optimization"); !strings.Contains(detail, "base") || hint != "" {
		t.Fatalf("boot optimization detail = (%q, %q), want extends 'base' and empty reset hint", detail, hint)
	}

	m.selectedPkg = GlobalPkgName
	m.resetOptionToDefault("optimization")
	if got := m.getValue("optimization"); got != "0" {
		t.Fatalf("single-stage R on inherited option = %v, want the default 0 (masked)", got)
	}
	if !m.hasAnyMultiUnitChanges() {
		t.Fatalf("single-stage R on inherited option must mark the unit modified")
	}

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'>'}})
	m = *updated.(*Model)
	if m.ActiveScopeName() != "app" {
		t.Fatalf("ActiveScopeName after '>' = %q, want app", m.ActiveScopeName())
	}
	if badge := m.optionProvenanceBadge(GlobalPkgName, "optimization"); badge != "[unit]" {
		t.Fatalf("app optimization provenance = %q, want [unit]", badge)
	}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'<'}})
	m = *updated.(*Model)
	if m.ActiveScopeName() != "boot" {
		t.Fatalf("ActiveScopeName after '<' = %q, want boot", m.ActiveScopeName())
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
	if got := m.getValue("optimization"); got != "0" {
		t.Fatalf("R on unit override optimization = %v, want the default 0 (masked)", got)
	}
	if got := m.totalModifiedCount(); got != 2 {
		t.Fatalf("totalModifiedCount = %d, want 2", got)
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
	if got := m.totalModifiedCount(); got != 3 {
		t.Fatalf("totalModifiedCount with description edit = %d, want 3", got)
	}
	m.saved = true
	committed, err := m.result().Commit(nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if committed.Description != "updated multi-unit desc" {
		t.Fatalf("committed Description = %q, want updated multi-unit desc", committed.Description)
	}
	if appUnit := committed.Units["app"]; appUnit == nil || appUnit.Global == nil {
		t.Fatal("expected the reverted unit override to be masked in the leaf app unit")
	} else if v, exists := appUnit.Global.Options["optimization"]; !exists || v != nil {
		t.Fatalf("reverted optimization = %v (exists %v), want an explicit null mask", v, exists)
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

	appUnit := resolved.UnitMap["app"]
	appInitPrev, _ := appPreview(appUnit.Config)
	bootUnit := resolved.UnitMap["boot"]
	bootInitPrev, _ := bootPreview(bootUnit.Config)

	rootWB := &config.Workbench{
		Packages: []config.WorkbenchPackage{
			{Name: "//app"},
			{Name: "//boot"},
			{Name: "//board/evb"},
			{Name: "//board/k137"},
			{Name: "//demos/lvgl"},
		},
		Deps: map[string][]string{
			"//app":  {"//board/evb", "//board/k137", "//demos/lvgl"},
			"//boot": {"//board/evb", "//board/k137"},
		},
		Options: map[string]map[string]*api.Option{
			"//app":        {"board": boardOpt, "demo": demoOpt},
			"//boot":       {"board": boardOpt},
			"//demos/lvgl": {"fps": fpsOpt},
		},
		GlobalOptions: map[string]*api.Option{},
		LeafConfig:    leaf.Clone(),
		ConfigFile:    "configs/product.json",
		MultiUnit:     true,
		Resolved:      resolved,
		Scopes: []config.WorkbenchScope{
			{
				Name:           "app",
				Install:        false,
				Roots:          []string{"//app"},
				Extends:        "sku-k137",
				Inherited:      appUnit.Inherited,
				LeafConfig:     appUnit.Leaf,
				FocusActive:    true,
				InitialPreview: appInitPrev,
				Preview:        appPreview,
			},
			{
				Name:           "boot",
				Install:        true,
				Roots:          []string{"//boot"},
				Inherited:      bootUnit.Inherited,
				LeafConfig:     bootUnit.Leaf,
				FocusActive:    true,
				InitialPreview: bootInitPrev,
				Preview:        bootPreview,
			},
		},
	}

	m := NewModel(Input{Workbench: rootWB, WorkDir: root})
	m.language = languageEnglish
	m.width = 120
	m.height = 30

	if m.ActiveScopeName() != "app" {
		t.Fatalf("initial ActiveScopeName = %q, want app", m.ActiveScopeName())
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

	if !m.activePreview().ActivePackages["//board/k137"] || m.activePreview().ActivePackages["//board/evb"] {
		t.Fatalf("app initial active boards = %v, want //board/k137 active and //board/evb inactive", m.activePreview().ActivePackages)
	}
	if !m.activePreview().ActivePackages["//demos/lvgl"] {
		t.Fatalf("app initial active packages missing inherited //demos/lvgl: %v", m.activePreview().ActivePackages)
	}
	appDeps := strings.Join(m.activePreview().ActiveDeps["//app"], ",")
	if !strings.Contains(appDeps, "//board/k137") || !strings.Contains(appDeps, "//demos/lvgl") {
		t.Fatalf("app initial active deps = %v, want //board/k137 and //demos/lvgl", m.activePreview().ActiveDeps["//app"])
	}
	if g := findGroup("//board/k137"); g != LocalGroupPkgName {
		t.Fatalf("//board/k137 tree group = %q, want %q", g, LocalGroupPkgName)
	}
	if g := findGroup("//demos/lvgl"); g != LocalGroupPkgName {
		t.Fatalf("//demos/lvgl tree group = %q, want %q", g, LocalGroupPkgName)
	}
	if g := findGroup("//board/evb"); g != LocalGroupPkgName || m.pkgState("//board/evb") != pkgStateInactive {
		t.Fatalf("//board/evb tree group/state = %q/%v, want %q/pkgStateInactive", g, m.pkgState("//board/evb"), LocalGroupPkgName)
	}

	m.selectedPkg = "//app"
	m.setValue("board", "evb")
	if !m.activePreview().ActivePackages["//board/evb"] || m.activePreview().ActivePackages["//board/k137"] {
		t.Fatalf("app active boards after choice toggle = %v, want //board/evb active", m.activePreview().ActivePackages)
	}
	if g := findGroup("//board/evb"); g != LocalGroupPkgName || m.pkgState("//board/evb") == pkgStateInactive {
		t.Fatalf("//board/evb tree group/state after toggle = %q/%v, want %q/active", g, m.pkgState("//board/evb"), LocalGroupPkgName)
	}
	if g := findGroup("//board/k137"); g != LocalGroupPkgName || m.pkgState("//board/k137") != pkgStateInactive {
		t.Fatalf("//board/k137 tree group/state after toggle = %q/%v, want %q/pkgStateInactive", g, m.pkgState("//board/k137"), LocalGroupPkgName)
	}
	m.setValue("demo", false)
	if m.activePreview().ActivePackages["//demos/lvgl"] {
		t.Fatalf("app active packages after demo=false should deactivate //demos/lvgl: %v", m.activePreview().ActivePackages)
	}
	if g := findGroup("//demos/lvgl"); g != LocalGroupPkgName || m.pkgState("//demos/lvgl") != pkgStateInactive {
		t.Fatalf("//demos/lvgl tree group/state after demo=false = %q/%v, want %q/pkgStateInactive", g, m.pkgState("//demos/lvgl"), LocalGroupPkgName)
	}
	if strings.Contains(strings.Join(m.activePreview().ActiveDeps["//app"], ","), "//demos/lvgl") {
		t.Fatalf("app active deps after demo=false still has //demos/lvgl: %v", m.activePreview().ActiveDeps["//app"])
	}

	m.SwitchScope(1)
	if !m.activePreview().ActivePackages["//board/k137"] || m.activePreview().ActivePackages["//board/evb"] {
		t.Fatalf("boot active boards were polluted by app edits: %v", m.activePreview().ActivePackages)
	}

	m.saved = true
	committed, err := m.result().Commit(nil)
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

	rootWB := &config.Workbench{
		Packages: []config.WorkbenchPackage{
			{Name: "//app"},
			{Name: "//orphan"},
			{Name: "//firmware"},
		},
		GlobalOptions: map[string]*api.Option{},
		Options:       map[string]map[string]*api.Option{"//app": {}, "//orphan": {}, "//firmware": {}},
		ConfigFile:    "configs/product.json",
		MultiUnit:     true,
		Resolved:      resolved,
		LeafConfig:    leaf.Clone(),
		Scopes: []config.WorkbenchScope{
			{
				Name:           "app",
				Install:        false,
				Roots:          []string{"//app"},
				Consumers:      []string{"firmware"},
				LeafConfig:     resolved.UnitMap["app"].Leaf,
				FocusActive:    true,
				InitialPreview: config.Preview{Roots: []string{"//app"}, ActivePackages: map[string]bool{"//app": true}},
			},
			{
				Name:           "orphan",
				Install:        false,
				Roots:          []string{"//orphan"},
				LeafConfig:     resolved.UnitMap["orphan"].Leaf,
				FocusActive:    true,
				InitialPreview: config.Preview{Roots: []string{"//orphan"}, ActivePackages: map[string]bool{"//orphan": true}},
			},
			{
				Name:           "firmware",
				Install:        true,
				Roots:          []string{"//firmware"},
				LeafConfig:     resolved.UnitMap["firmware"].Leaf,
				FocusActive:    true,
				InitialPreview: config.Preview{Roots: []string{"//firmware"}, ActivePackages: map[string]bool{"//firmware": true}},
			},
		},
	}

	m := NewModel(Input{Workbench: rootWB, WorkDir: root})
	m.width = 120
	m.height = 30

	if m.ActiveScopeName() != "app" {
		t.Fatalf("initial ActiveScopeName = %q, want app (first unit, not last install:true firmware)", m.ActiveScopeName())
	}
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

	m.SwitchScope(1)
	m.language = languageEnglish
	if v := m.View(); !strings.Contains(v, "no-install") {
		t.Fatalf("EN view missing no-install for unreferenced unit:\n%s", v)
	}
	m.language = languageChinese
	if v := m.View(); !strings.Contains(v, "不安装") {
		t.Fatalf("ZH view missing 不安装 for unreferenced unit:\n%s", v)
	}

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
	bootU := resolved.UnitMap["boot"]
	appU := resolved.UnitMap["app"]
	rootWB := &config.Workbench{
		Packages: []config.WorkbenchPackage{
			{Name: "//boot"},
			{Name: "//app"},
			{Name: "//common"},
		},
		GlobalOptions: map[string]*api.Option{},
		Options:       map[string]map[string]*api.Option{"//boot": {}, "//app": {}, "//common": {"algo": algoDef}},
		ConfigFile:    "configs/prod.json",
		MultiUnit:     true,
		Resolved:      resolved,
		LeafConfig:    leaf.Clone(),
		Scopes: []config.WorkbenchScope{
			{
				Name:           "boot",
				Install:        false,
				Roots:          []string{"//boot"},
				Inherited:      bootU.Inherited,
				LeafConfig:     bootU.Leaf,
				FocusActive:    true,
				InitialPreview: config.Preview{Roots: []string{"//boot"}, ActivePackages: map[string]bool{"//boot": true, "//common": true}},
			},
			{
				Name:           "app",
				Install:        true,
				Roots:          []string{"//app"},
				Inherited:      appU.Inherited,
				LeafConfig:     appU.Leaf,
				FocusActive:    true,
				InitialPreview: config.Preview{Roots: []string{"//app"}, ActivePackages: map[string]bool{"//app": true, "//common": true}},
			},
		},
	}

	m := NewModel(Input{Workbench: rootWB, WorkDir: root})
	m.language = languageEnglish
	m.width = 120
	m.height = 30

	if m.ActiveScopeName() != "boot" {
		t.Fatalf("initial ActiveScopeName = %q, want boot", m.ActiveScopeName())
	}
	if badge := m.optionProvenanceBadge("//common", "algo"); badge != "[shared]" {
		t.Fatalf("boot //common:algo provenance = %q, want [shared]", badge)
	}

	m.SwitchScope(1)
	if badge := m.optionProvenanceBadge("//common", "algo"); badge != "[unit]" {
		t.Fatalf("app //common:algo provenance = %q, want [unit]", badge)
	}
	m.selectedPkg = "//common"
	m.resetOptionToDefault("algo")
	if got := m.getValue("algo"); got != "none" {
		t.Fatalf("reverted algo = %v, want the default none (masked)", got)
	}
	m.saved = true
	committed, err := m.result().Commit(nil)
	if err != nil {
		t.Fatal(err)
	}
	if committed.Shared == nil || committed.Shared.Entries["//common"].Options["algo"] != "ecdsa" {
		t.Fatalf("expected shared section preserved, got %+v", committed.Shared)
	}
	if appUnit := committed.Units["app"]; appUnit == nil || appUnit.Entries["//common"] == nil {
		t.Fatal("expected the reverted option to be masked in the app leaf")
	} else if v, exists := appUnit.Entries["//common"].Options["algo"]; !exists || v != nil {
		t.Fatalf("reverted algo = %v (exists %v), want an explicit null mask", v, exists)
	}
}

func TestMultiUnitSharedTabLiveSyncCrossScopeBrowseAndProfileSaveAs(t *testing.T) {
	root := t.TempDir()
	basePath := filepath.Join(root, "configs", "base.json")
	prodPath := filepath.Join(root, "configs", "prod.json")
	otherPath := filepath.Join(root, "configs", "other.json")
	if err := os.MkdirAll(filepath.Dir(basePath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(basePath, []byte(`{
  "version": "1",
  "shared": {
    "entries": { "//common": { "options": { "algo": "ecdsa" } } }
  },
  "units": {
    "boot": { "root": "//boot", "install": false },
    "app":  { "root": "//app", "install": false },
    "fw":   { "root": "//fw", "install": true }
  }
}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prodPath, []byte(`{
  "version": "1",
  "description": "Product profile",
  "extends": "base",
  "units": {
    "boot": {},
    "app":  {},
    "fw":   {}
  }
}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherPath, []byte(`{
  "version": "1",
  "description": "Other profile",
  "units": {
    "fw": { "root": "//fw", "install": true }
  }
}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.UseProjectConfig(root, "prod"); err != nil {
		t.Fatal(err)
	}

	resolved, _, err := config.LoadResolvedProjectWithOverride(root, "")
	if err != nil {
		t.Fatal(err)
	}
	algoDef := (&api.Option{}).SetType(api.OptionChoice).SetValues("none", "ecdsa", "ed25519").SetDefault("none").SetDescription("Signing algorithm")
	otaDef := (&api.Option{}).SetType(api.OptionBool).SetDefault(false).SetDescription("Enable OTA")
	verDef := (&api.Option{}).SetType(api.OptionString).SetDefault("1.0").SetDescription("Bundle version")

	wb := &config.Workbench{
		Packages: []config.WorkbenchPackage{
			{Name: "//boot"},
			{Name: "//app"},
			{Name: "//fw"},
			{Name: "//common"},
		},
		PackageDescriptions: map[string]string{
			"//boot":   "Bootloader stage",
			"//app":    "Application image",
			"//fw":     "Firmware bundler",
			"//common": "Shared crypto policy",
		},
		Options: map[string]map[string]*api.Option{
			"//boot":   {},
			"//app":    {"ota": otaDef},
			"//fw":     {"ver": verDef},
			"//common": {"algo": algoDef},
		},
		GlobalOptions: map[string]*api.Option{
			"optimization": (&api.Option{}).SetType(api.OptionChoice).SetValues("0", "2", "s").SetDefault("0"),
		},
		ConfigFile: "configs/prod.json",
		MultiUnit:  true,
		Resolved:   resolved,
		LeafConfig: resolved.Leaf.Clone(),
		RefreshUnitActivity: func(next *config.ResolvedProjectConfig) (map[string]bool, map[string][]string) {
			otaOn := false
			if u := next.UnitMap["app"]; u != nil && u.Config.Entries["//app"] != nil {
				otaOn, _ = u.Config.Entries["//app"].Options["ota"].(bool)
			}
			if otaOn {
				return map[string]bool{}, map[string][]string{"boot": {"fw"}, "app": {"fw"}}
			}
			return map[string]bool{"boot": true}, map[string][]string{"app": {"fw"}}
		},
		Scopes: []config.WorkbenchScope{
			{
				Name:            "boot",
				InactiveUnit:    true,
				Install:         false,
				Roots:           []string{"//boot"},
				AllowedPackages: map[string]bool{"//boot": true, "//common": true},
				Inherited:       resolved.UnitMap["boot"].Inherited,
				LeafConfig:      resolved.UnitMap["boot"].Leaf,
				FocusActive:     true,
				InitialPreview:  config.Preview{Roots: []string{"//boot"}, ActivePackages: map[string]bool{"//boot": true, "//common": true}},
			},
			{
				Name:            "app",
				Install:         false,
				Roots:           []string{"//app"},
				Consumers:       []string{"fw"},
				AllowedPackages: map[string]bool{"//app": true, "//common": true},
				Inherited:       resolved.UnitMap["app"].Inherited,
				LeafConfig:      resolved.UnitMap["app"].Leaf,
				FocusActive:     true,
				InitialPreview:  config.Preview{Roots: []string{"//app"}, ActivePackages: map[string]bool{"//app": true, "//common": true}},
			},
			{
				Name:                "fw",
				CompilerIndependent: true,
				Install:             true,
				Roots:               []string{"//fw"},
				AllowedPackages:     map[string]bool{"//fw": true, "//common": true},
				Inherited:           resolved.UnitMap["fw"].Inherited,
				LeafConfig:          resolved.UnitMap["fw"].Leaf,
				FocusActive:         true,
				InitialPreview:      config.Preview{Roots: []string{"//fw"}, ActivePackages: map[string]bool{"//fw": true, "//common": true}},
			},
			{
				Name:       config.SharedScopeName,
				IsShared:   true,
				Inherited:  resolved.Shared.Inherited,
				LeafConfig: resolved.Shared.Leaf,
			},
		},
	}

	m := NewModel(Input{
		Workbench: wb,
		WorkDir:   root,
		Save: func(res *ConfigResult) error {
			_, err := res.Commit(config.PublishFile)
			return err
		},
	})
	m.language = languageEnglish
	m.width = 120
	m.height = 32

	if m.ActiveScopeName() != "app" {
		t.Fatalf("initial ActiveScopeName = %q, want app", m.ActiveScopeName())
	}
	if m.MultiUnitScopeCount() != 3 {
		t.Fatalf("MultiUnitScopeCount = %d, want 3 (no separate shared tab)", m.MultiUnitScopeCount())
	}
	if strings.Contains(stripAnsi(m.View()), ":shared]") {
		t.Fatalf("top bar must not expose [shared] as a unit tab:\n%s", stripAnsi(m.View()))
	}
	if idx := m.findFlatPkg("//common"); idx < 0 {
		t.Fatalf("//common must remain visible in [app] tree")
	}

	m.selectedPkg = "//common"
	m.buildOptionItems()
	m.setValue("algo", "ed25519")
	if badge := m.optionProvenanceBadge("//common", "algo"); badge != "[shared]" {
		t.Fatalf("app provenance after in-place shared edit = %q, want [shared]", badge)
	}
	m.SwitchScope(0) // boot
	if m.ActiveScopeName() != "boot" {
		t.Fatalf("ActiveScopeName = %q, want boot", m.ActiveScopeName())
	}
	if got := m.ed().Get("//common", "algo"); got != "ed25519" {
		t.Fatalf("boot did not see live in-place shared edit: got %v, want ed25519", got)
	}

	m.SwitchScope(2)
	if m.ActiveScopeName() != "fw" {
		t.Fatalf("ActiveScopeName = %q, want fw", m.ActiveScopeName())
	}
	if m.findFlatPkg(GlobalPkgName) >= 0 {
		t.Fatalf("compiler-independent unit fw must omit Global node")
	}

	m.SwitchScope(1)
	m.selectedPkg = "//common"
	m.buildOptionItems()
	m.toggleOptionWriteScope("algo")
	if badge := m.optionProvenanceBadge("//common", "algo"); badge != "[unit]" {
		t.Fatalf("after w toggle to unit, provenance = %q, want [unit]", badge)
	}
	m.setValue("algo", "none")
	if got := m.sess().Scope("boot").Get("//common", "algo"); got != "ed25519" {
		t.Fatalf("unit-only edit leaked to boot: got %v, want ed25519", got)
	}
	m.toggleOptionWriteScope("algo")
	if badge := m.optionProvenanceBadge("//common", "algo"); badge != "[shared]" {
		t.Fatalf("after w toggle back to shared, provenance = %q, want [shared]", badge)
	}
	if got := m.sess().Scope("boot").Get("//common", "algo"); got != "none" {
		t.Fatalf("promoting back to shared did not sync boot: got %v, want none", got)
	}
	m.setValue("algo", "ed25519")

	m.Update(keyRunes("/"))
	m.Update(keyRunes("optimization"))
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.filterActive || m.filterInput != "optimization" {
		t.Fatalf("expected multi-match browse mode, active=%v input=%q", m.filterActive, m.filterInput)
	}
	if len(m.flat) != 2 {
		t.Fatalf("expected optimization in 2 compiler units (app, boot) omitting compiler-independent fw, got %d", len(m.flat))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.ActiveScopeName() != "boot" || m.selectedPkg != GlobalPkgName {
		t.Fatalf("browse Enter landed on scope=%q pkg=%q, want boot Global", m.ActiveScopeName(), m.selectedPkg)
	}

	m.SwitchScope(1) // app
	m.selectedPkg = "//common"
	m.buildOptionItems()
	m.resetOptionToDefault("algo")
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if !m.saved {
		t.Fatalf("Ctrl+S did not save draft (err=%v)", m.saveError)
	}
	prodSaved, err := os.ReadFile(prodPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(prodSaved), `"algo": null`) {
		t.Fatalf("expected null mask in saved prod.json shared section:\n%s", prodSaved)
	}
}

func TestDirectSharedClearResetAndExtendsWriteScopeGuard(t *testing.T) {
	root := t.TempDir()
	skuPath := filepath.Join(root, "configs", "sku.json")
	directPath := filepath.Join(root, "configs", "direct.json")
	if err := os.MkdirAll(filepath.Dir(skuPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skuPath, []byte(`{
  "version": "1",
  "entries": { "//app": { "options": { "sku_opt": "from-sku" } } }
}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(directPath, []byte(`{
  "version": "1",
  "shared": {
    "entries": { "//common": { "options": { "tag": "v1" } } }
  },
  "units": {
    "boot": { "root": "//boot", "install": false },
    "app":  { "root": "//app", "extends": "sku", "install": true }
  }
}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.UseProjectConfig(root, "direct"); err != nil {
		t.Fatal(err)
	}
	resolved, _, err := config.LoadResolvedProjectWithOverride(root, "")
	if err != nil {
		t.Fatal(err)
	}
	tagDef := (&api.Option{}).SetType(api.OptionString).SetDefault("v0")
	skuDef := (&api.Option{}).SetType(api.OptionString).SetDefault("default-sku")

	wb := &config.Workbench{
		Packages: []config.WorkbenchPackage{{Name: "//boot"}, {Name: "//app"}, {Name: "//common"}},
		Options: map[string]map[string]*api.Option{
			"//boot":   {},
			"//app":    {"sku_opt": skuDef},
			"//common": {"tag": tagDef},
		},
		ConfigFile: "configs/direct.json",
		MultiUnit:  true,
		Resolved:   resolved,
		LeafConfig: resolved.Leaf.Clone(),
		Scopes: []config.WorkbenchScope{
			{
				Name:            "boot",
				Install:         false,
				Roots:           []string{"//boot"},
				AllowedPackages: map[string]bool{"//boot": true, "//common": true},
				Inherited:       resolved.UnitMap["boot"].Inherited,
				LeafConfig:      resolved.UnitMap["boot"].Leaf,
				FocusActive:     true,
				InitialPreview:  config.Preview{Roots: []string{"//boot"}, ActivePackages: map[string]bool{"//boot": true, "//common": true}},
			},
			{
				Name:            "app",
				Install:         true,
				Roots:           []string{"//app"},
				Extends:         "sku",
				AllowedPackages: map[string]bool{"//app": true, "//common": true},
				Inherited:       resolved.UnitMap["app"].Inherited,
				LeafConfig:      resolved.UnitMap["app"].Leaf,
				FocusActive:     true,
				InitialPreview:  config.Preview{Roots: []string{"//app"}, ActivePackages: map[string]bool{"//app": true, "//common": true}},
			},
			{
				Name:       config.SharedScopeName,
				IsShared:   true,
				Inherited:  resolved.Shared.Inherited,
				LeafConfig: resolved.Shared.Leaf,
			},
		},
	}

	m := NewModel(Input{Workbench: wb, WorkDir: root})
	m.language = languageEnglish
	m.width = 120
	m.height = 32

	m.selectedPkg = "//common"
	m.buildOptionItems()
	if !m.ed().TargetsShared("//common", "tag") {
		t.Fatalf("expected direct shared option //common:tag to target shared initially")
	}
	m.resetOptionToDefault("tag")
	if got := m.ed().Get("//common", "tag"); got != "v0" {
		t.Fatalf("after R clear on direct shared option, got %v, want default v0", got)
	}
	if !m.ed().TargetsShared("//common", "tag") {
		t.Fatalf("TargetsShared must stay true after R clear on direct shared baseline option")
	}
	if !m.ed().IsEffectiveModified("//common", "tag") {
		t.Fatalf("IsEffectiveModified must stay true after R clear on direct shared baseline option")
	}
	m.resetOption("tag")
	if got := m.ed().Get("//common", "tag"); got != "v1" {
		t.Fatalf("after r reset on direct shared option, got %v, want baseline v1", got)
	}
	if m.ed().IsEffectiveModified("//common", "tag") {
		t.Fatalf("IsEffectiveModified must be false after r reset back to baseline")
	}

	m.SwitchScope(1)
	if m.ActiveScopeName() != "app" {
		t.Fatalf("ActiveScopeName = %q, want app", m.ActiveScopeName())
	}
	m.selectedPkg = "//app"
	m.buildOptionItems()
	if badge := m.optionProvenanceBadge("//app", "sku_opt"); badge != "[extends]" {
		t.Fatalf("sku_opt provenance = %q, want [extends]", badge)
	}
	_, hint := m.optionProvenanceDetail("//app", "sku_opt")
	if strings.Contains(hint, "w:") {
		t.Fatalf("extends-bound option must not advertise w promote-to-shared hint: got %q", hint)
	}
	m.toggleOptionWriteScope("sku_opt")
	if m.ed().TargetsShared("//app", "sku_opt") {
		t.Fatalf("extends-bound option must not switch write scope to shared")
	}
	if m.sess().Scope(config.SharedScopeName).HasChanges() {
		t.Fatalf("rejected w toggle on extends-bound option polluted shared scope")
	}
	if !strings.Contains(m.statusNotice, "extends") {
		t.Fatalf("expected statusNotice explaining extends precedence, got %q", m.statusNotice)
	}
}

func TestMultiUnitInactiveBannerAutoSetAndJumpFallback(t *testing.T) {
	blOpt := (&api.Option{}).SetValues("none", "bundled", "prebuilt").SetDefault("none").SetDescription("Bootloader mode")
	rescueOpt := (&api.Option{}).SetDefault(false).SetDescription("Boot rescue")

	makeModel := func(cond api.Condition) Model {
		root := t.TempDir()
		cfgPath := filepath.Join(root, "configs", "default.json")
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0755); err != nil {
			t.Fatal(err)
		}
		rawJSON := `{
  "version": "1",
  "units": {
    "firmware": { "root": "//firmware", "install": true },
    "boot":     { "root": "//boot", "install": false }
  }
}`
		if err := os.WriteFile(cfgPath, []byte(rawJSON), 0644); err != nil {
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

		wb := &config.Workbench{
			Packages: []config.WorkbenchPackage{
				{Name: "//firmware"},
				{Name: "//boot"},
			},
			Options: map[string]map[string]*api.Option{
				"//firmware": {"bootloader": blOpt},
				"//boot":     {"rescue": rescueOpt},
			},
			UnitRequires: map[string][]api.BindUnitRequire{
				"//firmware": {{Condition: cond, Units: []string{"boot"}}},
			},
			ConfigFile: "configs/default.json",
			MultiUnit:  true,
			Resolved:   resolved,
			LeafConfig: leaf.Clone(),
			Scopes: []config.WorkbenchScope{
				{
					Name:            "firmware",
					Install:         true,
					Roots:           []string{"//firmware"},
					AllowedPackages: map[string]bool{"//firmware": true},
					Inherited:       resolved.UnitMap["firmware"].Inherited,
					LeafConfig:      resolved.UnitMap["firmware"].Leaf,
					FocusActive:     true,
					InitialPreview:  config.Preview{Roots: []string{"//firmware"}, ActivePackages: map[string]bool{"//firmware": true}},
				},
				{
					Name:            "boot",
					Install:         false,
					InactiveUnit:    true,
					Roots:           []string{"//boot"},
					AllowedPackages: map[string]bool{"//boot": true},
					Inherited:       resolved.UnitMap["boot"].Inherited,
					LeafConfig:      resolved.UnitMap["boot"].Leaf,
					FocusActive:     true,
					InitialPreview:  config.Preview{Roots: []string{"//boot"}, ActivePackages: map[string]bool{"//boot": true}},
				},
			},
			RefreshUnitActivity: func(res *config.ResolvedProjectConfig) (map[string]bool, map[string][]string) {
				mode := "none"
				if res != nil {
					if fw := res.UnitMap["firmware"]; fw != nil && fw.Config != nil && fw.Config.Entries["//firmware"] != nil {
						if s, ok := fw.Config.Entries["//firmware"].Options["bootloader"].(string); ok && s != "" {
							mode = s
						}
					}
				}
				active := false
				if condOp, _ := api.BindCondition(cond, map[string]any{"bootloader": mode}, map[string]*api.Option{"bootloader": blOpt}); condOp.Op != "" {
					active = condOp.Matched
				}
				consumers := map[string][]string{}
				if active {
					consumers["boot"] = []string{"firmware"}
				}
				return map[string]bool{
					"firmware": false,
					"boot":     !active,
				}, consumers
			},
		}
		m := NewModel(Input{Workbench: wb, WorkDir: root})
		m.language = languageEnglish
		m.Update(tea.WindowSizeMsg{Width: 140, Height: 34})
		return m
	}

	// 1. Unambiguous Eq("bootloader", "bundled"): clicking unitBanner activates boot in 1 click!
	m1 := makeModel(api.Eq("bootloader", "bundled"))
	m1.SwitchScope(1)
	s1 := m1.layout()
	if s1.unitBanner.width <= 0 || !strings.Contains(s1.view, "firmware:bootloader = bundled") {
		t.Fatalf("expected clickable white-box banner on inactive boot:\n%s", s1.view)
	}
	updated, _ := m1.handleMouse(tea.MouseMsg{X: s1.unitBanner.x + 2, Y: s1.unitBanner.y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m1 = *updated.(*Model)
	if m1.ed().InactiveUnit() || m1.sess().Scope("firmware").Get("//firmware", "bootloader") != "bundled" {
		t.Fatalf("expected banner click to auto-enable boot via bootloader=bundled")
	}

	// 2. Multi-choice Ne("bootloader", "none"): pressing E jumps to @firmware //firmware:bootloader and Esc returns!
	m2 := makeModel(api.Ne("bootloader", "none"))
	m2.SwitchScope(1)
	updated, _ = m2.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'E'}})
	m2 = *updated.(*Model)
	if m2.ActiveScopeName() != "firmware" || m2.selectedPkg != "//firmware" {
		t.Fatalf("expected E on ambiguous condition to jump to @firmware //firmware, got scope=%q pkg=%q", m2.ActiveScopeName(), m2.selectedPkg)
	}
	updated, _ = m2.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m2 = *updated.(*Model)
	if m2.ActiveScopeName() != "boot" {
		t.Fatalf("expected Esc after E jump to return to boot, got %q", m2.ActiveScopeName())
	}
}
