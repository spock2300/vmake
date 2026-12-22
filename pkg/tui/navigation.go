package tui

import (
	"maps"
	"slices"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/api"
)

type navigation struct {
	tree                         []*TreeNode
	userExpanded                 map[string]bool
	treeFilter                   treeFilterMode
	node, option                 string
	focus, treeOff, optOff, near int
	advanced, hideEmpty          bool
	history                      []string
	up, down                     int
	downSelected                 bool
	guideCursor                  int
}

func (m *Model) position() navigation {
	n := navigation{
		tree:         m.tree,
		userExpanded: maps.Clone(m.userExpanded),
		treeFilter:   m.treeFilter,
		focus:        m.focusArea,
		treeOff:      m.treeOff,
		optOff:       m.optOff,
		near:         m.optCursor,
		advanced:     m.showAdvanced,
		hideEmpty:    m.hideEmptyPkgs,
		history:      m.navHistory,
		up:           m.upEdgeIdx,
		down:         m.downEdgeIdx,
		downSelected: m.downEdgeSelected,
	}
	if cur := m.currentTreeNode(); cur != nil {
		n.node = cur.PkgName
	}
	n.option = m.selectedOptionName()
	n.guideCursor = m.guide.cursor
	return n
}

func (m *Model) restorePosition(n navigation) {
	m.tree = n.tree
	m.userExpanded = maps.Clone(n.userExpanded)
	m.treeFilter = n.treeFilter
	m.showAdvanced, m.hideEmptyPkgs = n.advanced, n.hideEmpty
	m.navHistory, m.upEdgeIdx, m.downEdgeIdx, m.downEdgeSelected = n.history, n.up, n.down, n.downSelected
	if m.tree == nil && !m.focusActive() {
		m.rebuildScopeTree()
	}
	m.rebuildFlat()
	if n.node == "" {
		m.selectFirstPkg()
	} else {
		m.treeCursor = max(0, m.findFlatIndex(func(node *TreeNode) bool { return node.PkgName == n.node }))
		m.selectCurrentNode()
	}
	m.focusArea, m.treeOff, m.optOff = n.focus, n.treeOff, n.optOff
	m.locateOption(n.option, n.near)
	m.guide.cursor = n.guideCursor
	if m.guidePage() != guideOptions {
		m.focusArea = n.focus
	}
}

func (m *Model) locateOption(name string, near int) {
	rows := m.optionRowIndices()
	if i := slices.IndexFunc(rows.visible, func(item OptionItem) bool { return item.Name == name }); i >= 0 {
		m.optCursor = rows.optionBase + i
		return
	}
	total := rows.total
	if name != "" {
		total = rows.optionBase + len(rows.visible)
	}
	if total == 0 {
		m.optCursor = 0
		m.focusArea = 0
		return
	}
	m.optCursor = clamp(near, 0, total-1)
}

func (m *Model) selectedOptionName() string {
	rows := m.optionRowIndices()
	if item, ok := rows.optionAt(m.optCursor); ok {
		return item.Name
	}
	return ""
}

func (m *Model) endSearch() {
	m.filterActive, m.filterInput = false, ""
	if m.searchOrigin != nil {
		m.restorePosition(*m.searchOrigin)
		m.searchOrigin = nil
	} else {
		m.rebuildFlat()
	}
}

func (m *Model) chooseSearchResult() {
	cur := m.currentTreeNode()
	if cur == nil || cur.IsGroup {
		return
	}
	targetScope := cur.ScopeName
	pkg, opt := cur.PkgName, m.matchedOptionInScope(targetScope, cur.PkgName, m.filterInput)
	m.endSearch()
	if targetScope != "" {
		m.switchToScopeByName(targetScope)
	}
	m.jumpToMatch(pkg, opt)
}

func (m *Model) activateTree() {
	if cur := m.currentTreeNode(); cur != nil && len(cur.Children) > 0 && cur.IsGroup {
		cur.Expanded = !cur.Expanded
		m.recordGroupExpanded(cur.PkgName, cur.Expanded)
		m.rebuildFlat()
		m.ensureTreeCursorVisible()
	} else if !m.isGroupSelected() && !m.isUnwiredExport(m.selectedPkg) {
		m.focusArea = 1
	}
}

func (m *Model) activateOption() (tea.Model, tea.Cmd) {
	if m.isUnwiredExport(m.selectedPkg) {
		return m, nil
	}
	rows := m.optionRowIndices()
	if m.optCursor < 0 || m.optCursor >= rows.total {
		return m, nil
	}
	switch m.optCursor {
	case rows.enableToggleIdx:
		m.triggerDirectToggle(m.selectedPkg)
	case rows.advToggleIdx:
		m.toggleAdvanced()
	case rows.menuconfigIdx:
		if m.hasKConfigTree() && m.openKConfig(m.selectedPkg) {
			return m, nil
		}
		entries := m.ed().KConfigs[m.selectedPkg]
		m.menuconfigErr = nil
		m.runningMenuconfig = true
		m.saved = false
		return m, m.runMenuconfig(entries[0])
	default:
		if item, ok := rows.optionAt(m.optCursor); ok {
			if item.Opt.Type() == api.OptionChoice && len(item.Opt.Values()) > 1 {
				m.openChoiceOverlay(item.Name, item.Opt.Values())
				return m, nil
			}
		}
		m.handleOptionAction(rows, false, "enter")
	}
	return m, nil
}
