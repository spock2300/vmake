package tui

import (
	"fmt"
	"maps"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/spock2300/vmake/pkg/config"
)

type scopeEntry struct {
	name          string
	label         string
	install       bool
	roots         []string
	extends       string
	editor        *config.Editor
	wb            *config.Workbench
	provenance    config.OptionProvenance
	clearedGlobal map[string]bool
	clearedEntry  map[string]map[string]bool
}

func (m *Model) initMultiUnitScopes(wb *config.Workbench) {
	if wb == nil || !wb.MultiUnit || len(wb.Units) == 0 {
		return
	}
	m.multiUnit = true
	m.resolvedCfg = wb.Resolved
	m.scopes = make([]*scopeEntry, 0, 1+len(wb.Units))

	m.scopes = append(m.scopes, &scopeEntry{
		name:          "",
		label:         "Shared",
		editor:        m.editor,
		wb:            wb,
		clearedGlobal: make(map[string]bool),
		clearedEntry:  make(map[string]map[string]bool),
	})

	for _, u := range wb.Units {
		uEd := resolveInitialState(u.Workbench)
		m.scopes = append(m.scopes, &scopeEntry{
			name:          u.Name,
			label:         u.Name,
			install:       u.Install,
			roots:         append([]string(nil), u.Roots...),
			extends:       u.Extends,
			editor:        uEd,
			wb:            u.Workbench,
			provenance:    u.Provenance,
			clearedGlobal: make(map[string]bool),
			clearedEntry:  make(map[string]map[string]bool),
		})
	}
	m.activeScope = 0
}

func (m *Model) currentScope() *scopeEntry {
	if !m.multiUnit || len(m.scopes) == 0 || m.activeScope < 0 || m.activeScope >= len(m.scopes) {
		return nil
	}
	return m.scopes[m.activeScope]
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
}

func (m *Model) renderScopeBar(contentWidth int) string {
	if !m.multiUnit || len(m.scopes) == 0 {
		return ""
	}
	parts := make([]string, 0, len(m.scopes))
	for i, sc := range m.scopes {
		tag := "[" + sc.label + "]"
		if i == m.activeScope {
			parts = append(parts, optionNameStyle.Bold(true).Underline(true).Render(tag))
		} else {
			parts = append(parts, optionDescStyle.Render(tag))
		}
	}
	bar := "Scope: " + strings.Join(parts, " ")
	if sc := m.currentScope(); sc != nil && sc.name != "" {
		meta := ""
		if !sc.install {
			meta += " (install=false)"
		}
		if sc.extends != "" {
			meta += " extends " + sc.extends
		}
		if meta != "" {
			bar += "  " + optionDescStyle.Render(strings.TrimSpace(meta))
		}
	}
	return lipgloss.NewStyle().MaxWidth(contentWidth).Render(bar)
}

func (m *Model) optionProvenanceBadge(pkg, opt string) string {
	sc := m.currentScope()
	if sc == nil {
		return ""
	}
	if pkg == GlobalPkgName {
		if sc.clearedGlobal[opt] {
			return "[cleared(null)]"
		}
		if sc.name == "" {
			if m.ed().ExplicitGlobals[opt] {
				return "[shared]"
			}
			return "[default]"
		}
		if src, ok := sc.provenance.Global[opt]; ok {
			return formatProvenanceBadge(src)
		}
		return "[default]"
	}
	if sc.clearedEntry[pkg] != nil && sc.clearedEntry[pkg][opt] {
		return "[cleared(null)]"
	}
	if sc.name == "" {
		if m.ed().ExplicitValues[pkg] != nil && m.ed().ExplicitValues[pkg][opt] {
			return "[shared]"
		}
		return "[default]"
	}
	if sc.provenance.EntryOpt != nil && sc.provenance.EntryOpt[pkg] != nil {
		if src, ok := sc.provenance.EntryOpt[pkg][opt]; ok {
			return formatProvenanceBadge(src)
		}
	}
	return "[default]"
}

func formatProvenanceBadge(src config.ValueSource) string {
	switch src {
	case config.ValueSourceShared:
		return "[shared]"
	case config.ValueSourceExtends:
		return "[extends]"
	case config.ValueSourceUnit:
		return "[unit]"
	case config.ValueSourceCleared:
		return "[cleared(null)]"
	default:
		return "[default]"
	}
}

func (m *Model) hasAnyMultiUnitChanges() bool {
	if !m.multiUnit {
		return m.ed().HasChanges()
	}
	for _, sc := range m.scopes {
		if sc.editor.HasChanges() || len(sc.clearedGlobal) > 0 || len(sc.clearedEntry) > 0 {
			return true
		}
	}
	return false
}

func commitMultiUnitLeaf(base *config.ConfigFile, resolved *config.ResolvedProjectConfig, workDir string, scopes []*scopeEntry) (*config.ConfigFile, error) {
	commitScopes := make([]config.MultiUnitCommitScope, len(scopes))
	for i, sc := range scopes {
		commitScopes[i] = config.MultiUnitCommitScope{
			Name:          sc.name,
			Editor:        sc.editor,
			ClearedGlobal: sc.clearedGlobal,
			ClearedEntry:  sc.clearedEntry,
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
		cp.clearedGlobal = maps.Clone(sc.clearedGlobal)
		cp.clearedEntry = make(map[string]map[string]bool, len(sc.clearedEntry))
		for k, v := range sc.clearedEntry {
			cp.clearedEntry[k] = maps.Clone(v)
		}
		out[i] = &cp
	}
	return out
}

func formatOptionWithProvenance(base, badge string) string {
	if badge == "" {
		return base
	}
	return fmt.Sprintf("%s %s", base, optionDescStyle.Render(badge))
}
