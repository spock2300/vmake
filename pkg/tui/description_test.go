package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func descriptionModelWith(desc string) Model {
	return descriptionModelWithFile(desc, "")
}

func descriptionModelWithFile(desc, cfgFile string) Model {
	opts := map[string]map[string]*api.Option{
		"app": {"debug": mkOpt("debug", api.OptionBool, false)},
	}
	m := NewModel(Input{
		WorkDir: "/w",
		Session: config.NewSession(config.SessionSpec{
			Catalog: &config.Catalog{
				ConfigFile: cfgFile,
				Packages:   mkSources("app"),
				Options:    opts,
			},
			Description: desc,
			Scopes: []config.ScopeSpec{{
				Name:             config.DefaultUnitName,
				Install:          true,
				Values:           map[string]map[string]any{},
				CurrentToolchain: "host",
			}},
		}),
	})
	m.language = languageEnglish
	m.width = 100
	m.height = 20
	m.focusArea = 1
	m.selectedPkg = "app"
	m.buildOptionItems()
	return m
}

func descriptionModel() Model {
	return descriptionModelWith("old")
}

func TestDescriptionDisplayAndEdit(t *testing.T) {
	m := descriptionModel()
	view := stripAnsi(m.View())
	if !strings.Contains(view, "Config Description: old") || m.layout().descRow.height != 1 {
		t.Fatalf("description row missing (rect=%+v):\n%s", m.layout().descRow, view)
	}
	if optView := stripAnsi(m.layout().optionContent); strings.Contains(optView, "Description:") {
		t.Fatalf("config description should live in header, not inside package options:\n%s", optView)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("D")})
	if !m.descEditing {
		t.Fatal("D did not start description editing")
	}
	if view := stripAnsi(m.View()); !strings.Contains(view, "old▎") {
		t.Fatalf("edit field missing:\n%s", view)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" new")})
	if m.descInput != "old new" {
		t.Fatalf("input = %q, want %q", m.descInput, "old new")
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.descEditing || m.sess().Description() != "old new" || !m.sess().HasChanges() || m.modifiedCount() != 1 {
		t.Fatalf("after edit: editing=%t description=%q changes=%t count=%d", m.descEditing, m.sess().Description(), m.sess().HasChanges(), m.modifiedCount())
	}
	if view := stripAnsi(m.View()); !strings.Contains(view, "Config Description: old new") {
		t.Fatalf("edited description not rendered:\n%s", view)
	}
}

func TestDescriptionShowsConfigFileAndEditsFromTreeFocus(t *testing.T) {
	m := descriptionModelWithFile("无线诊断固件", "configs/py32f539/evb/wifi-ble.json")
	m.focusArea = 0
	m.language = languageChinese

	view := stripAnsi(m.View())
	want := "配置说明 [configs/py32f539/evb/wifi-ble.json]: 无线诊断固件"
	if !strings.Contains(view, want) {
		t.Fatalf("expected %q in header:\n%s", want, view)
	}
	if optView := stripAnsi(m.layout().optionContent); strings.Contains(optView, "配置说明") || strings.Contains(optView, "无线诊断固件") {
		t.Fatalf("package options panel must not display config description:\n%s", optView)
	}
	if !strings.Contains(view, "D 编辑说明") {
		t.Fatalf("tree-focus footer should advertise D description shortcut:\n%s", view)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("D")})
	if !m.descEditing {
		t.Fatal("D should start description editing even when package tree is focused")
	}

	if got := m.descriptionLabel(100); got != "配置说明 [configs/py32f539/evb/wifi-ble.json]:" {
		t.Fatalf("wide descriptionLabel = %q", got)
	}
	if got := m.descriptionLabel(50); got != "配置说明 [wifi-ble.json]:" {
		t.Fatalf("medium descriptionLabel = %q", got)
	}
	if got := m.descriptionLabel(30); got != "配置说明:" {
		t.Fatalf("narrow descriptionLabel = %q", got)
	}
}

func TestDescriptionEditCancelAndClear(t *testing.T) {
	m := descriptionModel()
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("D")})
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	m.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	if m.descEditing || m.sess().Description() != "old" || m.sess().HasChanges() {
		t.Fatalf("esc: editing=%t description=%q changes=%t", m.descEditing, m.sess().Description(), m.sess().HasChanges())
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("D")})
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlU})
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.descEditing || m.sess().Description() != "" || !m.sess().HasChanges() || m.modifiedCount() != 1 {
		t.Fatalf("clear: editing=%t description=%q changes=%t count=%d", m.descEditing, m.sess().Description(), m.sess().HasChanges(), m.modifiedCount())
	}
}

func TestDescriptionInputFiltersControlRunes(t *testing.T) {
	m := descriptionModel()
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("D")})
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a\nb\tc")})
	if m.descInput != "oldabc" {
		t.Fatalf("control runes kept: %q", m.descInput)
	}
	long := []rune(strings.Repeat("x", int(config.MaxDescriptionLength)))
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlU})
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: long})
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if got := len([]rune(m.descInput)); got != int(config.MaxDescriptionLength) {
		t.Fatalf("input length = %d, want %d", got, config.MaxDescriptionLength)
	}
}

func TestDescriptionRowHiddenOnTinyLayout(t *testing.T) {
	m := descriptionModel()
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 8})
	if m.layout().tooSmall {
		t.Fatal("60x8 should remain a live compact layout, not tooSmall")
	}
	if m.layout().descRow.height != 0 {
		t.Fatalf("description row height = %d, want 0", m.layout().descRow.height)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("D")})
	if m.descEditing {
		t.Fatal("D must not start description editing when description row is hidden")
	}
}

func TestDescriptionEditPausesWhenResizeHidesRow(t *testing.T) {
	m := descriptionModel()
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("D")})
	if !m.descEditing {
		t.Fatal("D did not start description editing")
	}
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 8})
	before := m.descInput
	m.Update(keyRunes("hidden"))
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.descEditing || m.descInput != before || !m.layout().tooSmall {
		t.Fatal("invisible description was modified")
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(keyRunes("visible"))
	if m.descInput == before {
		t.Fatal("description did not resume")
	}
}

func TestDescriptionRowClickStartsEditing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		width   int
		workDir string
	}{
		{name: "single_line_header", width: 100, workDir: "/w"},
		{name: "wrapped_header", width: 70, workDir: "/home/user/projects/very/deeply/nested/firmware/working/directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := descriptionModel()
			m.width = tc.width
			m.workDir = tc.workDir
			view := m.View()
			x, y := mouseTestPosition(t, view, "Config Description: old")
			m.Update(tea.MouseMsg{X: x + 2, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			if !m.descEditing {
				t.Fatalf("click on rendered description (%d,%d) did not start editing (rect=%+v):\n%s", x+2, y, m.layout().descRow, stripAnsi(view))
			}
		})
	}
}

func TestDescriptionLoadedMultilineIsSanitized(t *testing.T) {
	m := descriptionModelWith("short\nsecond")
	header := stripAnsi(m.renderHeader())
	if !strings.Contains(header, "Config Description: short second") {
		t.Fatalf("multiline description not collapsed for display:\n%s", header)
	}
	if lines := strings.Split(strings.TrimRight(header, "\n"), "\n"); len(lines) != 3 {
		t.Fatalf("header occupied %d lines, want 3 (title + description + border):\n%s", len(lines), header)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("D")})
	if m.descInput != "short second" {
		t.Fatalf("edit seed = %q, want %q", m.descInput, "short second")
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" x")})
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.sess().Description() != "short second x" || !m.sess().HasChanges() {
		t.Fatalf("edit lost: description=%q changes=%t", m.sess().Description(), m.sess().HasChanges())
	}
}

func TestDescriptionNoopEditKeepsLoadedLineBreaks(t *testing.T) {
	m := descriptionModelWith("first\nsecond")
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("D")})
	if m.descInput != "first second" {
		t.Fatalf("edit seed = %q, want %q", m.descInput, "first second")
	}
	// 打开编辑后直接回车（没改内容）：不能把多行原文覆盖成单行。
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if m.sess().Description() != "first\nsecond" || m.sess().HasChanges() {
		t.Fatalf("no-op edit flattened: description=%q changes=%t", m.sess().Description(), m.sess().HasChanges())
	}
}

func TestDescriptionLoadedOverlongIsTruncated(t *testing.T) {
	m := descriptionModelWith(strings.Repeat("x", int(config.MaxDescriptionLength)+50))
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("D")})
	if got := len([]rune(m.descInput)); got != int(config.MaxDescriptionLength) {
		t.Fatalf("edit seed length = %d, want %d", got, config.MaxDescriptionLength)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if got := len([]rune(m.sess().Description())); got != int(config.MaxDescriptionLength) {
		t.Fatalf("saved length = %d, want %d", got, config.MaxDescriptionLength)
	}
}
