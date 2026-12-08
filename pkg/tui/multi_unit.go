package tui

import (
	"fmt"
	"maps"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

type scopeTabHitbox struct {
	idx  int
	rect dialogRect
}

type scopeOptionSet struct {
	global map[string]bool
	entry  map[string]map[string]bool
}

func newScopeOptionSet() scopeOptionSet {
	return scopeOptionSet{
		global: make(map[string]bool),
		entry:  make(map[string]map[string]bool),
	}
}

func (s *scopeOptionSet) has(pkg, opt string) bool {
	if pkg == GlobalPkgName {
		return s.global[opt]
	}
	return s.entry[pkg] != nil && s.entry[pkg][opt]
}

func (s *scopeOptionSet) add(pkg, opt string) {
	if pkg == GlobalPkgName {
		s.global[opt] = true
		return
	}
	if s.entry[pkg] == nil {
		s.entry[pkg] = make(map[string]bool)
	}
	s.entry[pkg][opt] = true
}

func (s *scopeOptionSet) remove(pkg, opt string) {
	if pkg == GlobalPkgName {
		delete(s.global, opt)
		return
	}
	if s.entry[pkg] != nil {
		delete(s.entry[pkg], opt)
	}
}

func (s *scopeOptionSet) empty() bool {
	if len(s.global) > 0 {
		return false
	}
	for _, m := range s.entry {
		if len(m) > 0 {
			return false
		}
	}
	return true
}

func (s *scopeOptionSet) clone() scopeOptionSet {
	out := scopeOptionSet{
		global: maps.Clone(s.global),
		entry:  make(map[string]map[string]bool, len(s.entry)),
	}
	for k, v := range s.entry {
		out.entry[k] = maps.Clone(v)
	}
	return out
}

func (s *scopeOptionSet) each(fn func(pkg, opt string)) {
	for opt := range s.global {
		fn(GlobalPkgName, opt)
	}
	for pkg, opts := range s.entry {
		for opt := range opts {
			fn(pkg, opt)
		}
	}
}

type scopeEntry struct {
	name          string
	label         string
	install       bool
	roots         []string
	extends       string
	consumers     []string
	inherited     *config.ConfigFile
	inheritedProv config.OptionProvenance
	editor        *config.Editor
	wb            *config.Workbench
	provenance    config.OptionProvenance
	reverted      scopeOptionSet
}

func (sc *scopeEntry) setProvenance(pkg, opt string, src config.ValueSource) {
	if pkg == GlobalPkgName {
		if sc.provenance.Global == nil {
			sc.provenance.Global = make(map[string]config.ValueSource)
		}
		if src == config.ValueSourceDefault {
			delete(sc.provenance.Global, opt)
		} else {
			sc.provenance.Global[opt] = src
		}
		return
	}
	if sc.provenance.EntryOpt == nil {
		sc.provenance.EntryOpt = make(map[string]map[string]config.ValueSource)
	}
	if src == config.ValueSourceDefault {
		if sc.provenance.EntryOpt[pkg] != nil {
			delete(sc.provenance.EntryOpt[pkg], opt)
		}
		return
	}
	if sc.provenance.EntryOpt[pkg] == nil {
		sc.provenance.EntryOpt[pkg] = make(map[string]config.ValueSource)
	}
	sc.provenance.EntryOpt[pkg][opt] = src
}

func (sc *scopeEntry) baseProvenance(pkg, opt string) (config.ValueSource, bool) {
	if pkg == GlobalPkgName {
		src, ok := sc.provenance.Global[opt]
		return src, ok
	}
	if sc.provenance.EntryOpt == nil || sc.provenance.EntryOpt[pkg] == nil {
		return "", false
	}
	src, ok := sc.provenance.EntryOpt[pkg][opt]
	return src, ok
}

func (sc *scopeEntry) inheritedProvenance(pkg, opt string) config.ValueSource {
	if pkg == GlobalPkgName {
		if src, ok := sc.inheritedProv.Global[opt]; ok && src != "" {
			return src
		}
		return config.ValueSourceExtends
	}
	if sc.inheritedProv.EntryOpt != nil && sc.inheritedProv.EntryOpt[pkg] != nil {
		if src, ok := sc.inheritedProv.EntryOpt[pkg][opt]; ok && src != "" {
			return src
		}
	}
	return config.ValueSourceExtends
}

func (m *Model) initMultiUnitScopes(wb *config.Workbench) {
	if wb == nil || !wb.MultiUnit || len(wb.Units) == 0 {
		return
	}
	m.multiUnit = true
	m.resolvedCfg = wb.Resolved
	m.scopes = make([]*scopeEntry, 0, len(wb.Units))

	for _, u := range wb.Units {
		uEd := resolveInitialState(u.Workbench)
		uEd.Desc = wb.Description
		uEd.OrigDesc = wb.Description
		m.scopes = append(m.scopes, &scopeEntry{
			name:          u.Name,
			label:         u.Name,
			install:       u.Install,
			roots:         append([]string(nil), u.Roots...),
			extends:       u.Extends,
			consumers:     append([]string(nil), u.Consumers...),
			inherited:     u.Inherited,
			inheritedProv: u.InheritedProvenance,
			editor:        uEd,
			wb:            u.Workbench,
			provenance:    u.Provenance,
			reverted:      newScopeOptionSet(),
		})
	}

	m.activeScope = -1
	m.SwitchScope(0)
}

func (m *Model) currentScope() *scopeEntry {
	if !m.multiUnit || len(m.scopes) == 0 || m.activeScope < 0 || m.activeScope >= len(m.scopes) {
		return nil
	}
	return m.scopes[m.activeScope]
}

func (m *Model) scopeModified(sc *scopeEntry) bool {
	if sc == nil {
		return false
	}
	if sc.editor != nil && sc.editor.HasChanges() {
		return true
	}
	return !sc.reverted.empty()
}

func (m *Model) SwitchScope(idx int) {
	if !m.multiUnit || len(m.scopes) == 0 {
		return
	}
	if idx < 0 {
		idx = len(m.scopes) - 1
	} else if idx >= len(m.scopes) {
		idx = 0
	}
	if idx == m.activeScope {
		return
	}
	m.activeScope = idx
	sc := m.scopes[idx]
	wb := sc.wb
	m.editor = sc.editor
	m.optCounts = computeOptCountsForHost(wb.Options, wb.GlobalOptions, wb.HostPackages)
	m.deps = normalizeGraphDeps(wb.Packages, wb.Deps)
	m.hostPackages = wb.HostPackages
	m.containers = wb.Containers
	m.pkgContainer = wb.PackageContainer
	m.preview = wb.InitialPreview
	m.focusActive = wb.FocusActive
	m.baseConfig = wb.BaseConfig
	m.previewFn = wb.Preview
	localOrder, localSet := extractLocalPackages(wb.Packages)
	m.localPkgOrder = localOrder
	m.localPkgSet = localSet
	if m.focusActive {
		m.tree = m.buildWorkbenchTree()
	} else {
		m.tree = buildDepGraph(wb.Packages, wb.Deps)
	}
	m.treeCursor = 0
	m.optCursor = 0
	m.treeOff = 0
	m.optOff = 0
	m.rebuildFlat()
	if len(m.flat) > 0 {
		m.selectFirstPkg()
	}
	m.refreshPreview()
}

func (m *Model) renderScopeBar(contentWidth, baseX, baseY int) (string, []scopeTabHitbox) {
	if !m.multiUnit || len(m.scopes) == 0 {
		return "", nil
	}
	var hitboxes []scopeTabHitbox
	var b strings.Builder
	col := 0

	unitsPrefix := optionDescStyle.Render(m.text(textUnitsLabel)) + " "
	b.WriteString(unitsPrefix)
	col += lipgloss.Width(m.text(textUnitsLabel)) + 1

	for i, sc := range m.scopes {
		if i > 0 {
			b.WriteString(" ")
			col++
		}
		star := ""
		if m.scopeModified(sc) {
			star = "*"
		}
		tag := fmt.Sprintf("[%d:%s%s]", i+1, sc.label, star)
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
		if i == m.activeScope {
			b.WriteString(optionNameStyle.Bold(true).Underline(true).Render(tag))
		} else {
			b.WriteString(optionDescStyle.Render(tag))
		}
		col += w
	}

	if sc := m.currentScope(); sc != nil {
		var metaParts []string
		if !sc.install {
			if len(sc.consumers) > 0 {
				metaParts = append(metaParts, m.textf(textUnitUpstream, strings.Join(sc.consumers, ", ")))
			} else {
				metaParts = append(metaParts, m.text(textUnitNoInstall))
			}
		}
		if sc.extends != "" {
			metaParts = append(metaParts, m.textf(textUnitExtends, sc.extends))
		}
		if len(metaParts) > 0 {
			meta := "  (" + strings.Join(metaParts, " · ") + ")"
			b.WriteString(optionDescStyle.Render(meta))
		}
	}

	rendered := lipgloss.NewStyle().MaxWidth(contentWidth).Render(b.String())
	return rendered, hitboxes
}

func (m *Model) effectiveProvenance(sc *scopeEntry, pkg, opt string) config.ValueSource {
	if sc == nil {
		return config.ValueSourceDefault
	}
	if sc.reverted.has(pkg, opt) {
		if _, ok := m.inheritedValue(sc, pkg, opt); ok {
			return sc.inheritedProvenance(pkg, opt)
		}
		return config.ValueSourceDefault
	}
	if sc.editor.IsModified(pkg, opt) && sc.editor.IsExplicit(pkg, opt) {
		return config.ValueSourceUnit
	}
	if src, ok := sc.baseProvenance(pkg, opt); ok {
		if src == config.ValueSourceCleared {
			return config.ValueSourceDefault
		}
		return src
	}
	return config.ValueSourceDefault
}

func (m *Model) inheritedValue(sc *scopeEntry, pkg, opt string) (any, bool) {
	if sc == nil || sc.inherited == nil {
		return nil, false
	}
	if pkg == GlobalPkgName {
		if opt == api.ToolchainOptionName {
			if sc.inherited.Global != nil && sc.inherited.Global.Toolchain != "" {
				return sc.inherited.Global.Toolchain, true
			}
			return nil, false
		}
		if sc.inherited.Global != nil {
			if v, ok := sc.inherited.Global.Options[opt]; ok && v != nil {
				return v, true
			}
		}
		return nil, false
	}
	if entry := sc.inherited.Entries[pkg]; entry != nil {
		if v, ok := entry.Options[opt]; ok && v != nil {
			return v, true
		}
	}
	return nil, false
}

func (m *Model) optionProvenanceBadge(pkg, opt string) string {
	sc := m.currentScope()
	if sc == nil {
		return ""
	}
	switch m.effectiveProvenance(sc, pkg, opt) {
	case config.ValueSourceShared:
		return "[" + m.text(textProvShared) + "]"
	case config.ValueSourceExtends:
		return "[" + m.text(textProvExtends) + "]"
	case config.ValueSourceUnit:
		return "[" + m.text(textProvUnit) + "]"
	default:
		return ""
	}
}

func (m *Model) optionProvenanceDetail(pkg, opt string) (string, string) {
	sc := m.currentScope()
	if sc == nil {
		return "", ""
	}
	switch m.effectiveProvenance(sc, pkg, opt) {
	case config.ValueSourceShared:
		return m.text(textProvDetailShared), ""
	case config.ValueSourceExtends:
		extTarget := sc.extends
		if extTarget == "" && m.resolvedCfg != nil && m.resolvedCfg.Leaf != nil {
			extTarget = m.resolvedCfg.Leaf.Extends
		}
		label := m.text(textProvDetailExtends)
		if extTarget != "" {
			label = m.textf(textProvDetailExtendsOf, extTarget)
		}
		return label, ""
	case config.ValueSourceUnit:
		if _, hasInh := m.inheritedValue(sc, pkg, opt); hasInh {
			return m.text(textProvDetailUnit), m.text(textResetHintRevert)
		}
		return m.text(textProvDetailUnit), m.text(textResetHintDefault)
	default:
		return m.text(textProvDefault), ""
	}
}

func (m *Model) onMultiUnitOptionSet(pkg, opt string, _ any) {
	sc := m.currentScope()
	if sc == nil {
		return
	}
	sc.reverted.remove(pkg, opt)
}

func (m *Model) onMultiUnitOptionReset(pkg, opt string) {
	sc := m.currentScope()
	if sc == nil {
		return
	}
	sc.reverted.remove(pkg, opt)
}

func (m *Model) resetMultiUnitOptionStep(pkg, opt string) {
	sc := m.currentScope()
	if sc == nil {
		return
	}
	if m.effectiveProvenance(sc, pkg, opt) != config.ValueSourceUnit {
		return
	}

	hadLeafOverride := false
	if m.resolvedCfg != nil && m.resolvedCfg.Leaf != nil {
		cfgPkg := pkg
		if pkg == GlobalPkgName {
			cfgPkg = ""
		}
		hadLeafOverride = m.resolvedCfg.Leaf.HasUnitExplicitOption(sc.name, cfgPkg, opt)
	}

	if inhVal, ok := m.inheritedValue(sc, pkg, opt); ok {
		if hadLeafOverride {
			m.ed().Set(pkg, opt, inhVal)
			sc.reverted.add(pkg, opt)
			sc.setProvenance(pkg, opt, sc.inheritedProvenance(pkg, opt))
		} else {
			m.ed().Reset(pkg, opt)
			sc.reverted.remove(pkg, opt)
		}
	} else {
		m.ed().ResetToDefault(pkg, opt)
		if hadLeafOverride {
			sc.reverted.add(pkg, opt)
		} else {
			sc.reverted.remove(pkg, opt)
		}
	}
	m.refreshPreview()
}

func (m *Model) hasAnyMultiUnitChanges() bool {
	if !m.multiUnit {
		return m.ed().HasChanges()
	}
	for _, sc := range m.scopes {
		if m.scopeModified(sc) {
			return true
		}
	}
	return false
}

func (m *Model) totalModifiedCount() int {
	if !m.multiUnit {
		return m.modifiedCount()
	}
	total := 0
	descCounted := false
	for _, sc := range m.scopes {
		if sc.editor == nil {
			continue
		}
		n := sc.editor.ModifiedCount()
		if sc.editor.Desc != sc.editor.OrigDesc {
			if descCounted {
				n--
			} else {
				descCounted = true
			}
		}
		sc.reverted.each(func(pkg, opt string) {
			if !sc.editor.IsModified(pkg, opt) {
				n++
			}
		})
		total += n
	}
	return total
}

func commitMultiUnitLeaf(base *config.ConfigFile, resolved *config.ResolvedProjectConfig, scopes []*scopeEntry) (*config.ConfigFile, error) {
	commitScopes := make([]config.MultiUnitCommitScope, len(scopes))
	for i, sc := range scopes {
		commitScopes[i] = config.MultiUnitCommitScope{
			Name:         sc.name,
			Editor:       sc.editor,
			RevertGlobal: sc.reverted.global,
			RevertEntry:  sc.reverted.entry,
		}
	}
	return config.CommitMultiUnitLeaf(base, resolved, commitScopes)
}

func (m *Model) ActiveScopeName() string {
	if sc := m.currentScope(); sc != nil {
		return sc.name
	}
	return ""
}

func (m *Model) MultiUnitScopeCount() int {
	return len(m.scopes)
}

func (m *Model) snapshotScopes() []*scopeEntry {
	if !m.multiUnit {
		return nil
	}
	out := make([]*scopeEntry, len(m.scopes))
	for i, sc := range m.scopes {
		cp := *sc
		cp.reverted = sc.reverted.clone()
		out[i] = &cp
	}
	return out
}
