package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/spock2300/vmake/pkg/config"
)

type guidePage int

const (
	guideOptions guidePage = iota
	guideConditions
	guideLinks
)

type guideKey struct{ unit, pkg string }
type guideState struct {
	enabled bool
	explain map[string]*config.ExplanationView
	job     *guideJob
	trial   *trialView
	pages   map[guideKey]guidePage
	cursor  int
	folded  map[string]bool
	back    []guideOrigin
}
type guideOrigin struct {
	position navigation
	scope    int
	page     guidePage
}
type guideRow struct {
	label, pkg, option, fold, unit, detail string
}
type guideHit struct {
	rect   dialogRect
	action string
	index  int
	row    guideRow
}

func (m *Model) guideAvailable() bool {
	return m.guide.enabled && isRealPackage(m.selectedPkg) && m.filterInput == "" && !m.filterActive
}
func (m *Model) guideID() guideKey { return guideKey{m.ed().Name(), m.selectedPkg} }
func (m *Model) guidePage() guidePage {
	if !m.guideAvailable() {
		return guideOptions
	}
	if page, ok := m.guide.pages[m.guideID()]; ok {
		if page == guideLinks && m.linkWidth() != 0 {
			return guideConditions
		}
		return page
	}
	if !m.isActivePkg(m.selectedPkg) {
		return guideConditions
	}
	return guideOptions
}
func (m *Model) setGuidePage(page guidePage) {
	if m.guide.pages == nil {
		m.guide.pages = map[guideKey]guidePage{}
	}
	m.guide.pages[m.guideID()] = page
	m.guide.cursor = 0
	m.focusArea = 1
}
func (m *Model) linkWidth() int {
	if !m.guideAvailable() || m.width < 120 || m.height < 16 {
		return 0
	}
	return min(44, (m.width-m.treePanelWidth())/3)
}
func (m *Model) returnToGuide() {
	i := len(m.guide.back) - 1
	origin, back := m.guide.back[i], m.guide.back[:i]
	if origin.scope != m.sess().ActiveIndex() {
		m.SwitchScope(origin.scope)
	}
	m.guide.back = back
	m.restorePosition(origin.position)
	m.setGuidePage(origin.page)
	m.focusArea, m.guide.cursor = origin.position.focus, origin.position.guideCursor
}

func (m *Model) guideKeyAction(key string) bool {
	if key == "esc" && len(m.guide.back) > 0 {
		m.returnToGuide()
		return true
	}
	if !m.guideAvailable() {
		return false
	}
	page := m.guidePage()
	switch key {
	case "i":
		m.setGuidePage(guideConditions)
		return true
	case "v":
		if page == guideOptions {
			m.setGuidePage(guideConditions)
		} else if page == guideConditions && m.linkWidth() == 0 && m.focusArea == 1 {
			m.setGuidePage(guideLinks)
		} else {
			m.setGuidePage(guideOptions)
		}
		return true
	}
	if m.focusArea != 1 || page == guideOptions {
		return false
	}
	rows := m.guideRows(page)
	switch key {
	case "up", "k":
		m.guide.cursor = max(0, m.guide.cursor-1)
	case "down", "j":
		m.guide.cursor = min(max(0, len(rows)-1), m.guide.cursor+1)
	case "home":
		m.guide.cursor = 0
	case "end":
		m.guide.cursor = max(0, len(rows)-1)
	case "?":
		if m.guide.cursor < len(rows) {
			r := rows[m.guide.cursor]
			m.guide.trial = &trialView{message: strings.TrimSpace(r.label + "\n" + r.detail)}
		}
	case "enter", " ":
		if m.guide.cursor < len(rows) {
			m.activateGuideRow(rows[m.guide.cursor])
		}
	case "left", "h":
		m.focusArea = 0
	default:
		return false
	}
	return true
}
func (m *Model) activateGuideRow(row guideRow) {
	if row.fold != "" {
		if m.guide.folded == nil {
			m.guide.folded = map[string]bool{}
		}
		m.guide.folded[row.fold] = !m.guide.folded[row.fold]
		return
	}
	origin := guideOrigin{m.position(), m.sess().ActiveIndex(), m.guidePage()}
	back := m.guide.back
	if row.unit != "" {
		for i, u := range m.sess().Scopes() {
			if u.Name() == row.unit && u.DisabledReason() == "" {
				row.pkg = m.selectedPkg
				m.SwitchScope(i)
				break
			}
		}
	}
	if row.pkg == "" {
		return
	}
	m.guide.back = append(back, origin)
	if !m.jumpToMatch(row.pkg, row.option) || row.option != "" && m.selectedOptionName() != row.option {
		m.returnToGuide()
		m.guide.trial = &trialView{message: m.localized("Controller unavailable", "当前无法定位控制项")}
		return
	}
	if row.option != "" {
		m.setGuidePage(guideOptions)
	}
}
func (m *Model) guideRows(page guidePage) []guideRow {
	e, err := m.guide.explain[m.ed().Name()].Explain(m.selectedPkg)
	if err != nil {
		return []guideRow{{label: m.localized("Preview unavailable", "预览不可用")}}
	}
	var rows []guideRow
	add := func(text, pkg string) { rows = append(rows, guideRow{label: text, pkg: pkg}) }
	if page == guideLinks && len(e.Path) > 0 {
		for i, p := range e.Path {
			add(strings.Repeat(" ", min(i, 5))+"↳ "+p, p)
		}
	}
	if e.Root {
		add(m.localized("Build root", "构建入口"), "")
	}
	for _, unit := range e.OtherUnits {
		rows = append(rows, guideRow{label: m.localized("Active in @", "生效于 @") + unit, unit: unit})
	}
	for _, edges := range [][]config.DependencyReason{e.Incoming, e.Outgoing} {
		for _, d := range edges {
			pkg, arrow := d.From, "← "
			if d.From == e.Package {
				pkg, arrow = d.To, "→ "
			}
			state := m.localized("unmatched", "未满足")
			if !d.SourceActive {
				state = m.localized("source inactive", "来源未生效")
			} else if d.Matched {
				state = m.localized("active", "生效")
			}
			add(arrow+pkg+" · "+state, pkg)
			if page == guideConditions {
				for i, c := range d.Conditions {
					key := fmt.Sprintf("%s:%s:%s:%d", e.Unit, d.From, d.To, i)
					rows = m.conditionRows(rows, c, key, 1)
				}
			}
		}
	}
	return rows
}
func (m *Model) conditionRows(rows []guideRow, c config.ConditionReason, key string, depth int) []guideRow {
	r := guideRow{}
	prefix := strings.Repeat(" ", min(depth, 8))
	if c.Matched {
		prefix += "✓ "
	} else if c.HasTruth() {
		prefix += "· "
	}
	op := string(c.Op)
	switch c.Op {
	case config.OpAny:
		op = m.localized("Any of", "任一满足")
	case config.OpAll:
		op = m.localized("All of", "全部满足")
	case config.OpNot:
		op = m.localized("Not", "不满足")
	case config.OpAlways:
		op = m.localized("Always", "无条件")
	case config.OpPrivate:
		op = m.localized("Private condition", "内部条件")
	case config.OpUnknown:
		op = m.localized("Unknown", "未知")
	case config.OpEq:
		op = "="
	case config.OpNe:
		op = "≠"
	case config.OpIn:
		op = m.localized("in", "属于")
	case config.OpNotIn:
		op = m.localized("not in", "不属于")
	}
	if len(c.Children) > 0 {
		r.fold = key
		if m.guide.folded[key] {
			prefix += "▸ "
		} else {
			prefix += "▾ "
		}
	}
	r.label = prefix + op
	if c.Current != nil {
		r.pkg, r.option = c.Package, c.Option
		if r.pkg == "" {
			r.pkg = GlobalPkgName
		}
		name := c.Option
		if c.Package != "" {
			name = c.Package + ":" + name
		}
		expected := fmt.Sprint(c.Values)
		if len(c.Values) == 1 {
			expected = fmt.Sprintf("%#v", c.Values[0])
		}
		r.label = fmt.Sprintf("%s%s %s %s · %v [%s]", prefix, name, op, expected, c.Current.Value, c.Current.Provenance)
		r.detail = fmt.Sprintf("%s(%s, %s)", c.Op, name, expected)
		if c.Current.Owner != "" {
			r.detail += "\n← " + c.Current.Owner
		}
	}
	rows = append(rows, r)
	if !m.guide.folded[key] {
		for i, child := range c.Children {
			rows = m.conditionRows(rows, child, fmt.Sprintf("%s.%d", key, i), depth+1)
		}
	}
	return rows
}
func (m *Model) guidePanel(s *screen, page guidePage, left, width, height int, focused bool) string {
	title := m.localized("Conditions", "条件")
	if page == guideLinks {
		title = m.text(textDependencies)
	} else if m.isInactivePkg(m.selectedPkg) {
		if lipgloss.Width(title+m.selectedPkg)+24 <= width {
			title += " · " + m.localized("Not in this build", "未参与当前构建")
		} else {
			title += " · " + m.text(textInactiveBadge)
		}
	}
	title += " · " + m.selectedPkg
	rows := m.guideRows(page)
	cap := max(1, height-1)
	idx := 0
	if focused {
		s.guideRows = len(rows)
		idx = clamp(m.guide.cursor, 0, max(0, len(rows)-1))
	}
	start := choiceScrollOffset(0, idx, len(rows), cap)
	w := max(1, width-2)
	lines := []string{panelTitleStyle.Render(truncateDisplay(title, w))}
	if height == 1 {
		lines = nil
	}
	for i := start; i < min(start+cap, len(rows)); i++ {
		line := truncateDisplay(rows[i].label, w)
		if focused && idx == i {
			line = lipgloss.NewStyle().Reverse(true).Render(line)
		}
		s.guideHits = append(s.guideHits, guideHit{rect: dialogRect{x: left, y: s.headerH + len(lines), width: width, height: 1}, action: "row", index: i, row: rows[i]})
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}
func (m *Model) hasGuideBar() bool {
	return m.guideAvailable() && !m.editing && !m.descEditing && !m.runningMenuconfig
}
func (m *Model) guideBar(s *screen, ch chromeLayout) string {
	if !m.hasGuideBar() {
		return ch.footer
	}
	var bar string
	items := []helpEntry{{"i", m.localized("conditions", "条件")}, {"v", m.localized("view", "视图")}, {"e", m.localized("analyze", "分析")}, {"U", m.localized("undo", "撤销")}}
	if m.focusArea == 1 {
		items = append(items, helpEntry{"?", m.localized("detail", "详情")})
	}
	items = append(items, helpEntry{"^K", m.localized("check draft", "校验草稿")}, helpEntry{"esc", m.localized("back", "返回")})
	if m.height < 12 {
		tail := "Tab Ctrl+S F1"
		if m.hasAnyMultiUnitChanges() {
			tail = fmt.Sprintf("*%d %s", m.totalModifiedCount(), tail)
		}
		limit := m.width - lipgloss.Width(tail) - 2
		for _, item := range items {
			x := lipgloss.Width(bar)
			label := item.key + " " + item.act
			if x+lipgloss.Width(label) > limit {
				break
			}
			s.guideHits = append(s.guideHits, guideHit{rect: dialogRect{x: x, y: s.headerH + s.mainH, width: lipgloss.Width(label), height: 1}, action: item.key})
			bar += label + "  "
		}
		if bar == "" {
			return truncateDisplay(tail, m.width)
		}
		return bar + tail
	}
	for _, item := range items {
		x := lipgloss.Width(bar)
		label := item.key + " " + item.act
		if x+lipgloss.Width(label) > m.width {
			break
		}
		s.guideHits = append(s.guideHits, guideHit{rect: dialogRect{x: x, y: s.headerH + s.mainH, width: lipgloss.Width(label), height: 1}, action: item.key})
		bar += label + "  "
	}
	return strings.TrimSpace(bar) + "\n" + ch.footer
}
func (m *Model) guideMouse(msg tea.MouseMsg, s screen) (bool, tea.Cmd) {
	for _, h := range s.guideHits {
		if !h.rect.contains(msg.X, msg.Y) {
			continue
		}
		if mouseLeftPress(msg) {
			if h.action == "row" {
				m.guide.cursor = h.index
				m.focusArea = 1
				m.activateGuideRow(h.row)
				return true, nil
			}
			if h.action == "^K" {
				_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlK})
				return true, cmd
			}
			if h.action == "esc" {
				_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
				return true, cmd
			}
			_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(h.action)})
			return true, cmd
		}
	}
	if msg.X >= s.optionsLeft && msg.Y >= s.optionsTopY && msg.Y < s.headerH+s.mainH && m.guidePage() != guideOptions {
		if delta := mouseWheel(msg); delta != 0 {
			m.focusArea = 1
			m.guide.cursor = clamp(m.guide.cursor+delta, 0, max(0, len(m.guideRows(m.guidePage()))-1))
		}
		return true, nil
	}
	return false, nil
}
