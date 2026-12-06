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
	name       string
	label      string
	install    bool
	roots      []string
	extends    string
	inherited  *config.ConfigFile
	editor     *config.Editor
	wb         *config.Workbench
	provenance config.OptionProvenance
	cleared    scopeOptionSet
	reverted   scopeOptionSet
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

func (sc *scopeEntry) clearPendingFlags(pkg, opt string) {
	sc.cleared.remove(pkg, opt)
	sc.reverted.remove(pkg, opt)
}

func (m *Model) initMultiUnitScopes(wb *config.Workbench) {
	if wb == nil || !wb.MultiUnit || len(wb.Units) == 0 {
		return
	}
	m.multiUnit = true
	m.resolvedCfg = wb.Resolved
	m.scopes = make([]*scopeEntry, 0, 1+len(wb.Units))

	m.scopes = append(m.scopes, &scopeEntry{
		name:     "",
		label:    "Shared",
		editor:   m.editor,
		wb:       wb,
		cleared:  newScopeOptionSet(),
		reverted: newScopeOptionSet(),
	})

	defaultIdx := 1
	foundInstall := false
	for i, u := range wb.Units {
		uEd := resolveInitialState(u.Workbench)
		m.scopes = append(m.scopes, &scopeEntry{
			name:       u.Name,
			label:      u.Name,
			install:    u.Install,
			roots:      append([]string(nil), u.Roots...),
			extends:    u.Extends,
			inherited:  u.Inherited,
			editor:     uEd,
			wb:         u.Workbench,
			provenance: u.Provenance,
			cleared:    newScopeOptionSet(),
			reverted:   newScopeOptionSet(),
		})
		if u.Install && !foundInstall {
			defaultIdx = i + 1
			foundInstall = true
		}
	}

	m.rebuildSharedUnionPreview()
	m.activeScope = -1
	m.SwitchScope(defaultIdx)
}

func (m *Model) rebuildSharedUnionPreview() {
	if !m.multiUnit || len(m.scopes) < 2 {
		return
	}
	shared := m.scopes[0]
	unionActive := make(map[string]bool)
	unionDeps := make(map[string][]string)
	unionRoots := make([]string, 0)
	rootSeen := make(map[string]bool)
	for _, sc := range m.scopes[1:] {
		if sc.wb == nil {
			continue
		}
		prev := sc.wb.InitialPreview
		for _, r := range prev.Roots {
			if !rootSeen[r] {
				rootSeen[r] = true
				unionRoots = append(unionRoots, r)
			}
		}
		for pkg, active := range prev.ActivePackages {
			if active {
				unionActive[pkg] = true
			}
		}
		for pkg, deps := range prev.ActiveDeps {
			existing := unionDeps[pkg]
			seen := make(map[string]bool, len(existing))
			for _, d := range existing {
				seen[d] = true
			}
			for _, d := range deps {
				if !seen[d] {
					seen[d] = true
					existing = append(existing, d)
				}
			}
			unionDeps[pkg] = existing
		}
	}
	if len(unionActive) == 0 {
		return
	}
	shared.wb.FocusActive = true
	shared.wb.InitialPreview = config.Preview{
		Roots:          unionRoots,
		ActivePackages: unionActive,
		ActiveDeps:     unionDeps,
		DerivedOptions: shared.wb.InitialPreview.DerivedOptions,
		DerivedOwners:  shared.wb.InitialPreview.DerivedOwners,
	}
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
	return !sc.cleared.empty() || !sc.reverted.empty()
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
	if idx == 0 {
		m.rebuildSharedUnionPreview()
	}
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
	if idx > 0 {
		m.refreshPreview()
	}
}

func (m *Model) renderScopeBar(contentWidth, baseX, baseY int) (string, []scopeTabHitbox) {
	if !m.multiUnit || len(m.scopes) == 0 {
		return "", nil
	}
	var hitboxes []scopeTabHitbox
	var b strings.Builder
	col := 0

	appendPlain := func(s string) {
		b.WriteString(s)
		col += lipgloss.Width(s)
	}
	appendTab := func(idx int, label string) {
		star := ""
		if m.scopeModified(m.scopes[idx]) {
			star = "*"
		}
		tag := fmt.Sprintf("[%d:%s%s]", idx+1, label, star)
		w := lipgloss.Width(tag)
		hitboxes = append(hitboxes, scopeTabHitbox{
			idx: idx,
			rect: dialogRect{
				x:      baseX + col,
				y:      baseY,
				width:  w,
				height: 1,
			},
		})
		if idx == m.activeScope {
			b.WriteString(optionNameStyle.Bold(true).Underline(true).Render(tag))
		} else {
			b.WriteString(optionDescStyle.Render(tag))
		}
		col += w
	}

	sharedPrefix := optionDescStyle.Render(m.text(textSharedConfigLabel)) + " "
	b.WriteString(sharedPrefix)
	col += lipgloss.Width(m.text(textSharedConfigLabel)) + 1
	appendTab(0, m.text(textSharedScope))

	sep := " │ "
	b.WriteString(helpSepStyle.Render(sep))
	col += lipgloss.Width(sep)

	unitsPrefix := optionDescStyle.Render(m.text(textUnitsLabel)) + " "
	b.WriteString(unitsPrefix)
	col += lipgloss.Width(m.text(textUnitsLabel)) + 1

	for i := 1; i < len(m.scopes); i++ {
		if i > 1 {
			appendPlain(" ")
		}
		appendTab(i, m.scopes[i].label)
	}

	if sc := m.currentScope(); sc != nil && sc.name != "" {
		var metaParts []string
		if !sc.install {
			metaParts = append(metaParts, m.text(textUnitNoInstall))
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
	if sc.cleared.has(pkg, opt) {
		return config.ValueSourceCleared
	}
	isExplicit := sc.editor.IsExplicit(pkg, opt)
	if sc.name == "" {
		if isExplicit {
			return config.ValueSourceShared
		}
		return config.ValueSourceDefault
	}
	if sc.reverted.has(pkg, opt) {
		return m.inheritedSourceFor(sc, pkg, opt)
	}
	if sc.editor.IsModified(pkg, opt) && isExplicit {
		return config.ValueSourceUnit
	}
	if src, ok := sc.baseProvenance(pkg, opt); ok {
		return src
	}
	return config.ValueSourceDefault
}

func (m *Model) sharedExplicitValue(pkg, opt string) (any, bool) {
	if len(m.scopes) == 0 || m.scopes[0].editor == nil {
		return nil, false
	}
	ed := m.scopes[0].editor
	if !ed.IsExplicit(pkg, opt) {
		return nil, false
	}
	if pkg == GlobalPkgName {
		v, ok := ed.GlobalValues[opt]
		return v, ok && v != nil
	}
	if ed.Values[pkg] == nil {
		return nil, false
	}
	v, ok := ed.Values[pkg][opt]
	return v, ok && v != nil
}

func (m *Model) inheritedValueAndSource(sc *scopeEntry, pkg, opt string) (any, config.ValueSource, bool) {
	if sc == nil || sc.name == "" {
		return nil, config.ValueSourceDefault, false
	}
	inhSrc := m.inheritedSourceFor(sc, pkg, opt)
	if inhSrc == config.ValueSourceShared {
		if v, ok := m.sharedExplicitValue(pkg, opt); ok {
			return v, config.ValueSourceShared, true
		}
		return nil, config.ValueSourceDefault, false
	}
	if sc.inherited != nil {
		if pkg == GlobalPkgName {
			if opt == api.ToolchainOptionName {
				if sc.inherited.Global != nil && sc.inherited.Global.Toolchain != "" {
					return sc.inherited.Global.Toolchain, inhSrc, true
				}
			} else if sc.inherited.Global != nil {
				if v, ok := sc.inherited.Global.Options[opt]; ok && v != nil {
					return v, inhSrc, true
				}
			}
		} else if entry := sc.inherited.Entries[pkg]; entry != nil {
			if v, ok := entry.Options[opt]; ok && v != nil {
				return v, inhSrc, true
			}
		}
	}
	if v, ok := m.sharedExplicitValue(pkg, opt); ok {
		return v, config.ValueSourceShared, true
	}
	return nil, config.ValueSourceDefault, false
}

func (m *Model) inheritedSourceFor(sc *scopeEntry, pkg, opt string) config.ValueSource {
	if sc == nil || sc.name == "" {
		return config.ValueSourceDefault
	}
	if origSrc, ok := sc.baseProvenance(pkg, opt); ok && (origSrc == config.ValueSourceShared || origSrc == config.ValueSourceExtends) {
		return origSrc
	}
	if sc.inherited != nil {
		cfgPkg := pkg
		if pkg == GlobalPkgName {
			cfgPkg = ""
		}
		if sc.inherited.HasExplicitOption(cfgPkg, opt) {
			if sc.extends != "" {
				return config.ValueSourceExtends
			}
			if _, ok := m.sharedExplicitValue(pkg, opt); ok {
				return config.ValueSourceShared
			}
			return config.ValueSourceExtends
		}
	}
	if _, ok := m.sharedExplicitValue(pkg, opt); ok {
		return config.ValueSourceShared
	}
	return config.ValueSourceDefault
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
	case config.ValueSourceCleared:
		return "[" + m.text(textProvCleared) + "]"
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
		if sc.name == "" {
			return m.text(textProvDetailShared), m.text(textResetHintDefault)
		}
		return m.text(textProvDetailShared), m.text(textResetHintClearNull)
	case config.ValueSourceExtends:
		extTarget := sc.extends
		if extTarget == "" && m.resolvedCfg != nil && m.resolvedCfg.Leaf != nil {
			extTarget = m.resolvedCfg.Leaf.Extends
		}
		label := m.text(textProvDetailExtends)
		if extTarget != "" {
			label = m.textf(textProvDetailExtendsOf, extTarget)
		}
		return label, m.text(textResetHintClearNull)
	case config.ValueSourceUnit:
		if _, _, hasInh := m.inheritedValueAndSource(sc, pkg, opt); hasInh {
			return m.text(textProvDetailUnit), m.text(textResetHintRevert)
		}
		return m.text(textProvDetailUnit), m.text(textResetHintDefault)
	case config.ValueSourceCleared:
		return m.text(textProvDetailCleared), ""
	default:
		return m.text(textProvDefault), ""
	}
}

func (m *Model) onMultiUnitOptionSet(pkg, opt string, val any) {
	sc := m.currentScope()
	if sc == nil {
		return
	}
	sc.clearPendingFlags(pkg, opt)
	if sc.name == "" {
		m.propagateSharedChangeToUnits(pkg, opt, val, false)
	}
}

func (m *Model) onMultiUnitOptionReset(pkg, opt string) {
	sc := m.currentScope()
	if sc == nil {
		return
	}
	sc.clearPendingFlags(pkg, opt)
	if sc.name == "" {
		if v, ok := m.sharedExplicitValue(pkg, opt); ok {
			m.propagateSharedChangeToUnits(pkg, opt, v, false)
		} else {
			m.propagateSharedChangeToUnits(pkg, opt, nil, true)
		}
	}
}

func (m *Model) resetMultiUnitOptionStep(pkg, opt string) {
	sc := m.currentScope()
	if sc == nil {
		return
	}
	if sc.name == "" {
		m.ed().ResetToDefault(pkg, opt)
		sc.clearPendingFlags(pkg, opt)
		m.propagateSharedChangeToUnits(pkg, opt, nil, true)
		m.refreshPreview()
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

	switch m.effectiveProvenance(sc, pkg, opt) {
	case config.ValueSourceUnit:
		if inhVal, inhSrc, ok := m.inheritedValueAndSource(sc, pkg, opt); ok {
			if hadLeafOverride {
				m.ed().Set(pkg, opt, inhVal)
				sc.cleared.remove(pkg, opt)
				sc.reverted.add(pkg, opt)
				sc.setProvenance(pkg, opt, inhSrc)
			} else {
				m.ed().Reset(pkg, opt)
				sc.clearPendingFlags(pkg, opt)
			}
		} else {
			m.ed().ResetToDefault(pkg, opt)
			sc.cleared.remove(pkg, opt)
			if hadLeafOverride {
				sc.reverted.add(pkg, opt)
			} else {
				sc.reverted.remove(pkg, opt)
			}
		}
	case config.ValueSourceShared, config.ValueSourceExtends:
		m.ed().ResetToDefault(pkg, opt)
		sc.reverted.remove(pkg, opt)
		sc.cleared.add(pkg, opt)
	default:
		m.ed().ResetToDefault(pkg, opt)
	}
	m.refreshPreview()
}

func (m *Model) propagateSharedChangeToUnits(pkg, opt string, val any, cleared bool) {
	if !m.multiUnit || len(m.scopes) < 2 {
		return
	}
	for _, sc := range m.scopes[1:] {
		src := m.effectiveProvenance(sc, pkg, opt)
		if src == config.ValueSourceUnit || src == config.ValueSourceExtends || src == config.ValueSourceCleared {
			continue
		}
		if !sc.editor.SyncInheritedValue(pkg, opt, val, cleared) {
			continue
		}
		if cleared {
			sc.setProvenance(pkg, opt, config.ValueSourceDefault)
		} else {
			sc.setProvenance(pkg, opt, config.ValueSourceShared)
		}
		if sc.wb != nil && sc.wb.Preview != nil {
			res := &ConfigResult{
				Values:         sc.editor.SparseValues(),
				GlobalValues:   sc.editor.SparseGlobalValues(),
				DerivedGlobals: sc.editor.DerivedGlobals,
				Description:    sc.editor.Desc,
				MenuconfigRan:  sc.editor.MenuconfigRan,
				PresetValues:   sc.editor.PresetValues,
			}
			if snap, err := res.Commit(sc.wb.BaseConfig, sc.editor.KConfigs, nil); err == nil {
				if prev, ok := sc.wb.Preview(snap); ok {
					sc.wb.InitialPreview = prev
					sc.editor.ApplyDerivedOptions(prev.DerivedOptions)
				}
			}
		}
	}
	m.rebuildSharedUnionPreview()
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
	for _, sc := range m.scopes {
		if sc.editor == nil {
			continue
		}
		n := sc.editor.ModifiedCount()
		seen := make(map[string]bool)
		countExtra := func(pkg, opt string) {
			key := pkg + "\x00" + opt
			if seen[key] {
				return
			}
			seen[key] = true
			if !sc.editor.IsModified(pkg, opt) {
				n++
			}
		}
		sc.cleared.each(countExtra)
		sc.reverted.each(countExtra)
		total += n
	}
	return total
}

func commitMultiUnitLeaf(base *config.ConfigFile, resolved *config.ResolvedProjectConfig, workDir string, scopes []*scopeEntry) (*config.ConfigFile, error) {
	commitScopes := make([]config.MultiUnitCommitScope, len(scopes))
	for i, sc := range scopes {
		commitScopes[i] = config.MultiUnitCommitScope{
			Name:          sc.name,
			Editor:        sc.editor,
			ClearedGlobal: sc.cleared.global,
			ClearedEntry:  sc.cleared.entry,
			RevertGlobal:  sc.reverted.global,
			RevertEntry:   sc.reverted.entry,
		}
	}
	return config.CommitMultiUnitLeaf(base, resolved, workDir, commitScopes)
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
		cp.cleared = sc.cleared.clone()
		cp.reverted = sc.reverted.clone()
		out[i] = &cp
	}
	return out
}
