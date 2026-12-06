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
  "global": { "options": { "optimization": "2" } },
  "units": {
    "boot": { "root": "//boot", "install": false, "global": { "options": { "optimization": "s" } } },
    "app":  { "root": "//app" }
  }
}`
	childJSON := `{
  "version": "1",
  "extends": "base",
  "units": {
    "boot": {},
    "app":  {}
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
		wb := &config.Workbench{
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
		return wb
	}

	sharedWB := makeWB(resolved.SharedBase, "//boot")
	sharedWB.Packages = []buildscript.Source{
		{Name: "//boot", Path: filepath.Join(root, "boot", "build.go"), Dir: filepath.Join(root, "boot")},
		{Name: "//app", Path: filepath.Join(root, "app", "build.go"), Dir: filepath.Join(root, "app")},
		{Name: "//unused", Path: filepath.Join(root, "unused", "build.go"), Dir: filepath.Join(root, "unused")},
	}
	sharedWB.InitialPreview = config.Preview{
		Roots:          []string{"//boot"},
		ActivePackages: map[string]bool{"//boot": true},
	}
	sharedWB.Preview = func(cfg *config.ConfigFile) (config.Preview, bool) {
		return config.Preview{
			Roots:          []string{"//boot"},
			ActivePackages: map[string]bool{"//boot": true},
		}, true
	}
	sharedWB.MultiUnit = true
	sharedWB.Resolved = resolved
	sharedWB.Units = []*config.WorkbenchUnit{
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

	m := NewModel(Input{Workbench: sharedWB, WorkDir: root})
	m.language = languageEnglish
	m.width = 120
	m.height = 30
	return m, leaf
}

func TestMultiUnitTUIScopeSwitchingProvenanceAndLeafCommit(t *testing.T) {
	m, leaf := buildMultiUnitTestModel(t)

	if m.MultiUnitScopeCount() != 3 {
		t.Fatalf("MultiUnitScopeCount = %d, want 3 ([Shared], [boot], [app])", m.MultiUnitScopeCount())
	}
	if m.ActiveScopeName() != "app" {
		t.Fatalf("initial ActiveScopeName = %q, want app", m.ActiveScopeName())
	}
	view0 := m.View()
	if !strings.Contains(view0, "[1:Shared]") || !strings.Contains(view0, "[2:boot]") || !strings.Contains(view0, "[3:app]") {
		t.Fatalf("scope bar missing in View:\n%s", view0)
	}
	if !strings.Contains(view0, "<>/1-9") {
		t.Fatalf("footer missing scope switch hint:\n%s", view0)
	}
	if badge := m.optionProvenanceBadge(GlobalPkgName, "optimization"); badge != "[shared]" {
		t.Fatalf("app optimization provenance = %q, want [shared]", badge)
	}
	if !strings.Contains(view0, "[shared]") {
		t.Fatalf("expected rendered provenance badge [shared] in View:\n%s", view0)
	}

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'<'}})
	m = *updated.(*Model)
	if m.ActiveScopeName() != "boot" {
		t.Fatalf("ActiveScopeName after '<' = %q, want boot", m.ActiveScopeName())
	}
	if badge := m.optionProvenanceBadge(GlobalPkgName, "optimization"); badge != "[extends]" {
		t.Fatalf("boot optimization provenance = %q, want [extends]", badge)
	}
	if detail, _ := m.optionProvenanceDetail(GlobalPkgName, "optimization"); !strings.Contains(detail, "base") {
		t.Fatalf("boot optimization detail = %q, want config-level extends 'base'", detail)
	}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	m = *updated.(*Model)
	if m.ActiveScopeName() != "" {
		t.Fatalf("ActiveScopeName after '1' = %q, want empty (Shared)", m.ActiveScopeName())
	}

	s := m.layout()
	if len(s.scopeTabs) != 3 {
		t.Fatalf("scopeTabs count = %d, want 3", len(s.scopeTabs))
	}
	bootTab := s.scopeTabs[1].rect
	updated, _ = m.handleMouse(tea.MouseMsg{X: bootTab.x + 1, Y: bootTab.y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m = *updated.(*Model)
	if m.ActiveScopeName() != "boot" {
		t.Fatalf("ActiveScopeName after mouse click = %q, want boot", m.ActiveScopeName())
	}

	m.selectedPkg = GlobalPkgName
	m.setValue("optimization", "0")
	if badge := m.optionProvenanceBadge(GlobalPkgName, "optimization"); badge != "[unit]" {
		t.Fatalf("after unit edit, badge = %q, want [unit]", badge)
	}
	m.resetOptionToDefault("optimization")
	if got := m.getValue("optimization"); got != "s" {
		t.Fatalf("after first R, optimization = %v, want inherited 's'", got)
	}
	if badge := m.optionProvenanceBadge(GlobalPkgName, "optimization"); badge != "[extends]" {
		t.Fatalf("after first R, badge = %q, want [extends]", badge)
	}
	if m.hasAnyMultiUnitChanges() {
		t.Fatalf("reverting an in-session unit edit should not leave scope modified")
	}

	m.resetOptionToDefault("optimization")
	if got := m.getValue("optimization"); got != "0" {
		t.Fatalf("after second R, optimization = %v, want default '0'", got)
	}
	if badge := m.optionProvenanceBadge(GlobalPkgName, "optimization"); badge != "[cleared]" {
		t.Fatalf("after second R, badge = %q, want [cleared]", badge)
	}
	if got := m.totalModifiedCount(); got != 1 {
		t.Fatalf("totalModifiedCount = %d, want 1 (no double counting)", got)
	}

	m.SwitchScope(2)
	m.focusArea = 0
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = *updated.(*Model)
	if !m.confirmQuit {
		t.Fatalf("Esc on unmodified scope should prompt confirmQuit when another scope has changes")
	}

	m.confirmQuit = false
	m.saved = true
	res := m.result()
	committed, err := res.Commit(leaf, nil, nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	bootUnit := committed.Units["boot"]
	if bootUnit == nil || bootUnit.Global == nil {
		t.Fatalf("committed leaf missing boot global: %+v", committed.Units)
	}
	val, exists := bootUnit.Global.Options["optimization"]
	if !exists || val != nil {
		t.Fatalf("committed boot optimization = %v (exists=%v), want explicit null mask", val, exists)
	}
}

func TestMultiUnitSharedChangePropagatesLiveAndPreservesUnionTree(t *testing.T) {
	m, leaf := buildMultiUnitTestModel(t)
	m.SwitchScope(0)
	m.selectedPkg = GlobalPkgName
	m.setValue("optimization", "0")

	if !m.preview.ActivePackages["//app"] || !m.preview.ActivePackages["//boot"] {
		t.Fatalf("shared union preview lost after setValue: %+v", m.preview.ActivePackages)
	}

	m.SwitchScope(2)
	if got := m.getValue("optimization"); got != "0" {
		t.Fatalf("app optimization after shared update = %v, want 0", got)
	}
	if badge := m.optionProvenanceBadge(GlobalPkgName, "optimization"); badge != "[shared]" {
		t.Fatalf("app optimization badge = %q, want [shared]", badge)
	}
	if m.scopeModified(m.scopes[2]) {
		t.Fatalf("app should not be marked modified by shared update")
	}

	m.SwitchScope(1)
	if got := m.getValue("optimization"); got != "s" {
		t.Fatalf("boot optimization after shared update = %v, want s (extends preserved)", got)
	}

	m.SwitchScope(0)
	m.selectedPkg = GlobalPkgName
	m.resetOptionToDefault("optimization")
	if !m.preview.ActivePackages["//app"] || !m.preview.ActivePackages["//boot"] {
		t.Fatalf("shared union preview lost after reset: %+v", m.preview.ActivePackages)
	}
	if m.scopeModified(m.scopes[2]) {
		t.Fatalf("clearing shared option must not mark unaffected unit app dirty")
	}

	m.saved = true
	committed, err := m.result().Commit(leaf, nil, nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if appUnit := committed.Units["app"]; appUnit != nil && appUnit.Global != nil {
		if _, exists := appUnit.Global.Options["optimization"]; exists {
			t.Fatalf("clearing shared option must not write spurious null mask into app: %+v", appUnit.Global.Options)
		}
	}
}
