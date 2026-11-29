package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
)

func kconfigTestModel(t *testing.T, entry *api.KConfigEntry, base *config.ConfigFile) Model {
	t.Helper()
	m := NewModel(Input{
		WorkDir: "/project",
		Workbench: &config.Workbench{
			Packages:   []buildscript.Source{{Name: "linux"}},
			Options:    map[string]map[string]*api.Option{"linux": {}},
			Values:     map[string]map[string]any{"linux": {}},
			KConfigs:   map[string][]*api.KConfigEntry{"linux": {entry}},
			BaseConfig: base,
		},
	})
	m.selectedPkg = "linux"
	m.buildOptionItems()
	return m
}

func kconfigTestEntry() *api.KConfigEntry {
	tree := api.NewKConfigTree()
	menu := tree.AddMenu("General")
	menu.AddConfig("NET").SetType(api.KConfigBool).SetDefault("y").SetPrompt("Networking support")
	menu.AddConfig("DEBUG").SetType(api.KConfigBool).SetDefault("n")
	menu.AddConfig("LOCALVERSION").SetType(api.KConfigString).SetDefault("-vmake")
	return (&api.KConfigEntry{}).
		SetTree(tree).
		OnEval(func(values map[string]string) api.EvalResult {
			states := []api.NodeState{
				{ID: "NET", Value: values["NET"]},
				{ID: "DEBUG", Value: values["DEBUG"]},
				{ID: "LOCALVERSION", Value: values["LOCALVERSION"]},
			}
			if values["NET"] != "y" {
				states[1].Hidden = true
			}
			return api.EvalResult{States: states}
		}).
		OnRender(func(values map[string]string) api.RenderResult {
			var b strings.Builder
			b.WriteString("CONFIG_NET=" + values["NET"] + "\n")
			if values["NET"] == "y" {
				b.WriteString("CONFIG_DEBUG=" + values["DEBUG"] + "\n")
			}
			b.WriteString("CONFIG_LOCALVERSION=\"" + values["LOCALVERSION"] + "\"\n")
			return api.RenderResult{Text: b.String()}
		}).
		OnLoad(func(text string) api.LoadResult {
			values := map[string]string{}
			for _, line := range strings.Split(text, "\n") {
				line = strings.TrimSpace(line)
				if !strings.HasPrefix(line, "CONFIG_") {
					continue
				}
				key, raw, ok := strings.Cut(line, "=")
				if !ok {
					continue
				}
				values[strings.TrimPrefix(key, "CONFIG_")] = strings.Trim(raw, "\"")
			}
			return api.LoadResult{Values: values}
		})
}

func TestOpenKConfigLoadsValuesAndHidesRows(t *testing.T) {
	base := &config.ConfigFile{Entries: map[string]*config.EntryConfig{
		"linux": {KConfig: "CONFIG_NET=n\nCONFIG_LOCALVERSION=\"-board\"\n"},
	}}
	m := kconfigTestModel(t, kconfigTestEntry(), base)
	if !m.hasKConfigTree() {
		t.Fatal("hasKConfigTree = false")
	}
	if !m.openKConfig("linux") {
		t.Fatal("openKConfig = false")
	}
	st := m.kconfig
	if st == nil {
		t.Fatal("kconfig state is nil")
	}
	expandKConfig(st)
	if st.values["NET"] != "n" || st.values["LOCALVERSION"] != "-board" {
		t.Fatalf("loaded values = %v", st.values)
	}
	for _, row := range st.rows {
		if row.node.ID() == "DEBUG" {
			t.Fatal("DEBUG row should be hidden while NET=n")
		}
	}
	if len(st.rows) != 3 {
		t.Fatalf("rows = %d, want 3 (menu, NET, LOCALVERSION)", len(st.rows))
	}
}

// expandKConfig opens every menu so a test can address a nested row directly.
func expandKConfig(st *kconfigState) {
	for id := range st.collapsed {
		st.collapsed[id] = false
	}
	st.reevaluate()
}

func kconfigRowIndex(st *kconfigState, id string) int {
	for i, row := range st.rows {
		if row.node.ID() == id {
			return i
		}
	}
	return -1
}

func TestKConfigToggleAndSave(t *testing.T) {
	base := &config.ConfigFile{Entries: map[string]*config.EntryConfig{
		"linux": {KConfig: "CONFIG_NET=n\n"},
	}}
	m := kconfigTestModel(t, kconfigTestEntry(), base)
	if !m.openKConfig("linux") {
		t.Fatal("openKConfig = false")
	}
	st := m.kconfig
	expandKConfig(st)
	st.cursor = kconfigRowIndex(st, "NET")
	if st.cursor < 0 {
		t.Fatal("NET row not found")
	}
	m.activateKConfigRow()
	if st.values["NET"] != "y" {
		t.Fatalf("NET = %q, want y", st.values["NET"])
	}
	visibleDebug := false
	for _, row := range st.rows {
		if row.node.ID() == "DEBUG" {
			visibleDebug = true
		}
	}
	if !visibleDebug {
		t.Fatal("DEBUG row should appear after NET=y")
	}
	m.closeKConfig(true)
	text := m.kconfigTexts["linux"]
	if !strings.Contains(text, "CONFIG_NET=y") || !strings.Contains(text, "CONFIG_DEBUG=n") {
		t.Fatalf("rendered text = %q", text)
	}
	if m.kconfig != nil {
		t.Fatal("kconfig page should close")
	}
}

func TestKConfigStringEdit(t *testing.T) {
	m := kconfigTestModel(t, kconfigTestEntry(), &config.ConfigFile{})
	if !m.openKConfig("linux") {
		t.Fatal("openKConfig = false")
	}
	st := m.kconfig
	expandKConfig(st)
	st.cursor = kconfigRowIndex(st, "LOCALVERSION")
	if st.cursor < 0 {
		t.Fatal("LOCALVERSION row not found")
	}
	m.activateKConfigRow()
	if !st.editing || st.editID != "LOCALVERSION" {
		t.Fatalf("editing=%v id=%q", st.editing, st.editID)
	}
	st.editBuf = "custom"
	m.kconfig = st
	if _, _ = m.handleKConfigKey(tea.KeyMsg{Type: tea.KeyEnter}); m.kconfig == nil {
		t.Fatal("page closed during edit commit")
	}
	if st.values["LOCALVERSION"] != "custom" {
		t.Fatalf("LOCALVERSION = %q", st.values["LOCALVERSION"])
	}
	m.closeKConfig(true)
	if !strings.Contains(m.kconfigTexts["linux"], `CONFIG_LOCALVERSION="custom"`) {
		t.Fatalf("rendered text = %q", m.kconfigTexts["linux"])
	}
}

func TestKConfigReopenKeepsEditedValues(t *testing.T) {
	m := kconfigTestModel(t, kconfigTestEntry(), &config.ConfigFile{})
	if !m.openKConfig("linux") {
		t.Fatal("openKConfig = false")
	}
	st := m.kconfig
	expandKConfig(st)
	st.cursor = kconfigRowIndex(st, "NET")
	m.activateKConfigRow()
	m.closeKConfig(true)
	if !m.openKConfig("linux") {
		t.Fatal("reopen failed")
	}
	if got := m.kconfig.values["NET"]; got != "n" {
		t.Fatalf("reopened NET = %q, want n (default y toggled)", got)
	}
}

func TestKConfigResultIncludesText(t *testing.T) {
	m := kconfigTestModel(t, kconfigTestEntry(), &config.ConfigFile{})
	if !m.openKConfig("linux") {
		t.Fatal("openKConfig = false")
	}
	m.closeKConfig(true)
	res := m.result()
	if res.KConfigText["linux"] == "" {
		t.Fatal("result KConfigText is empty")
	}
}

func TestOpenKConfigLoadsDiskConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".config"), []byte("CONFIG_NET=n\nCONFIG_LOCALVERSION=\"-disk\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	entry := kconfigTestEntry().SetSrcDir(dir)
	m := kconfigTestModel(t, entry, &config.ConfigFile{})
	if !m.openKConfig("linux") {
		t.Fatal("openKConfig = false")
	}
	if got := m.kconfig.values["LOCALVERSION"]; got != "-disk" {
		t.Fatalf("LOCALVERSION = %q, want -disk", got)
	}
}

func TestKConfigEditsMarkEditorDirty(t *testing.T) {
	m := kconfigTestModel(t, kconfigTestEntry(), &config.ConfigFile{})
	if !m.openKConfig("linux") {
		t.Fatal("openKConfig = false")
	}
	st := m.kconfig
	expandKConfig(st)
	st.cursor = kconfigRowIndex(st, "NET")
	m.activateKConfigRow()
	m.closeKConfig(true)
	if !m.ed().HasChanges() {
		t.Fatal("tree edit did not mark the editor dirty")
	}
}

func TestPresetChangeClearsKConfigText(t *testing.T) {
	m := kconfigTestModel(t, kconfigTestEntry(), &config.ConfigFile{})
	m.kconfigTexts["linux"] = "CONFIG_NET=y\n"
	m.ed().KConfigChanged = true
	m.selectPreset("other")
	if _, ok := m.kconfigTexts["linux"]; ok {
		t.Fatal("preset change should drop the edited tree text")
	}
	if m.ed().KConfigChanged {
		t.Fatal("preset change should clear the kconfig dirty flag")
	}
}

func TestDisabledKConfigRowDoesNotToggle(t *testing.T) {
	entry := (&api.KConfigEntry{}).
		SetTree(func() *api.KConfigTree {
			tree := api.NewKConfigTree()
			tree.AddConfig("LOCKED").SetType(api.KConfigBool).SetDefault("n")
			return tree
		}()).
		OnEval(func(values map[string]string) api.EvalResult {
			return api.EvalResult{States: []api.NodeState{{ID: "LOCKED", Disabled: true, Value: values["LOCKED"]}}}
		}).
		OnRender(func(values map[string]string) api.RenderResult {
			return api.RenderResult{Text: "CONFIG_LOCKED=" + values["LOCKED"] + "\n"}
		})
	m := kconfigTestModel(t, entry, &config.ConfigFile{})
	if !m.openKConfig("linux") {
		t.Fatal("openKConfig = false")
	}
	st := m.kconfig
	expandKConfig(st)
	st.cursor = kconfigRowIndex(st, "LOCKED")
	m.activateKConfigRow()
	if st.values["LOCKED"] != "n" {
		t.Fatalf("disabled row toggled to %q", st.values["LOCKED"])
	}
}

func TestChoiceSelectionClearsSiblings(t *testing.T) {
	tree := api.NewKConfigTree()
	choice := tree.AddChoice("Compression")
	choice.AddConfig("GZIP").SetType(api.KConfigBool).SetDefault("n")
	choice.AddConfig("XZ").SetType(api.KConfigBool).SetDefault("y")
	entry := (&api.KConfigEntry{}).SetTree(tree).
		OnEval(func(values map[string]string) api.EvalResult {
			return api.EvalResult{States: []api.NodeState{
				{ID: "GZIP", Value: values["GZIP"]},
				{ID: "XZ", Value: values["XZ"]},
			}}
		}).
		OnRender(func(values map[string]string) api.RenderResult { return api.RenderResult{Text: "x"} })
	m := kconfigTestModel(t, entry, &config.ConfigFile{})
	if !m.openKConfig("linux") {
		t.Fatal("openKConfig = false")
	}
	st := m.kconfig
	expandKConfig(st)
	st.cursor = kconfigRowIndex(st, "GZIP")
	m.activateKConfigRow()
	if st.values["GZIP"] != "y" || st.values["XZ"] != "n" {
		t.Fatalf("choice values = GZIP %q, XZ %q", st.values["GZIP"], st.values["XZ"])
	}
}

func TestKConfigMenusStartCollapsed(t *testing.T) {
	m := kconfigTestModel(t, kconfigTestEntry(), &config.ConfigFile{})
	if !m.openKConfig("linux") {
		t.Fatal("openKConfig = false")
	}
	st := m.kconfig
	if len(st.rows) != 1 || st.rows[0].node.ID() != "menu:General" {
		t.Fatalf("initial rows = %d, want just the folded menu", len(st.rows))
	}
	line := m.renderKConfigRow(st, st.rows[0], false)
	if !strings.Contains(line, "▸") || !strings.Contains(line, "--->") {
		t.Fatalf("folded menu row = %q, want a fold marker", line)
	}
	m.activateKConfigRow()
	if kconfigRowIndex(st, "NET") < 0 {
		t.Fatal("Enter did not open the menu")
	}
	line = m.renderKConfigRow(st, st.rows[0], false)
	if !strings.Contains(line, "▾") || strings.Contains(line, "--->") {
		t.Fatalf("open menu row = %q, want no fold hint", line)
	}
	st.cursor = kconfigRowIndex(st, "menu:General")
	m.activateKConfigRow()
	if len(st.rows) != 1 {
		t.Fatalf("Enter did not fold the menu back: %d rows", len(st.rows))
	}
	if st.cursor != 0 {
		t.Fatalf("cursor = %d, want it on the folded menu", st.cursor)
	}
}

func TestKConfigLeftWalksBackToTheMenu(t *testing.T) {
	m := kconfigTestModel(t, kconfigTestEntry(), &config.ConfigFile{})
	if !m.openKConfig("linux") {
		t.Fatal("openKConfig = false")
	}
	st := m.kconfig
	expandKConfig(st)
	st.cursor = kconfigRowIndex(st, "NET")
	if _, _ = m.handleKConfigKey(tea.KeyMsg{Type: tea.KeyLeft}); st.cursor != kconfigRowIndex(st, "menu:General") {
		t.Fatalf("left from a leaf landed on row %d", st.cursor)
	}
	// Left on an open menu closes it, and keeps the cursor on the menu.
	m.activateKConfigRow() // open
	if _, _ = m.handleKConfigKey(tea.KeyMsg{Type: tea.KeyLeft}); len(st.rows) != 1 {
		t.Fatalf("left did not fold the menu: %d rows", len(st.rows))
	}
}

func TestKConfigSpaceTogglesAParentValue(t *testing.T) {
	tree := api.NewKConfigTree()
	menu := tree.AddConfig("FEATURE").SetType(api.KConfigBool).SetDefault("n").SetPrompt("Feature")
	menu.AddConfig("FEATURE_OPT").SetType(api.KConfigBool).SetDefault("n").SetPrompt("Option")
	entry := (&api.KConfigEntry{}).SetTree(tree).
		OnEval(func(values map[string]string) api.EvalResult {
			return api.EvalResult{States: []api.NodeState{
				{ID: "FEATURE", Value: values["FEATURE"]},
				{ID: "FEATURE_OPT", Value: values["FEATURE_OPT"]},
			}}
		}).
		OnRender(func(values map[string]string) api.RenderResult {
			return api.RenderResult{Text: "CONFIG_FEATURE=" + values["FEATURE"] + "\n"}
		})
	m := kconfigTestModel(t, entry, &config.ConfigFile{})
	if !m.openKConfig("linux") {
		t.Fatal("openKConfig = false")
	}
	st := m.kconfig
	st.cursor = kconfigRowIndex(st, "FEATURE")
	if _, _ = m.handleKConfigKey(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")}); st.values["FEATURE"] != "y" {
		t.Fatalf("space on a parent symbol left FEATURE = %q", st.values["FEATURE"])
	}
	if kconfigRowIndex(st, "FEATURE_OPT") >= 0 {
		t.Fatal("Enter/Space should not fold a symbol's submenu open")
	}
}

func TestKConfigValueShortcuts(t *testing.T) {
	m := kconfigTestModel(t, kconfigTestEntry(), &config.ConfigFile{})
	if !m.openKConfig("linux") {
		t.Fatal("openKConfig = false")
	}
	st := m.kconfig
	expandKConfig(st)
	st.cursor = kconfigRowIndex(st, "NET")
	if _, _ = m.handleKConfigKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")}); st.values["NET"] != "n" {
		t.Fatalf("n left NET = %q", st.values["NET"])
	}
	if _, _ = m.handleKConfigKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")}); st.values["NET"] != "y" {
		t.Fatalf("y left NET = %q", st.values["NET"])
	}
	// A bool has no m; a string ignores the shortcuts entirely.
	st.cursor = kconfigRowIndex(st, "LOCALVERSION")
	if _, _ = m.handleKConfigKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")}); st.values["LOCALVERSION"] != "-vmake" {
		t.Fatalf("m changed a string row to %q", st.values["LOCALVERSION"])
	}
}
