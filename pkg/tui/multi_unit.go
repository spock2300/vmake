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

func (m *Model) scopeDisplayName(sc *config.ScopeSession) string {
	if sc == nil {
		return ""
	}
	if sc.IsShared() {
		return m.text(textSharedTabName)
	}
	return sc.Name()
}

func (m *Model) scopeOverlayLabel(idx int, sc *config.ScopeSession) string {
	name := m.scopeDisplayName(sc)
	if sc == nil {
		return fmt.Sprintf("%d: %s", idx+1, name)
	}
	if sc.IsShared() {
		return fmt.Sprintf("%d: %s (%s)", idx+1, name, m.text(textUnitSharedMeta))
	}
	if !sc.Install() && sc.InactiveUnit() {
		return fmt.Sprintf("%d: %s ○ (%s)", idx+1, name, m.text(textUnitInactiveMeta))
	}
	if !sc.Install() && len(sc.Consumers()) > 0 {
		return fmt.Sprintf("%d: %s ●", idx+1, name)
	}
	return fmt.Sprintf("%d: %s", idx+1, name)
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

	unitsPrefix := styleMuted.Render(m.text(textUnitsLabel)) + " "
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
		badge := ""
		if !sc.IsShared() && !sc.Install() {
			if sc.InactiveUnit() {
				badge = " ○"
			} else if len(sc.Consumers()) > 0 {
				badge = " ●"
			}
		}
		tags[i] = fmt.Sprintf("[%d:%s%s%s]", i+1, m.scopeDisplayName(sc), star, badge)
	}
	tags[activeIdx] = ">" + tags[activeIdx]

	available := max(1, contentWidth-col)
	totalWithSep := func(sharedSep string) int {
		sum := 0
		for i, tag := range tags {
			if i > 0 {
				if scopes[i].IsShared() {
					sum += lipgloss.Width(sharedSep)
				} else {
					sum++
				}
			}
			sum += lipgloss.Width(tag)
		}
		return sum
	}
	fullSep := "  │ " + m.text(textSharedBarPrefix) + " "
	sharedSep := " "
	if totalWithSep(fullSep) <= available {
		sharedSep = fullSep
	} else if totalWithSep(" │ ") <= available {
		sharedSep = " │ "
	}
	gapBefore := func(i int) string {
		if i > 0 && scopes[i].IsShared() {
			return sharedSep
		}
		return " "
	}

	start := activeIdx
	used := lipgloss.Width(tags[start])
	for start > 0 && used+lipgloss.Width(gapBefore(start))+lipgloss.Width(tags[start-1]) <= available {
		used += lipgloss.Width(gapBefore(start)) + lipgloss.Width(tags[start-1])
		start--
	}
	for i := start; i < len(tags); i++ {
		tag := truncateDisplay(tags[i], available)
		w := lipgloss.Width(tag)
		if i > start {
			gap := gapBefore(i)
			gapW := lipgloss.Width(gap)
			if col+gapW+w > contentWidth {
				break
			}
			b.WriteString(styleMuted.Render(gap))
			col += gapW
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
			b.WriteString(styleSuccess.Bold(true).Underline(true).Render(tag))
		} else if scopes[i].IsShared() {
			b.WriteString(styleAccent.Render(tag))
		} else {
			b.WriteString(styleMuted.Render(tag))
		}
		col += w
	}

	if len(hitboxes) < len(scopes) && col+4 <= contentWidth {
		b.WriteString("  u…")
	}
	if sc := sess.Active(); sc != nil {
		var metaParts []string
		if sc.IsShared() {
			metaParts = append(metaParts, m.text(textUnitSharedMeta))
		} else if !sc.Install() {
			if sc.InactiveUnit() {
				metaParts = append(metaParts, m.text(textUnitInactiveMeta))
			} else if consumers := sc.Consumers(); len(consumers) > 0 {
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
			b.WriteString(styleMuted.Render(meta))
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
