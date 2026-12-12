package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/pipeline"
)

func guideInput(t *testing.T) Input {
	t.Helper()
	dir := t.TempDir()
	for path, body := range map[string]string{
		"vmake.json": `{"roots":["//app"]}`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package){
 p.OnConfig(func(c *api.ConfigContext){c.Option("bus").SetDefault(false);c.Option("http").SetDefault(false);c.Option("socket").SetDefault(false)})
 p.AddRequiresIf(api.Enabled("bus"),"//can")
 p.AddRequiresIf(api.Any(api.Enabled("http"),api.Enabled("socket")),"//web")
 p.OnBuild(func(c *api.BuildContext){c.Target("app").SetKind(api.TargetVoid)})
}`,
		"can/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package){p.OnConfig(func(c *api.ConfigContext){c.Option("canopen").SetDefault(false)})}`,
		"web/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package){}`,
		"configs/default.json": `{"version":"1","root":"//app"}`,
	} {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	r, path, err := config.LoadResolvedProjectWithOverride(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	paths := &pipeline.Paths{ProjectDir: dir, DepsDir: filepath.Join(dir, ".vmake_deps"), CacheDir: t.TempDir(), ReposDir: t.TempDir(), LockPath: filepath.Join(dir, ".vmake", "vmake.lock")}
	ws, err := pipeline.LoadWorkspace(t.Context(), pipeline.ResolveParams{WorkDir: dir, ConfigPath: path, Config: r.Units[0].Config, ResolvedConfig: r, Paths: paths}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ctx := ws.RootContext()
	if err := pipeline.ApplyConfigured(ctx); err != nil {
		t.Fatal(err)
	}
	return Input{Workbench: ws.Workbench(), WorkDir: dir, Save: func(result *ConfigResult) error {
		return pipeline.CommitConfig(ctx, result.Session, config.PublishFile)
	}}
}
func guideModel(t *testing.T, in Input) *Model {
	t.Helper()
	m := NewModel(in)
	m.width = 160
	m.height = 45
	m.language = languageEnglish
	if !m.jumpToMatch("//can", "") {
		t.Fatal("missing inactive package")
	}
	return &m
}
func TestGuideNavigate(t *testing.T) {
	m := guideModel(t, guideInput(t))
	view := stripAnsi(m.View())
	if !strings.Contains(view, "//app:bus") || !strings.Contains(view, "Conditions") {
		t.Fatal(view)
	}
	mouseTestClickText(t, m, "//app:bus")
	if m.selectedPkg != "//app" || m.selectedOptionName() != "bus" || m.focusArea != 1 {
		t.Fatal(m.selectedPkg, m.selectedOptionName())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.selectedPkg != "//can" {
		t.Fatal(m.selectedPkg)
	}
	m.Update(keyRunes("v"))
	if !strings.Contains(stripAnsi(m.View()), "canopen") {
		t.Fatal(m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.ed().Get("//can", "canopen") != true || m.isActivePkg("//can") {
		t.Fatal("preconfiguration")
	}
	m.Update(keyRunes("i"))
	for _, size := range [][2]int{{120, 32}, {100, 30}, {80, 24}, {60, 8}, {50, 8}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		v := m.View()
		if lipgloss.Width(v) > m.width || lipgloss.Height(v) > m.height || !strings.Contains(stripAnsi(v), "bus") {
			t.Fatalf("%v:\n%s", size, v)
		}
	}
}
