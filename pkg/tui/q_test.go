package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/config"
)

func TestMainViewQCancelsCleanModel(t *testing.T) {
	for _, focus := range []int{0, 1} {
		m := newLanguageTestModel()
		m.focusArea = focus
		m.selectedPkg = "app"
		m.buildOptionItems()
		updated, cmd := m.Update(keyRunes("q"))
		got := updated.(*Model)
		if cmd == nil {
			t.Fatalf("focus=%d: q on clean main view did not quit", focus)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatalf("focus=%d: q command = %T, want tea.QuitMsg", focus, cmd())
		}
		if got.saved || got.confirmQuit || got.sess().HasChanges() {
			t.Fatalf("focus=%d: q state saved=%v confirm=%v changes=%v", focus, got.saved, got.confirmQuit, got.sess().HasChanges())
		}
	}
}

func TestMainViewQDirtyPromptsAndDiscards(t *testing.T) {
	m := newLanguageTestModel()
	m.focusArea = 1
	m.selectedPkg = "app"
	m.buildOptionItems()
	m.Update(tea.KeyMsg{Type: tea.KeySpace})
	if !m.sess().HasChanges() {
		t.Fatal("setup did not create unsaved changes")
	}
	updated, cmd := m.Update(keyRunes("q"))
	got := updated.(*Model)
	if cmd != nil || !got.confirmQuit || got.confirmBtn != 0 || got.saved {
		t.Fatalf("dirty q: cmd=%v confirm=%v btn=%d saved=%v", cmd != nil, got.confirmQuit, got.confirmBtn, got.saved)
	}
	if !strings.Contains(stripAnsi(got.View()), got.text(textUnsavedChanges)) {
		t.Fatalf("dirty q did not show unsaved confirmation:\n%s", stripAnsi(got.View()))
	}
	updated, cmd = got.Update(tea.KeyMsg{Type: tea.KeyRight})
	got = updated.(*Model)
	if cmd != nil || got.confirmBtn != 1 {
		t.Fatalf("select discard: cmd=%v btn=%d", cmd != nil, got.confirmBtn)
	}
	updated, cmd = got.Update(tea.KeyMsg{Type: tea.KeyEnter})
	got = updated.(*Model)
	if cmd == nil {
		t.Fatal("discard did not quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok || got.saved || !got.sess().HasChanges() {
		t.Fatalf("discard quit: saved=%v changes=%v", got.saved, got.sess().HasChanges())
	}
}

func TestMainViewQStaysLiteralInInputsAndDialogs(t *testing.T) {
	t.Run("search", func(t *testing.T) {
		m := newLanguageTestModel()
		m.focusArea = 0
		m.Update(keyRunes("/"))
		updated, cmd := m.Update(keyRunes("q"))
		got := updated.(*Model)
		if cmd != nil || got.filterInput != "q" || got.confirmQuit || got.saved {
			t.Fatalf("search q: cmd=%v filter=%q confirm=%v saved=%v", cmd != nil, got.filterInput, got.confirmQuit, got.saved)
		}
	})

	t.Run("edit", func(t *testing.T) {
		m := newLanguageTestModel()
		m.selectedPkg = "app"
		m.buildOptionItems()
		m.focusArea = 1
		for i, row := range m.optionRowIndices().visible {
			if row.Name == "name" {
				m.optCursor = i
				break
			}
		}
		m.Update(tea.KeyMsg{Type: tea.KeySpace})
		if !m.editing {
			t.Fatal("setup did not enter edit mode")
		}
		before := m.editInput
		updated, cmd := m.Update(keyRunes("q"))
		got := updated.(*Model)
		if cmd != nil || got.editInput != before+"q" || !got.editing || got.confirmQuit || got.saved {
			t.Fatalf("edit q: cmd=%v input=%q editing=%v confirm=%v", cmd != nil, got.editInput, got.editing, got.confirmQuit)
		}
	})

	t.Run("description", func(t *testing.T) {
		m := newLanguageTestModel()
		m.startDescriptionEdit()
		before := m.descInput
		updated, cmd := m.Update(keyRunes("q"))
		got := updated.(*Model)
		if cmd != nil || got.descInput != before+"q" || !got.descEditing || got.confirmQuit || got.saved {
			t.Fatalf("description q: cmd=%v input=%q editing=%v confirm=%v", cmd != nil, got.descInput, got.descEditing, got.confirmQuit)
		}
	})

	t.Run("overlay", func(t *testing.T) {
		m := newLanguageTestModel()
		m.Update(tea.KeyMsg{Type: tea.KeyF1})
		if m.overlay != overlayHelp {
			t.Fatal("setup did not open help overlay")
		}
		updated, cmd := m.Update(keyRunes("q"))
		got := updated.(*Model)
		if cmd != nil || got.overlay != overlayHelp || got.confirmQuit || got.saved {
			t.Fatalf("overlay q: cmd=%v overlay=%d confirm=%v saved=%v", cmd != nil, got.overlay, got.confirmQuit, got.saved)
		}
	})

	t.Run("failure overlay still quits", func(t *testing.T) {
		m := newLanguageTestModel()
		m.saveError = &config.ConfigConflict{Path: "base.json"}
		m.overlay = overlayFailure
		updated, cmd := m.Update(keyRunes("q"))
		got := updated.(*Model)
		if cmd == nil {
			t.Fatal("failure overlay q did not quit")
		}
		if _, ok := cmd().(tea.QuitMsg); !ok || got.saved {
			t.Fatalf("failure overlay q: cmd=%v saved=%v", cmd, got.saved)
		}
	})
}
