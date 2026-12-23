package tui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

type ConfigResult struct {
	Saved   bool
	Session *config.ConfigSession
}

func (r *ConfigResult) Commit(publish func(*config.ResolvedProjectConfig) error) (*config.ConfigFile, error) {
	if r == nil || r.Session == nil {
		return nil, nil
	}
	return r.Session.Commit(publish)
}

func Run(in Input) (*ConfigResult, error) {
	if in.Save == nil {
		return nil, fmt.Errorf("configuration editor requires a save callback")
	}
	m := NewModel(in)
	defer m.stopGuideJob()
	p := tea.NewProgram(&m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := p.Run(); err != nil {
		return nil, err
	}
	return m.result(), nil
}

func (m *Model) result() *ConfigResult {
	return &ConfigResult{
		Saved:   m.saved,
		Session: m.sess(),
	}
}

func (m *Model) Init() tea.Cmd {
	return nil
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	defer m.syncScroll()
	switch msg := msg.(type) {
	case guideDone:
		m.finishGuide(msg)
		return m, nil
	case menuconfigDone:
		ed := m.sess().Scope(msg.unit)
		if ed == nil {
			m.runningMenuconfig = false
			m.menuconfigErr = fmt.Errorf("unknown Kconfig unit %q", msg.unit)
			return m, nil
		}
		m.runningMenuconfig = false
		if msg.err == nil && ed.KConfigInput(msg.pkgName) != msg.input {
			msg.err = fmt.Errorf("Kconfig draft changed during editing")
		}
		ed.RecordKConfigError(msg.pkgName, msg.err)
		if msg.err == nil && msg.text != "" {
			ed.SetKConfigText(msg.pkgName, msg.text)
		}
		m.menuconfigErr = m.sess().CaptureError()
		return m, nil
	case tea.KeyMsg:
		if m.inputRestricted() {
			if msg.Type == tea.KeyCtrlC && !m.sess().HasChanges() && !m.descEditing && !m.editing && m.kconfig == nil && !m.runningMenuconfig {
				return m, tea.Quit
			}
			return m, nil
		}
		return m.handleKey(msg)
	case tea.MouseMsg:
		if m.inputRestricted() {
			return m, nil
		}
		return m.handleMouse(msg)
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if m.kconfig != nil {
			m.kconfig.clampScroll(m.kconfigBodyHeight())
		}
		if !tooSmallSize(m.width, m.height) && m.ed().DisabledReason() == "" {
			m.ensureTreeCursorVisible()
		}
		return m, nil
	}
	return m, nil
}

func (m *Model) inputRestricted() bool {
	if tooSmallSize(m.width, m.height) {
		return true
	}
	if !m.modalKind().hidesOnTinyLayout() {
		return false
	}
	return m.layout().tooSmall
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.modalKind() {
	case modalTooSmall:
		return m, nil
	case modalKConfig:
		return m.handleKConfigKey(msg)
	case modalGuide:
		return m, m.trialAction(msg.String())
	case modalConfirmQuit:
		return m.confirmAction(msg.String())
	case modalOverlayChoice, modalOverlayDetail, modalOverlayLanguage, modalOverlayScopes, modalOverlayChanges, modalOverlayHelp, modalOverlayFailure:
		return m.handleOverlayKey(msg)
	case modalReadOnly:
		return m.handleReadOnlyKey(msg)
	case modalEditing:
		return m.handleEditKey(msg)
	case modalDescEditing:
		return m.handleDescEditKey(msg)
	case modalRunningMenuconfig:
		return m, nil
	case modalFilterActive:
		return m.handleFilterKey(msg)
	case modalFilterInput:
		return m.handleFilterResultKey(msg)
	default:
		return m.handleNormalKey(msg)
	}
}

func (m *Model) handleReadOnlyKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "u", "<", ">", "1", "2", "3", "4", "5", "6", "7", "8", "9", "q", "esc", "ctrl+c":
	default:
		return m, nil
	}
	if m.guideKeyAction(msg.String()) {
		return m, nil
	}
	return m.handleMainKey(msg)
}

func (m *Model) handleNormalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() != " " {
		m.statusNotice = ""
	}
	if m.guide.enabled && m.disabledReason() == "" {
		switch msg.String() {
		case "e":
			if m.guideAvailable() {
				return m, m.startGuide(false)
			}
		case "ctrl+k":
			return m, m.startGuide(true)
		case "U":
			m.publishGuide(true)
			return m, nil
		}
	}
	if m.guideKeyAction(msg.String()) {
		return m, nil
	}
	return m.handleMainKey(msg)
}

func (m *Model) handleFilterResultKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.endSearch()
	case "enter":
		m.chooseSearchResult()
	case "down", "j":
		m.moveTreeCursor(1)
	case "up", "k":
		m.moveTreeCursor(-1)
	case "/":
		m.filterActive = true
	}
	return m, nil
}

func (m *Model) handleMainKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "f1":
		m.overlay = overlayHelp
		m.detailOff = 0
		return m, nil
	case "ctrl+d":
		m.showChanges()
		return m, nil
	case "u":
		indices := m.unitScopeIndices()
		if m.isMultiUnit() && len(indices) > 0 {
			allScopes := m.sess().Scopes()
			var values []string
			for pos, sessIdx := range indices {
				values = append(values, m.scopeOverlayLabel(pos, allScopes[sessIdx]))
			}
			m.openListOverlay(overlayScopes, "", values, m.activeUnitPos())
		}
		return m, nil
	case "<":
		if m.isMultiUnit() {
			m.SwitchScope(m.activeUnitPos() - 1)
			return m, nil
		}
	case ">":
		if m.isMultiUnit() {
			m.SwitchScope(m.activeUnitPos() + 1)
			return m, nil
		}
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		if m.isMultiUnit() {
			idx := int(msg.String()[0] - '1')
			if idx >= 0 && idx < len(m.unitScopeIndices()) {
				m.SwitchScope(idx)
				return m, nil
			}
		}
	case "q", "ctrl+c":
		return m.requestCancel()
	case "ctrl+s":
		return m.requestSave()
	case "/":
		origin := m.position()
		m.searchOrigin = &origin
		m.focusArea = 0
		m.filterActive = true
		m.rebuildFlat()
		return m, nil
	case "esc":
		if m.focusArea == 0 {
			return m.requestCancel()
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
	case "E":
		if m.activateOrLocateInactiveUnit() {
			return m, nil
		}
	case "a":
		m.toggleAdvanced()
		return m, nil
	}
	if m.focusArea == 0 {
		return m.handleTreeKey(msg)
	}
	if m.guidePage() != guideOptions {
		return m, nil
	}
	return m.handleOptionsKey(msg)
}

func (m *Model) toggleAdvanced() {
	curOpt := m.selectedOptionName()
	toggle := m.optionRowIndices().advToggleIdx == m.optCursor
	m.showAdvanced = !m.showAdvanced
	if toggle {
		m.optCursor = m.optionRowIndices().advToggleIdx
	} else {
		m.locateOption(curOpt, m.optCursor)
	}
	m.syncScroll()
}

func (m *Model) handleFilterKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.endSearch()
		return m, nil
	case "enter":
		query := m.filterInput
		if m.filteredMatchCount() <= 1 {
			if query == "" {
				m.endSearch()
				return m, nil
			}
			scopeIdx, pkg, opt := m.findFirstGlobalMatch(query)
			if pkg == "" {
				return m, nil
			}
			m.endSearch()
			if scopeIdx >= 0 && scopeIdx != m.activeUnitPos() {
				m.SwitchScope(scopeIdx)
			}
			m.jumpToMatch(pkg, opt)
		} else {
			m.filterActive = false
			m.focusArea = 0
			if len(m.flat) > 0 {
				ed := m.ed()
				m.treeCursor = max(0, m.findFlatIndex(func(n *TreeNode) bool {
					sc := ed
					if n.ScopeName != "" {
						if target := m.sess().Scope(n.ScopeName); target != nil {
							sc = target
						}
					}
					return nodeDirectMatchWithDesc(n, query, sc.Options, sc.GlobalOptions, m.pkgDescriptions)
				}))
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
	kind := m.modalKind()
	if kind == modalTooSmall || kind == modalKConfig {
		return m, nil
	}
	if kind == modalGuide {
		return m, m.trialMouse(msg)
	}
	if tooSmallSize(m.width, m.height) || msg.X < 0 || msg.Y < 0 || msg.X >= m.width || msg.Y >= m.height {
		return m, nil
	}
	if !mouseLeftPress(msg) && mouseWheel(msg) == 0 {
		return m, nil
	}
	s := m.layout()
	switch kind {
	case modalConfirmQuit:
		return m.handleConfirmMouse(msg, s)
	case modalOverlayChoice, modalOverlayDetail, modalOverlayLanguage, modalOverlayScopes, modalOverlayChanges, modalOverlayHelp, modalOverlayFailure:
		return m.handleOverlayMouse(msg, s)
	case modalEditing:
		return m.handleEditingMouse(msg, s)
	case modalDescEditing:
		return m.handleDescriptionMouse(msg, s)
	case modalFilterActive, modalRunningMenuconfig:
		return m, nil
	}

	mx, my := msg.X, msg.Y
	if kind == modalFilterInput {
		if mx < s.treeW && mouseLeftPress(msg) {
			for _, row := range s.treeRows {
				if my >= row.y && my < row.y+row.height {
					m.treeCursor = row.index
					m.chooseSearchResult()
					break
				}
			}
		}
		return m, nil
	}
	if handled, cmd := m.guideMouse(msg, s); handled {
		return m, cmd
	}
	if m.ed().DisabledReason() == "" && mouseLeftPress(msg) && s.advancedToggle.contains(mx, my) {
		m.toggleAdvanced()
		return m, nil
	}
	if mouseLeftPress(msg) && s.languageSelector.contains(mx, my) {
		m.openLanguageSelector()
		return m, nil
	}
	if m.ed().DisabledReason() == "" && mouseLeftPress(msg) && s.descRow.contains(mx, my) {
		m.startDescriptionEdit()
		return m, nil
	}
	if m.ed().DisabledReason() == "" && mouseLeftPress(msg) && s.unitBanner.contains(mx, my) {
		if m.activateOrLocateInactiveUnit() {
			return m, nil
		}
	}
	if mouseLeftPress(msg) && m.isMultiUnit() {
		for _, tab := range s.scopeTabs {
			if tab.rect.contains(mx, my) {
				m.SwitchScope(tab.idx)
				return m, nil
			}
		}
	}
	if m.ed().DisabledReason() != "" || my < s.headerH || my >= s.headerH+s.mainH {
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
					m.activateTree()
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

func (m *Model) handleOverlayKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	return m.overlayAction(msg.String())
}

func (m *Model) overlayAction(action string) (tea.Model, tea.Cmd) {
	kind := m.modalKind()
	if kind == modalOverlayFailure {
		switch action {
		case "l", "q", "y":
			return m.failureAction(action)
		case "ctrl+d":
			m.showChanges()
			return m, nil
		}
	}
	if kind.scrollableOverlay() {
		switch action {
		case "up", "k", "down", "j", "pgup", "pgdown", "home", "g", "end", "G":
			m.scrollDetail(action)
			return m, nil
		}
	}
	if kind.isOverlay() && !kind.scrollableOverlay() {
		if next, ok := stepListKey(action, m.choiceCursor, 0, max(0, len(m.choiceValues)-1), true); ok {
			m.choiceCursor = next
			return m, nil
		}
	}
	switch action {
	case "esc", "ctrl+c":
		m.closeOverlay()
		return m, nil
	case "?", "d":
		if kind == modalOverlayDetail {
			m.closeOverlay()
			return m, nil
		}
	case "enter":
		switch kind {
		case modalOverlayChanges:
			m.locateChange()
			return m, nil
		case modalOverlayScopes:
			m.SwitchScope(m.choiceCursor)
		case modalOverlayChoice:
			if m.choiceCursor < len(m.choiceValues) {
				name, value := m.choiceOpt, m.choiceValues[m.choiceCursor]
				m.closeOverlay()
				m.setValue(name, value)
				return m, nil
			}
		case modalOverlayLanguage:
			if m.choiceCursor < len(m.choiceValues) {
				if m.choiceCursor == 0 {
					m.language = languageEnglish
				} else {
					m.language = languageChinese
				}
			}
		}
		m.closeOverlay()
	}
	return m, nil
}

func (m *Model) handleTreeKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		m.moveTreeCursor(-1)
	case "down", "j":
		m.moveTreeCursor(1)
	case "left", "h":
		if cur := m.currentTreeNode(); cur != nil && len(cur.Children) > 0 && cur.Expanded {
			cur.Expanded = false
			if cur.IsGroup {
				m.recordGroupExpanded(cur.PkgName, false)
			}
			m.rebuildFlat()
			m.ensureTreeCursorVisible()
		} else if !m.isGroupSelected() {
			m.stepUpstream()
		}
	case "right", "l":
		if cur := m.currentTreeNode(); cur != nil && len(cur.Children) > 0 && !cur.Expanded {
			cur.Expanded = true
			if cur.IsGroup {
				m.recordGroupExpanded(cur.PkgName, true)
			}
			m.rebuildFlat()
			m.ensureTreeCursorVisible()
		} else if !m.isGroupSelected() && m.totalOptRows() > 0 {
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
	case "enter":
		m.activateTree()
	case " ":
		m.spaceOnTree()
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

func (m *Model) spaceOnTree() {
	cur := m.currentTreeNode()
	if cur == nil {
		return
	}
	if cur.IsGroup {
		cur.Expanded = !cur.Expanded
		m.recordGroupExpanded(cur.PkgName, cur.Expanded)
		m.rebuildFlat()
		m.ensureTreeCursorVisible()
		return
	}
	if cur.PkgName == GlobalPkgName {
		m.focusArea = 1
		return
	}
	m.triggerDirectToggle(cur.PkgName)
}

func (m *Model) selectCurrentNode() {
	m.guide.cursor = 0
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
	enableToggleIdx := layout.enableToggleIdx
	advToggleIdx := layout.advToggleIdx
	menuconfigIdx := layout.menuconfigIdx

	if enableToggleIdx >= 0 && m.optCursor == enableToggleIdx && (msg.String() == "enter" || msg.String() == " ") {
		m.triggerDirectToggle(m.selectedPkg)
		return m, nil
	}
	if advToggleIdx >= 0 && m.optCursor == advToggleIdx && (msg.String() == "enter" || msg.String() == " ") {
		m.toggleAdvanced()
		return m, nil
	}

	if menuconfigIdx >= 0 && m.optCursor == menuconfigIdx && msg.String() == "ctrl+x" && m.menuconfigErr != nil {
		m.ed().RecordKConfigError(m.selectedPkg, nil)
		m.menuconfigErr = m.sess().CaptureError()
		return m, nil
	}
	if msg.String() == "enter" {
		return m.activateOption()
	}

	switch msg.String() {
	case "up", "k":
		m.moveOptionCursor(-1)
	case "down", "j":
		m.moveOptionCursor(1)
	case "r":
		if item, ok := layout.optionAt(m.optCursor); ok {
			m.resetOption(item.Name)
		}
	case "R":
		if item, ok := layout.optionAt(m.optCursor); ok {
			m.resetOptionToDefault(item.Name)
		}
	case "w":
		if item, ok := layout.optionAt(m.optCursor); ok {
			m.toggleOptionWriteScope(item.Name)
		}
	case "?", "d":
		if item, ok := layout.optionAt(m.optCursor); ok {
			m.openDetailOverlay(item)
		}
	case " ", "right", "l":
		m.handleOptionAction(layout, false, msg.String())
	case "left", "h":
		m.handleOptionAction(layout, true, msg.String())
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

func cycleChoice(choices []string, current string, reverse bool) (string, bool) {
	if len(choices) < 2 {
		return "", false
	}
	idx := max(0, slices.Index(choices, current))
	delta := 1
	if reverse {
		delta = -1
	}
	return choices[wrapIndex(idx+delta, len(choices))], true
}

func (m *Model) handleOptionAction(layout optionRowLayout, reverse bool, key string) {
	if layout.presetIdx >= 0 && m.optCursor == layout.presetIdx {
		if next, ok := cycleChoice(m.presetOptions(), m.currentPreset(), reverse); ok {
			m.selectPreset(next)
		}
		return
	}

	item, ok := layout.optionAt(m.optCursor)
	if !ok {
		return
	}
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
		if next, ok := cycleChoice(item.Opt.Values(), formatValue(m.getValue(item.Name)), reverse); ok {
			m.setValue(item.Name, next)
		}
	case api.OptionString, api.OptionInt:
		if !reverse {
			m.editing = true
			m.editInput = formatValue(m.getValue(item.Name))
			m.editCursor = len(m.editInput)
		}
	}
}

func applyLineEditKey(key string, buf *string, cursor *int) bool {
	switch key {
	case "left":
		if *cursor > 0 {
			_, sz := utf8.DecodeLastRuneInString((*buf)[:*cursor])
			*cursor -= sz
		}
	case "right":
		if *cursor < len(*buf) {
			_, sz := utf8.DecodeRuneInString((*buf)[*cursor:])
			*cursor += sz
		}
	case "home", "ctrl+a":
		*cursor = 0
	case "end", "ctrl+e":
		*cursor = len(*buf)
	case "backspace":
		if *cursor > 0 {
			_, sz := utf8.DecodeLastRuneInString((*buf)[:*cursor])
			*buf = (*buf)[:*cursor-sz] + (*buf)[*cursor:]
			*cursor -= sz
		}
	case "delete":
		if *cursor < len(*buf) {
			_, sz := utf8.DecodeRuneInString((*buf)[*cursor:])
			*buf = (*buf)[:*cursor] + (*buf)[*cursor+sz:]
		}
	case "ctrl+u":
		*buf = (*buf)[*cursor:]
		*cursor = 0
	case "ctrl+k":
		*buf = (*buf)[:*cursor]
	default:
		return false
	}
	return true
}

func insertAtCursor(buf *string, cursor *int, text string) {
	*buf = (*buf)[:*cursor] + text + (*buf)[*cursor:]
	*cursor += len(text)
}

func (m *Model) handleEditKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	item, ok := m.optionRowIndices().optionAt(m.optCursor)
	if !ok {
		m.editing = false
		return m, nil
	}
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
			if err := api.ValidateOptionValue(item.Opt, val); err != nil {
				m.showFailure(err)
				return m, nil
			}
			m.setValue(item.Name, val)
		}
		return m, nil
	}
	if applyLineEditKey(s, &m.editInput, &m.editCursor) || msg.Type != tea.KeyRunes {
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
	insertAtCursor(&m.editInput, &m.editCursor, ch)
	return m, nil
}

func (m *Model) startDescriptionEdit() {
	m.descEditing = true
	m.descInput = sanitizeDescription(m.sess().Description())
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
		desc := m.sess().Description()
		if _, err := config.ValidateDescription(desc); err != nil || m.descInput != sanitizeDescription(desc) {
			m.setDescription(m.descInput)
		}
		return m, nil
	}
	if applyLineEditKey(s, &m.descInput, &m.descCursor) || msg.Type != tea.KeyRunes {
		return m, nil
	}
	ch := string(descRunes(msg.Runes))
	if ch == "" || utf8.RuneCountInString(m.descInput)+utf8.RuneCountInString(ch) > config.MaxDescriptionLength {
		return m, nil
	}
	insertAtCursor(&m.descInput, &m.descCursor, ch)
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
	m.sess().SetDescription(text)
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
	header, _, _, _ := m.renderHeaderWithDesc(0, true)
	return header
}

func (m *Model) formatActivatorPkg(pkg string) string {
	if pkg == "" || pkg == GlobalPkgName {
		return m.text(textGlobal)
	}
	return shortPkgDisplayName(pkg, m.localPkgSet)
}

func (m *Model) inactiveUnitBannerText() (string, bool) {
	if !m.isMultiUnit() || m.ed() == nil || !m.ed().InactiveUnit() {
		return "", false
	}
	acts := m.sess().InactiveUnitActivators(m.ed().Name())
	if len(acts) == 0 {
		return m.text(textUnitInactiveBanner), false
	}
	act := acts[0]
	pkgLabel := m.formatActivatorPkg(act.Package)
	if len(acts) == 1 && act.AutoSet {
		return m.textf(
			textUnitInactiveAutoBanner,
			act.CallerUnit,
			pkgLabel,
			act.Option,
			formatValue(act.Target),
			formatValue(act.Current),
		), true
	}
	return m.textf(
		textUnitInactiveJumpBanner,
		act.CallerUnit,
		pkgLabel,
		act.Condition,
	), true
}

func applyScopeOptionEdit(sc *config.ScopeSession, pkg, name string, val any) bool {
	if sc == nil {
		return false
	}
	wroteShared := sc.TargetsShared(pkg, name)
	targetEd := sc
	if wroteShared {
		targetEd = sc.SharedScope()
	}
	st := targetEd.State(pkg, name)
	isGlobal := pkg == GlobalPkgName || pkg == ""
	chipGlobal := isGlobal && (name == api.ToolchainOptionName || name == api.TargetOSOptionName || name == api.TargetTripleOptionName)
	if !st.HasInherited && !chipGlobal && !st.BaselineExplicit && config.SameValue(val, st.Baseline) {
		sc.EditReset(pkg, name)
	} else {
		sc.EditSet(pkg, name, val)
	}
	return wroteShared
}

func (m *Model) activateOrLocateInactiveUnit() bool {
	if !m.isMultiUnit() || m.ed() == nil || m.ed().DisabledReason() != "" || !m.ed().InactiveUnit() {
		return false
	}
	unitName := m.ed().Name()
	acts := m.sess().InactiveUnitActivators(unitName)
	if len(acts) == 0 {
		return false
	}
	act := acts[0]
	if len(acts) == 1 && act.AutoSet {
		snap := m.sess().Snapshot()
		snapCaller := snap.Scope(act.CallerUnit)
		if snapCaller != nil && snapCaller.DisabledReason() == "" {
			applyScopeOptionEdit(snapCaller, act.Package, act.Option, act.Target)
			_, _ = snapCaller.RefreshPreview()
			if !snapCaller.HasBlockingError() {
				snap.RefreshUnitActivity()
				if sc := snap.Scope(unitName); sc != nil && (!sc.InactiveUnit() || !snap.HasUnitActivityRefresher()) {
					caller := m.sess().Scope(act.CallerUnit)
					wroteShared := applyScopeOptionEdit(caller, act.Package, act.Option, act.Target)
					_, _ = caller.RefreshPreview()
					if wroteShared {
						m.refreshSiblingPreviews()
					}
					m.sess().RefreshUnitActivity()
					m.refreshConditions()
					m.saved = false
					m.statusNotice = ""
					return true
				}
			}
		}
	}
	origin := guideOrigin{m.position(), unitName, m.guidePage()}
	jumpPkg := act.Package
	if jumpPkg == "" {
		jumpPkg = GlobalPkgName
	}
	m.switchToScopeByName(act.CallerUnit)
	if m.jumpToMatch(jumpPkg, act.Option) {
		m.guide.back = append(m.guide.back, origin)
		m.focusArea = 1
	}
	return true
}

func (m *Model) renderHeaderWithDesc(maxHeight int, includeDesc bool) (string, dialogRect, dialogRect, []scopeTabHitbox) {
	title := titleStyle.Padding(0).Render("◆ " + m.text(textVMakeConfiguration))

	var rightParts []string
	if m.configFile != "" {
		rightParts = append(rightParts, styleMuted.Render(filepath.Base(m.configFile)))
	}
	if m.hasAnyMultiUnitChanges() {
		n := m.totalModifiedCount()
		rightParts = append(rightParts, styleWarningBold.Render(m.textf(textModified, n)))
	}
	hm := m.headerSelector()
	rightPart := strings.Join(rightParts, "  ")

	leftContent := title
	if rightPart != "" && lipgloss.Width(title)+2+lipgloss.Width(rightPart) <= hm.leftW {
		leftContent += lipgloss.PlaceHorizontal(hm.leftW-lipgloss.Width(title), lipgloss.Right, rightPart)
	} else if rightPart != "" {
		leftContent = rightPart
	}
	if m.workDir != "" && lipgloss.Width(leftContent)+2+lipgloss.Width(m.workDir) <= hm.leftW {
		leftContent += "  " + styleMuted.Render(m.workDir)
	}
	if lipgloss.Width(leftContent) > hm.leftW {
		leftContent = ansi.Truncate(leftContent, hm.leftW, "…")
	}
	leftStyle := lipgloss.NewStyle().Width(hm.leftW)
	if maxHeight > 0 {
		leftStyle = leftStyle.MaxHeight(max(1, maxHeight-hm.style.GetVerticalFrameSize()))
	}
	left := leftStyle.Render(leftContent)
	topRow := lipgloss.JoinHorizontal(lipgloss.Top, left, "  ", hm.selector)
	headerContent := topRow
	var scopeTabs []scopeTabHitbox
	if m.isMultiUnit() && hm.headerW > 0 {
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
	var unitBannerRect dialogRect
	if includeDesc && hm.headerW > 0 && m.isMultiUnit() && m.ed() != nil && m.ed().InactiveUnit() {
		bannerText, actionable := m.inactiveUnitBannerText()
		if actionable {
			unitBannerRect = dialogRect{
				x:      hm.style.GetBorderLeftSize() + hm.style.GetPaddingLeft(),
				y:      hm.style.GetBorderTopSize() + hm.style.GetPaddingTop() + lipgloss.Height(headerContent),
				width:  hm.headerW,
				height: 1,
			}
		}
		banner := styleWarningBold.Render(truncateDisplay(bannerText, hm.headerW))
		headerContent = headerContent + "\n" + lipgloss.NewStyle().MaxWidth(hm.headerW).Render(banner)
	}

	return hm.style.Render(headerContent), descRect, unitBannerRect, scopeTabs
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
		return lipgloss.NewStyle().MaxWidth(contentWidth).Render(styleMutedBold.Render(truncateDisplay(label, contentWidth)))
	}
	var value string
	switch {
	case m.descEditing:
		value = styleInput.Render(truncateDisplay(renderEditField(m.descInput, m.descCursor), valueWidth))
	case m.sess().Description() != "":
		value = styleMuted.Render(truncateDisplay(sanitizeDescription(m.sess().Description()), valueWidth))
	default:
		value = styleMuted.Render(truncateDisplay(m.text(textDescriptionNotSet), valueWidth))
	}
	line := styleMutedBold.Render(label) + " " + value
	return lipgloss.NewStyle().MaxWidth(contentWidth).Render(line)
}

type rowKind int

const (
	rowGroup rowKind = iota
	rowEnableModule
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
		marker = bg(styleDangerBold).Render("!")
	} else if m.isOptionModified(item.Name) {
		marker = bg(styleWarningBold).Render("*")
	} else if m.ed().IsExplicit(m.selectedPkg, item.Name) {
		marker = bg(styleAccentBold).Render("•")
	} else if isDerived {
		marker = bg(styleDropdownBold).Render("←")
	}

	var val string
	valPlainCols := 0
	if m.editing && selected {
		switch item.Opt.Type() {
		case api.OptionString, api.OptionInt:
			ef := renderEditField(m.editInput, m.editCursor)
			valPlainCols = lipgloss.Width(ef)
			val = bg(styleInput).Render(ef)
		}
	} else if isConflict {
		cv := m.text(textConflictValue)
		valPlainCols = lipgloss.Width(cv)
		val = bg(styleDangerBold).Render(cv)
	} else {
		switch item.Opt.Type() {
		case api.OptionBool:
			valPlainCols = 1
			v := m.getValue(item.Name)
			if b, ok := v.(bool); ok && b {
				val = bg(styleSuccess).Render("●")
			} else {
				val = bg(styleMuted).Render("○")
			}
		case api.OptionString, api.OptionInt:
			fv := formatValue(m.getValue(item.Name))
			valPlainCols = lipgloss.Width(fv)
			val = bg(styleInput).Render(fv)
		case api.OptionChoice:
			fv := fmt.Sprintf("◀ %s ▶", formatValue(m.getValue(item.Name)))
			valPlainCols = lipgloss.Width(fv)
			val = bg(styleDropdown).Render(fv)
		}
	}

	name = truncateDisplay(name, nameW)
	namePad := name + strings.Repeat(" ", max(0, nameW-lipgloss.Width(name)))
	if !m.editing && valPlainCols > valW && valW > 0 {
		val = ansi.Truncate(val, valW, "…")
		valPlainCols = lipgloss.Width(val)
	}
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
		descRendered = bg(styleMuted).Render(shownDesc)
	} else {
		var tagParts []string
		if m.isMultiUnit() {
			if provPlain := m.optionProvenanceBadge(m.selectedPkg, item.Name); provPlain != "" {
				tagParts = append(tagParts, bg(styleAccentBold).Render(provPlain))
			}
		}
		if isDerived && globalDerivedTag != "" {
			tagParts = append(tagParts, bg(styleDropdown).Render(globalDerivedTag))
		} else if isDerived && derivedOwner != "" {
			tagParts = append(tagParts, bg(styleDropdown).Render("[← "+shortPkgDisplayName(derivedOwner, m.localPkgSet)+"]"))
		}
		if len(tagParts) > 0 {
			tagRendered := strings.Join(tagParts, space(1))
			tagW := lipgloss.Width(tagRendered)
			if shownDesc != "" {
				rem := availDesc - tagW - 1
				if availDesc >= 14 && rem >= 4 {
					shownDesc = truncateDisplay(shownDesc, rem)
				}
				descCols = tagW + 1 + lipgloss.Width(shownDesc)
				descRendered = tagRendered + space(1) + bg(styleMuted).Render(shownDesc)
			} else {
				descCols = tagW
				descRendered = tagRendered
			}
		} else {
			if availDesc >= 12 {
				shownDesc = truncateDisplay(shownDesc, availDesc)
			}
			descCols = lipgloss.Width(shownDesc)
			descRendered = bg(styleMuted).Render(shownDesc)
		}
	}

	var nameRendered string
	isPreconfigDim := m.pkgState(m.selectedPkg) == pkgStateInactive
	if selected {
		nameRendered = bg(stylePrimaryBold).Render(namePad)
	} else if isPreconfigDim {
		nameRendered = styleMuted.Render(namePad)
	} else {
		nameRendered = styleSuccess.Render(namePad)
	}

	pointer := space(1)
	if selected {
		pointer = ">"
	}
	line := marker + pointer + nameRendered + space(2) + valRendered + space(2) + descRendered
	if selected {
		tail := m.optionsContentWidth() - (prefixCols + descCols)
		if tail > 0 {
			line += space(tail)
		}
	}
	return line
}

func renderEditField(input string, cursor int) string {
	cursor = clamp(cursor, 0, len(input))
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

func (m *Model) renderEnableModuleRow(selected bool) string {
	label := m.text(textEnableModuleRow)
	if selected {
		text := styleAccentBold.Background(colorHighlight).Render(" >" + label)
		if tail := m.optionsContentWidth() - lipgloss.Width(text); tail > 0 {
			text += selectedRowStyle.Render(strings.Repeat(" ", tail))
		}
		return text
	}
	return "  " + styleAccentBold.Render(label)
}

func (m *Model) renderAdvancedToggleRow(selected bool) string {
	var label string
	var style lipgloss.Style
	if hiddenAdv := m.hiddenAdvancedCount(); hiddenAdv > 0 {
		label = m.textf(textShowAdvancedRow, hiddenAdv)
		style = styleDropdownBold
	} else {
		label = m.textf(textHideAdvancedRow, m.advancedOptionCount())
		style = styleSuccess.Bold(true)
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

func renderActionRow(name string, nameW int, right string, selected bool) string {
	namePad := fmt.Sprintf("%-*s", nameW, name)
	if selected {
		return selectedRowStyle.Render(fmt.Sprintf("  %s  %s", stylePrimaryBold.Render(namePad), right))
	}
	return fmt.Sprintf("  %s  %s", styleSuccess.Render(namePad), right)
}

func (m *Model) renderPresetRow(selected bool, nameW, valW int) string {
	return renderActionRow(m.text(textPreset), nameW, styleDropdown.Render(fmt.Sprintf("◀ %s ▶", m.currentPreset())), selected)
}

func (m *Model) renderMenuconfigRow(selected bool, nameW int) string {
	name, descText := "menuconfig", m.text(textRunMenuconfig)
	if m.hasKConfigTree() {
		name, descText = "kconfig", m.text(textEditKconfig)
	}
	return renderActionRow(name, nameW, styleMuted.Render("▸ "+descText), selected)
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
	} else if m.focusArea == 1 && m.guidePage() != guideOptions {
		helpText = m.localized("↑↓ select · Enter fold / locate · ? details · Tab packages · Ctrl+S save", "↑↓ 选择 · Enter 折叠或定位 · ? 详情 · Tab 构建包 · Ctrl+S 保存")
	} else if m.focusArea == 0 {
		entries := []helpEntry{
			{"↑↓", m.text(textNavigate)}, {"Space", m.text(textToggleModule)}, {"[]", m.text(textStepDeps)}, {"{}", m.text(textCycleEdges)}, {"←→", m.text(textCollapseExpand)},
			{"/", m.text(textSearch)}, {"z/Z", m.text(textCollapseExpandAll)}, {"H", m.text(textHideEmpty)},
		}
		if m.isMultiUnit() {
			if m.ed() != nil && m.ed().InactiveUnit() && len(m.sess().InactiveUnitActivators(m.ed().Name())) > 0 {
				entries = append(entries, helpEntry{"E", m.text(textEnableUnitKey)})
			}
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
		if m.isMultiUnit() {
			if m.ed() != nil && m.ed().InactiveUnit() && len(m.sess().InactiveUnitActivators(m.ed().Name())) > 0 {
				entries = append(entries, helpEntry{"E", m.text(textEnableUnitKey)})
			}
			entries = append(entries, helpEntry{"w", m.text(textToggleWriteScope)}, helpEntry{"<>/1-9", m.text(textSwitchScope)})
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
		helpText += "  " + styleWarningBold.Render(badge)
	}
	if !m.editing && !m.descEditing && !m.filterActive && m.filterInput == "" {
		helpText += "  F1 · Ctrl+D"
		if m.isMultiUnit() {
			helpText += " · u"
		}
	}
	if m.statusNotice != "" {
		helpText += "\n" + styleWarningBold.Render(m.statusNotice)
	}
	if m.menuconfigErr != nil {
		helpText += "\n" + m.menuconfigErr.Error() + " · Enter retry / Ctrl+X discard failed edit"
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
		parts = append(parts, stylePrimaryBold.Render(e.key)+" "+e.act)
	}
	return strings.Join(parts, styleDimBorder.Render(" │ "))
}
