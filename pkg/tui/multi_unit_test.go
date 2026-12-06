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

func TestMultiUnitTUIScopeSwitchingProvenanceAndLeafCommit(t *testing.T) {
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
		return &config.Workbench{
			Packages:      []buildscript.Source{{Name: pkgName, Path: filepath.Join(root, "build.go"), Dir: root}},
			GlobalOptions: map[string]*api.Option{"optimization": optDef},
			GlobalValues:  config.BuildGlobalValues(cfg),
			Options:       map[string]map[string]*api.Option{pkgName: {}},
			Values:        map[string]map[string]any{pkgName: {}},
			BaseConfig:    cfg.Clone(),
			ConfigFile:    "configs/child.json",
		}
	}

	sharedWB := makeWB(resolved.SharedBase, "//boot")
	sharedWB.MultiUnit = true
	sharedWB.Resolved = resolved
	sharedWB.Units = []*config.WorkbenchUnit{
		{
			Name:       "app",
			Install:    true,
			Roots:      []string{"//app"},
			Workbench:  makeWB(resolved.UnitMap["app"].Config, "//app"),
			Provenance: resolved.UnitMap["app"].Provenance,
		},
		{
			Name:       "boot",
			Install:    false,
			Roots:      []string{"//boot"},
			Workbench:  makeWB(resolved.UnitMap["boot"].Config, "//boot"),
			Provenance: resolved.UnitMap["boot"].Provenance,
		},
	}

	m := NewModel(Input{Workbench: sharedWB, WorkDir: root})
	m.width = 100
	m.height = 30

	if m.MultiUnitScopeCount() != 3 {
		t.Fatalf("MultiUnitScopeCount = %d, want 3 ([Shared], [app], [boot])", m.MultiUnitScopeCount())
	}
	view0 := m.View()
	if !strings.Contains(view0, "[Shared]") || !strings.Contains(view0, "[app]") || !strings.Contains(view0, "[boot]") {
		t.Fatalf("scope bar missing in View:\n%s", view0)
	}

	// Switch to [app] with ']'
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{']'}})
	m = *updated.(*Model)
	if m.ActiveScopeName() != "app" {
		t.Fatalf("ActiveScopeName = %q, want app", m.ActiveScopeName())
	}
	if badge := m.optionProvenanceBadge(GlobalPkgName, "optimization"); badge != "[shared]" {
		t.Fatalf("app optimization provenance = %q, want [shared]", badge)
	}

	// Switch to [boot] with ']'
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{']'}})
	m = *updated.(*Model)
	if m.ActiveScopeName() != "boot" {
		t.Fatalf("ActiveScopeName = %q, want boot", m.ActiveScopeName())
	}
	if badge := m.optionProvenanceBadge(GlobalPkgName, "optimization"); badge != "[extends]" {
		t.Fatalf("boot optimization provenance = %q, want [extends]", badge)
	}

	// Reset inherited optimization in boot -> should write explicit null mask to leaf only
	m.scopes[m.activeScope].clearedGlobal["optimization"] = true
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
