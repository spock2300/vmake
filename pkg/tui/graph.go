package tui

import (
	"cmp"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

type gutterRole uint8

const (
	gutterNone gutterRole = iota
	gutterFocal
	gutterUpstream
	gutterUpstreamInactive
	gutterDownstream
	gutterDownstreamInactive
)

type egoNeighbor struct {
	PkgName   string
	Label     string
	OptCount  int
	Modified  bool
	Active    bool
	HasConfig bool
}

type egoGraphView struct {
	FocalPkg         string
	FocalLabel       string
	FocalOpts        int
	FocalMod         bool
	FocalActive      bool
	FocalIsRoot      bool
	IsGlobal         bool
	IsGroup          bool
	Upstream         []egoNeighbor
	Downstream       []egoNeighbor
	ActiveUpstream   int
	ActiveDownstream int
}

func isSyntheticGroupPkg(pkgName string) bool {
	return pkgName == LocalGroupPkgName ||
		pkgName == RemoteGroupPkgName ||
		pkgName == InactiveGroupPkgName ||
		strings.HasPrefix(pkgName, containerGroupPrefix) ||
		strings.HasPrefix(pkgName, dirGroupPrefix)
}

func isRealPackage(pkgName string) bool {
	return pkgName != "" && pkgName != GlobalPkgName && !isSyntheticGroupPkg(pkgName)
}

func normalizeGraphDeps(packages []config.WorkbenchPackage, deps map[string][]string) map[string][]string {
	out := make(map[string][]string, len(deps)+len(packages))
	for _, pkg := range packages {
		if pkg.Name != "" {
			out[pkg.Name] = nil
		}
	}
	for from, list := range deps {
		if from == "" {
			continue
		}
		seen := make(map[string]bool, len(list))
		var clean []string
		for _, to := range list {
			if to == "" || to == from || seen[to] {
				continue
			}
			seen[to] = true
			clean = append(clean, to)
		}
		out[from] = clean
	}
	return out
}

func extractLocalPackages(packages []config.WorkbenchPackage) ([]string, map[string]bool) {
	localSet := make(map[string]bool, len(packages))
	localOrder := make([]string, 0, len(packages))
	for _, pkg := range packages {
		if pkg.Origin != api.SourceRemote && pkg.Name != "" && !localSet[pkg.Name] {
			localSet[pkg.Name] = true
			localOrder = append(localOrder, pkg.Name)
		}
	}
	return localOrder, localSet
}

func computeDAGLayers(nodes []string, edges map[string][]string) map[string]int {
	state := make(map[string]uint8, len(nodes))
	postOrder := make([]string, 0, len(nodes))
	var dfs func(u string)
	dfs = func(u string) {
		state[u] = 1
		for _, v := range edges[u] {
			if state[v] == 0 {
				dfs(v)
			}
		}
		state[u] = 2
		postOrder = append(postOrder, u)
	}
	for _, u := range nodes {
		if state[u] == 0 {
			dfs(u)
		}
	}
	layer := make(map[string]int, len(nodes))
	for i := len(postOrder) - 1; i >= 0; i-- {
		u := postOrder[i]
		for _, v := range edges[u] {
			if layer[u]+1 > layer[v] {
				layer[v] = layer[u] + 1
			}
		}
	}
	return layer
}

func sortLocalTopological(localOrder []string, localSet map[string]bool, normDeps map[string][]string, roots map[string]bool) []string {
	localIdx := make(map[string]int, len(localOrder))
	for i, name := range localOrder {
		localIdx[name] = i
	}
	localDeps := make(map[string][]string, len(localOrder))
	localCallers := make(map[string][]string, len(localOrder))
	allCallers := make(map[string][]string, len(normDeps))
	for _, from := range localOrder {
		for _, to := range normDeps[from] {
			allCallers[to] = append(allCallers[to], from)
			if localSet[to] {
				localDeps[from] = append(localDeps[from], to)
				localCallers[to] = append(localCallers[to], from)
			}
		}
	}
	for from, list := range normDeps {
		if localSet[from] {
			continue
		}
		for _, to := range list {
			allCallers[to] = append(allCallers[to], from)
		}
	}

	layer := computeDAGLayers(localOrder, localDeps)
	for _, u := range localOrder {
		if len(localCallers[u]) == 0 && len(localDeps[u]) > 0 && !roots[u] {
			minDepLayer := 1 << 30
			for _, v := range localDeps[u] {
				if layer[v] < minDepLayer {
					minDepLayer = layer[v]
				}
			}
			if minDepLayer > 1 && minDepLayer < (1<<30) {
				layer[u] = minDepLayer - 1
			}
		}
	}

	isolated := make(map[string]bool, len(localOrder))
	hasConnected := false
	for _, u := range localOrder {
		if len(normDeps[u]) == 0 && len(allCallers[u]) == 0 {
			isolated[u] = true
		} else {
			hasConnected = true
		}
	}

	sorted := append([]string(nil), localOrder...)
	slices.SortStableFunc(sorted, func(a, b string) int {
		if roots[a] != roots[b] {
			if roots[a] {
				return -1
			}
			return 1
		}
		if hasConnected && isolated[a] != isolated[b] {
			if !isolated[a] {
				return -1
			}
			return 1
		}
		return cmp.Or(
			cmp.Compare(layer[a], layer[b]),
			cmp.Compare(len(localCallers[b])+len(normDeps[b]), len(localCallers[a])+len(normDeps[a])),
			cmp.Compare(localIdx[a], localIdx[b]),
		)
	})
	return sorted
}

func buildDepGraph(packages []config.WorkbenchPackage, deps map[string][]string) []*TreeNode {
	normDeps := normalizeGraphDeps(packages, deps)

	globalNode := &TreeNode{
		Name:     "Global",
		PkgName:  GlobalPkgName,
		Expanded: true,
		Depth:    0,
	}

	localOrder, localSet := extractLocalPackages(packages)
	sortedLocals := sortLocalTopological(localOrder, localSet, normDeps, nil)

	result := make([]*TreeNode, 0, 2+len(sortedLocals))
	result = append(result, globalNode)
	for _, name := range sortedLocals {
		result = append(result, &TreeNode{
			Name:    name,
			PkgName: name,
			Depth:   0,
		})
	}

	if remoteNode := buildRemoteGroupNode(packages, localSet, normDeps); remoteNode != nil {
		remoteNode.Depth = 0
		remoteNode.Prefix = ""
		remoteLayer := computeAllPkgLayers(normDeps)
		adjustRemoteDepths(remoteNode.Children, 1, remoteLayer)
		result = append(result, remoteNode)
	}

	return result
}

func (m *Model) isDelegatedToShared(sc *config.ScopeSession, pkgName string) bool {
	if sc == nil || sc.IsShared() || !isRealPackage(pkgName) || !m.isMultiUnit() {
		return false
	}
	sharedSc := m.sess().Scope(config.SharedScopeName)
	if sharedSc == nil || sharedSc.AllowedPackages() == nil || !sharedSc.AllowsPackage(pkgName) {
		return false
	}
	for optName := range sc.Options[pkgName] {
		st := sc.State(pkgName, optName)
		if st.LeafExplicit || st.LeafCleared || st.Provenance == config.ProvenanceUnit || st.Provenance == config.ProvenanceExtends {
			return false
		}
	}
	if sc.PkgHasModified(pkgName) {
		return false
	}
	return true
}

func (m *Model) buildScopeDepGraph() []*TreeNode {
	sc := m.ed()
	if sc == nil || sc.AllowedPackages() == nil {
		return buildDepGraph(m.packages, m.deps)
	}
	var filteredPkgs []config.WorkbenchPackage
	for _, p := range m.packages {
		if sc.AllowsPackage(p.Name) && !m.isDelegatedToShared(sc, p.Name) {
			filteredPkgs = append(filteredPkgs, p)
		}
	}
	filteredDeps := make(map[string][]string)
	for from, list := range m.deps {
		if !sc.AllowsPackage(from) || m.isDelegatedToShared(sc, from) {
			continue
		}
		var kept []string
		for _, to := range list {
			if sc.AllowsPackage(to) && !m.isDelegatedToShared(sc, to) {
				kept = append(kept, to)
			}
		}
		filteredDeps[from] = kept
	}
	return buildDepGraph(filteredPkgs, filteredDeps)
}

func (m *Model) knownPackagesForScope(sc *config.ScopeSession) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(name string) {
		if !isRealPackage(name) || seen[name] || !sc.AllowsPackage(name) || m.isDelegatedToShared(sc, name) {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, name := range m.localPkgOrder {
		add(name)
	}
	for from, list := range m.deps {
		add(from)
		for _, to := range list {
			add(to)
		}
	}
	for pkg := range sc.Options {
		add(pkg)
	}
	for pkg := range sc.KConfigs {
		add(pkg)
	}
	slices.Sort(out)
	return out
}

func (m *Model) allKnownPackages() []string {
	return m.knownPackagesForScope(m.ed())
}

func (m *Model) activityKnown() bool {
	if m.ed().IsShared() {
		return true
	}
	return !m.guide.enabled || m.ed().PreviewAvailable()
}

func (m *Model) isActivePkg(name string) bool {
	if name == GlobalPkgName {
		return true
	}
	if !isRealPackage(name) || !m.activityKnown() {
		return false
	}
	if m.ed().IsShared() {
		return m.ed().AllowsPackage(name)
	}
	prev := m.activePreview()
	if len(prev.ActivePackages) == 0 && !m.guide.enabled {
		return true
	}
	return prev.ActivePackages[name]
}

func (m *Model) isWiredPkg(name string) bool {
	if !isRealPackage(name) {
		return false
	}
	if m.ed().AllowedPackages() != nil {
		return m.ed().AllowsPackage(name)
	}
	return m.wiredPkgSet[name]
}

func (m *Model) isUnwiredExport(name string) bool {
	if !isRealPackage(name) || m.ed().IsShared() {
		return false
	}
	return m.exportedPkgSet[name] && !m.isWiredPkg(name)
}

func (m *Model) pkgState(name string) pkgState {
	if name == GlobalPkgName {
		return pkgStateMandatory
	}
	if m.isUnwiredExport(name) {
		return pkgStateUnwired
	}
	if !m.activityKnown() || m.ed().IsShared() {
		return pkgStateMandatory
	}
	if !m.isActivePkg(name) {
		return pkgStateInactive
	}
	if m.guide.enabled {
		if view := m.guide.explain[m.ed().Name()]; view != nil {
			if view.IsUnconditionalActive(name) {
				return pkgStateMandatory
			}
			return pkgStateActiveOptional
		}
		if m.ed().UnconditionalActivePackages()[name] {
			return pkgStateMandatory
		}
		return pkgStateActiveOptional
	}
	return pkgStateMandatory
}

func (m *Model) isInactivePkg(name string) bool {
	if m.isUnwiredExport(name) {
		return true
	}
	return m.activityKnown() && !m.isActivePkg(name)
}

func (m *Model) isRootPkg(name string) bool {
	return slices.Contains(m.activePreview().Roots, name)
}

func (m *Model) hasPkgConfig(name string) bool {
	if name == GlobalPkgName {
		return len(m.ed().GlobalOptions) > 0
	}
	return m.optCounts[name] > 0 || len(m.ed().KConfigs[name]) > 0
}

func (m *Model) pkgHasModified(pkgName string) bool {
	return m.ed().PkgHasModified(pkgName)
}

func (m *Model) pkgModifiedCount(pkgName string) int {
	return m.ed().PkgModifiedCount(pkgName)
}

func (m *Model) countVisibleOptions(pkgName string, pred func(name string, opt *api.Option) bool) int {
	ed := m.ed()
	var opts map[string]*api.Option
	if pkgName == GlobalPkgName {
		opts = ed.GlobalOptions
	} else if isRealPackage(pkgName) {
		opts = ed.Options[pkgName]
	} else {
		return 0
	}
	n := 0
	for name, opt := range opts {
		if opt == nil || (pkgName != GlobalPkgName && opt.IsGlobal()) || !ed.Visible(pkgName, opt) {
			continue
		}
		if pred(name, opt) {
			n++
		}
	}
	return n
}

func (m *Model) pkgExplicitUnmodifiedCount(pkgName string) int {
	ed := m.ed()
	modPkg := pkgName
	if pkgName == GlobalPkgName {
		modPkg = ""
	}
	return m.countVisibleOptions(pkgName, func(name string, _ *api.Option) bool {
		return ed.IsExplicit(pkgName, name) && !ed.IsModified(modPkg, name)
	})
}

func (m *Model) optionDerivedBy(pkgName, optName string) (string, bool) {
	if !isRealPackage(pkgName) || !m.ed().HasDerivedDefault(pkgName, optName) {
		return "", false
	}
	return m.ed().DerivedOwner(pkgName, optName), true
}

func (m *Model) globalOptionDerivedInfo(optName string) (tag, detail string, ok bool) {
	ed := m.ed()
	if ed.IsExplicit(GlobalPkgName, optName) || m.isToolchainConflict(optName) {
		return "", "", false
	}
	res, resolved := ed.Resolved(GlobalPkgName, optName)
	if !resolved || res.Value == nil || res.Value == "" {
		return "", "", false
	}
	switch res.Provenance {
	case config.ProvenanceChip:
		chipName := cmp.Or(ed.ActiveChipName(), res.Owner)
		if chipName != "" {
			tag = "[← chip:" + chipName + "]"
		}
		if res.Owner != "" {
			detail = m.textf(textProvDetailChipOwned, chipName, res.Owner)
		} else if chipName != "" {
			detail = m.textf(textProvDetailChip, chipName)
		}
		return tag, detail, true
	case config.ProvenanceToolchain:
		tcName := cmp.Or(res.Owner, ed.SelectedToolchain())
		if tcName != "" {
			tag = "[← tc:" + tcName + "]"
			detail = m.textf(textProvDetailToolchain, tcName)
		}
		return tag, detail, true
	default:
		return "", "", false
	}
}

func (m *Model) pkgDerivedCount(pkgName string) int {
	return m.countVisibleOptions(pkgName, func(name string, _ *api.Option) bool {
		if pkgName == GlobalPkgName {
			_, _, ok := m.globalOptionDerivedInfo(name)
			return ok
		}
		_, ok := m.optionDerivedBy(pkgName, name)
		return ok
	})
}

func localPkgDisplayName(pkgName string) string {
	if pkgName == api.LocalContainerID {
		return api.LocalContainerID
	}
	if strings.HasPrefix(pkgName, api.LocalContainerID) {
		return strings.TrimPrefix(pkgName, api.LocalContainerID)
	}
	return pkgName
}

func (m *Model) containerOf(pkgName string) string {
	if m.pkgContainer != nil {
		if c := m.pkgContainer[pkgName]; c != "" {
			return c
		}
	}
	if m.localPkgSet[pkgName] || api.IsLocalPackageID(pkgName) {
		return api.LocalContainerID
	}
	root, _ := remoteRootAndRel(pkgName)
	return root
}

func (m *Model) relPathInContainer(pkgName, containerID string) string {
	if containerID == api.LocalContainerID {
		if pkgName == api.LocalContainerID {
			return ""
		}
		if strings.HasPrefix(pkgName, api.LocalContainerID) {
			return strings.TrimPrefix(pkgName, api.LocalContainerID)
		}
		return pkgName
	}
	if pkgName == containerID {
		return ""
	}
	if strings.HasPrefix(pkgName, containerID+"/") {
		return strings.TrimPrefix(pkgName, containerID+"/")
	}
	return pkgName
}

func shortPkgDisplayName(pkgName string, localSet map[string]bool) string {
	if localSet[pkgName] || api.IsLocalPackageID(pkgName) {
		return localPkgDisplayName(pkgName)
	}
	if !strings.Contains(pkgName, "/") {
		return pkgName
	}
	_, rel := remoteRootAndRel(pkgName)
	if rel == "" {
		return pkgName
	}
	return path.Base(rel)
}

func disambiguatedPkgNames(pkgs []string, localSet map[string]bool) map[string]string {
	baseCounts := make(map[string]int, len(pkgs))
	bases := make(map[string]string, len(pkgs))
	for _, p := range pkgs {
		b := shortPkgDisplayName(p, localSet)
		bases[p] = b
		baseCounts[b]++
	}
	out := make(map[string]string, len(pkgs))
	for _, p := range pkgs {
		b := bases[p]
		if baseCounts[b] <= 1 || localSet[p] || api.IsLocalPackageID(p) {
			out[p] = b
			continue
		}
		_, rel := remoteRootAndRel(p)
		parts := strings.Split(rel, "/")
		if len(parts) >= 2 {
			out[p] = parts[len(parts)-2] + "/" + parts[len(parts)-1]
		} else {
			out[p] = p
		}
	}
	return out
}

func collectExpandedGroupStates(nodes []*TreeNode, out map[string]bool) {
	for _, n := range nodes {
		if len(n.Children) > 0 && n.PkgName != "" {
			out[n.PkgName] = n.Expanded
			collectExpandedGroupStates(n.Children, out)
		}
	}
}

func applyExpandedGroupStates(nodes []*TreeNode, states map[string]bool) {
	for _, n := range nodes {
		if len(n.Children) > 0 && n.PkgName != "" {
			if exp, ok := states[n.PkgName]; ok {
				n.Expanded = exp
			}
			applyExpandedGroupStates(n.Children, states)
		}
	}
}

func compactRemoteGroupChains(nodes []*TreeNode, depth int) []*TreeNode {
	for _, n := range nodes {
		for n.IsGroup && len(n.Children) == 1 && n.Children[0].IsGroup {
			child := n.Children[0]
			n.Name = n.Name + "/" + child.Name
			n.PkgName = child.PkgName
			n.Children = child.Children
		}
		n.Depth = depth
		n.Children = compactRemoteGroupChains(n.Children, depth+1)
	}
	setChildPrefixes(nodes)
	return nodes
}

func (m *Model) subtreeHasActivePkg(node *TreeNode) bool {
	if node == nil {
		return false
	}
	if !node.IsGroup && isRealPackage(node.PkgName) && m.isActivePkg(node.PkgName) {
		return true
	}
	for _, c := range node.Children {
		if m.subtreeHasActivePkg(c) {
			return true
		}
	}
	return false
}

func (m *Model) setDefaultExternalDirExpansion(nodes []*TreeNode) {
	for _, n := range nodes {
		if len(n.Children) > 0 {
			m.setDefaultExternalDirExpansion(n.Children)
			if n.IsGroup && n.ContainerID == "" {
				n.Expanded = m.subtreeHasActivePkg(n)
			}
		}
	}
}

func (m *Model) buildContainerNode(containerID string, pkgs []string, remoteLayer map[string]int) *TreeNode {
	pkgSet := make(map[string]bool, len(pkgs))
	hasRootPkg := false
	trieRoot := newRemoteTrieNode(containerID, containerID)
	for _, full := range pkgs {
		pkgSet[full] = true
		rel := m.relPathInContainer(full, containerID)
		if rel == "" {
			hasRootPkg = true
			continue
		}
		trieRoot.insert(rel)
	}

	var children []*TreeNode
	if hasRootPkg {
		children = append(children, &TreeNode{
			Name:       path.Base(containerID),
			PkgName:    containerID,
			IsExternal: true,
			IsGroup:    false,
			Depth:      1,
		})
	}
	subChildren := trieRoot.toTreeNodes(pkgSet, containerID, 1)
	adjustRemoteDepths(subChildren, 1, remoteLayer)
	subChildren = compactRemoteGroupChains(subChildren, 1)
	m.setDefaultExternalDirExpansion(subChildren)
	children = append(children, subChildren...)
	setChildPrefixes(children)

	return &TreeNode{
		Name:        containerID,
		PkgName:     containerGroupPkgName(containerID),
		ContainerID: containerID,
		IsExternal:  true,
		IsGroup:     true,
		Expanded:    true,
		Depth:       0,
		Children:    children,
	}
}

func (m *Model) buildWorkbenchTree() []*TreeNode {
	prev := m.activePreview()
	rootMap := make(map[string]bool, len(prev.Roots))
	for _, r := range prev.Roots {
		rootMap[r] = true
	}

	effectiveDeps := m.deps
	if len(prev.ActiveDeps) > 0 {
		effectiveDeps = prev.ActiveDeps
	}
	sortedLocals := sortLocalTopological(m.localPkgOrder, m.localPkgSet, effectiveDeps, rootMap)

	var result []*TreeNode
	result = append(result, &TreeNode{
		Name:     "Global",
		PkgName:  GlobalPkgName,
		Expanded: true,
		Depth:    0,
	})

	var localChildren []*TreeNode
	for _, name := range sortedLocals {
		if !m.ed().AllowsPackage(name) || m.isDelegatedToShared(m.ed(), name) {
			continue
		}
		if m.treeFilter == filterActive && m.isInactivePkg(name) {
			continue
		}
		if m.hideEmptyPkgs && !m.hasPkgConfig(name) {
			continue
		}
		localChildren = append(localChildren, &TreeNode{
			Name:    localPkgDisplayName(name),
			PkgName: name,
			Depth:   1,
		})
	}
	if len(localChildren) > 0 {
		setChildPrefixes(localChildren)
		result = append(result, &TreeNode{
			Name:        "Local",
			PkgName:     LocalGroupPkgName,
			ContainerID: api.LocalContainerID,
			Expanded:    true,
			IsGroup:     true,
			Depth:       0,
			Children:    localChildren,
		})
	}

	allPkgs := m.allKnownPackages()
	byContainer := make(map[string][]string)
	seenInContainer := make(map[string]bool)
	for _, name := range allPkgs {
		if m.localPkgSet[name] {
			continue
		}
		if m.treeFilter == filterActive && m.isInactivePkg(name) {
			continue
		}
		if m.hideEmptyPkgs && !m.hasPkgConfig(name) {
			continue
		}
		cID := m.containerOf(name)
		byContainer[cID] = append(byContainer[cID], name)
		seenInContainer[name] = true
	}
	if !m.ed().IsShared() && m.treeFilter == filterAll {
		for _, expPkg := range m.exportedPackages {
			if seenInContainer[expPkg] || !m.isUnwiredExport(expPkg) || m.isDelegatedToShared(m.ed(), expPkg) {
				continue
			}
			cID := m.containerOf(expPkg)
			byContainer[cID] = append(byContainer[cID], expPkg)
			seenInContainer[expPkg] = true
		}
	}

	if len(byContainer) > 0 {
		remoteLayer := computeAllPkgLayers(m.deps)
		for _, cID := range slices.Sorted(maps.Keys(byContainer)) {
			result = append(result, m.buildContainerNode(cID, byContainer[cID], remoteLayer))
		}
	}

	applyExpandedGroupStates(result, m.userExpanded)
	return result
}

func computeAllPkgLayers(normDeps map[string][]string) map[string]int {
	seen := make(map[string]bool, len(normDeps))
	for from, list := range normDeps {
		seen[from] = true
		for _, to := range list {
			seen[to] = true
		}
	}
	return computeDAGLayers(slices.Sorted(maps.Keys(seen)), normDeps)
}

func adjustRemoteDepths(nodes []*TreeNode, depth int, remoteLayer map[string]int) {
	if len(nodes) > 1 {
		slices.SortStableFunc(nodes, func(a, b *TreeNode) int {
			return cmp.Or(cmp.Compare(remoteLayer[a.PkgName], remoteLayer[b.PkgName]), cmp.Compare(a.Name, b.Name))
		})
		setChildPrefixes(nodes)
	}
	for _, n := range nodes {
		n.Depth = depth
		adjustRemoteDepths(n.Children, depth+1, remoteLayer)
	}
}

func (m *Model) nodeIconString(node *TreeNode) string {
	switch {
	case node == nil:
		return " "
	case node.PkgName == GlobalPkgName:
		return "◈"
	case node.IsGroup:
		if node.Expanded {
			return "▾"
		}
		return "▸"
	default:
		var stateIcon string
		switch m.pkgState(node.PkgName) {
		case pkgStateActiveOptional:
			stateIcon = "[x]"
		case pkgStateInactive:
			stateIcon = "[ ]"
		case pkgStateUnwired:
			stateIcon = "◌"
		default:
			stateIcon = "●"
		}
		if len(node.Children) > 0 {
			if node.Expanded {
				return "▾ " + stateIcon
			}
			return "▸ " + stateIcon
		}
		return stateIcon
	}
}

func (m *Model) nodeFixedPrefixCols(node *TreeNode) int {
	indentLen := 0
	if node.Depth > 0 {
		indentLen = (node.Depth - 1) * 2
	}
	prefixLen := utf8.RuneCountInString(node.Prefix)
	iconLen := utf8.RuneCountInString(m.nodeIconString(node))
	return indentLen + prefixLen + iconLen + 1
}

func nodeFixedPrefixRunes(node *TreeNode) int {
	indentLen := 0
	if node.Depth > 0 {
		indentLen = (node.Depth - 1) * 2
	}
	prefixLen := 0
	for range node.Prefix {
		prefixLen++
	}
	return indentLen + prefixLen + 2
}

func collectSubtreePackages(node *TreeNode, out map[string]bool) {
	if node == nil {
		return
	}
	if !node.IsGroup && isRealPackage(node.PkgName) {
		out[node.PkgName] = true
	}
	for _, c := range node.Children {
		collectSubtreePackages(c, out)
	}
}

func subtreePackageCount(node *TreeNode) int {
	out := make(map[string]bool)
	collectSubtreePackages(node, out)
	return len(out)
}

func rowRepresentedPackages(node *TreeNode) map[string]bool {
	out := make(map[string]bool)
	if node == nil || node.PkgName == GlobalPkgName {
		return out
	}
	if len(node.Children) > 0 && !node.Expanded {
		collectSubtreePackages(node, out)
		return out
	}
	if !node.IsGroup && isRealPackage(node.PkgName) {
		out[node.PkgName] = true
	}
	return out
}

func (m *Model) hasEagerEdge(fromPkg, toPkg string) bool {
	if fromPkg == "" || toPkg == "" || fromPkg == toPkg {
		return false
	}
	return slices.Contains(m.deps[fromPkg], toPkg)
}

func (m *Model) isEdgeActive(fromPkg, toPkg string) bool {
	if !m.isActivePkg(fromPkg) || !m.isActivePkg(toPkg) {
		return false
	}
	if prev := m.activePreview(); len(prev.ActiveDeps) > 0 {
		return slices.Contains(prev.ActiveDeps[fromPkg], toPkg)
	}
	return m.hasEagerEdge(fromPkg, toPkg)
}

func (m *Model) egoGraphData() egoGraphView {
	if !m.activityKnown() {
		return egoGraphView{}
	}
	if cur := m.currentTreeNode(); cur != nil && cur.IsGroup {
		return egoGraphView{
			FocalPkg:         cur.PkgName,
			FocalLabel:       m.treeNodeLabel(cur),
			FocalActive:      cur.PkgName != InactiveGroupPkgName,
			IsGroup:          true,
			ActiveUpstream:   -1,
			ActiveDownstream: -1,
		}
	}
	focal := m.selectedPkg
	if focal == "" && m.treeCursor >= 0 && m.treeCursor < len(m.flat) {
		focal = m.flat[m.treeCursor].PkgName
	}
	allPkgs := m.allKnownPackages()
	shortNames := disambiguatedPkgNames(allPkgs, m.localPkgSet)

	makeNeighbor := func(pkg string, edgeActive bool) egoNeighbor {
		lbl := shortNames[pkg]
		if lbl == "" {
			lbl = shortPkgDisplayName(pkg, m.localPkgSet)
		}
		return egoNeighbor{
			PkgName:   pkg,
			Label:     lbl,
			OptCount:  m.optCountFor(pkg),
			Modified:  m.pkgHasModified(pkg),
			Active:    edgeActive,
			HasConfig: m.hasPkgConfig(pkg),
		}
	}

	sortNeighbors := func(list []egoNeighbor) {
		slices.SortStableFunc(list, func(a, b egoNeighbor) int {
			if a.Active != b.Active {
				if a.Active {
					return -1
				}
				return 1
			}
			if locA, locB := m.localPkgSet[a.PkgName], m.localPkgSet[b.PkgName]; locA != locB && a.HasConfig == b.HasConfig {
				if locA {
					return -1
				}
				return 1
			}
			if a.HasConfig != b.HasConfig {
				if a.HasConfig {
					return -1
				}
				return 1
			}
			return cmp.Or(cmp.Compare(b.OptCount, a.OptCount), cmp.Compare(a.Label, b.Label))
		})
	}

	if focal == "" || focal == GlobalPkgName {
		var roots []egoNeighbor
		for _, r := range m.activePreview().Roots {
			roots = append(roots, makeNeighbor(r, m.isActivePkg(r)))
		}
		if len(roots) == 0 {
			for _, p := range m.localPkgOrder {
				if m.isActivePkg(p) && m.hasPkgConfig(p) {
					roots = append(roots, makeNeighbor(p, true))
				}
			}
		}
		sortNeighbors(roots)
		activeCaller := -1
		if len(roots) > 0 {
			activeCaller = wrapIndex(m.downEdgeIdx, len(roots))
		}
		return egoGraphView{
			FocalPkg:         GlobalPkgName,
			FocalLabel:       m.packageLabel(GlobalPkgName),
			FocalOpts:        m.optCountFor(GlobalPkgName),
			FocalMod:         m.pkgHasModified(GlobalPkgName),
			FocalActive:      true,
			IsGlobal:         true,
			Downstream:       roots,
			ActiveUpstream:   -1,
			ActiveDownstream: activeCaller,
		}
	}

	if isSyntheticGroupPkg(focal) {
		return egoGraphView{
			FocalPkg:         focal,
			FocalLabel:       m.packageLabel(focal),
			FocalActive:      focal == RemoteGroupPkgName,
			IsGroup:          true,
			ActiveUpstream:   -1,
			ActiveDownstream: -1,
		}
	}

	seenCaller := make(map[string]bool)
	var callers []egoNeighbor
	for _, p := range allPkgs {
		if p == focal {
			continue
		}
		if m.hasEagerEdge(p, focal) || m.isEdgeActive(p, focal) {
			if !seenCaller[p] {
				seenCaller[p] = true
				callers = append(callers, makeNeighbor(p, m.isEdgeActive(p, focal)))
			}
		}
	}
	sortNeighbors(callers)

	seenDep := make(map[string]bool)
	var deps []egoNeighbor
	for _, list := range [2][]string{m.deps[focal], m.activePreview().ActiveDeps[focal]} {
		for _, d := range list {
			if d != "" && d != focal && !seenDep[d] {
				seenDep[d] = true
				deps = append(deps, makeNeighbor(d, m.isEdgeActive(focal, d)))
			}
		}
	}
	sortNeighbors(deps)

	activeCaller := -1
	if len(callers) > 0 {
		if !m.downEdgeSelected && len(m.navHistory) > 0 {
			back := m.navHistory[len(m.navHistory)-1]
			activeCaller = slices.IndexFunc(callers, func(c egoNeighbor) bool { return c.PkgName == back })
		}
		if activeCaller < 0 {
			activeCaller = wrapIndex(m.downEdgeIdx, len(callers))
		}
	}
	activeDep := -1
	if len(deps) > 0 {
		activeDep = wrapIndex(m.upEdgeIdx, len(deps))
	}

	focalLbl := cmp.Or(shortNames[focal], shortPkgDisplayName(focal, m.localPkgSet))
	return egoGraphView{
		FocalPkg:         focal,
		FocalLabel:       focalLbl,
		FocalOpts:        m.optCountFor(focal),
		FocalMod:         m.pkgHasModified(focal),
		FocalActive:      m.isActivePkg(focal),
		FocalIsRoot:      m.isRootPkg(focal),
		Downstream:       callers,
		Upstream:         deps,
		ActiveUpstream:   activeDep,
		ActiveDownstream: activeCaller,
	}
}

func wrapIndex(idx, n int) int {
	return ((idx % n) + n) % n
}

func (m *Model) jumpToGraphNeighbor(targetPkg string, pushHistory bool) bool {
	if targetPkg == "" {
		return false
	}
	prevPkg := m.selectedPkg
	if !m.jumpToMatch(targetPkg, "") {
		if m.isDelegatedToShared(m.ed(), targetPkg) {
			for i, sc := range m.sess().Scopes() {
				if sc.IsShared() {
					m.SwitchScope(i)
					if m.jumpToMatch(targetPkg, "") {
						m.upEdgeIdx = 0
						m.downEdgeIdx = 0
						m.downEdgeSelected = false
						return true
					}
					break
				}
			}
		}
		return false
	}
	if pushHistory && prevPkg != "" && prevPkg != targetPkg && !isSyntheticGroupPkg(prevPkg) {
		m.navHistory = append(m.navHistory, prevPkg)
	}
	m.upEdgeIdx = 0
	m.downEdgeIdx = 0
	m.downEdgeSelected = false
	return true
}

func (m *Model) stepUpstream() bool {
	if m.ed().IsShared() {
		return false
	}
	ego := m.egoGraphData()
	if len(ego.Upstream) == 0 || ego.ActiveUpstream < 0 {
		return false
	}
	return m.jumpToGraphNeighbor(ego.Upstream[ego.ActiveUpstream].PkgName, true)
}

func (m *Model) stepDownstream() bool {
	if m.ed().IsShared() {
		return false
	}
	ego := m.egoGraphData()
	if ego.IsGlobal {
		if len(ego.Downstream) == 0 || ego.ActiveDownstream < 0 {
			return false
		}
		return m.jumpToGraphNeighbor(ego.Downstream[ego.ActiveDownstream].PkgName, true)
	}
	if !m.downEdgeSelected && len(m.navHistory) > 0 {
		back := m.navHistory[len(m.navHistory)-1]
		for _, c := range ego.Downstream {
			if c.PkgName == back {
				m.navHistory = m.navHistory[:len(m.navHistory)-1]
				return m.jumpToGraphNeighbor(back, false)
			}
		}
		if back == GlobalPkgName {
			m.navHistory = m.navHistory[:len(m.navHistory)-1]
			return m.jumpToGraphNeighbor(GlobalPkgName, false)
		}
	}
	if len(ego.Downstream) == 0 || ego.ActiveDownstream < 0 {
		return false
	}
	return m.jumpToGraphNeighbor(ego.Downstream[ego.ActiveDownstream].PkgName, false)
}
