package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/spock2300/vmake/pkg/config"
)

type scopeTabHitbox struct {
	idx  int
	rect dialogRect
}

func (m *Model) isMultiUnit() bool {
	return m.sess().MultiUnit()
}

func (m *Model) SwitchScope(idx int) {
	sess := m.sess()
	if !sess.MultiUnit() || len(sess.Scopes()) == 0 {
		return
	}
	prevIdx := sess.ActiveIndex()
	sess.SelectScope(idx)
	if sess.ActiveIndex() == prevIdx {
		return
	}
	if m.ed().DisabledReason() != "" {
		m.focusArea = 0
		return
	}
	if m.focusActive() {
		m.tree = m.buildWorkbenchTree()
	} else {
		m.tree = buildDepGraph(m.packages, m.deps)
	}
	m.treeCursor = 0
	m.optCursor = 0
	m.treeOff = 0
	m.optOff = 0
	m.rebuildFlat()
	if len(m.flat) > 0 {
		m.selectFirstPkg()
	}
}

func (m *Model) renderScopeBar(contentWidth, baseX, baseY int) (string, []scopeTabHitbox) {
	sess := m.sess()
	scopes := sess.Scopes()
	if !sess.MultiUnit() || len(scopes) == 0 {
		return "", nil
	}
	var hitboxes []scopeTabHitbox
	var b strings.Builder
	col := 0

	unitsPrefix := optionDescStyle.Render(m.text(textUnitsLabel)) + " "
	b.WriteString(unitsPrefix)
	col += lipgloss.Width(m.text(textUnitsLabel)) + 1

	activeIdx := sess.ActiveIndex()
	for i, sc := range scopes {
		if i > 0 {
			b.WriteString(" ")
			col++
		}
		star := ""
		if sc.DisabledReason() != "" {
			star = "!"
		} else if sc.HasChanges() {
			star = "*"
		}
		tag := fmt.Sprintf("[%d:%s%s]", i+1, sc.Name(), star)
		w := lipgloss.Width(tag)
		hitboxes = append(hitboxes, scopeTabHitbox{
			idx: i,
			rect: dialogRect{
				x:      baseX + col,
				y:      baseY,
				width:  w,
				height: 1,
			},
		})
		if i == activeIdx {
			b.WriteString(optionNameStyle.Bold(true).Underline(true).Render(tag))
		} else {
			b.WriteString(optionDescStyle.Render(tag))
		}
		col += w
	}

	if sc := sess.Active(); sc != nil {
		var metaParts []string
		if !sc.Install() {
			if consumers := sc.Consumers(); len(consumers) > 0 {
				metaParts = append(metaParts, m.textf(textUnitUpstream, strings.Join(consumers, ", ")))
			} else {
				metaParts = append(metaParts, m.text(textUnitNoInstall))
			}
		}
		if ext := sc.Extends(); ext != "" {
			metaParts = append(metaParts, m.textf(textUnitExtends, ext))
		}
		if len(metaParts) > 0 {
			meta := "  (" + strings.Join(metaParts, " · ") + ")"
			b.WriteString(optionDescStyle.Render(meta))
		}
	}

	rendered := lipgloss.NewStyle().MaxWidth(contentWidth).Render(b.String())
	return rendered, hitboxes
}

func (m *Model) optionProvenanceBadge(pkg, opt string) string {
	if !m.isMultiUnit() {
		return ""
	}
	switch m.ed().State(pkg, opt).Provenance {
	case config.ProvenanceShared:
		return "[" + m.text(textProvShared) + "]"
	case config.ProvenanceExtends:
		return "[" + m.text(textProvExtends) + "]"
	case config.ProvenanceUnit:
		return "[" + m.text(textProvUnit) + "]"
	default:
		return ""
	}
}

func (m *Model) optionProvenanceDetail(pkg, opt string) (string, string) {
	if !m.isMultiUnit() {
		return "", ""
	}
	u := m.ed()
	st := u.State(pkg, opt)
	switch st.Provenance {
	case config.ProvenanceShared:
		return m.text(textProvDetailShared), ""
	case config.ProvenanceExtends:
		extTarget := u.Extends()
		if extTarget == "" {
			if resolved := m.sess().Resolved(); resolved != nil && resolved.Leaf != nil {
				extTarget = resolved.Leaf.Extends
			}
		}
		label := m.text(textProvDetailExtends)
		if extTarget != "" {
			label = m.textf(textProvDetailExtendsOf, extTarget)
		}
		return label, ""
	case config.ProvenanceUnit:
		if st.HasInherited {
			return m.text(textProvDetailUnit), m.text(textResetHintRevert)
		}
		return m.text(textProvDetailUnit), m.text(textResetHintDefault)
	default:
		return m.text(textProvDefault), ""
	}
}

func (m *Model) hasAnyMultiUnitChanges() bool {
	return m.sess().HasChanges()
}

func (m *Model) totalModifiedCount() int {
	return m.sess().TotalModifiedCount()
}

func (m *Model) ActiveScopeName() string {
	if !m.isMultiUnit() {
		return ""
	}
	if u := m.ed(); u != nil {
		return u.Name()
	}
	return ""
}

func (m *Model) MultiUnitScopeCount() int {
	if !m.isMultiUnit() {
		return 0
	}
	return len(m.sess().Scopes())
}
