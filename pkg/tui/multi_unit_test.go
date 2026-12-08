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
