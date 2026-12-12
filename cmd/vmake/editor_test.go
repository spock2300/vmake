package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/tui"
)

func TestEditorReloadAndSaveUnderCommandLock(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	t.Setenv("HOME", state)
	t.Setenv("VMAKE_CACHE", filepath.Join(state, "cache"))
	writeCLIFiles(t, root, map[string]string{"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package){p.OnConfig(func(c *api.ConfigContext){c.Option("flag").SetDefault(false)})}`,
		"configs/default.json": `{"description":"initial"}`})
	app, _, _ := newTestApp(runEnv{VmakeDir: state})
	session := app.currentCommandSession()
	session.exclusive = true
	defer session.close()
	ctx, err := app.openProject(projectOptions{root: root})
	if err != nil {
		t.Fatal(err)
	}
	input := app.editorInput(ctx, ctx.Workspace().Workbench())
	closeProject(ctx)
	m := tui.NewModel(input)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 32})
	key := func(s string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}) }
	edit := func(s string) {
		key("D")
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
		key(s)
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	edit("draft")
	if err := os.WriteFile(ctx.ConfigPath, []byte(`{"description":"external"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS}); cmd != nil || !strings.Contains(m.View(), "changed since opening") {
		t.Fatal(m.View())
	}
	key("l")
	key("y")
	if !strings.Contains(m.View(), "external") {
		t.Fatal(m.View())
	}
	edit("reloaded")
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS}); cmd == nil {
		t.Fatal(m.View())
	}
	saved, _, err := config.LoadProject(root)
	if err != nil || saved.Description != "reloaded" {
		t.Fatal(saved, err)
	}
}
