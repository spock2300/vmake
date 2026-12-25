package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/config"
)

func TestSaveFailureRetainsDraft(t *testing.T) {
	m := compactLayoutModel()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 25})
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	calls := 0
	m.save = func(result *ConfigResult) error {
		calls++
		if calls == 1 {
			return errors.New("disk full")
		}
		_, err := result.Commit(nil)
		return err
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if cmd != nil || m.saved || calls != 1 || !m.sess().HasChanges() || !strings.Contains(m.View(), "disk full") {
		t.Fatal("save failure exited or lost draft")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || !m.saved || calls != 2 || m.sess().HasChanges() {
		t.Fatal("confirmation did not retry")
	}
}

func TestSaveConflictRequiresConfirmedReload(t *testing.T) {
	m := compactLayoutModel()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 25})
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	old := m.sess()
	calls := 0
	m.save = func(*ConfigResult) error { return &config.ConfigConflict{Path: "base.json"} }
	m.reload = func() (Input, error) {
		calls++
		if calls == 1 {
			return Input{}, errors.New("invalid config")
		}
		return Input{Session: config.NewSession(config.SessionSpec{Catalog: &config.Catalog{ConfigFile: "fresh.json"}})}, nil
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m.Update(keyRunes("l"))
	if calls != 0 || !strings.Contains(m.View(), "base.json") {
		t.Fatal("reload was not confirmed")
	}
	m.Update(keyRunes("y"))
	if calls != 1 || m.sess() != old || !old.HasChanges() || !strings.Contains(m.View(), "invalid config") {
		t.Fatal("failed reload lost draft")
	}
	m.Update(keyRunes("l"))
	m.Update(keyRunes("y"))
	if calls != 2 || m.catalog().ConfigFile != "fresh.json" || m.sess() == old {
		t.Fatal("did not reload")
	}
}

func TestDiffJumpsToOriginalScope(t *testing.T) {
	m, _ := buildMultiUnitTestModel(t)
	m.SwitchScope(1)
	m.ed().Set("", "optimization", "3")
	m.SwitchScope(0)
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	if !strings.Contains(m.View(), "optimization") {
		t.Fatal(m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.sess().ActiveIndex() != 1 || m.selectedOptionName() != "optimization" || m.focusArea != 1 {
		t.Fatal("diff did not locate option")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyF1})
	if !strings.Contains(m.View(), "Ctrl+D") {
		t.Fatal("no help")
	}
}
