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

func (m *Model) unitScopeIndices() []int {
	var out []int
	for i, sc := range m.sess().Scopes() {
		if sc != nil && !sc.IsShared() {
			out = append(out, i)
		}
	}
	return out
}

func (m *Model) activeUnitPos() int {
	indices := m.unitScopeIndices()
	active := m.sess().ActiveIndex()
	for pos, sessIdx := range indices {
		if sessIdx == active {
			return pos
		}
	}
	return 0
}

func (m *Model) SwitchScope(idx int) {
	sess := m.sess()
	indices := m.unitScopeIndices()
	if !sess.MultiUnit() || len(indices) == 0 {
		return
	}
	idx = wrapIndex(idx, len(indices))
	targetSessIdx := indices[idx]
	prevIdx := sess.ActiveIndex()
	if m.positions == nil {
		m.positions = map[string]navigation{}
	}
	if m.ed().DisabledReason() == "" {
		m.positions[m.ed().Name()] = m.position()
	}
	sess.SelectScope(targetSessIdx)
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
	return sc.Name()
}

func (m *Model) scopeOverlayLabel(idx int, sc *config.ScopeSession) string {
	name := m.scopeDisplayName(sc)
	if sc == nil {
		return fmt.Sprintf("%d: %s", idx+1, name)
	}
	if !sc.Install() && sc.InactiveUnit() {
		return fmt.Sprintf("%d: %s ○ (%s)", idx+1, name, m.text(textUnitInactiveMeta))
	}
	if !sc.Install() && len(sc.Consumers()) > 0 {
		return fmt.Sprintf("%d: %s ●", idx+1, name)
	}
	if sc.Install() && len(sc.Consumers()) == 0 {
		return fmt.Sprintf("%d: %s (%s)", idx+1, name, m.text(textUnitDeliveryRoot))
	}
	return fmt.Sprintf("%d: %s", idx+1, name)
}

func (m *Model) unitHasEffectiveChanges(sc *config.ScopeSession) bool {
	if sc == nil {
		return false
	}
	if sc.HasChanges() {
		return true
	}
	sh := sc.SharedScope()
	if sh == nil || !sh.HasChanges() {
		return false
	}
	for _, d := range sh.Diff() {
		if d.Package == "" && sc.CompilerIndependent() {
			continue
		}
		if sc.AllowsPackage(d.Package) && sc.TargetsShared(d.Package, d.Option) {
			return true
		}
	}
	return false
}

func (m *Model) renderScopeBar(contentWidth, baseX, baseY int) (string, []scopeTabHitbox) {
	sess := m.sess()
	indices := m.unitScopeIndices()
	if !sess.MultiUnit() || len(indices) == 0 {
		return "", nil
	}
	allScopes := sess.Scopes()
	scopes := make([]*config.ScopeSession, len(indices))
	for i, sessIdx := range indices {
		scopes[i] = allScopes[sessIdx]
	}
	var hitboxes []scopeTabHitbox
	var b strings.Builder
	col := 0

	unitsPrefix := styleMuted.Render(m.text(textUnitsLabel)) + " "
	b.WriteString(unitsPrefix)
	col += lipgloss.Width(m.text(textUnitsLabel)) + 1

	activeIdx := m.activeUnitPos()
	tags := make([]string, len(scopes))
	for i, sc := range scopes {
		star := ""
		if sc.DisabledReason() != "" {
			star = "!"
		} else if m.unitHasEffectiveChanges(sc) {
			star = "*"
		}
		badge := ""
		if !sc.Install() {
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
	start := activeIdx
	used := lipgloss.Width(tags[start])
	for start > 0 && used+1+lipgloss.Width(tags[start-1]) <= available {
		used += 1 + lipgloss.Width(tags[start-1])
		start--
	}
	for i := start; i < len(tags); i++ {
		tag := truncateDisplay(tags[i], available)
		w := lipgloss.Width(tag)
		if i > start {
			if col+1+w > contentWidth {
				break
			}
			b.WriteByte(' ')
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
			b.WriteString(styleSuccess.Bold(true).Underline(true).Render(tag))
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
		if !sc.Install() {
			if sc.InactiveUnit() {
				metaText := m.text(textUnitInactiveMeta)
				if len(m.sess().InactiveUnitActivators(sc.Name())) > 0 {
					metaText += " · E " + m.text(textEnableUnitKey)
				}
				metaParts = append(metaParts, metaText)
			} else if consumers := sc.Consumers(); len(consumers) > 0 {
				metaParts = append(metaParts, m.textf(textUnitUpstream, strings.Join(consumers, ", ")))
			} else {
				metaParts = append(metaParts, m.text(textUnitNoInstall))
			}
		} else if len(sc.Consumers()) == 0 {
			metaParts = append(metaParts, m.text(textUnitDeliveryRoot))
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
	if m.ed().TargetsShared(pkg, opt) {
		return "[" + m.text(textProvShared) + "]"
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
	if u.TargetsShared(pkg, opt) {
		if st.Provenance == config.ProvenanceShared {
			return m.text(textProvDetailShared), m.text(textScopeHintToUnit)
		}
		return m.text(textProvDetailSharedContract), m.text(textScopeHintToUnit)
	}
	shareHint := ""
	if !u.HasUnitExtendsBinding(pkg, opt) {
		shareHint = m.text(textScopeHintToShared)
	}
	joinHint := func(first, second string) string {
		if first == "" {
			return second
		}
		if second == "" {
			return first
		}
		return first + " · " + second
	}
	switch st.Provenance {
	case config.ProvenanceShared:
		return m.text(textProvDetailShared), m.text(textScopeHintToUnit)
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
		return label, shareHint
	case config.ProvenanceUnit:
		if st.HasInherited {
			return m.text(textProvDetailUnit), joinHint(m.text(textResetHintRevert), shareHint)
		}
		return m.text(textProvDetailUnit), joinHint(m.text(textResetHintDefault), shareHint)
	case config.ProvenanceOverride:
		return m.text(textExplicitSource), shareHint
	case config.ProvenanceCleared, config.ProvenanceChip, config.ProvenanceDerived, config.ProvenanceToolchain:
		return string(st.Provenance), shareHint
	default:
		return m.text(textProvDefault), shareHint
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
	return len(m.unitScopeIndices())
}
