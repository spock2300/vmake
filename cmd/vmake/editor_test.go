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

func TestSingleUnitCheckRejectsSharedKconfigConflict(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	const script = `package main
 import "github.com/spock2300/vmake/pkg/api"
 func Main(p *api.Package){p.OnConfig(func(c *api.ConfigContext){c.KConfig("cfg").SetSrcDir("../shared")})}`
	writeCLIFiles(t, root, map[string]string{"vmake.json": `{"roots":["//left","//right"]}`, "left/build.go": script, "right/build.go": script, "configs/default.json": `{"entries":{"//left":{"kconfig":"left"},"//right":{"kconfig":"right"}}}`})
	for _, args := range [][]string{{"config", "check"}, {"inspect"}, {"build"}} {
		out, stderr, code := runCLI(t, root, state, nil, args...)
		if code == 0 || !strings.Contains(out+stderr, "conflicting Kconfig") {
			t.Errorf("%v: %d %s%s", args, code, out, stderr)
		}
	}
}

func TestInterruptedEditorBlocksSourceCleanup(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{"build.go": `package main
import ("os";"github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package){p.OnClean(func(c *api.CleanContext){os.WriteFile("cleaned",[]byte("bad"),0644)})}`, "build/keep": "keep", ".vmake/_kconfig/edit.json": "incomplete"})
	for _, args := range [][]string{{"pkg", "link", "//app", root}, {"rebuild"}, {"distclean", "--purge-sources"}, {"pkg", "clean", "-a", "official/tinyexpr"}, {"clean", "--all"}} {
		out, stderr, code := runCLI(t, root, state, nil, args...)
		if _, err := os.Stat(filepath.Join(root, "cleaned")); !os.IsNotExist(err) {
			t.Fatalf("%s ran OnClean", args)
		}
		if _, err := os.Stat(filepath.Join(root, "build", "keep")); err != nil {
			t.Fatalf("%s deleted output: %v", args, err)
		}
		if code == 0 || !strings.Contains(out+stderr, "unfinished Kconfig edit") {
			t.Errorf("%v: %d %s%s", args, code, out, stderr)
		}
	}
}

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
	input := app.editorInput(ctx, ctx.Workspace().InteractiveSession())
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
