package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/api"
)

func TestSearchPreservesOrigin(t *testing.T) {
	for _, q := range []string{"zzzzz", "package_1"} {
		t.Run(q, func(t *testing.T) {
			m := compactLayoutModel()
			m.Update(tea.WindowSizeMsg{Width: 100, Height: 25})
			m.jumpToMatch("package_02", "second")
			m.focusArea = 1
			before := m.View()
			m.Update(keyRunes("/"))
			m.Update(keyRunes(q))
			m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			if q == "zzzzz" && !m.filterActive {
				t.Error("no results closed search")
			}
			if q != "zzzzz" {
				m.Update(tea.KeyMsg{Type: tea.KeyDown})
			}
			m.Update(tea.KeyMsg{Type: tea.KeyEsc})
			if m.selectedPkg != "package_02" || m.currentTreeNode().PkgName != m.selectedPkg || m.focusArea != 1 || m.optCursor != 1 || m.View() != before {
				t.Fatalf("lost position: %s %s %d %d", m.selectedPkg, m.currentTreeNode().PkgName, m.focusArea, m.optCursor)
			}
		})
	}
}

func TestNavigationAcrossConditionalOptions(t *testing.T) {
	opts := map[string]map[string]*api.Option{"app": {
		"a":       mkOpt("a", api.OptionBool, false).SetShowIf(func(c *api.ConfigContext) bool { return c.Bool("toggle") }),
		"toggle":  mkOpt("toggle", api.OptionBool, false),
		"verbose": mkOpt("verbose", api.OptionBool, false).SetAdvanced(true),
	}}
	m := testModel(mkSources("app"), nil, opts, nil, "/w", "", nil, nil, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 25})
	m.jumpToMatch("app", "toggle")
	m.focusArea = 1
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.selectedOptionName() != "toggle" {
		t.Fatalf("selection changed: %s", m.selectedOptionName())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m.setValue("toggle", false)
	if m.selectedOptionName() != "toggle" {
		t.Error("no fallback after conditional row disappeared")
	}
	m.Update(keyRunes("/"))
	m.Update(keyRunes("verbose"))
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.showAdvanced || m.selectedOptionName() != "verbose" {
		t.Fatal("advanced search did not reveal match")
	}
}

func TestScopeRestoresNavigation(t *testing.T) {
	m, _ := buildMultiUnitTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(keyRunes("1"))
	m.Update(keyRunes("a"))
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	before := m.View()
	m.Update(keyRunes("2"))
	if m.showAdvanced || m.focusArea != 0 {
		t.Error("scope inherited navigation")
	}
	m.Update(keyRunes("1"))
	if m.View() != before {
		t.Error("scope failed to restore original position")
	}
}
