package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/pipeline"
)

func guideFixture(t *testing.T) (config.SessionSpec, Input) {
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
		"configs/default.json": `{"version":"1","roots":["//app"]}`,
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
	spec := ws.SessionSpec(true)
	in := Input{Session: config.NewSession(spec), WorkDir: dir, Save: func(result *ConfigResult) error {
		return pipeline.CommitConfig(ctx, result.Session, config.PublishFile)
	}}
	return spec, in
}

func guideInput(t *testing.T) Input {
	_, in := guideFixture(t)
	return in
}

func evalSingleDraftForTest(eval func(*config.ResolvedProjectConfig, bool) (config.DraftSnapshot, error), leaf *config.ConfigFile) config.Preview {
	unit := &config.ResolvedUnit{Name: config.DefaultUnitName, Install: true, Config: leaf, Leaf: leaf}
	snap, err := eval(&config.ResolvedProjectConfig{
		Leaf:      leaf,
		Units:     []*config.ResolvedUnit{unit},
		UnitMap:   map[string]*config.ResolvedUnit{config.DefaultUnitName: unit},
		UnitOrder: []string{config.DefaultUnitName},
	}, false)
	if err != nil {
		return config.Preview{Err: err}
	}
	return snap.Units[config.DefaultUnitName].Preview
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
func TestGuideNavigationUsesPreparedConditions(t *testing.T) {
	spec, in := guideFixture(t)
	index := spec.Catalog.Dependencies
	calls := 0
	spec.Catalog.Dependencies = func() *config.DependencyIndex {
		calls++
		return index()
	}
	in.Session = config.NewSession(spec)
	m := guideModel(t, in)
	calls = 0
	m.refreshPreview()
	for _, width := range []int{120, 80, 160} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 32})
		m.Update(keyRunes("i"))
		if view := stripAnsi(m.View()); !strings.Contains(view, "bus") {
			t.Fatal(view)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	if calls != 0 {
		t.Fatalf("navigation reopened dependency declarations %d times", calls)
	}
}

func TestGuidePageIsolation(t *testing.T) {
	for _, width := range []int{50, 80, 160} {
		m := guideModel(t, guideInput(t))
		m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
		m.Update(keyRunes("i"))
		m.Update(tea.KeyMsg{Type: tea.KeyDown})
		m.Update(tea.KeyMsg{Type: tea.KeyRight})
		if m.sess().HasChanges() {
			t.Errorf("%d columns: edited hidden option: %v", width, m.sess().Changes())
		}
		if width < 120 {
			m.Update(keyRunes("v"))
			if m.guidePage() != guideLinks {
				t.Fatal("missing links page")
			}
			m.Update(tea.WindowSizeMsg{Width: 160, Height: 45})
			if view := stripAnsi(m.View()); strings.Count(view, "Dependencies · //can") != 1 || !strings.Contains(view, "bus") {
				t.Fatal(view)
			}
		}
	}
}

func TestGuideReturn(t *testing.T) {
	m := guideModel(t, guideInput(t))
	m.jumpToMatch("//app", "")
	m.Update(keyRunes("i"))
	for i, row := range m.guideRows(guideConditions) {
		if row.option != "bus" {
			continue
		}
		for range i {
			m.Update(tea.KeyMsg{Type: tea.KeyDown})
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if m.selectedOptionName() != "bus" || m.guidePage() != guideOptions {
			t.Fatal(m.View())
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if m.guidePage() != guideConditions || m.guide.cursor != i {
			t.Fatal(m.View())
		}
		return
	}
	t.Fatal("missing bus condition")
}

func TestGuideOtherUnitReturn(t *testing.T) {
	spec, in := guideFixture(t)
	a, b := spec.Scopes[0], spec.Scopes[0]
	a.Name, b.Name = "one", "two"
	b.LeafConfig = b.LeafConfig.Clone()
	b.LeafConfig.SetOption("//app", "bus", true)
	b.InitialPreview = evalSingleDraftForTest(spec.Ports.EvaluateDraft, b.LeafConfig)
	spec.MultiUnit, spec.Resolved, spec.Scopes = true, nil, []config.ScopeSpec{a, b}
	in.Session = config.NewSession(spec)
	m := guideModel(t, in)
	m.Update(keyRunes("i"))
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.ed().Name() != "two" {
		t.Fatal(m.View())
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd != nil || m.ed().Name() != "one" || m.selectedPkg != "//can" || m.guidePage() != guideConditions {
		t.Fatal(m.View())
	}
}

func TestGuideHiddenController(t *testing.T) {
	spec, in := guideFixture(t)
	spec.Catalog.Options["//app"]["bus"].SetShowIf(api.Eq("bus", "hidden_never"))
	in.Session = config.NewSession(spec)
	m := guideModel(t, in)
	m.Update(keyRunes("i"))
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.selectedPkg != "//can" || m.guidePage() != guideConditions {
		t.Error("lost position for hidden controller")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.sess().HasChanges() {
		t.Fatal(m.sess().Changes())
	}
}

func TestGuideMissingPreviewIsUnknown(t *testing.T) {
	spec, in := guideFixture(t)
	s := &spec.Scopes[0]
	s.InitialPreview, s.FocusActive = config.Preview{}, false
	in.Session = config.NewSession(spec)
	m := guideModel(t, in)
	m.Update(keyRunes("i"))
	if view := stripAnsi(m.View()); m.isActivePkg("//can") || strings.Contains(view, "Not in this build") || !strings.Contains(view, "Preview unavailable") {
		t.Fatal(view)
	}
}

func TestGuideUnknownGraph(t *testing.T) {
	spec, in := guideFixture(t)
	s := &spec.Scopes[0]
	s.InitialPreview, s.FocusActive = config.Preview{}, false
	in.Session = config.NewSession(spec)
	m := guideModel(t, in)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 32})
	m.Update(keyRunes("i"))
	m.Update(keyRunes("v"))
	m.Update(keyRunes("v"))
	for _, pkg := range []string{"//can", "//app", GlobalPkgName} {
		if !m.jumpToMatch(pkg, "") {
			t.Fatal(pkg)
		}
		if pkg != GlobalPkgName {
			m.setGuidePage(guideOptions)
		}
		view := stripAnsi(m.View())
		if !strings.Contains(view, "Preview unavailable") || strings.Contains(view, "◌ inactive") || strings.Contains(view, "active packages") {
			t.Errorf("%s: %s", pkg, view)
		}
	}
}

func TestGuideResizeSelection(t *testing.T) {
	spec, in := guideFixture(t)
	s := &spec.Scopes[0]
	s.LeafConfig = s.LeafConfig.Clone()
	s.LeafConfig.SetOption("//app", "bus", true)
	s.InitialPreview = evalSingleDraftForTest(spec.Ports.EvaluateDraft, s.LeafConfig)
	in.Session = config.NewSession(spec)
	m := guideModel(t, in)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(keyRunes("i"))
	m.Update(keyRunes("v"))
	m.Update(tea.KeyMsg{Type: tea.KeyEnd})
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 45})
	m.Update(keyRunes("?"))
	if m.guide.trial == nil {
		t.Fatal("no focused row after resize")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.selectedPkg != "//app" {
		t.Fatal(m.View())
	}
}

func TestGuideFailedPreviewTreeSelection(t *testing.T) {
	spec, in := guideFixture(t)
	eval := spec.Ports.EvaluateDraft
	spec.Ports.EvaluateDraft = func(next *config.ResolvedProjectConfig, includeActivity bool) (config.DraftSnapshot, error) {
		if next != nil && len(next.Units) > 0 {
			if entry := next.Units[0].Config.Entries["//app"]; entry != nil && entry.Options["bus"] == true {
				return config.DraftSnapshot{
					Units: map[string]config.UnitSnapshot{
						next.Units[0].Name: {Preview: config.Preview{Err: errors.New("bus conflict")}},
					},
				}, nil
			}
		}
		return eval(next, includeActivity)
	}
	in.Session = config.NewSession(spec)
	m := guideModel(t, in)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 24})
	key := func(k tea.KeyType) { m.Update(tea.KeyMsg{Type: k}) }
	if !m.jumpToMatch("//app", "bus") {
		t.Fatal("missing controller")
	}
	key(tea.KeyTab)
	key(tea.KeyEnter)
	if m.saveError == nil {
		t.Fatal("expected failed preview")
	}
	key(tea.KeyEsc)
	key(tea.KeyTab)
	if strings.Contains(stripAnsi(m.View()), "Inactive (2)") {
		t.Error("stale inactive group")
	}
	for _, name := range []string{"//can", "//web"} {
		for i := 0; i < len(m.flat) && m.selectedPkg != name; i++ {
			key(tea.KeyDown)
		}
		m.Update(keyRunes("Z"))
		if cur := m.currentTreeNode(); cur == nil || cur.PkgName != name || m.selectedPkg != name {
			t.Fatalf("want %s, selected %s, cursor %+v", name, m.selectedPkg, cur)
		}
	}
	if !m.jumpToMatch("//app", "bus") {
		t.Fatal("missing controller after failure")
	}
	key(tea.KeyTab)
	key(tea.KeyEnter)
	key(tea.KeyTab)
	if !m.ed().PreviewAvailable() || m.selectedPkg != "//app" || m.currentTreeNode().PkgName != "//app" || !strings.Contains(stripAnsi(m.View()), "[ ] can (1)") || strings.Contains(stripAnsi(m.View()), "Inactive") {
		t.Fatal(m.View())
	}
}

func TestGuideFailedPreviewImpact(t *testing.T) {
	spec, in := guideFixture(t)
	spec.Ports.EvaluateDraft = func(next *config.ResolvedProjectConfig, _ bool) (config.DraftSnapshot, error) {
		return config.DraftSnapshot{
			Units: map[string]config.UnitSnapshot{
				config.DefaultUnitName: {Preview: config.Preview{Err: errors.New("bus conflict")}},
			},
		}, nil
	}
	in.Session = config.NewSession(spec)
	m := guideModel(t, in)
	m.jumpToMatch("//app", "bus")
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	view := stripAnsi(m.View())
	if !strings.Contains(view, "bus conflict") || !strings.Contains(view, "//app:bus") || strings.Contains(view, "! Toolchain:") || strings.Contains(view, "! Build axes:") {
		t.Fatal(view)
	}
}

func TestGuideTrial(t *testing.T) {
	in := guideInput(t)
	m := guideModel(t, in)
	key := func(k tea.KeyType) tea.Cmd { _, cmd := m.Update(tea.KeyMsg{Type: k}); return cmd }
	_, cmd := m.Update(keyRunes("e"))
	if cmd == nil {
		t.Fatal("expected analysis command")
	}
	m.Update(cmd())
	if view := stripAnsi(m.View()); !strings.Contains(view, "//app:bus") || !strings.Contains(view, "unchecked") || m.sess().HasChanges() {
		t.Fatal(view)
	}
	cmd = key(tea.KeyCtrlK)
	if cmd == nil {
		t.Fatal("expected strict check")
	}
	m.Update(cmd())
	if !strings.Contains(stripAnsi(m.View()), "passed") {
		t.Fatal(m.View())
	}
	key(tea.KeyEnter)
	if m.sess().HasChanges() {
		t.Fatal("missing confirmation")
	}
	key(tea.KeyEnter)
	if !m.isActivePkg("//can") || m.selectedPkg != "//can" || !m.sess().HasChanges() {
		t.Fatal(m.View())
	}
	key(tea.KeyCtrlD)
	if !strings.Contains(stripAnsi(m.View()), "+ //can") {
		t.Fatal(m.View())
	}
	key(tea.KeyEsc)
	m.Update(keyRunes("U"))
	if m.isActivePkg("//can") || m.selectedPkg != "//can" || m.sess().HasChanges() {
		t.Fatal(m.View())
	}
	cmd = mouseTestClickText(t, m, "e analyze")
	if cmd == nil {
		t.Fatal("mouse analysis")
	}
	m.Update(cmd())
	mouseTestClickText(t, m, "Review")
	mouseTestClickText(t, m, "Enter Apply")
	if !m.isActivePkg("//can") {
		t.Fatal(m.View())
	}
	key(tea.KeyCtrlS)
	if !m.saved {
		t.Fatal(m.View())
	}
	r, _, err := config.LoadResolvedProjectWithOverride(in.WorkDir, "")
	if err != nil || r.Units[0].Config.Entries["//app"].Options["bus"] != true {
		t.Fatal(err, r)
	}
}

func TestGuideCancelAndStale(t *testing.T) {
	m := guideModel(t, guideInput(t))
	_, cmd := m.Update(keyRunes("e"))
	if cmd == nil {
		t.Fatal("analysis unavailable")
	}
	late := cmd()
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(late)
	if strings.Contains(stripAnsi(m.View()), "unchecked") || m.sess().HasChanges() {
		t.Fatal(m.View())
	}
	_, cmd = m.Update(keyRunes("e"))
	late = cmd()
	m.ed().Set("//can", "canopen", true)
	m.Update(late)
	if strings.Contains(stripAnsi(m.View()), "unchecked") || m.isActivePkg("//can") {
		t.Fatal(m.View())
	}
}

func TestGuideAlternativesAndBlocked(t *testing.T) {
	spec, in := guideFixture(t)
	spec.Ports.CheckDraft = func(context.Context, *config.ResolvedProjectConfig, config.CheckMode) ([]string, error) {
		return []string{"bus busy"}, nil
	}
	in.Session = config.NewSession(spec)
	m := guideModel(t, in)
	if !m.jumpToMatch("//web", "") {
		t.Fatal("missing web")
	}
	m.Update(keyRunes("i"))
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if strings.Contains(stripAnsi(m.View()), "//app:http") {
		t.Fatal("did not collapse")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(stripAnsi(m.View()), "//app:http") {
		t.Fatal("did not expand")
	}
	_, cmd := m.Update(keyRunes("e"))
	m.Update(cmd())
	if len(m.guide.trial.analysis.Suggestions) != 2 {
		t.Fatal(m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRight})
	if m.guide.trial.index != 1 {
		t.Fatal("lost alternative")
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	m.Update(cmd())
	if !strings.Contains(stripAnsi(m.View()), "bus busy") {
		t.Fatal(m.View())
	}
	for range 3 {
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	if m.sess().HasChanges() || m.guide.trial.confirm {
		t.Fatal("blocked candidate applicable")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 8})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.guide.trial.confirm {
		t.Fatal("confirmed before reviewing impact")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnd})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.guide.trial.confirm {
		t.Fatal(m.View())
	}
	m.Update(tea.WindowSizeMsg{Width: 49, Height: 15})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.sess().HasChanges() {
		t.Fatal("invisible apply")
	}
}

func TestGuideCancelDuringCheck(t *testing.T) {
	spec, in := guideFixture(t)
	started := make(chan struct{})
	release := make(chan struct{})
	spec.Ports.CheckDraft = func(ctx context.Context, _ *config.ResolvedProjectConfig, _ config.CheckMode) ([]string, error) {
		close(started)
		<-ctx.Done()
		<-release
		return nil, ctx.Err()
	}
	in.Session = config.NewSession(spec)
	m := guideModel(t, in)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	<-started
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if _, cmd := m.Update(keyRunes("e")); cmd != nil {
		t.Error("overlapping callback")
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if !strings.Contains(stripAnsi(m.View()), "Cancelled") {
		t.Error(m.View())
	}
	close(release)
	m.Update(<-done)
	if m.guide.job != nil || m.guide.trial != nil || m.sess().HasChanges() {
		t.Fatal(m.View())
	}
}

func TestGuideFooterPreservesStatusAndShortcuts(t *testing.T) {
	m := guideModel(t, guideInput(t))
	m.ed().Set("//can", "canopen", true)
	m.refreshPreview()
	for _, size := range [][2]int{{160, 45}, {80, 24}, {60, 8}, {50, 8}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		v := m.View()
		plain := stripAnsi(v)
		if lipgloss.Width(v) > size[0] || lipgloss.Height(v) > size[1] {
			t.Fatalf("%v overflow %dx%d:\n%s", size, lipgloss.Width(v), lipgloss.Height(v), plain)
		}
		for _, want := range []string{"i conditions", "v view", "e analyze", "Tab", "Ctrl+S", "F1"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("%v missing %q:\n%s", size, want, plain)
			}
		}
		if size[1] >= 12 && (!strings.Contains(plain, "1 modified") || !strings.Contains(plain, "Ctrl+D")) {
			t.Fatalf("%v missing modified badge or Ctrl+D:\n%s", size, plain)
		}
		if size[1] < 12 && !strings.Contains(plain, "*1") {
			t.Fatalf("%v missing compact modified count:\n%s", size, plain)
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 45})
	mouseTestClickText(t, m, "i conditions")
	if m.guidePage() != guideConditions {
		t.Fatalf("click on guide bar 'i conditions' did not switch page: %v", m.guidePage())
	}
	mouseTestClickText(t, m, "v view")
	if m.guidePage() != guideOptions {
		t.Fatalf("click on guide bar 'v view' did not switch page: %v", m.guidePage())
	}
}

func TestGuideNavigate(t *testing.T) {
	m := guideModel(t, guideInput(t))
	view := stripAnsi(m.View())
	if !strings.Contains(view, "Enable this module") || !strings.Contains(view, "canopen") {
		t.Fatal(view)
	}
	m.Update(keyRunes("i"))
	view = stripAnsi(m.View())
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
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.ed().Get("//can", "canopen") != true || m.isActivePkg("//can") {
		t.Fatal("preconfiguration")
	}
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 8})
	if !strings.Contains(stripAnsi(m.View()), "inactive") {
		t.Fatal(m.View())
	}
	m.Update(keyRunes("i"))
	for _, size := range [][2]int{{120, 32}, {100, 30}, {80, 24}, {60, 8}, {50, 8}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		v := m.View()
		if lipgloss.Width(v) > m.width || lipgloss.Height(v) > m.height || !strings.Contains(stripAnsi(v), "bus") || !strings.Contains(stripAnsi(v), "//can") {
			t.Fatalf("%v:\n%s", size, v)
		}
	}
}
