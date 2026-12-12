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
	if m.positions == nil {
		m.positions = map[string]navigation{}
	}
	if m.ed().DisabledReason() == "" {
		m.positions[m.ed().Name()] = m.position()
	}
	sess.SelectScope(idx)
	if sess.ActiveIndex() == prevIdx {
		return
	}
	m.guide.back = nil
	if m.ed().DisabledReason() != "" {
		m.focusArea = 0
		return
	}
	m.restorePosition(m.positions[m.ed().Name()])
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
	tags := make([]string, len(scopes))
	for i, sc := range scopes {
		star := ""
		if sc.DisabledReason() != "" {
			star = "!"
		} else if sc.HasChanges() {
			star = "*"
		}
		tags[i] = fmt.Sprintf("[%d:%s%s]", i+1, sc.Name(), star)
	}
	tags[activeIdx] = ">" + tags[activeIdx]
	start := activeIdx
	available := max(1, contentWidth-col)
	used := lipgloss.Width(tags[start])
	for start > 0 && used+1+lipgloss.Width(tags[start-1]) <= available {
		start--
		used += 1 + lipgloss.Width(tags[start])
	}
	for i := start; i < len(tags); i++ {
		tag := truncateDisplay(tags[i], available)
		w := lipgloss.Width(tag)
		if i > start {
			if col+1+w > contentWidth {
				break
			}
			b.WriteString(" ")
			col++
		}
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

	if len(hitboxes) < len(scopes) && col+4 <= contentWidth {
		b.WriteString("  u…")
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
	case config.ProvenanceOverride:
		return m.text(textExplicitSource), ""
	case config.ProvenanceCleared, config.ProvenanceChip, config.ProvenanceDerived, config.ProvenanceToolchain:
		return string(st.Provenance), ""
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
