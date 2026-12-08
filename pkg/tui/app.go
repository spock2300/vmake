package tui

import (
	"fmt"
	"maps"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

type ConfigResult struct {
	Saved          bool
	Description    string
	Values         map[string]map[string]any
	Toolchain      string
	GlobalValues   map[string]any
	DerivedGlobals map[string]bool
	MenuconfigRan  map[string]bool
	PresetValues   map[string]string
	KConfigText    map[string]string
	Editor         *config.Editor

	multiUnit   bool
	resolvedCfg *config.ResolvedProjectConfig
	workDir     string
	scopes      []*scopeEntry
}

func (r *ConfigResult) Commit(base *config.ConfigFile, kconfigs map[string][]*api.KConfigEntry, readKConfig func(pkg string, entry *api.KConfigEntry) (string, error)) (*config.ConfigFile, error) {
	if r == nil {
		return base.Clone(), nil
	}
	if r.multiUnit {
		return commitMultiUnitLeaf(base, r.resolvedCfg, r.scopes)
	}
	return config.CommitSnapshot(base, config.CommitSnapshotInput{
		Description:    r.Description,
		Values:         r.Values,
		Toolchain:      r.Toolchain,
		GlobalValues:   r.GlobalValues,
		DerivedGlobals: r.DerivedGlobals,
		MenuconfigRan:  r.MenuconfigRan,
		PresetValues:   r.PresetValues,
		KConfigText:    r.KConfigText,
		KConfigs:       kconfigs,
	}, readKConfig)
}

func Run(in Input) (*ConfigResult, error) {
	m := NewModel(in)
	p := tea.NewProgram(&m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := p.Run(); err != nil {
		return nil, err
	}
	return m.result(), nil
}

func (m *Model) result() *ConfigResult {
	ed := m.ed()
	return &ConfigResult{
		Saved:          m.saved,
		Description:    ed.Desc,
		Values:         m.sparseValues(),
		Toolchain:      ed.SelectedToolchain(),
		GlobalValues:   m.sparseGlobalValues(),
		DerivedGlobals: ed.DerivedGlobalsMap(),
		MenuconfigRan:  ed.MenuconfigRan,
		PresetValues:   ed.PresetValues,
		KConfigText:    maps.Clone(m.kconfigTexts),
		Editor:         ed,
		multiUnit:      m.multiUnit,
		resolvedCfg:    m.resolvedCfg,
		workDir:        m.workDir,
		scopes:         m.snapshotScopes(),
	}
}

func getToolchainValue(globalValues map[string]any) string {
	if tc, ok := globalValues["toolchain"].(string); ok {
		return tc
	}
	return ""
}

type menuconfigDone struct {
	pkgName string
	err     error
	ensured bool
}

type makeResolver func() (string, error)

func ensureConfigCmd(pkgName string, entries []*api.KConfigEntry, workDir string, resolveMake makeResolver) tea.Cmd {
	return func() tea.Msg {
		if len(entries) == 0 {
			return menuconfigDone{pkgName: pkgName}
		}
		e := entries[0]
		srcDir := e.SrcDir()
		if srcDir == "" {
			srcDir = workDir
		}
		_, err := api.BindEnsureKConfigPreset(e, srcDir, false, func(dir string, extraEnv map[string]string, args ...string) error {
			makeTool, err := resolveMake()
			if err != nil {
				return fmt.Errorf("generate preset %s: %w", strings.Join(args, " "), err)
			}
			makeArgs := append([]string{"-C", filepath.ToSlash(dir)}, args...)
			_, err = iexec.RunWithOptions(makeTool, makeArgs, iexec.RunOptions{Quiet: true, Env: extraEnv})
			return err
		})
		return menuconfigDone{pkgName: pkgName, ensured: true, err: err}
	}
}

func runMenuconfigCmd(pkgName string, entries []*api.KConfigEntry, workDir string, resolveMake makeResolver) tea.Cmd {
	if len(entries) == 0 {
		return func() tea.Msg { return menuconfigDone{pkgName: pkgName} }
	}
	cmd, err := menuconfigProcess(entries[0], workDir, resolveMake)
	if err != nil {
		return func() tea.Msg { return menuconfigDone{pkgName: pkgName, err: err} }
	}
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			err = fmt.Errorf("%s: %w", iexec.FormatCommandLine(cmd.Path, cmd.Args[1:]), err)
		}
		return menuconfigDone{pkgName: pkgName, err: err}
	})
}

func menuconfigProcess(entry *api.KConfigEntry, workDir string, resolveMake makeResolver) (*exec.Cmd, error) {
	srcDir := entry.SrcDir()
	if srcDir == "" {
		srcDir = workDir
	}
	program := entry.MenuconfigCmd()
	args := entry.MenuconfigArgs()
	if program == "" {
		var err error
		program, err = resolveMake()
		if err != nil {
			return nil, fmt.Errorf("menuconfig: %w", err)
		}
		args = []string{"menuconfig"}
	}
	cmd := exec.Command(program, args...)
	cmd.Dir = srcDir
	if configName := entry.ConfigPath(); configName != "" && configName != ".config" {
		cmd.Env = append(cmd.Environ(), "KCONFIG_CONFIG="+filepath.ToSlash(filepath.Join(srcDir, configName)))
	}
	return cmd, nil
}

func (m *Model) Init() tea.Cmd {
	return nil
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	defer m.syncScroll()
	switch msg := msg.(type) {
	case menuconfigDone:
		ed := m.ed()
		m.menuconfigErr = msg.err
		if msg.ensured {
			if msg.err != nil {
				m.runningMenuconfig = false
				ed.SetHasChanges(true)
				return m, nil
			}
			entries := ed.KConfigs[msg.pkgName]
			return m, runMenuconfigCmd(msg.pkgName, entries, m.workDir, m.resolveMake())
		}
		m.runningMenuconfig = false
		if msg.err != nil {
			ed.SetHasChanges(true)
		} else {
			ed.MarkMenuconfigRan(msg.pkgName)
		}
		return m, nil
	case tea.KeyMsg:
		return m.handleKey(msg)
	case tea.MouseMsg:
		return m.handleMouse(msg)
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if m.kconfig != nil {
			m.kconfig.clampScroll(m.kconfigBodyHeight())
		}
		if m.descEditing && (tooSmallSize(m.width, m.height) || m.layout().descRow.height == 0) {
			m.descEditing = false
		}
		m.ensureTreeCursorVisible()
		return m, nil
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.kconfig != nil {
		return m.handleKConfigKey(msg)
	}

	if m.confirmQuit {
		return m.handleConfirmKey(msg)
	}

	if m.overlay != overlayNone {
		return m.handleOverlayKey(msg)
	}

	if m.editing {
		return m.handleEditKey(msg)
	}

	if m.descEditing {
		return m.handleDescEditKey(msg)
	}

	if m.runningMenuconfig {
		return m, nil
	}

	if m.filterActive {
		return m.handleFilterKey(msg)
	}

	switch msg.String() {
	case "<":
		if m.multiUnit {
			m.SwitchScope(m.activeScope - 1)
			return m, nil
		}
	case ">":
		if m.multiUnit {
			m.SwitchScope(m.activeScope + 1)
			return m, nil
		}
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		if m.multiUnit {
			idx := int(msg.String()[0] - '1')
			if idx >= 0 && idx < len(m.scopes) {
				m.SwitchScope(idx)
				return m, nil
			}
		}
	case "ctrl+c":
		if m.hasAnyMultiUnitChanges() {
			m.confirmQuit = true
			m.confirmBtn = 0
			return m, nil
		}
		m.saved = false
		return m, tea.Quit
	case "ctrl+s":
		m.saved = true
		return m, tea.Quit
	case "/":
		m.filterActive = true
		m.rebuildFlat()
		return m, nil
	case "esc":
		if m.filterInput != "" && !m.filterActive {
			m.filterInput = ""
			m.rebuildFlat()
			if len(m.flat) > 0 {
				if m.treeCursor >= len(m.flat) {
					m.treeCursor = max(0, len(m.flat)-1)
				}
				m.selectCurrentNode()
			}
			m.ensureTreeCursorVisible()
			return m, nil
		}
		if m.focusArea == 0 {
			if m.hasAnyMultiUnitChanges() {
				m.confirmQuit = true
				m.confirmBtn = 0
				return m, nil
			}
			m.saved = false
			return m, tea.Quit
		}
		m.focusArea = 0
		return m, nil
	case "tab":
		m.focusArea = (m.focusArea + 1) % 2
		return m, nil
	case "shift+tab":
		m.focusArea = (m.focusArea - 1 + 2) % 2
		return m, nil
	case "D":
		if m.layout().descRow.height > 0 {
			m.startDescriptionEdit()
		}
		return m, nil
	case "a":
		m.toggleAdvanced()
		return m, nil
	}

	if m.focusArea == 0 {
		return m.handleTreeKey(msg)
	}
	return m.handleOptionsKey(msg)
}

func (m *Model) toggleAdvanced() {
	curOpt := ""
	if vis := m.visibleOptions(); m.optCursor >= 0 && m.optCursor < len(vis) {
		curOpt = vis[m.optCursor].Name
	}
	m.showAdvanced = !m.showAdvanced
	if curOpt != "" {
		for i, item := range m.visibleOptions() {
			if item.Name == curOpt {
				m.optCursor = i
				break
			}
		}
	}
	if total := m.totalOptRows(); total == 0 {
		m.optCursor = 0
	} else if m.optCursor >= total {
		m.optCursor = total - 1
	}
	m.syncScroll()
}

func (m *Model) handleFilterKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.filterActive = false
		m.filterInput = ""
		m.rebuildFlat()
		if len(m.flat) > 0 {
			m.selectFirstPkg()
		}
		return m, nil
	case "enter":
		query := m.filterInput
		if m.filteredMatchCount() <= 1 {
			m.filterActive = false
			m.filterInput = ""
			m.rebuildFlat()
			if query != "" {
				pkg, opt := m.findFirstMatch(query)
				m.jumpToMatch(pkg, opt)
			} else if len(m.flat) > 0 {
				m.selectFirstPkg()
			}
		} else {
			m.filterActive = false
			m.focusArea = 0
			if len(m.flat) > 0 {
				ed := m.ed()
				m.treeCursor = 0
				for i, n := range m.flat {
					if nodeDirectMatch(n, query, ed.Options, ed.GlobalOptions) {
						m.treeCursor = i
						break
					}
				}
				m.selectCurrentNode()
				m.ensureTreeCursorVisible()
			}
		}
		return m, nil
	case "backspace":
		if len(m.filterInput) > 0 {
			_, sz := utf8.DecodeLastRuneInString(m.filterInput)
			m.filterInput = m.filterInput[:len(m.filterInput)-sz]
			m.rebuildFlat()
		}
		return m, nil
	case "ctrl+u":
		m.filterInput = ""
		m.rebuildFlat()
		return m, nil
	}

	if msg.Type == tea.KeyRunes {
		m.filterInput += string(msg.Runes)
		m.rebuildFlat()
	}
	return m, nil
}

func (m *Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if tooSmallSize(m.width, m.height) || msg.X < 0 || msg.Y < 0 || msg.X >= m.width || msg.Y >= m.height {
		return m, nil
	}
	if !mouseLeftPress(msg) && mouseWheel(msg) == 0 {
		return m, nil
	}
	s := m.layout()
	if m.confirmQuit {
		return m.handleConfirmMouse(msg, s)
	}
	if m.overlay != overlayNone {
		return m.handleOverlayMouse(msg, s)
	}
	if m.editing {
		return m.handleEditingMouse(msg, s)
	}
	if m.descEditing {
		return m.handleDescriptionMouse(msg, s)
	}
	if m.filterActive || m.runningMenuconfig {
		return m, nil
	}

	mx, my := msg.X, msg.Y
	if mouseLeftPress(msg) && s.advancedToggle.contains(mx, my) {
		m.toggleAdvanced()
		return m, nil
	}
	if mouseLeftPress(msg) && s.languageSelector.contains(mx, my) {
		m.openLanguageSelector()
		return m, nil
	}
	if mouseLeftPress(msg) && s.descRow.contains(mx, my) {
		m.startDescriptionEdit()
		return m, nil
	}
	if mouseLeftPress(msg) && m.multiUnit {
		for _, tab := range s.scopeTabs {
			if tab.rect.contains(mx, my) {
				m.SwitchScope(tab.idx)
				return m, nil
			}
		}
	}
	if my < s.headerH || my >= s.headerH+s.mainH {
		return m, nil
	}
	inTree := mx < s.treeW
	inGraph := !inTree && s.graphH > 0 && my < s.headerH+s.graphH

	switch {
	case mouseLeftPress(msg):
		if inTree {
			m.focusArea = 0
			for _, target := range s.treeRows {
				if my < target.y || my >= target.y+target.height {
					continue
				}
				idx := target.index
				m.treeCursor = idx
				m.selectCurrentNode()
				if len(m.flat[idx].Children) > 0 {
					m.flat[idx].Expanded = !m.flat[idx].Expanded
					m.rebuildFlat()
				}
				m.ensureTreeCursorVisible()
				break
			}
		} else if inGraph {
			if hit, ok := s.egoHitAt(mx, my); ok {
				if hit.isMore {
					if hit.isUpstream {
						m.upEdgeIdx++
					} else {
						m.downEdgeSelected = true
						m.downEdgeIdx++
					}
				} else if hit.pkgName != "" {
					m.jumpToGraphNeighbor(hit.pkgName, true)
				}
			}
		} else {
			m.focusArea = 1
			if s.optAdvancedToggle.contains(mx, my) {
				m.toggleAdvanced()
				return m, nil
			}
			return m.handleMouseOptionClick(msg, s)
		}
	case mouseWheel(msg) != 0:
		if inTree {
			m.focusArea = 0
			m.moveTreeCursor(mouseWheel(msg))
		} else if inGraph {
			delta := mouseWheel(msg)
			midX := s.treeW + s.optionsW/2
			if mx < midX {
				m.upEdgeIdx += delta
			} else {
				m.downEdgeSelected = true
				m.downEdgeIdx += delta
			}
		} else {
			m.focusArea = 1
			m.moveOptionCursor(mouseWheel(msg))
		}
	}
	return m, nil
}

func (m *Model) moveTreeCursor(delta int) {
	if len(m.flat) == 0 {
		return
	}
	next := clamp(m.treeCursor+delta, 0, len(m.flat)-1)
	if next == m.treeCursor {
		return
	}
	m.navHistory = nil
	m.upEdgeIdx = 0
	m.downEdgeIdx = 0
	m.downEdgeSelected = false
	m.treeCursor = next
	m.selectCurrentNode()
	m.ensureTreeCursorVisible()
}

func (m *Model) moveOptionCursor(delta int) {
	m.optCursor = clamp(m.optCursor+delta, 0, max(0, m.totalOptRows()-1))
}

func (m *Model) handleConfirmKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "y", "Y":
		m.saved = true
		return m, tea.Quit
	case "n", "N":
		m.saved = false
		return m, tea.Quit
	case "tab", "right", "l":
		m.confirmBtn = (m.confirmBtn + 1) % 2
		return m, nil
	case "shift+tab", "left", "h":
		m.confirmBtn = (m.confirmBtn - 1 + 2) % 2
		return m, nil
	case "enter":
		if m.confirmBtn == 0 {
			m.saved = true
		} else {
			m.saved = false
		}
		return m, tea.Quit
	case "esc":
		m.confirmQuit = false
		return m, nil
	}
	return m, nil
}

func (m *Model) handleOverlayKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.overlay == overlayDetail {
		switch msg.String() {
		case "up", "k", "down", "j", "pgup", "pgdown", "home", "g", "end", "G":
			m.scrollDetail(msg.String())
			return m, nil
		}
	}
	switch msg.String() {
	case "esc", "ctrl+c":
		m.closeOverlay()
		return m, nil
	case "?", "d":
		if m.overlay == overlayDetail {
			m.closeOverlay()
			return m, nil
		}
	case "up", "k":
		if (m.overlay == overlayChoice || m.overlay == overlayLanguage) && m.choiceCursor > 0 {
			m.choiceCursor--
		}
	case "down", "j":
		if (m.overlay == overlayChoice || m.overlay == overlayLanguage) && m.choiceCursor < len(m.choiceValues)-1 {
			m.choiceCursor++
		}
	case "home", "g":
		if m.overlay == overlayChoice || m.overlay == overlayLanguage {
			m.choiceCursor = 0
		}
	case "end", "G":
		if (m.overlay == overlayChoice || m.overlay == overlayLanguage) && len(m.choiceValues) > 0 {
			m.choiceCursor = len(m.choiceValues) - 1
		}
	case "enter":
		if m.overlay == overlayChoice && m.choiceCursor < len(m.choiceValues) {
			m.setValue(m.choiceOpt, m.choiceValues[m.choiceCursor])
		} else if m.overlay == overlayLanguage && m.choiceCursor < len(m.choiceValues) {
			if m.choiceCursor == 0 {
				m.language = languageEnglish
			} else {
				m.language = languageChinese
			}
		}
		m.closeOverlay()
	}
	return m, nil
}

func (m *Model) handleTreeKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	browsing := m.filterInput != "" && !m.filterActive

	if browsing && msg.String() == "enter" {
		pkg := ""
		if cur := m.currentTreeNode(); cur != nil && !cur.IsGroup {
			pkg = cur.PkgName
		}
		query := m.filterInput
		m.filterInput = ""
		m.rebuildFlat()
		if pkg == "" {
			return m, nil
		}
		m.jumpToMatch(pkg, m.matchedOptionIn(pkg, query))
		return m, nil
	}

	switch msg.String() {
	case "up", "k":
		m.moveTreeCursor(-1)
	case "down", "j":
		m.moveTreeCursor(1)
	case "left", "h":
		if cur := m.currentTreeNode(); cur != nil && len(cur.Children) > 0 && cur.Expanded {
			cur.Expanded = false
			m.rebuildFlat()
			m.ensureTreeCursorVisible()
		} else if !m.isGroupSelected() {
			m.stepUpstream()
		}
	case "right", "l":
		if cur := m.currentTreeNode(); cur != nil && len(cur.Children) > 0 && !cur.Expanded {
			cur.Expanded = true
			m.rebuildFlat()
			m.ensureTreeCursorVisible()
		} else if !m.isGroupSelected() && (len(m.visibleOptions()) > 0 || m.hasAdvancedToggleRow() || m.hasKConfig()) {
			m.focusArea = 1
		}
	case "[":
		if !m.isGroupSelected() {
			m.stepUpstream()
		}
	case "]":
		if !m.isGroupSelected() {
			m.stepDownstream()
		}
	case "{":
		if !m.isGroupSelected() {
			m.upEdgeIdx++
		}
	case "}":
		if !m.isGroupSelected() {
			m.downEdgeSelected = true
			m.downEdgeIdx++
		}
	case "enter", " ":
		if cur := m.currentTreeNode(); cur != nil && len(cur.Children) > 0 {
			cur.Expanded = !cur.Expanded
			m.rebuildFlat()
			m.ensureTreeCursorVisible()
		} else if !m.isGroupSelected() {
			m.focusArea = 1
		}
	case "z":
		m.collapseAll()
	case "Z":
		m.expandAll()
	case "H":
		m.hideEmptyPkgs = !m.hideEmptyPkgs
		m.rebuildFlat()
		if m.treeCursor >= len(m.flat) {
			m.treeCursor = max(0, len(m.flat)-1)
		}
		m.selectCurrentNode()
		m.ensureTreeCursorVisible()
	}
	return m, nil
}

func (m *Model) currentTreeNode() *TreeNode {
	if m.treeCursor >= 0 && m.treeCursor < len(m.flat) {
		return m.flat[m.treeCursor]
	}
	return nil
}

func (m *Model) isGroupSelected() bool {
	cur := m.currentTreeNode()
	return cur != nil && cur.IsGroup
}

func (m *Model) selectCurrentNode() {
	cur := m.currentTreeNode()
	if cur != nil && cur.PkgName != "" && !cur.IsGroup {
		m.selectedPkg = cur.PkgName
		m.buildOptionItems()
		m.optCursor = 0
		m.optOff = 0
		return
	}
	m.selectedPkg = ""
	m.optItems = nil
	m.optCursor = 0
	m.optOff = 0
}

func (m *Model) handleOptionsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	layout := m.optionRowIndices()
	visible := layout.visible
	advToggleIdx := layout.advToggleIdx
	presetIdx := layout.presetIdx
	menuconfigIdx := layout.menuconfigIdx

	if advToggleIdx >= 0 && m.optCursor == advToggleIdx && (msg.String() == "enter" || msg.String() == " ") {
		m.toggleAdvanced()
		return m, nil
	}

	if menuconfigIdx >= 0 && m.optCursor == menuconfigIdx && msg.String() == "enter" {
		if m.hasKConfigTree() && m.openKConfig(m.selectedPkg) {
			return m, nil
		}
		entries := m.ed().KConfigs[m.selectedPkg]
		m.menuconfigErr = nil
		m.runningMenuconfig = true
		m.saved = false
		return m, ensureConfigCmd(m.selectedPkg, entries, m.workDir, m.resolveMake())
	}

	if msg.String() == "enter" && m.optCursor < len(visible) {
		item := visible[m.optCursor]
		if item.Opt.Type() == api.OptionChoice && len(item.Opt.Values()) > 1 {
			m.openChoiceOverlay(item.Name, item.Opt.Values())
			return m, nil
		}
	}

	switch msg.String() {
	case "up", "k":
		m.moveOptionCursor(-1)
	case "down", "j":
		m.moveOptionCursor(1)
	case "r":
		if m.optCursor < len(visible) {
			m.resetOption(visible[m.optCursor].Name)
		}
	case "R":
		if m.optCursor < len(visible) {
			m.resetOptionToDefault(visible[m.optCursor].Name)
		}
	case "?", "d":
		if m.optCursor < len(visible) {
			m.openDetailOverlay(visible[m.optCursor])
		}
	case " ", "enter", "right", "l":
		m.handleOptionAction(visible, presetIdx, false, msg.String())
	case "left", "h":
		m.handleOptionAction(visible, presetIdx, true, msg.String())
	case "[":
		m.stepUpstream()
	case "]":
		m.stepDownstream()
	case "{":
		m.upEdgeIdx++
	case "}":
		m.downEdgeSelected = true
		m.downEdgeIdx++
	}
	return m, nil
}

func (m *Model) handleOptionAction(visible []OptionItem, presetIdx int, reverse bool, key string) {
	if presetIdx >= 0 && m.optCursor == presetIdx {
		presets := m.presetOptions()
		if len(presets) > 1 {
			current := m.currentPreset()
			idx := 0
			for i, p := range presets {
				if p == current {
					idx = i
					break
				}
			}
			if reverse {
				idx--
				if idx < 0 {
					idx = len(presets) - 1
				}
			} else {
				idx = (idx + 1) % len(presets)
			}
			m.selectPreset(presets[idx])
		}
		return
	}

	if m.optCursor >= len(visible) {
		return
	}

	item := visible[m.optCursor]
	switch item.Opt.Type() {
	case api.OptionBool:
		if key == "enter" || key == " " || key == "right" || key == "l" || key == "left" || key == "h" {
			current := m.getValue(item.Name)
			if b, ok := current.(bool); ok {
				m.setValue(item.Name, !b)
			} else {
				m.setValue(item.Name, true)
			}
		}
	case api.OptionChoice:
		choices := item.Opt.Values()
		if len(choices) < 2 {
			return
		}
		current := formatValue(m.getValue(item.Name))
		idx := 0
		for i, v := range choices {
			if v == current {
				idx = i
				break
			}
		}
		if reverse {
			idx--
			if idx < 0 {
				idx = len(choices) - 1
			}
		} else {
			idx = (idx + 1) % len(choices)
		}
		m.setValue(item.Name, choices[idx])
	case api.OptionString, api.OptionInt:
		if !reverse {
			m.editing = true
			m.editInput = formatValue(m.getValue(item.Name))
			m.editCursor = len(m.editInput)
		}
	}
}

func (m *Model) handleEditKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	visible := m.visibleOptions()
	if m.optCursor >= len(visible) {
		m.editing = false
		return m, nil
	}

	item := visible[m.optCursor]
	s := msg.String()

	switch s {
	case "esc":
		m.editing = false
		return m, nil
	case "enter":
		m.editing = false
		if m.editInput == formatValue(m.getValue(item.Name)) {
			return m, nil
		}
		switch item.Opt.Type() {
		case api.OptionString:
			m.setValue(item.Name, m.editInput)
		case api.OptionInt:
			val, ok := parseIntInput(m.editInput)
			if !ok {
				return m, nil
			}
			m.setValue(item.Name, val)
		}
		return m, nil
	case "left":
		if m.editCursor > 0 {
			_, sz := utf8.DecodeLastRuneInString(m.editInput[:m.editCursor])
			m.editCursor -= sz
		}
		return m, nil
	case "right":
		if m.editCursor < len(m.editInput) {
			_, sz := utf8.DecodeRuneInString(m.editInput[m.editCursor:])
			m.editCursor += sz
		}
		return m, nil
	case "home", "ctrl+a":
		m.editCursor = 0
		return m, nil
	case "end", "ctrl+e":
		m.editCursor = len(m.editInput)
		return m, nil
	case "backspace":
		if m.editCursor > 0 {
			_, sz := utf8.DecodeLastRuneInString(m.editInput[:m.editCursor])
			m.editInput = m.editInput[:m.editCursor-sz] + m.editInput[m.editCursor:]
			m.editCursor -= sz
		}
		return m, nil
	case "delete":
		if m.editCursor < len(m.editInput) {
			_, sz := utf8.DecodeRuneInString(m.editInput[m.editCursor:])
			m.editInput = m.editInput[:m.editCursor] + m.editInput[m.editCursor+sz:]
		}
		return m, nil
	case "ctrl+u":
		m.editInput = m.editInput[m.editCursor:]
		m.editCursor = 0
		return m, nil
	case "ctrl+k":
		m.editInput = m.editInput[:m.editCursor]
		return m, nil
	}

	if msg.Type != tea.KeyRunes {
		return m, nil
	}
	ch := string(msg.Runes)
	if item.Opt.Type() == api.OptionInt {
		if len(ch) != 1 {
			return m, nil
		}
		c := ch[0]
		if !((c >= '0' && c <= '9') || (c == '-' && m.editCursor == 0)) {
			return m, nil
		}
	}
	m.editInput = m.editInput[:m.editCursor] + ch + m.editInput[m.editCursor:]
	m.editCursor += len(ch)
	return m, nil
}

func (m *Model) startDescriptionEdit() {
	m.descEditing = true
	m.descInput = sanitizeDescription(m.ed().Desc)
	m.descCursor = len(m.descInput)
}

func (m *Model) handleDescEditKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := msg.String()
	switch s {
	case "esc":
		m.descEditing = false
		return m, nil
	case "enter":
		m.descEditing = false
		// 编辑框是单行、显示时折行；没改内容就不要用折行版本覆盖原文（原文可以含换行）。
		// 非法原文（例如旧版本写下的超长文本）仍要借这次编辑归一化。
		if _, err := config.ValidateDescription(m.ed().Desc); err != nil || m.descInput != sanitizeDescription(m.ed().Desc) {
			m.setDescription(m.descInput)
		}
		return m, nil
	case "left":
		if m.descCursor > 0 {
			_, sz := utf8.DecodeLastRuneInString(m.descInput[:m.descCursor])
			m.descCursor -= sz
		}
		return m, nil
	case "right":
		if m.descCursor < len(m.descInput) {
			_, sz := utf8.DecodeRuneInString(m.descInput[m.descCursor:])
			m.descCursor += sz
		}
		return m, nil
	case "home", "ctrl+a":
		m.descCursor = 0
		return m, nil
	case "end", "ctrl+e":
		m.descCursor = len(m.descInput)
		return m, nil
	case "backspace":
		if m.descCursor > 0 {
			_, sz := utf8.DecodeLastRuneInString(m.descInput[:m.descCursor])
			m.descInput = m.descInput[:m.descCursor-sz] + m.descInput[m.descCursor:]
			m.descCursor -= sz
		}
		return m, nil
	case "delete":
		if m.descCursor < len(m.descInput) {
			_, sz := utf8.DecodeRuneInString(m.descInput[m.descCursor:])
			m.descInput = m.descInput[:m.descCursor] + m.descInput[m.descCursor+sz:]
		}
		return m, nil
	case "ctrl+u":
		m.descInput = m.descInput[m.descCursor:]
		m.descCursor = 0
		return m, nil
	case "ctrl+k":
		m.descInput = m.descInput[:m.descCursor]
		return m, nil
	}

	if msg.Type != tea.KeyRunes {
		return m, nil
	}
	ch := string(descRunes(msg.Runes))
	if ch == "" {
		return m, nil
	}
	if utf8.RuneCountInString(m.descInput)+utf8.RuneCountInString(ch) > config.MaxDescriptionLength {
		return m, nil
	}
	m.descInput = m.descInput[:m.descCursor] + ch + m.descInput[m.descCursor:]
	m.descCursor += len(ch)
	return m, nil
}

func descRunes(runes []rune) []rune {
	var out []rune
	for _, r := range runes {
		if r == '\t' || r < 32 || r == 127 {
			continue
		}
		out = append(out, r)
	}
	return out
}

func sanitizeDescription(text string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\t' || r < 32 || r == 127 {
			return ' '
		}
		return r
	}, text)
	runes := []rune(cleaned)
	if len(runes) > config.MaxDescriptionLength {
		runes = runes[:config.MaxDescriptionLength]
	}
	return string(runes)
}

func (m *Model) setDescription(text string) {
	text, err := config.ValidateDescription(text)
	if err != nil {
		return
	}
	if m.multiUnit {
		for _, sc := range m.scopes {
			if sc.editor != nil {
				sc.editor.SetDescription(text)
			}
		}
		return
	}
	m.ed().SetDescription(text)
}

func parseIntInput(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	var val int
	if _, err := fmt.Sscanf(s, "%d", &val); err != nil {
		return 0, false
	}
	return val, true
}

func (m *Model) View() string {
	return m.layout().view
}

func (m *Model) renderHeader() string {
	header, _, _ := m.renderHeaderWithDesc(0, true)
	return header
}

func (m *Model) renderHeaderWithDesc(maxHeight int, includeDesc bool) (string, dialogRect, []scopeTabHitbox) {
	title := titleStyle.Padding(0).Render("◆ " + m.text(textVMakeConfiguration))

	var rightParts []string
	if m.workDir != "" {
		rightParts = append(rightParts, titlePathStyle.Render(m.workDir))
	}
	if m.hasAnyMultiUnitChanges() {
		n := m.totalModifiedCount()
		rightParts = append(rightParts, modifiedBadgeStyle.Render(m.textf(textModified, n)))
	}
	hm := m.headerSelector()
	rightPart := strings.Join(rightParts, "  ")

	leftContent := title
	if rightPart != "" {
		if lipgloss.Width(title)+2+lipgloss.Width(rightPart) <= hm.leftW {
			leftContent += lipgloss.PlaceHorizontal(hm.leftW-lipgloss.Width(title), lipgloss.Right, rightPart)
		} else {
			leftContent += "\n" + rightPart
		}
	}
	leftStyle := lipgloss.NewStyle().Width(hm.leftW)
	if maxHeight > 0 {
		leftStyle = leftStyle.MaxHeight(max(1, maxHeight-hm.style.GetVerticalFrameSize()))
	}
	left := leftStyle.Render(leftContent)
	topRow := lipgloss.JoinHorizontal(lipgloss.Top, left, "  ", hm.selector)
	headerContent := topRow
	var scopeTabs []scopeTabHitbox
	if m.multiUnit && hm.headerW > 0 {
		baseX := hm.style.GetBorderLeftSize() + hm.style.GetPaddingLeft()
		baseY := hm.style.GetBorderTopSize() + hm.style.GetPaddingTop() + lipgloss.Height(headerContent)
		if scopeBar, tabs := m.renderScopeBar(hm.headerW, baseX, baseY); scopeBar != "" {
			headerContent += "\n" + scopeBar
			scopeTabs = tabs
		}
	}

	var descRect dialogRect
	if includeDesc && hm.headerW > 0 {
		descLine := m.renderDescriptionRow(hm.headerW)
		descRect = dialogRect{
			x:      hm.style.GetBorderLeftSize() + hm.style.GetPaddingLeft(),
			y:      hm.style.GetBorderTopSize() + hm.style.GetPaddingTop() + lipgloss.Height(headerContent),
			width:  hm.headerW,
			height: 1,
		}
		headerContent = headerContent + "\n" + descLine
	}

	return hm.style.Render(headerContent), descRect, scopeTabs
}

func (m *Model) descriptionLabel(contentWidth int) string {
	base := m.text(textDescription)
	if m.configFile == "" {
		return base + ":"
	}
	full := fmt.Sprintf("%s [%s]:", base, m.configFile)
	if contentWidth-lipgloss.Width(full)-1 >= 16 {
		return full
	}
	short := fmt.Sprintf("%s [%s]:", base, filepath.Base(m.configFile))
	if contentWidth-lipgloss.Width(short)-1 >= 16 {
		return short
	}
	return base + ":"
}

func (m *Model) renderDescriptionRow(contentWidth int) string {
	label := m.descriptionLabel(contentWidth)
	valueWidth := contentWidth - lipgloss.Width(label) - 1
	if valueWidth < 1 {
		return lipgloss.NewStyle().MaxWidth(contentWidth).Render(groupStyle.Render(truncateDisplay(label, contentWidth)))
	}
	var value string
	switch {
	case m.descEditing:
		value = inputStyle.Render(truncateDisplay(renderEditField(m.descInput, m.descCursor), valueWidth))
	case m.ed().Desc != "":
		value = optionDescStyle.Render(truncateDisplay(sanitizeDescription(m.ed().Desc), valueWidth))
	default:
		value = optionDescStyle.Render(truncateDisplay(m.text(textDescriptionNotSet), valueWidth))
	}
	line := groupStyle.Render(label) + " " + value
	return lipgloss.NewStyle().MaxWidth(contentWidth).Render(line)
}

type rowKind int

const (
	rowGroup rowKind = iota
	rowOption
	rowAdvancedToggle
	rowPreset
	rowMenuconfig
)

type optionRow struct {
	kind   rowKind
	text   string
	navIdx int
	item   OptionItem
}

func (m *Model) renderOptionAligned(item OptionItem, selected bool, nameW, valW int) string {
	name := item.Name
	desc := item.Opt.Description()
	bg := func(s lipgloss.Style) lipgloss.Style {
		if selected {
			return s.Background(colorHighlight)
		}
		return s
	}
	space := func(n int) string {
		if n <= 0 {
			return ""
		}
		s := strings.Repeat(" ", n)
		if selected {
			return selectedRowStyle.Render(s)
		}
		return s
	}

	isConflict := m.isToolchainConflict(item.Name)
	var derivedOwner, globalDerivedTag string
	var isDerived bool
	if m.selectedPkg == GlobalPkgName {
		globalDerivedTag, _, isDerived = m.globalOptionDerivedInfo(item.Name)
	} else {
		derivedOwner, isDerived = m.optionDerivedBy(m.selectedPkg, item.Name)
	}
	marker := space(1)
	if isConflict {
		marker = bg(conflictValueStyle).Render("!")
	} else if m.isOptionModified(item.Name) {
		marker = bg(modifiedMarkStyle).Render("*")
	} else if m.ed().IsExplicit(m.selectedPkg, item.Name) {
		marker = bg(explicitMarkStyle).Render("•")
	} else if isDerived {
		marker = bg(derivedMarkStyle).Render("←")
	}

	var val string
	valPlainCols := 0
	if m.editing && selected {
		switch item.Opt.Type() {
		case api.OptionString, api.OptionInt:
			ef := renderEditField(m.editInput, m.editCursor)
			valPlainCols = lipgloss.Width(ef)
			val = bg(inputStyle).Render(ef)
		}
	} else if isConflict {
		cv := m.text(textConflictValue)
		valPlainCols = lipgloss.Width(cv)
		val = bg(conflictValueStyle).Render(cv)
	} else {
		switch item.Opt.Type() {
		case api.OptionBool:
			valPlainCols = 1
			v := m.getValue(item.Name)
			if b, ok := v.(bool); ok && b {
				val = bg(checkboxStyle).Render("●")
			} else {
				val = bg(checkboxEmptyStyle).Render("○")
			}
		case api.OptionString, api.OptionInt:
			fv := formatValue(m.getValue(item.Name))
			valPlainCols = lipgloss.Width(fv)
			val = bg(inputStyle).Render(fv)
		case api.OptionChoice:
			fv := fmt.Sprintf("◀ %s ▶", formatValue(m.getValue(item.Name)))
			valPlainCols = lipgloss.Width(fv)
			val = bg(dropdownStyle).Render(fv)
		}
	}

	namePad := fmt.Sprintf("%-*s", nameW, name)
	valPadCols := max(0, valW-valPlainCols)
	valRendered := val + space(valPadCols)

	prefixCols := 2 + lipgloss.Width(namePad) + 2 + max(valW, valPlainCols) + 2
	availDesc := m.optionsContentWidth() - prefixCols

	shownDesc := desc
	var descRendered string
	descCols := 0
	if m.editing && selected {
		if def := m.defaultFor(item.Name); def != nil {
			shownDesc = fmt.Sprintf("(default: %s)", formatValue(def))
		}
		if availDesc >= 12 {
			shownDesc = truncateDisplay(shownDesc, availDesc)
		}
		descCols = lipgloss.Width(shownDesc)
		descRendered = bg(optionDescStyle).Render(shownDesc)
	} else {
		var tagPlainParts []string
		var tagRenderedParts []string
		if m.multiUnit {
			if provPlain := m.optionProvenanceBadge(m.selectedPkg, item.Name); provPlain != "" {
				tagPlainParts = append(tagPlainParts, provPlain)
				tagRenderedParts = append(tagRenderedParts, bg(explicitMarkStyle).Render(provPlain))
			}
		}
		if isDerived && globalDerivedTag != "" {
			tagPlainParts = append(tagPlainParts, globalDerivedTag)
			tagRenderedParts = append(tagRenderedParts, bg(derivedFromStyle).Render(globalDerivedTag))
		} else if isDerived && derivedOwner != "" {
			ownerPlain := "[← " + shortPkgDisplayName(derivedOwner, m.localPkgSet) + "]"
			tagPlainParts = append(tagPlainParts, ownerPlain)
			tagRenderedParts = append(tagRenderedParts, bg(derivedFromStyle).Render(ownerPlain))
		}
		if len(tagPlainParts) > 0 {
			tagPlain := strings.Join(tagPlainParts, " ")
			tagRendered := strings.Join(tagRenderedParts, space(1))
			if shownDesc != "" {
				rem := availDesc - lipgloss.Width(tagPlain) - 1
				if availDesc >= 14 && rem >= 4 {
					shownDesc = truncateDisplay(shownDesc, rem)
				}
				descCols = lipgloss.Width(tagPlain) + 1 + lipgloss.Width(shownDesc)
				descRendered = tagRendered + space(1) + bg(optionDescStyle).Render(shownDesc)
			} else {
				descCols = lipgloss.Width(tagPlain)
				descRendered = tagRendered
			}
		} else {
			if availDesc >= 12 {
				shownDesc = truncateDisplay(shownDesc, availDesc)
			}
			descCols = lipgloss.Width(shownDesc)
			descRendered = bg(optionDescStyle).Render(shownDesc)
		}
	}

	var nameRendered string
	if selected {
		nameRendered = bg(selectedOptStyle).Render(namePad)
	} else {
		nameRendered = optionNameStyle.Render(namePad)
	}

	line := marker + space(1) + nameRendered + space(2) + valRendered + space(2) + descRendered
	if selected {
		tail := m.optionsContentWidth() - (prefixCols + descCols)
		if tail > 0 {
			line += space(tail)
		}
	}
	return line
}

func renderEditField(input string, cursor int) string {
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(input) {
		cursor = len(input)
	}
	return input[:cursor] + "▎" + input[cursor:]
}

func truncateDisplay(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	var out strings.Builder
	width := 0
	for _, r := range s {
		runeWidth := lipgloss.Width(string(r))
		if width+runeWidth > max-1 {
			break
		}
		out.WriteRune(r)
		width += runeWidth
	}
	return out.String() + "…"
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	out := []rune{}
	for _, r := range s {
		if len(out) == max-1 {
			break
		}
		out = append(out, r)
	}
	out = append(out, '…')
	return string(out)
}

func (m *Model) renderAdvancedToggleRow(selected bool) string {
	var label string
	var style lipgloss.Style
	if hiddenAdv := m.hiddenAdvancedCount(); hiddenAdv > 0 {
		label = m.textf(textShowAdvancedRow, hiddenAdv)
		style = languageSelectorStyle
	} else {
		label = m.textf(textHideAdvancedRow, m.advancedOptionCount())
		style = optionNameStyle.Bold(true)
	}
	if selected {
		text := style.Background(colorHighlight).Render("  " + label)
		if tail := m.optionsContentWidth() - lipgloss.Width(text); tail > 0 {
			text += selectedRowStyle.Render(strings.Repeat(" ", tail))
		}
		return text
	}
	return "  " + style.Render(label)
}

func (m *Model) renderPresetRow(selected bool, nameW, valW int) string {
	presetName := m.currentPreset()
	name := m.text(textPreset)
	namePad := fmt.Sprintf("%-*s", nameW, name)
	val := dropdownStyle.Render(fmt.Sprintf("◀ %s ▶", presetName))

	var line string
	if selected {
		nameRendered := selectedOptStyle.Render(namePad)
		line = fmt.Sprintf("  %s  %s", nameRendered, val)
		line = selectedRowStyle.Render(line)
	} else {
		nameRendered := optionNameStyle.Render(namePad)
		line = fmt.Sprintf("  %s  %s", nameRendered, val)
	}
	return line
}

func (m *Model) renderMenuconfigRow(selected bool, nameW int) string {
	name := "menuconfig"
	descText := m.text(textRunMenuconfig)
	if m.hasKConfigTree() {
		name = "kconfig"
		descText = m.text(textEditKconfig)
	}
	namePad := fmt.Sprintf("%-*s", nameW, name)
	desc := optionDescStyle.Render("▸ " + descText)

	var line string
	if selected {
		nameRendered := selectedOptStyle.Render(namePad)
		line = fmt.Sprintf("  %s  %s", nameRendered, desc)
		line = selectedRowStyle.Render(line)
	} else {
		nameRendered := optionNameStyle.Render(namePad)
		line = fmt.Sprintf("  %s  %s", nameRendered, desc)
	}
	return line
}

func (m *Model) renderFooter() string {
	return m.renderFooterWithin(0)
}

func (m *Model) renderFooterWithin(maxHeight int) string {
	var helpText string
	if m.filterActive {
		helpText = renderHelpEntries([]helpEntry{
			{"Enter", m.text(textConfirmMatch)}, {"Backspace", m.text(textDelete)}, {"Esc", m.text(textCancel)},
		})
	} else if m.filterInput != "" {
		helpText = renderHelpEntries([]helpEntry{
			{"↑↓", m.text(textPickMatch)}, {"Enter", m.text(textJump)}, {"/", m.text(textRefine)}, {"Esc", m.text(textClear)},
		})
	} else if m.editing || m.descEditing {
		helpText = renderHelpEntries([]helpEntry{
			{"←→", m.text(textMoveCursor)}, {"Home/End", m.text(textJump)}, {"Backspace", m.text(textDelete)},
			{"Enter", m.text(textConfirm)}, {"Esc", m.text(textCancel)},
		})
	} else if m.focusArea == 0 {
		entries := []helpEntry{
			{"↑↓", m.text(textNavigate)}, {"[]", m.text(textStepDeps)}, {"{}", m.text(textCycleEdges)}, {"←→", m.text(textCollapseExpand)},
			{"/", m.text(textSearch)}, {"z/Z", m.text(textCollapseExpandAll)}, {"H", m.text(textHideEmpty)},
		}
		if m.multiUnit {
			entries = append(entries, helpEntry{"<>/1-9", m.text(textSwitchScope)})
		}
		if m.projectHasAdvancedOptions() {
			entries = append(entries, helpEntry{"a", m.text(textAllOptions)})
		}
		entries = append(entries,
			helpEntry{"D", m.text(textDescriptionEdit)}, helpEntry{"Tab", m.text(textOptions)},
			helpEntry{"Ctrl+S", m.text(textSave)}, helpEntry{"Esc", m.text(textCancel)},
		)
		helpText = renderHelpEntries(entries)
	} else {
		entries := []helpEntry{
			{"↑↓", m.text(textNavigate)}, {"←→", m.text(textCycleValue)}, {"Space/Enter", m.text(textEdit)},
			{"[]", m.text(textStepDeps)}, {"{}", m.text(textCycleEdges)}, {"r", m.text(textReset)}, {"R", m.text(textDefault)},
		}
		if m.multiUnit {
			entries = append(entries, helpEntry{"<>/1-9", m.text(textSwitchScope)})
		}
		if m.projectHasAdvancedOptions() {
			entries = append(entries, helpEntry{"a", m.text(textAllOptions)})
		}
		entries = append(entries,
			helpEntry{"?", m.text(textDetail)}, helpEntry{"D", m.text(textDescriptionEdit)},
			helpEntry{"Tab", m.text(textPackages)}, helpEntry{"Ctrl+S", m.text(textSave)}, helpEntry{"Esc", m.text(textBack)},
		)
		helpText = renderHelpEntries(entries)
	}

	if m.hasAnyMultiUnitChanges() {
		n := m.totalModifiedCount()
		badge := m.textf(textModified, n)
		helpText += "  " + modifiedBadgeStyle.Render(badge)
	}
	if m.menuconfigErr != nil {
		helpText += "\n" + m.menuconfigErr.Error()
	}
	if diagnostics := m.toolchainDiagnostics(); diagnostics != "" {
		helpText += "\n" + diagnostics
	}

	footerStyle := footerBorderStyle().Width(m.width - 4)
	if maxHeight > 0 {
		contentWidth := max(1, footerStyle.GetWidth()-footerStyle.GetHorizontalFrameSize())
		contentHeight := max(1, maxHeight-footerStyle.GetVerticalFrameSize())
		helpText = lipgloss.NewStyle().Width(contentWidth).MaxHeight(contentHeight).Render(helpText)
	}
	return footerStyle.Render(helpText)
}

type helpEntry struct {
	key string
	act string
}

func renderHelpEntries(entries []helpEntry) string {
	var parts []string
	for _, e := range entries {
		parts = append(parts, helpKeyStyle.Render(e.key)+" "+e.act)
	}
	return strings.Join(parts, helpSepStyle.Render(" │ "))
}
