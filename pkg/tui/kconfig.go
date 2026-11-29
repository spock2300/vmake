package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/spock2300/vmake/pkg/api"
)

type kconfigRow struct {
	node   *api.KConfigNode
	parent *api.KConfigNode
	depth  int
	state  api.NodeState
}

type kconfigState struct {
	pkg         string
	tree        *api.KConfigTree
	eval        func(map[string]string) api.EvalResult
	render      func(map[string]string) api.RenderResult
	load        func(string) api.LoadResult
	values      map[string]string
	states      map[string]api.NodeState
	collapsed   map[string]bool
	rows        []kconfigRow
	cursor      int
	off         int
	editing     bool
	editID      string
	editBuf     string
	showHelp    bool
	diagnostics []api.Diagnostic
	err         error
}

// hasKConfigTree reports whether the selected package declares a renderable
// Kconfig tree. Packages without one keep the external menuconfig entry.
func (m *Model) kconfigBinding(pkg string) (api.KConfigBinding, bool) {
	if pkg == "" {
		return api.KConfigBinding{}, false
	}
	entries := m.ed().KConfigs[pkg]
	if len(entries) == 0 {
		return api.KConfigBinding{}, false
	}
	b := api.BindKConfigTree(entries[0])
	if b.Tree == nil || b.Tree.Root() == nil || b.Render == nil {
		return api.KConfigBinding{}, false
	}
	return b, true
}

func (m *Model) hasKConfigTree() bool {
	_, ok := m.kconfigBinding(m.selectedPkg)
	return ok
}

func (m *Model) openKConfig(pkg string) bool {
	b, ok := m.kconfigBinding(pkg)
	if !ok {
		return false
	}
	st := &kconfigState{
		pkg:       pkg,
		tree:      b.Tree,
		eval:      b.Eval,
		render:    b.Render,
		load:      b.Load,
		values:    make(map[string]string),
		states:    make(map[string]api.NodeState),
		collapsed: make(map[string]bool),
	}
	// menuconfig opens every menu folded: the page shows the top level and
	// Enter walks in.
	walkKConfig(b.Tree.Root(), func(n *api.KConfigNode) {
		if len(n.Children()) > 0 {
			st.collapsed[n.ID()] = true
		}
	})
	walkKConfig(b.Tree.Root(), func(n *api.KConfigNode) {
		if n.Kind() != api.KConfigKindSymbol {
			return
		}
		if def := n.Default(); def != "" {
			st.values[n.ID()] = def
		}
	})
	text := m.kconfigTexts[pkg]
	if text == "" && m.baseConfig != nil {
		if entry := m.baseConfig.Entries[pkg]; entry != nil {
			text = entry.KConfig
		}
	}
	if text == "" {
		text = readKConfigFile(m.ed().KConfigs[pkg][0])
	}
	if b.Load != nil && text != "" {
		res := b.Load(text)
		for id, value := range res.Values {
			st.values[id] = value
		}
		st.diagnostics = append(st.diagnostics, res.Diagnostics...)
	}
	st.reevaluate()
	m.kconfig = st
	m.clampKConfigScroll()
	return true
}

func walkKConfig(node *api.KConfigNode, fn func(*api.KConfigNode)) {
	if node == nil {
		return
	}
	fn(node)
	for _, child := range node.Children() {
		walkKConfig(child, fn)
	}
}

func readKConfigFile(entry *api.KConfigEntry) string {
	if entry == nil || entry.SrcDir() == "" {
		return ""
	}
	name := entry.ConfigPath()
	if name == "" {
		name = ".config"
	}
	data, err := os.ReadFile(filepath.Join(entry.SrcDir(), name))
	if err != nil {
		return ""
	}
	return string(data)
}

func (st *kconfigState) reevaluate() {
	st.states = make(map[string]api.NodeState)
	values := make(map[string]string, len(st.values))
	for k, v := range st.values {
		values[k] = v
	}
	if st.eval != nil {
		res := st.eval(values)
		st.diagnostics = append(st.diagnostics[:0], res.Diagnostics...)
		for _, state := range res.States {
			st.states[state.ID] = state
			if state.Value != "" {
				st.values[state.ID] = state.Value
			}
		}
	}
	st.rows = st.rows[:0]
	st.flatten(st.tree.Root(), nil, -1)
	if st.cursor >= len(st.rows) {
		st.cursor = len(st.rows) - 1
	}
	if st.cursor < 0 {
		st.cursor = 0
	}
}

func (st *kconfigState) flatten(node, parent *api.KConfigNode, depth int) {
	if node == nil {
		return
	}
	if depth >= 0 {
		state, ok := st.states[node.ID()]
		if ok && state.Hidden {
			return
		}
		st.rows = append(st.rows, kconfigRow{node: node, parent: parent, depth: depth, state: state})
		if st.collapsed[node.ID()] {
			return
		}
	}
	for _, child := range node.Children() {
		st.flatten(child, node, depth+1)
	}
}

func (st *kconfigState) hasChildren(node *api.KConfigNode) bool {
	return node != nil && len(node.Children()) > 0
}

// marker is the fold glyph menuconfig puts in front of a menu or a symbol
// that has a submenu.
func (st *kconfigState) marker(node *api.KConfigNode) string {
	if !st.hasChildren(node) {
		return ""
	}
	if st.collapsed[node.ID()] {
		return "▸ "
	}
	return "▾ "
}

// foldHint marks a row that opens a submenu.
func (st *kconfigState) foldHint(node *api.KConfigNode) string {
	if !st.hasChildren(node) || !st.collapsed[node.ID()] {
		return ""
	}
	return "  --->"
}

func (m *Model) kconfigBodyHeight() int {
	height := m.height - 3
	if m.kconfig != nil && m.kconfig.showHelp {
		height -= 4
	}
	if height < 1 {
		height = 1
	}
	return height
}

func (m *Model) handleKConfigKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	st := m.kconfig
	if st == nil {
		return m, nil
	}
	key := msg.String()
	if st.editing {
		switch key {
		case "esc":
			st.editing = false
			st.editBuf = ""
		case "enter":
			st.values[st.editID] = st.editBuf
			st.editing = false
			st.editBuf = ""
			st.reevaluate()
		case "backspace":
			if st.editBuf != "" {
				_, size := utf8.DecodeLastRuneInString(st.editBuf)
				st.editBuf = st.editBuf[:len(st.editBuf)-size]
			}
		case "ctrl+u":
			st.editBuf = ""
		default:
			if msg.Type == tea.KeyRunes {
				st.editBuf += string(msg.Runes)
			} else if key == " " {
				st.editBuf += " "
			}
		}
		return m, nil
	}
	switch key {
	case "esc":
		return m.closeKConfig(true)
	case "q", "ctrl+c":
		return m.closeKConfig(false)
	case "up", "k":
		m.moveKConfigCursor(-1)
	case "down", "j":
		m.moveKConfigCursor(1)
	case "pgup":
		m.moveKConfigCursor(-m.kconfigBodyHeight())
	case "pgdown":
		m.moveKConfigCursor(m.kconfigBodyHeight())
	case "home":
		st.cursor = 0
	case "end":
		st.cursor = len(st.rows) - 1
	case "?":
		st.showHelp = !st.showHelp
	case "right":
		m.setKConfigExpanded(true)
	case "left":
		m.setKConfigExpanded(false)
	case "enter":
		m.activateKConfigRow()
	case " ":
		m.toggleKConfigValue()
	case "y", "Y":
		m.setKConfigValue("y")
	case "n", "N":
		m.setKConfigValue("n")
	case "m", "M":
		m.setKConfigValue("m")
	}
	m.clampKConfigScroll()
	return m, nil
}

func (m *Model) moveKConfigCursor(delta int) {
	st := m.kconfig
	if st == nil {
		return
	}
	st.cursor += delta
	if st.cursor < 0 {
		st.cursor = 0
	}
	if st.cursor >= len(st.rows) {
		st.cursor = len(st.rows) - 1
	}
}

func (m *Model) clampKConfigScroll() {
	st := m.kconfig
	if st == nil {
		return
	}
	body := m.kconfigBodyHeight()
	if st.cursor < st.off {
		st.off = st.cursor
	}
	if st.cursor >= st.off+body {
		st.off = st.cursor - body + 1
	}
	if st.off < 0 {
		st.off = 0
	}
}

// activateKConfigRow is menuconfig's Enter: open a submenu, edit a leaf.
func (m *Model) activateKConfigRow() {
	row, ok := m.currentKConfigRow()
	if !ok {
		return
	}
	if row.node.Kind() != api.KConfigKindSymbol || m.kconfig.hasChildren(row.node) {
		m.toggleKConfigFold(row.node)
		return
	}
	m.toggleKConfigValue()
}

// toggleKConfigValue is menuconfig's Space: flip the row's own value even when
// the symbol also has a submenu.
func (m *Model) toggleKConfigValue() {
	row, ok := m.currentKConfigRow()
	if !ok || row.node.Kind() != api.KConfigKindSymbol {
		return
	}
	st := m.kconfig
	node := row.node
	switch node.Type() {
	case api.KConfigBool:
		if st.values[node.ID()] == "y" {
			st.values[node.ID()] = "n"
		} else {
			st.values[node.ID()] = "y"
			clearChoiceSiblings(st, row)
		}
	case api.KConfigTristate:
		switch st.values[node.ID()] {
		case "y":
			st.values[node.ID()] = "m"
		case "m":
			st.values[node.ID()] = "n"
		default:
			st.values[node.ID()] = "y"
			clearChoiceSiblings(st, row)
		}
	default:
		st.editing = true
		st.editID = node.ID()
		st.editBuf = st.values[node.ID()]
		return
	}
	st.reevaluate()
}

// setKConfigValue is menuconfig's y/n/m shortcut: assign the value directly
// instead of cycling to it.
func (m *Model) setKConfigValue(value string) {
	row, ok := m.currentKConfigRow()
	if !ok || row.node.Kind() != api.KConfigKindSymbol {
		return
	}
	st := m.kconfig
	switch row.node.Type() {
	case api.KConfigBool:
		if value == "m" {
			return
		}
	case api.KConfigTristate:
	default:
		return
	}
	if st.values[row.node.ID()] == value {
		return
	}
	st.values[row.node.ID()] = value
	if value == "y" {
		clearChoiceSiblings(st, row)
	}
	st.reevaluate()
}

func (m *Model) currentKConfigRow() (kconfigRow, bool) {
	st := m.kconfig
	if st == nil || st.cursor < 0 || st.cursor >= len(st.rows) {
		return kconfigRow{}, false
	}
	row := st.rows[st.cursor]
	if row.state.Disabled {
		return kconfigRow{}, false
	}
	return row, true
}

func (m *Model) toggleKConfigFold(node *api.KConfigNode) {
	st := m.kconfig
	if st == nil || !st.hasChildren(node) {
		return
	}
	st.collapsed[node.ID()] = !st.collapsed[node.ID()]
	st.reevaluate()
	m.focusKConfigRow(node.ID())
}

// setKConfigExpanded is menuconfig's Right/Left: enter a submenu, and on a
// folded entry move back out to its parent.
func (m *Model) setKConfigExpanded(expand bool) {
	row, ok := m.currentKConfigRow()
	if !ok {
		return
	}
	st := m.kconfig
	if !st.hasChildren(row.node) || st.collapsed[row.node.ID()] != expand {
		if !expand && row.parent != nil {
			m.focusKConfigRow(row.parent.ID())
		}
		return
	}
	st.collapsed[row.node.ID()] = !expand
	st.reevaluate()
	m.focusKConfigRow(row.node.ID())
}

// focusKConfigRow keeps the cursor on a node after rows are rebuilt.
func (m *Model) focusKConfigRow(id string) {
	st := m.kconfig
	if st == nil {
		return
	}
	for i, row := range st.rows {
		if row.node.ID() == id {
			st.cursor = i
			break
		}
	}
	if st.cursor >= len(st.rows) {
		st.cursor = len(st.rows) - 1
	}
	if st.cursor < 0 {
		st.cursor = 0
	}
	m.clampKConfigScroll()
}

func clearChoiceSiblings(st *kconfigState, row kconfigRow) {
	if row.parent == nil || row.parent.Kind() != api.KConfigKindChoice {
		return
	}
	for _, child := range row.parent.Children() {
		if child.ID() != row.node.ID() {
			st.values[child.ID()] = "n"
		}
	}
}

func (m *Model) closeKConfig(save bool) (tea.Model, tea.Cmd) {
	st := m.kconfig
	if st == nil {
		return m, nil
	}
	if save {
		st.reevaluate()
		res := st.render(st.values)
		if len(res.Diagnostics) > 0 && res.Text == "" {
			st.diagnostics = res.Diagnostics
			st.err = errors.New(res.Diagnostics[0].Message)
			return m, nil
		}
		if m.kconfigTexts == nil {
			m.kconfigTexts = make(map[string]string)
		}
		m.kconfigTexts[st.pkg] = res.Text
		m.ed().KConfigChanged = true
		m.ed().CheckChanges()
	}
	m.kconfig = nil
	return m, nil
}

func (m *Model) kconfigView() string {
	st := m.kconfig
	if st == nil {
		return ""
	}
	if tooSmallSize(m.width, m.height) {
		return m.tooSmallView()
	}
	header := fmt.Sprintf("%s · %s", m.text(textKconfigTitle), st.pkg)
	bodyH := m.kconfigBodyHeight()
	lines := make([]string, 0, bodyH+4)
	for i := st.off; i < len(st.rows) && len(lines) < bodyH; i++ {
		lines = append(lines, m.renderKConfigRow(st, st.rows[i], i == st.cursor))
	}
	for len(lines) < bodyH {
		lines = append(lines, "")
	}
	parts := []string{lipgloss.NewStyle().Bold(true).Render(header)}
	parts = append(parts, lines...)
	if st.editing {
		parts = append(parts, m.text(textKconfigEditing)+": "+st.editBuf+"█")
	}
	if st.showHelp {
		parts = append(parts, m.kconfigHelpLines(st)...)
	}
	parts = append(parts, optionDescStyle.Render(m.text(textKconfigHint)))
	if st.err != nil {
		parts = append(parts, st.err.Error())
	} else if len(st.diagnostics) > 0 {
		parts = append(parts, optionDescStyle.Render(st.diagnostics[0].Message))
	}
	return strings.Join(parts, "\n")
}

func (m *Model) kconfigHelpLines(st *kconfigState) []string {
	if len(st.rows) == 0 || st.cursor >= len(st.rows) {
		return []string{m.text(textKconfigNoHelp)}
	}
	node := st.rows[st.cursor].node
	if node.Help() == "" {
		return []string{m.text(textKconfigNoHelp)}
	}
	lines := strings.Split(node.Help(), "\n")
	if len(lines) > 3 {
		lines = lines[:3]
	}
	return lines
}

func (m *Model) renderKConfigRow(st *kconfigState, row kconfigRow, selected bool) string {
	indent := strings.Repeat("  ", row.depth)
	node := row.node
	var label string
	switch node.Kind() {
	case api.KConfigKindMenu:
		label = st.marker(node) + node.Prompt() + st.foldHint(node)
	case api.KConfigKindComment:
		label = "# " + node.Prompt()
	case api.KConfigKindChoice:
		label = "◉ " + node.Prompt() + st.foldHint(node)
	case api.KConfigKindSymbol:
		value := st.values[node.ID()]
		switch node.Type() {
		case api.KConfigBool:
			if value == "y" {
				label = "[y] "
			} else {
				label = "[ ] "
			}
		case api.KConfigTristate:
			switch value {
			case "y":
				label = "[y] "
			case "m":
				label = "[m] "
			default:
				label = "[ ] "
			}
		case api.KConfigString:
			label = fmt.Sprintf("%s = %q ", node.ID(), value)
		default:
			label = fmt.Sprintf("%s = %s ", node.ID(), value)
		}
		if node.Type() != api.KConfigString {
			label += node.ID()
		}
		if node.Prompt() != "" {
			label += "  " + node.Prompt()
		}
		if st.hasChildren(node) {
			label = st.marker(node) + label + st.foldHint(node)
		}
	}
	line := indent + label
	if selected {
		return selectedRowStyle.Render(line)
	}
	if row.state.Disabled {
		return lipgloss.NewStyle().Faint(true).Render(line)
	}
	return optionNameStyle.Render(line)
}
