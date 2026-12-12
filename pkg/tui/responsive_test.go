package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func TestRestrictedFrameCannotEditOrConfirm(t *testing.T) {
	m := compactLayoutModel()
	m.Update(tea.WindowSizeMsg{Width: 49, Height: 15})
	for _, key := range []tea.KeyType{tea.KeySpace, tea.KeyCtrlC, tea.KeyEnter, tea.KeyCtrlS} {
		m.Update(tea.KeyMsg{Type: key})
	}
	if m.saved || m.sess().HasChanges() || m.confirmQuit {
		t.Fatalf("invisible action: saved %v count %d confirm %v", m.saved, m.modifiedCount(), m.confirmQuit)
	}
}

func TestActiveScopeAlwaysVisible(t *testing.T) {
	wb := &config.Workbench{MultiUnit: true, GlobalOptions: map[string]*api.Option{"enabled": mkOpt("enabled", api.OptionBool, false)}, ConfigFile: strings.Repeat("目录/", 30) + "board.json"}
	for i := 1; i <= 12; i++ {
		wb.Scopes = append(wb.Scopes, config.WorkbenchScope{Name: fmt.Sprintf("control_processor_%02d", i)})
	}
	for _, lang := range []language{languageEnglish, languageChinese} {
		for _, size := range [][2]int{{50, 8}, {60, 8}, {80, 24}, {100, 30}, {120, 32}, {160, 45}} {
			m := NewModel(Input{Workbench: wb, WorkDir: strings.Repeat("工作目录/", 60)})
			m.language = lang
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m.Update(keyRunes("6"))
			m.Update(tea.KeyMsg{Type: tea.KeyTab})
			s := m.layout()
			if !strings.Contains(stripAnsi(s.view), "control_processor_06") || !strings.Contains(stripAnsi(s.view), "enabled") || lipgloss.Width(s.view) > m.width || lipgloss.Height(s.view) > m.height {
				t.Errorf("%v active scope or option clipped:\n%s", size, stripAnsi(s.view))
				continue
			}
			for _, tab := range s.scopeTabs {
				if tab.rect.x+tab.rect.width > m.width || tab.rect.y >= s.headerH {
					t.Fatal(tab)
				}
			}
			m.Update(keyRunes("u"))
			m.Update(tea.KeyMsg{Type: tea.KeyEnd})
			m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			if m.ed().Name() != "control_processor_12" {
				t.Error("unit list inaccessible")
			}
		}
	}
}
