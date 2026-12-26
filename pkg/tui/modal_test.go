package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func modalMouseClick(x, y int) tea.MouseMsg {
	return tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress}
}

func modalKConfigModel(t *testing.T) *Model {
	t.Helper()
	m := kconfigTestModel(t, kconfigTestEntry(t), &config.ConfigFile{Entries: map[string]*config.EntryConfig{
		"linux": {KConfig: "CONFIG_NET=y\n"},
	}})
	m.language = languageEnglish
	m.width, m.height = 100, 30
	if !m.openKConfig("linux") {
		t.Fatal("openKConfig = false")
	}
	return &m
}

func modalEditingModel(t *testing.T) *Model {
	t.Helper()
	m := newLanguageTestModel()
	m.language = languageEnglish
	m.focusArea = 1
	m.selectedPkg = "app"
	m.buildOptionItems()
	for i, item := range m.visibleOptions() {
		if item.Name == "name" {
			m.optCursor = i
			break
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.editing {
		t.Fatal("setup did not enter edit mode")
	}
	return &m
}

func modalGuideJobModel(t *testing.T) *Model {
	t.Helper()
	m := newLanguageTestModel()
	m.language = languageEnglish
	m.guide.enabled = true
	ctx, cancel := context.WithCancel(context.Background())
	m.guide.job = &guideJob{ctx: ctx, cancel: cancel, title: "Analyzing…"}
	t.Cleanup(m.stopGuideJob)
	return &m
}

func modalReadOnlyModel() *Model {
	m := NewModel(Input{
		WorkDir: "/w",
		Session: config.NewSession(config.SessionSpec{
			Catalog: &config.Catalog{
				Packages: mkSources("//app"),
				Options:  map[string]map[string]*api.Option{"//app": {"enabled": mkOpt("enabled", api.OptionBool, false)}},
			},
			Scopes: []config.ScopeSpec{{
				Name:           config.DefaultUnitName,
				Install:        true,
				DisabledReason: "broken configuration",
			}},
		}),
	})
	m.language = languageEnglish
	m.width, m.height = 100, 30
	m.selectedPkg = "//app"
	m.buildOptionItems()
	return &m
}

type modalRouteCase struct {
	name       string
	setup      func(t *testing.T) *Model
	want       modalKind
	viewText   string
	key        tea.KeyMsg
	checkKey   func(t *testing.T, m *Model, cmd tea.Cmd)
	mouse      tea.MouseMsg
	checkMouse func(t *testing.T, m *Model, cmd tea.Cmd)
}

func TestModalRoutingMatrix(t *testing.T) {
	cases := []modalRouteCase{
		{
			name:     "kconfig",
			setup:    modalKConfigModel,
			want:     modalKConfig,
			viewText: "Kconfig",
			key:      keyRunes("q"),
			checkKey: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.kconfig != nil || m.saved || m.sess().HasChanges() {
					t.Fatalf("kconfig q: cmd=%v kconfig=%v saved=%v changes=%v", cmd != nil, m.kconfig != nil, m.saved, m.sess().HasChanges())
				}
			},
			mouse: modalMouseClick(50, 15),
			checkMouse: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.kconfig == nil || m.saved {
					t.Fatalf("kconfig mouse: cmd=%v kconfig=%v saved=%v", cmd != nil, m.kconfig != nil, m.saved)
				}
			},
		},
		{
			name: "confirmQuit",
			setup: func(t *testing.T) *Model {
				m := newLanguageTestModel()
				m.language = languageEnglish
				m.setValue("enabled", true)
				m.confirmQuit = true
				m.confirmBtn = 0
				return &m
			},
			want:     modalConfirmQuit,
			viewText: "Unsaved Changes",
			key:      tea.KeyMsg{Type: tea.KeyEsc},
			checkKey: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.confirmQuit || !m.sess().HasChanges() || m.saved {
					t.Fatalf("confirm esc: cmd=%v confirm=%v changes=%v saved=%v", cmd != nil, m.confirmQuit, m.sess().HasChanges(), m.saved)
				}
			},
			mouse: modalMouseClick(0, 0),
			checkMouse: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.confirmQuit || !m.sess().HasChanges() || m.saved {
					t.Fatalf("confirm outside click: cmd=%v confirm=%v changes=%v saved=%v", cmd != nil, m.confirmQuit, m.sess().HasChanges(), m.saved)
				}
			},
		},
		{
			name: "overlayFailure",
			setup: func(t *testing.T) *Model {
				m := newLanguageTestModel()
				m.language = languageEnglish
				m.showFailure(&config.ConfigConflict{Path: "base.json"})
				return &m
			},
			want:     modalOverlayFailure,
			viewText: "Esc back · l reload · q quit without saving",
			key:      keyRunes("l"),
			checkKey: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || !m.confirmReload || m.overlay != overlayFailure {
					t.Fatalf("failure l: cmd=%v reload=%v overlay=%d", cmd != nil, m.confirmReload, m.overlay)
				}
			},
			mouse: modalMouseClick(0, 0),
			checkMouse: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.overlay != overlayNone || m.saved {
					t.Fatalf("failure outside click: cmd=%v overlay=%d saved=%v", cmd != nil, m.overlay, m.saved)
				}
			},
		},
		{
			name: "overlayHelp",
			setup: func(t *testing.T) *Model {
				m := newLanguageTestModel()
				m.language = languageEnglish
				m.Update(tea.KeyMsg{Type: tea.KeyF1})
				return &m
			},
			want:     modalOverlayHelp,
			viewText: "Tab switch panel",
			key:      tea.KeyMsg{Type: tea.KeyEsc},
			checkKey: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.overlay != overlayNone {
					t.Fatalf("help esc: cmd=%v overlay=%d", cmd != nil, m.overlay)
				}
			},
			mouse: modalMouseClick(0, 0),
			checkMouse: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.overlay != overlayNone {
					t.Fatalf("help outside click: cmd=%v overlay=%d", cmd != nil, m.overlay)
				}
			},
		},
		{
			name:     "editing",
			setup:    modalEditingModel,
			want:     modalEditing,
			viewText: "▎",
			key:      keyRunes("q"),
			checkKey: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || !m.editing || !strings.HasSuffix(m.editInput, "q") || m.confirmQuit || m.saved {
					t.Fatalf("editing q: cmd=%v editing=%v input=%q confirm=%v saved=%v", cmd != nil, m.editing, m.editInput, m.confirmQuit, m.saved)
				}
			},
			mouse: modalMouseClick(0, 29),
			checkMouse: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.editing || m.saved {
					t.Fatalf("editing outside click: cmd=%v editing=%v saved=%v", cmd != nil, m.editing, m.saved)
				}
			},
		},
		{
			name: "descEditing",
			setup: func(t *testing.T) *Model {
				m := newLanguageTestModel()
				m.language = languageEnglish
				m.startDescriptionEdit()
				return &m
			},
			want:     modalDescEditing,
			viewText: "▎",
			key:      keyRunes("q"),
			checkKey: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || !m.descEditing || !strings.HasSuffix(m.descInput, "q") || m.confirmQuit || m.saved {
					t.Fatalf("description q: cmd=%v editing=%v input=%q confirm=%v saved=%v", cmd != nil, m.descEditing, m.descInput, m.confirmQuit, m.saved)
				}
			},
			mouse: modalMouseClick(0, 29),
			checkMouse: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.descEditing || m.saved {
					t.Fatalf("description outside click: cmd=%v editing=%v saved=%v", cmd != nil, m.descEditing, m.saved)
				}
			},
		},
		{
			name: "filterActive",
			setup: func(t *testing.T) *Model {
				m := newLanguageTestModel()
				m.language = languageEnglish
				m.Update(keyRunes("/"))
				if !m.filterActive {
					t.Fatal("setup did not enter filter input")
				}
				return &m
			},
			want:     modalFilterActive,
			viewText: "/▎",
			key:      keyRunes("q"),
			checkKey: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || !m.filterActive || m.filterInput != "q" || m.saved || m.confirmQuit {
					t.Fatalf("filter input q: cmd=%v active=%v input=%q saved=%v confirm=%v", cmd != nil, m.filterActive, m.filterInput, m.saved, m.confirmQuit)
				}
			},
			mouse: modalMouseClick(2, 5),
			checkMouse: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || !m.filterActive || m.filterInput != "" || m.saved {
					t.Fatalf("filter input mouse: cmd=%v active=%v input=%q saved=%v", cmd != nil, m.filterActive, m.filterInput, m.saved)
				}
			},
		},
		{
			name: "filterInput",
			setup: func(t *testing.T) *Model {
				m := newLanguageTestModel()
				m.language = languageEnglish
				m.filterInput = "app"
				m.rebuildFlat()
				return &m
			},
			want:     modalFilterInput,
			viewText: "app",
			key:      keyRunes("q"),
			checkKey: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.filterInput != "app" || m.filterActive || m.saved || m.confirmQuit {
					t.Fatalf("applied filter q: cmd=%v input=%q active=%v saved=%v confirm=%v", cmd != nil, m.filterInput, m.filterActive, m.saved, m.confirmQuit)
				}
			},
			mouse: func() tea.MouseMsg {
				return modalMouseClick(2, 0)
			}(),
			checkMouse: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.filterInput != "app" || m.selectedPkg != "app" {
					t.Fatalf("applied filter mouse: cmd=%v input=%q selected=%q", cmd != nil, m.filterInput, m.selectedPkg)
				}
			},
		},
		{
			name: "runningMenuconfig",
			setup: func(t *testing.T) *Model {
				m := newLanguageTestModel()
				m.language = languageEnglish
				m.runningMenuconfig = true
				return &m
			},
			want:     modalRunningMenuconfig,
			viewText: "Packages",
			key:      keyRunes("q"),
			checkKey: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || !m.runningMenuconfig || m.saved || m.confirmQuit || m.sess().HasChanges() {
					t.Fatalf("running menuconfig q: cmd=%v running=%v saved=%v confirm=%v changes=%v", cmd != nil, m.runningMenuconfig, m.saved, m.confirmQuit, m.sess().HasChanges())
				}
			},
			mouse: modalMouseClick(2, 5),
			checkMouse: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || !m.runningMenuconfig || m.saved || m.sess().HasChanges() {
					t.Fatalf("running menuconfig mouse: cmd=%v running=%v saved=%v changes=%v", cmd != nil, m.runningMenuconfig, m.saved, m.sess().HasChanges())
				}
			},
		},
		{
			name:     "guideJob",
			setup:    modalGuideJobModel,
			want:     modalGuide,
			viewText: "Analyzing…",
			key:      tea.KeyMsg{Type: tea.KeyEsc},
			checkKey: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.guide.job == nil || m.guide.job.ctx.Err() == nil {
					t.Fatalf("guide esc: cmd=%v job=%v", cmd != nil, m.guide.job != nil)
				}
			},
			mouse: modalMouseClick(0, 0),
			checkMouse: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.guide.job == nil || m.guide.job.ctx.Err() != nil {
					t.Fatalf("guide mouse: cmd=%v job=%v", cmd != nil, m.guide.job != nil)
				}
			},
		},
		{
			name: "readOnly",
			setup: func(t *testing.T) *Model {
				return modalReadOnlyModel()
			},
			want:     modalReadOnly,
			viewText: "Read-only",
			key:      keyRunes("q"),
			checkKey: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd == nil {
					t.Fatal("read-only q did not quit")
				}
				if _, ok := cmd().(tea.QuitMsg); !ok || m.saved || m.confirmQuit {
					t.Fatalf("read-only q: cmd=%v saved=%v confirm=%v", cmd, m.saved, m.confirmQuit)
				}
			},
			mouse: modalMouseClick(2, 5),
			checkMouse: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.saved || m.sess().HasChanges() {
					t.Fatalf("read-only mouse: cmd=%v saved=%v changes=%v", cmd != nil, m.saved, m.sess().HasChanges())
				}
			},
		},
		{
			name: "tooSmall",
			setup: func(t *testing.T) *Model {
				m := newLanguageTestModel()
				m.language = languageEnglish
				m.width, m.height = 40, 5
				return &m
			},
			want:     modalTooSmall,
			viewText: "Terminal too small",
			key:      keyRunes("q"),
			checkKey: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.saved || m.confirmQuit || m.sess().HasChanges() {
					t.Fatalf("too small q: cmd=%v saved=%v confirm=%v changes=%v", cmd != nil, m.saved, m.confirmQuit, m.sess().HasChanges())
				}
			},
			mouse: modalMouseClick(2, 2),
			checkMouse: func(t *testing.T, m *Model, cmd tea.Cmd) {
				if cmd != nil || m.saved || m.sess().HasChanges() {
					t.Fatalf("too small mouse: cmd=%v saved=%v changes=%v", cmd != nil, m.saved, m.sess().HasChanges())
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.setup(t)
			if got := m.modalKind(); got != tc.want {
				t.Fatalf("modalKind = %v, want %v", got, tc.want)
			}
			view := stripAnsi(m.View())
			if !strings.Contains(view, tc.viewText) {
				t.Fatalf("view missing %q:\n%s", tc.viewText, view)
			}

			km := tc.setup(t)
			updated, cmd := km.Update(tc.key)
			got := updated.(*Model)
			tc.checkKey(t, got, cmd)

			mm := tc.setup(t)
			updated, cmd = mm.Update(tc.mouse)
			got = updated.(*Model)
			tc.checkMouse(t, got, cmd)

			rm := tc.setup(t)
			origW, origH := rm.width, rm.height
			rm.Update(tea.WindowSizeMsg{Width: 40, Height: 5})
			if tc.want != modalTooSmall {
				if !rm.layout().tooSmall || !strings.Contains(stripAnsi(rm.View()), "Terminal too small") {
					t.Fatalf("small resize did not hide modal:\n%s", stripAnsi(rm.View()))
				}
				rm.Update(tea.WindowSizeMsg{Width: origW, Height: origH})
				if got := rm.modalKind(); got != tc.want {
					t.Fatalf("resize restore modalKind = %v, want %v", got, tc.want)
				}
			} else {
				rm.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
				if got := rm.modalKind(); got != modalNormal {
					t.Fatalf("resized normal modalKind = %v, want modalNormal", got)
				}
			}
		})
	}
}

func TestDescriptionEditHiddenModalPausesInput(t *testing.T) {
	m := newLanguageTestModel()
	m.language = languageEnglish
	m.startDescriptionEdit()
	before := m.descInput
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 8})
	if got := m.modalKind(); got != modalDescEditing {
		t.Fatalf("modalKind = %v, want modalDescEditing", got)
	}
	if !m.inputRestricted() || !m.layout().tooSmall {
		t.Fatal("hidden description modal did not restrict input")
	}
	m.Update(keyRunes("q"))
	if !m.descEditing || m.descInput != before || m.saved {
		t.Fatalf("hidden description edit modified: editing=%v input=%q before=%q", m.descEditing, m.descInput, before)
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(keyRunes("q"))
	if !m.descEditing || m.descInput != before+"q" {
		t.Fatalf("restored description edit: editing=%v input=%q", m.descEditing, m.descInput)
	}
}

func TestSaveCancelTransitionOutcomes(t *testing.T) {
	t.Run("clean cancel quits", func(t *testing.T) {
		m := newLanguageTestModel()
		if got := m.cancelEdit(); got != saveCancelled {
			t.Fatalf("cancelEdit = %v, want saveCancelled", got)
		}
		if m.saved || m.confirmQuit {
			t.Fatalf("clean cancel state: saved=%v confirm=%v", m.saved, m.confirmQuit)
		}
		m = newLanguageTestModel()
		_, cmd := m.requestCancel()
		if cmd == nil {
			t.Fatal("clean requestCancel did not quit")
		}
		if _, ok := cmd().(tea.QuitMsg); !ok || m.saved {
			t.Fatalf("clean requestCancel: cmd=%v saved=%v", cmd, m.saved)
		}
	})

	t.Run("dirty cancel prompts and confirm buttons", func(t *testing.T) {
		m := newLanguageTestModel()
		m.setValue("enabled", true)
		if got := m.cancelEdit(); got != saveKeep {
			t.Fatalf("cancelEdit = %v, want saveKeep", got)
		}
		if !m.confirmQuit || m.confirmBtn != 0 {
			t.Fatalf("dirty cancel state: confirm=%v btn=%d", m.confirmQuit, m.confirmBtn)
		}
		if _, cmd := m.confirmAction("tab"); cmd != nil || m.confirmBtn != 1 {
			t.Fatalf("confirm tab: cmd=%v btn=%d", cmd != nil, m.confirmBtn)
		}
		if _, cmd := m.confirmAction("esc"); cmd != nil || m.confirmQuit {
			t.Fatalf("confirm esc: cmd=%v confirm=%v", cmd != nil, m.confirmQuit)
		}
		m.confirmQuit = true
		m.confirmBtn = 1
		_, cmd := m.confirmAction("enter")
		if cmd == nil {
			t.Fatal("discard confirm did not quit")
		}
		if _, ok := cmd().(tea.QuitMsg); !ok || m.saved || !m.sess().HasChanges() {
			t.Fatalf("discard confirm: cmd=%v saved=%v changes=%v", cmd, m.saved, m.sess().HasChanges())
		}
	})

	t.Run("confirm save uses save outcome", func(t *testing.T) {
		m := newLanguageTestModel()
		m.setValue("enabled", true)
		calls := 0
		m.save = func(result *ConfigResult) error {
			calls++
			return nil
		}
		m.confirmQuit = true
		m.confirmBtn = 0
		_, cmd := m.confirmAction("y")
		if cmd == nil {
			t.Fatal("confirm save did not quit")
		}
		if _, ok := cmd().(tea.QuitMsg); !ok || !m.saved || m.confirmQuit || calls != 1 {
			t.Fatalf("confirm save: cmd=%v saved=%v confirm=%v calls=%d", cmd, m.saved, m.confirmQuit, calls)
		}
	})

	t.Run("save failure outcome opens failure overlay", func(t *testing.T) {
		m := newLanguageTestModel()
		m.setValue("enabled", true)
		m.save = func(*ConfigResult) error { return errors.New("boom") }
		outcome, err := m.saveDraft()
		if outcome != saveFailed || err == nil || err.Error() != "boom" || m.saved {
			t.Fatalf("saveDraft = (%v, %v) saved=%v", outcome, err, m.saved)
		}
		if _, cmd := m.requestSave(); cmd != nil {
			t.Fatal("failed requestSave should not quit")
		}
		if m.overlay != overlayFailure || m.saveError == nil || m.saved || !m.sess().HasChanges() {
			t.Fatalf("failure state: overlay=%d err=%v saved=%v changes=%v", m.overlay, m.saveError, m.saved, m.sess().HasChanges())
		}
	})

	t.Run("read-only save stays", func(t *testing.T) {
		m := modalReadOnlyModel()
		outcome, err := m.saveDraft()
		if outcome != saveKeep || err != nil || m.saved {
			t.Fatalf("saveDraft read-only = (%v, %v) saved=%v", outcome, err, m.saved)
		}
		if _, cmd := m.requestSave(); cmd != nil || m.saved || m.overlay != overlayNone {
			t.Fatalf("read-only requestSave: cmd=%v saved=%v overlay=%d", cmd != nil, m.saved, m.overlay)
		}
	})
}

func conflictTestModel(t *testing.T, reload func() (Input, error)) *Model {
	t.Helper()
	m := newLanguageTestModel()
	m.language = languageEnglish
	m.setValue("enabled", true)
	m.save = func(*ConfigResult) error { return &config.ConfigConflict{Path: "base.json"} }
	m.reload = reload
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if m.modalKind() != modalOverlayFailure {
		t.Fatalf("conflict save modalKind = %v, want modalOverlayFailure", m.modalKind())
	}
	return &m
}

func TestSaveConflictTransitions(t *testing.T) {
	t.Run("reload requires l then y and replaces draft", func(t *testing.T) {
		calls := 0
		m := conflictTestModel(t, func() (Input, error) {
			calls++
			return Input{Session: config.NewSession(config.SessionSpec{Catalog: &config.Catalog{ConfigFile: "fresh.json"}})}, nil
		})
		old := m.sess()
		m.Update(keyRunes("y"))
		if calls != 0 || m.overlay != overlayFailure || m.confirmReload {
			t.Fatalf("unconfirmed y: calls=%d overlay=%d reload=%v", calls, m.overlay, m.confirmReload)
		}
		m.Update(keyRunes("l"))
		if !m.confirmReload || !strings.Contains(stripAnsi(m.View()), "Discard draft and reload?") {
			t.Fatalf("l did not arm reload:\n%s", stripAnsi(m.View()))
		}
		m.Update(keyRunes("y"))
		if calls != 1 || m.sess() == old || m.catalog().ConfigFile != "fresh.json" || m.width != 100 || m.height != 30 || m.language != languageEnglish {
			t.Fatalf("reload result: calls=%d sameSession=%v config=%q size=%dx%d lang=%d", calls, m.sess() == old, m.catalog().ConfigFile, m.width, m.height, m.language)
		}
	})

	t.Run("reload failure keeps draft and reports both errors", func(t *testing.T) {
		calls := 0
		m := conflictTestModel(t, func() (Input, error) {
			calls++
			return Input{}, errors.New("invalid config")
		})
		old := m.sess()
		m.Update(keyRunes("l"))
		m.Update(keyRunes("y"))
		view := stripAnsi(m.View())
		if calls != 1 || m.sess() != old || m.overlay != overlayFailure || m.confirmReload || m.saved || !old.HasChanges() {
			t.Fatalf("failed reload state: calls=%d same=%v overlay=%d reload=%v saved=%v changes=%v", calls, m.sess() == old, m.overlay, m.confirmReload, m.saved, old.HasChanges())
		}
		if !strings.Contains(view, "base.json") || !strings.Contains(view, "invalid config") {
			t.Fatalf("reload failure missing errors:\n%s", view)
		}
	})

	t.Run("escape closes failure preserving draft", func(t *testing.T) {
		m := conflictTestModel(t, nil)
		old := m.sess()
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if m.overlay != overlayNone || m.sess() != old || !old.HasChanges() || m.saved {
			t.Fatalf("escape state: overlay=%d same=%v changes=%v saved=%v", m.overlay, m.sess() == old, old.HasChanges(), m.saved)
		}
	})

	t.Run("ctrl+d switches to changes overlay", func(t *testing.T) {
		m := conflictTestModel(t, nil)
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
		if m.modalKind() != modalOverlayChanges || !strings.Contains(stripAnsi(m.View()), "enabled") {
			t.Fatalf("ctrl+d modalKind=%v view:\n%s", m.modalKind(), stripAnsi(m.View()))
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if m.overlay != overlayNone || !m.sess().HasChanges() {
			t.Fatalf("changes esc: overlay=%d changes=%v", m.overlay, m.sess().HasChanges())
		}
	})

	t.Run("q quits without saving", func(t *testing.T) {
		m := conflictTestModel(t, nil)
		_, cmd := m.Update(keyRunes("q"))
		if cmd == nil {
			t.Fatal("conflict q did not quit")
		}
		if _, ok := cmd().(tea.QuitMsg); !ok || m.saved || !m.sess().HasChanges() {
			t.Fatalf("conflict q: cmd=%v saved=%v changes=%v", cmd, m.saved, m.sess().HasChanges())
		}
	})

	t.Run("non-conflict failure ignores conflict keys", func(t *testing.T) {
		m := newLanguageTestModel()
		m.language = languageEnglish
		m.setValue("enabled", true)
		m.save = func(*ConfigResult) error { return errors.New("disk full") }
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
		for _, key := range []string{"l", "q", "y"} {
			_, cmd := m.Update(keyRunes(key))
			if cmd != nil || m.overlay != overlayFailure || m.saved || !m.sess().HasChanges() {
				t.Fatalf("non-conflict %s: cmd=%v overlay=%d saved=%v changes=%v", key, cmd != nil, m.overlay, m.saved, m.sess().HasChanges())
			}
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if m.overlay != overlayNone || !m.sess().HasChanges() || m.saved {
			t.Fatalf("non-conflict esc: overlay=%d changes=%v saved=%v", m.overlay, m.sess().HasChanges(), m.saved)
		}
	})
}

func TestDirtyMultiUnitCancelConfirm(t *testing.T) {
	m, _ := buildMultiUnitTestModel(t)
	m.SwitchScope(1)
	m.ed().Set("", api.OptimizationOptionName, "s")
	if !m.sess().HasChanges() || m.MultiUnitScopeCount() < 2 {
		t.Fatal("setup did not create dirty multi-unit state")
	}
	_, cmd := m.Update(keyRunes("q"))
	if cmd != nil || !m.confirmQuit || m.confirmBtn != 0 || m.modalKind() != modalConfirmQuit {
		t.Fatalf("dirty multi-unit q: cmd=%v confirm=%v btn=%d kind=%v", cmd != nil, m.confirmQuit, m.confirmBtn, m.modalKind())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.confirmQuit || !m.sess().HasChanges() || m.saved {
		t.Fatalf("esc confirm: confirm=%v changes=%v saved=%v", m.confirmQuit, m.sess().HasChanges(), m.saved)
	}
	m.Update(keyRunes("q"))
	m.Update(tea.KeyMsg{Type: tea.KeyRight})
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("multi-unit discard did not quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok || m.saved || !m.sess().HasChanges() {
		t.Fatalf("multi-unit discard: cmd=%v saved=%v changes=%v", cmd, m.saved, m.sess().HasChanges())
	}
}

func TestModalFilterInputMouseSelectsResult(t *testing.T) {
	m := testModel(mkSources("app", "other"), map[string][]string{},
		map[string]map[string]*api.Option{"app": {}, "other": {}},
		map[string]map[string]any{}, "/w", "", nil, nil, nil)
	m.language = languageEnglish
	m.width, m.height = 100, 30
	m.selectedPkg = "app"
	m.filterInput = "other"
	m.rebuildFlat()
	var target panelRowTarget
	found := false
	for _, row := range m.layout().treeRows {
		if m.flat[row.index].PkgName == "other" {
			target = row
			found = true
			break
		}
	}
	if !found {
		t.Fatal("filtered tree row for other missing")
	}
	_, cmd := m.Update(modalMouseClick(2, target.y))
	if cmd != nil || m.filterInput != "" || m.selectedPkg != "other" || m.modalKind() != modalNormal {
		t.Fatalf("filter mouse select: cmd=%v filter=%q selected=%q kind=%v", cmd != nil, m.filterInput, m.selectedPkg, m.modalKind())
	}
}
