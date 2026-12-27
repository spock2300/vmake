package tui

import (
	"fmt"
	"os"
	"path/filepath"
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

func TestRenderedUnitSelectionSavesOnlyClickedScope(t *testing.T) {
	for _, mouse := range []bool{true, false} {
		t.Run(fmt.Sprint(mouse), func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "configs")
			if err := os.Mkdir(dir, 0755); err != nil {
				t.Fatal(err)
			}
			var units []string
			for i := 1; i <= 12; i++ {
				units = append(units, fmt.Sprintf(`"processor_controller_%02d":{"roots":["//"]}`, i))
			}
			if err := os.WriteFile(filepath.Join(dir, "default.json"), []byte(`{"units":{`+strings.Join(units, ",")+`}}`), 0644); err != nil {
				t.Fatal(err)
			}
			r, _, err := config.LoadResolvedProjectWithOverride(root, "")
			if err != nil {
				t.Fatal(err)
			}
			spec := config.SessionSpec{
				Resolved:  r,
				BaseLeaf:  r.Leaf,
				MultiUnit: true,
				Catalog:   &config.Catalog{GlobalOptions: map[string]*api.Option{"enabled": mkOpt("enabled", api.OptionBool, false)}},
			}
			for _, unit := range r.Units {
				spec.Scopes = append(spec.Scopes, config.ScopeSpec{Name: unit.Name, LeafConfig: unit.Leaf, Inherited: unit.Inherited})
			}
			m := NewModel(Input{
				Session: config.NewSession(spec),
				WorkDir: root,
				Save: func(res *ConfigResult) error {
					_, err := res.Commit(config.PublishFile)
					return err
				},
			})
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			m.Update(keyRunes("u"))
			m.Update(tea.KeyMsg{Type: tea.KeyEnd})
			m.Update(tea.KeyMsg{Type: tea.KeyUp})
			m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			if m.ActiveScopeName() != "processor_controller_11" {
				t.Fatal(m.View())
			}
			if mouse {
				x, y := mouseTestPosition(t, m.View(), "enabled")
				m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			} else {
				m.Update(tea.KeyMsg{Type: tea.KeyTab})
				m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			}
			m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
			m.Update(tea.WindowSizeMsg{Width: 40, Height: 6})
			m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			if !m.confirmQuit || m.saved {
				t.Fatal("hidden confirmation")
			}
			m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
			m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			if !m.saved {
				t.Fatal(m.View())
			}
			next, _, err := config.LoadResolvedProjectWithOverride(root, "")
			if err != nil {
				t.Fatal(err)
			}
			for _, u := range next.Units {
				got := u.Config.Global != nil && u.Config.Global.Options["enabled"] == true
				if got != (u.Name == "processor_controller_11") {
					t.Errorf("unit %s got %v", u.Name, got)
				}
			}
		})
	}
}

func TestActiveScopeAlwaysVisible(t *testing.T) {
	spec := config.SessionSpec{
		MultiUnit: true,
		Catalog: &config.Catalog{
			GlobalOptions: map[string]*api.Option{"enabled": mkOpt("enabled", api.OptionBool, false)},
			ConfigFile:    strings.Repeat("目录/", 30) + "board.json",
		},
	}
	for i := 1; i <= 12; i++ {
		spec.Scopes = append(spec.Scopes, config.ScopeSpec{Name: fmt.Sprintf("control_processor_%02d", i)})
	}
	for _, lang := range []language{languageEnglish, languageChinese} {
		for _, size := range [][2]int{{50, 8}, {60, 8}, {80, 24}, {100, 30}, {120, 32}, {160, 45}} {
			m := NewModel(Input{Session: config.NewSession(spec), WorkDir: strings.Repeat("工作目录/", 60)})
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
