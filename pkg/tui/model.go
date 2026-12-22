package tui

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type TreeNode struct {
	Name        string
	PkgName     string
	ScopeName   string
	ContainerID string
	Children    []*TreeNode
	Expanded    bool
	IsExternal  bool
	IsGroup     bool
	Depth       int
	Prefix      string
}

type OptionItem struct {
	Name  string
	Group string
	Opt   *api.Option
}

type treeFilterMode uint8

const (
	filterAll treeFilterMode = iota
	filterWired
	filterActive
)

type pkgState uint8

const (
	pkgStateMandatory pkgState = iota
	pkgStateActiveOptional
	pkgStateInactive
	pkgStateUnwired
)

const (
	GlobalPkgName        = "__global__"
	LocalGroupPkgName    = "__local__"
	RemoteGroupPkgName   = "__remote__"
	InactiveGroupPkgName = "__inactive__"
	containerGroupPrefix = "__container__:"
	dirGroupPrefix       = "__dir__:"
)

func containerGroupPkgName(id string) string { return containerGroupPrefix + id }
func dirGroupPkgName(containerID, rel string) string {
	if containerID == "" {
		return dirGroupPrefix + rel
	}
	return dirGroupPrefix + containerID + "/" + rel
}

type Model struct {
	save          func(*ConfigResult) error
	reload        func() (Input, error)
	listProfiles  func() ([]config.ProjectConfigInfo, error)
	switchProfile func(string) (Input, error)
	saveAs        func(*ConfigResult, string, bool) (Input, error)
	saveError     error
	confirmReload bool
	session       *config.ConfigSession
	tree          []*TreeNode
	flat          []*TreeNode

	profileItems   []config.ProjectConfigInfo
	pendingProfile string
	saveAsActive   bool
	saveAsInput    string
	saveAsCursor   int
	saveAsSwitch   bool
	saveAsErr      error

	selectedPkg string
	focusArea   int

	treeCursor int
	optCursor  int
	optItems   []OptionItem

	editing    bool
	editInput  string
	editCursor int

	width       int
	height      int
	saved       bool
	confirmQuit bool
	confirmBtn  int
	workDir     string
	configFile  string
	language    language

	descEditing bool
	descInput   string
	descCursor  int

	runningMenuconfig bool
	menuconfigErr     error

	treeWidth int
	treeOff   int
	optOff    int

	hideEmptyPkgs bool
	showAdvanced  bool
	treeFilter    treeFilterMode
	userExpanded  map[string]bool
	statusNotice  string
	optCounts     map[string]int

	overlay      overlayKind
	choiceCursor int
	choiceOff    int
	choiceOpt    string
	choiceValues []string
	detailOff    int

	guide        guideState
	positions    map[string]navigation
	searchOrigin *navigation
	filterActive bool
	filterInput  string

	packages         []config.WorkbenchPackage
	exportedPackages []string
	exportedPkgSet   map[string]bool
	wiredPkgSet      map[string]bool
	loadExportedPkg  func(string) config.ExportedPackagePreview
	exportedPreviews map[string]config.ExportedPackagePreview
	pkgDescriptions  map[string]string
	deps             map[string][]string
	hostPackages     map[string]bool
	containers       map[string]config.WorkbenchContainer
	pkgContainer     map[string]string
	localPkgOrder    []string
	localPkgSet      map[string]bool
	navHistory       []string
	upEdgeIdx        int
	downEdgeIdx      int
	downEdgeSelected bool

	kconfig         *kconfigState
	kconfigBindings map[string]kconfigBindCache
}

type overlayKind int

const (
	overlayNone overlayKind = iota
	overlayChoice
	overlayDetail
	overlayLanguage
	overlayScopes
	overlayProfiles
	overlayChanges
	overlayHelp
	overlayFailure
)

func (kind overlayKind) scrollable() bool {
	return kind == overlayDetail || kind == overlayFailure || kind == overlayHelp
}

type modalKind uint8

const (
	modalNormal modalKind = iota
	modalTooSmall
	modalKConfig
	modalGuide
	modalConfirmQuit
	modalSaveAs
	modalOverlayChoice
	modalOverlayDetail
	modalOverlayLanguage
	modalOverlayScopes
	modalOverlayProfiles
	modalOverlayChanges
	modalOverlayHelp
	modalOverlayFailure
	modalReadOnly
	modalEditing
	modalDescEditing
	modalRunningMenuconfig
	modalFilterActive
	modalFilterInput
)

func (kind modalKind) isOverlay() bool {
	switch kind {
	case modalOverlayChoice, modalOverlayDetail, modalOverlayLanguage, modalOverlayScopes, modalOverlayProfiles, modalOverlayChanges, modalOverlayHelp, modalOverlayFailure:
		return true
	}
	return false
}

func (kind modalKind) scrollableOverlay() bool {
	return kind == modalOverlayDetail || kind == modalOverlayHelp || kind == modalOverlayFailure
}

func (kind modalKind) hidesOnTinyLayout() bool {
	switch kind {
	case modalConfirmQuit, modalSaveAs, modalDescEditing, modalOverlayChoice, modalOverlayDetail, modalOverlayLanguage, modalOverlayScopes, modalOverlayProfiles, modalOverlayChanges, modalOverlayHelp, modalOverlayFailure:
		return true
	}
	return false
}

func modalKindForOverlay(overlay overlayKind) modalKind {
	switch overlay {
	case overlayChoice:
		return modalOverlayChoice
	case overlayDetail:
		return modalOverlayDetail
	case overlayLanguage:
		return modalOverlayLanguage
	case overlayScopes:
		return modalOverlayScopes
	case overlayProfiles:
		return modalOverlayProfiles
	case overlayChanges:
		return modalOverlayChanges
	case overlayHelp:
		return modalOverlayHelp
	case overlayFailure:
		return modalOverlayFailure
	default:
		return modalNormal
	}
}

func (m *Model) disabledReason() string {
	if m.session == nil {
		return ""
	}
	if ed := m.session.Active(); ed != nil {
		return ed.DisabledReason()
	}
	return "no configuration scopes"
}

func (m *Model) modalKind() modalKind {
	if m.width > 0 && m.height > 0 && tooSmallSize(m.width, m.height) {
		return modalTooSmall
	}
	switch {
	case m.kconfig != nil:
		return modalKConfig
	case m.guide.job != nil || m.guide.trial != nil:
		return modalGuide
	case m.overlay != overlayNone:
		return modalKindForOverlay(m.overlay)
	case m.saveAsActive:
		return modalSaveAs
	case m.confirmQuit:
		return modalConfirmQuit
	case m.disabledReason() != "":
		return modalReadOnly
	case m.editing:
		return modalEditing
	case m.descEditing:
		return modalDescEditing
	case m.runningMenuconfig:
		return modalRunningMenuconfig
	case m.filterActive:
		return modalFilterActive
	case m.filterInput != "":
		return modalFilterInput
	default:
		return modalNormal
	}
}

type Input struct {
	Save          func(*ConfigResult) error
	Reload        func() (Input, error)
	ListProfiles  func() ([]config.ProjectConfigInfo, error)
	SwitchProfile func(string) (Input, error)
	SaveAs        func(*ConfigResult, string, bool) (Input, error)
	Workbench     *config.Workbench
	WorkDir       string
}

func NewModel(in Input) Model {
	wb := in.Workbench
	if wb == nil {
		wb = &config.Workbench{}
	}
	sess := config.NewSession(wb.SessionInput())
	localOrder, localSet := extractLocalPackages(wb.Packages)
	expSet := make(map[string]bool, len(wb.ExportedPackages))
	for _, exp := range wb.ExportedPackages {
		if exp != "" {
			expSet[exp] = true
		}
	}
	wiredSet := make(map[string]bool)
	for _, p := range wb.Packages {
		if p.Name != "" {
			wiredSet[p.Name] = true
		}
	}
	for from, list := range wb.Deps {
		if from != "" {
			wiredSet[from] = true
		}
		for _, to := range list {
			if to != "" {
				wiredSet[to] = true
			}
		}
	}
	for pkg := range wb.Options {
		if pkg != "" {
			wiredSet[pkg] = true
		}
	}
	for pkg := range wb.KConfigs {
		if pkg != "" {
			wiredSet[pkg] = true
		}
	}
	m := Model{
		save:             in.Save,
		reload:           in.Reload,
		listProfiles:     in.ListProfiles,
		switchProfile:    in.SwitchProfile,
		saveAs:           in.SaveAs,
		session:          sess,
		guide:            guideState{enabled: wb.Dependencies != nil},
		treeCursor:       0,
		optCursor:        0,
		focusArea:        0,
		workDir:          in.WorkDir,
		configFile:       wb.ConfigFile,
		language:         systemLanguage(),
		optCounts:        computeOptCountsForHost(wb.Options, wb.GlobalOptions, wb.HostPackages),
		packages:         wb.Packages,
		exportedPackages: slices.Clone(wb.ExportedPackages),
		exportedPkgSet:   expSet,
		wiredPkgSet:      wiredSet,
		loadExportedPkg:  wb.LoadExportedPackage,
		exportedPreviews: make(map[string]config.ExportedPackagePreview),
		pkgDescriptions:  wb.PackageDescriptions,
		deps:             normalizeGraphDeps(wb.Packages, wb.Deps),
		hostPackages:     wb.HostPackages,
		containers:       wb.Containers,
		pkgContainer:     wb.PackageContainer,
		localPkgOrder:    localOrder,
		localPkgSet:      localSet,
		userExpanded:     make(map[string]bool),
	}
	if m.guide.enabled {
		m.guide.explain = make(map[string]*config.ExplanationView)
		for _, scope := range sess.Scopes() {
			view := new(config.ExplanationView)
			view.Refresh(scope)
			m.guide.explain[scope.Name()] = view
		}
	}
	if m.ed().DisabledReason() != "" {
		return m
	}
	m.rebuildScopeTree()
	m.rebuildFlat()

	if len(m.flat) > 0 {
		m.selectFirstPkg()
	}
	return m
}

func (m *Model) sess() *config.ConfigSession {
	if m.session == nil {
		m.session = config.NewSession(config.SessionInput{})
	}
	return m.session
}

func (m *Model) ed() *config.ScopeSession {
	return m.sess().Active()
}

func (m *Model) activePreview() config.Preview {
	return m.ed().Preview()
}

func (m *Model) focusActive() bool {
	return m.ed().FocusActive()
}

func resolveMakeTool(name string) (string, error) {
	tc, err := toolchain.GetManager().GetToolchain(name)
	if err != nil {
		return "", err
	}
	if tc.Tools.MAKE != "" {
		return toolchain.ResolveToolPath(tc.Tools.MAKE, tc.InstallPath)
	}
	return toolchain.ResolveToolPath(tc.MakeTool(), "")
}

func (m *Model) resolveMake() makeResolver {
	name := m.ed().SelectedToolchain()
	return func() (string, error) { return resolveMakeTool(name) }
}

func (m *Model) toolchainDiagnostics() string {
	mgr := toolchain.GetManager()
	var messages []string
	if errs := mgr.ToolchainErrors(); len(errs) > 0 {
		messages = append(messages, m.textf(textToolchainErrors, len(errs)))
	}
	if conflict := m.ed().ChipConflict(); conflict != "" {
		messages = append(messages, styleDangerBold.Render(m.textf(textChipConflict, conflict)))
		return strings.Join(messages, "\n")
	}
	name := m.ed().SelectedToolchain()
	if _, err := mgr.GetToolchain(name); err != nil {
		messages = append(messages, m.textf(textSelectedToolchain, name, err))
	}
	return strings.Join(messages, "\n")
}

func (m *Model) isToolchainConflict(optName string) bool {
	return m.selectedPkg == GlobalPkgName && optName == api.ToolchainOptionName && m.ed().ChipConflict() != ""
}

func isHiddenHostOption(name string) bool {
	switch name {
	case api.TargetOSOptionName,
		api.TargetTripleOptionName,
		api.ChipOptionName,
		api.OptimizationOptionName,
		api.DebugInfoOptionName,
		api.AssertionsOptionName:
		return true
	}
	return false
}

func (m *Model) isHostPkg(pkgName string) bool {
	return pkgName != "" && m.hostPackages[pkgName]
}

func computeOptCounts(options map[string]map[string]*api.Option, globalOptions map[string]*api.Option) map[string]int {
	return computeOptCountsForHost(options, globalOptions, nil)
}

func computeOptCountsForHost(options map[string]map[string]*api.Option, globalOptions map[string]*api.Option, hostPackages map[string]bool) map[string]int {
	counts := make(map[string]int)
	for pkgName, opts := range options {
		isHost := hostPackages[pkgName]
		n := 0
		for name, opt := range opts {
			if opt.IsGlobal() {
				continue
			}
			if isHost && isHiddenHostOption(name) {
				continue
			}
			n++
		}
		counts[pkgName] = n
	}
	counts[GlobalPkgName] = len(globalOptions)
	return counts
}

func (m *Model) rebuildScopeTree() {
	if m.focusActive() {
		m.tree = m.buildWorkbenchTree()
	} else {
		m.tree = m.buildScopeDepGraph()
	}
}

func (m *Model) rebuildFlat() {
	ed := m.ed()
	if m.focusActive() && m.filterInput == "" {
		m.tree = m.buildWorkbenchTree()
	}
	switch {
	case m.filterInput != "" && m.isMultiUnit():
		m.flat = m.buildMultiScopeSearchFlat(m.filterInput)
	case m.filterInput != "":
		m.flat = flattenTreeSearchWithDesc(m.tree, m.filterInput, ed.Options, ed.GlobalOptions, m.pkgDescriptions)
	case m.hideEmptyPkgs && !m.focusActive():
		m.flat = flattenTreeFiltered(m.tree, m.optCounts, ed.KConfigs)
	default:
		m.flat = flattenTree(m.tree)
	}
	m.treeWidth = m.calcTreeWidth(m.flat)
}

func (m *Model) recordGroupExpanded(pkgName string, expanded bool) {
	if pkgName == "" {
		return
	}
	if m.userExpanded == nil {
		m.userExpanded = make(map[string]bool)
	}
	m.userExpanded[pkgName] = expanded
}

func (m *Model) cycleTreeFilter() {
	m.treeFilter = (m.treeFilter + 1) % 3
	curPkg := m.selectedPkg
	m.rebuildFlat()
	if curPkg != "" {
		if idx := m.findFlatPkg(curPkg); idx >= 0 {
			m.treeCursor = idx
		}
	}
	if m.treeCursor >= len(m.flat) {
		m.treeCursor = max(0, len(m.flat)-1)
	}
	m.selectCurrentNode()
	m.ensureTreeCursorVisible()
}

func (m *Model) ensureExportedPreview(pkgID string) (config.ExportedPackagePreview, bool) {
	if !m.isUnwiredExport(pkgID) {
		return config.ExportedPackagePreview{}, false
	}
	if m.exportedPreviews == nil {
		m.exportedPreviews = make(map[string]config.ExportedPackagePreview)
	}
	if prev, ok := m.exportedPreviews[pkgID]; ok {
		return prev, true
	}
	if m.loadExportedPkg == nil {
		prev := config.ExportedPackagePreview{
			Package:    pkgID,
			Container:  m.containerOf(pkgID),
			AddSnippet: fmt.Sprintf("p.AddRequires(%q)", pkgID),
		}
		m.exportedPreviews[pkgID] = prev
		return prev, true
	}
	prev := m.loadExportedPkg(pkgID)
	m.exportedPreviews[pkgID] = prev
	return prev, true
}

func flattenTreeIf(nodes []*TreeNode, keep func(*TreeNode) bool, respectExpanded bool) []*TreeNode {
	var result []*TreeNode
	for _, n := range nodes {
		if keep != nil && !keep(n) {
			continue
		}
		result = append(result, n)
		if (!respectExpanded || n.Expanded) && len(n.Children) > 0 {
			result = append(result, flattenTreeIf(n.Children, keep, respectExpanded)...)
		}
	}
	return result
}

func flattenTreeSearch(nodes []*TreeNode, q string, options map[string]map[string]*api.Option, globalOptions map[string]*api.Option) []*TreeNode {
	return flattenTreeSearchWithDesc(nodes, q, options, globalOptions, nil)
}

func flattenTreeSearchWithDesc(nodes []*TreeNode, q string, options map[string]map[string]*api.Option, globalOptions map[string]*api.Option, pkgDesc map[string]string) []*TreeNode {
	q = strings.ToLower(q)
	return flattenTreeIf(nodes, func(n *TreeNode) bool {
		return searchVisibleWithDesc(n, q, options, globalOptions, pkgDesc)
	}, false)
}

func matchedOptionInMap(opts map[string]*api.Option, q string) string {
	for _, name := range slices.Sorted(maps.Keys(opts)) {
		opt := opts[name]
		if opt == nil {
			continue
		}
		if strings.Contains(strings.ToLower(name), q) || strings.Contains(strings.ToLower(opt.Description()), q) {
			return name
		}
	}
	return ""
}

func nodeMatch(n *TreeNode, q string, options map[string]map[string]*api.Option, globalOptions map[string]*api.Option) (bool, string) {
	return nodeMatchWithDesc(n, q, options, globalOptions, nil)
}

func nodeMatchWithDesc(n *TreeNode, q string, options map[string]map[string]*api.Option, globalOptions map[string]*api.Option, pkgDesc map[string]string) (bool, string) {
	if n == nil || n.IsGroup || n.PkgName == "" || isSyntheticGroupPkg(n.PkgName) {
		return false, ""
	}
	if strings.Contains(strings.ToLower(n.Name), q) || (n.PkgName != GlobalPkgName && strings.Contains(strings.ToLower(n.PkgName), q)) {
		return true, ""
	}
	if pkgDesc != nil && n.PkgName != GlobalPkgName {
		if desc := pkgDesc[n.PkgName]; desc != "" && strings.Contains(strings.ToLower(desc), q) {
			return true, ""
		}
	}
	opts := options[n.PkgName]
	if n.PkgName == GlobalPkgName {
		opts = globalOptions
	}
	if opt := matchedOptionInMap(opts, q); opt != "" {
		return true, opt
	}
	return false, ""
}

func nodeDirectMatch(n *TreeNode, q string, options map[string]map[string]*api.Option, globalOptions map[string]*api.Option) bool {
	return nodeDirectMatchWithDesc(n, q, options, globalOptions, nil)
}

func nodeDirectMatchWithDesc(n *TreeNode, q string, options map[string]map[string]*api.Option, globalOptions map[string]*api.Option, pkgDesc map[string]string) bool {
	matched, _ := nodeMatchWithDesc(n, strings.ToLower(q), options, globalOptions, pkgDesc)
	return matched
}

func searchVisible(n *TreeNode, q string, options map[string]map[string]*api.Option, globalOptions map[string]*api.Option) bool {
	return searchVisibleWithDesc(n, q, options, globalOptions, nil)
}

func searchVisibleWithDesc(n *TreeNode, q string, options map[string]map[string]*api.Option, globalOptions map[string]*api.Option, pkgDesc map[string]string) bool {
	if n.PkgName == "" && !n.IsGroup {
		return true
	}
	if matched, _ := nodeMatchWithDesc(n, q, options, globalOptions, pkgDesc); matched {
		return true
	}
	return slices.ContainsFunc(n.Children, func(c *TreeNode) bool {
		return searchVisibleWithDesc(c, q, options, globalOptions, pkgDesc)
	})
}

func (m *Model) findFirstMatch(query string) (pkgName, optName string) {
	ed := m.ed()
	q := strings.ToLower(query)
	for _, node := range m.tree {
		if p, o := searchNodeMatchWithDesc(node, q, ed.Options, ed.GlobalOptions, m.pkgDescriptions); p != "" {
			return p, o
		}
	}
	return "", ""
}

func (m *Model) findFirstGlobalMatch(query string) (scopeIdx int, pkgName, optName string) {
	if !m.isMultiUnit() {
		p, o := m.findFirstMatch(query)
		return m.sess().ActiveIndex(), p, o
	}
	matches := m.buildMultiScopeSearchFlat(query)
	if len(matches) == 0 {
		return -1, "", ""
	}
	first := matches[0]
	idx := m.scopeIndexByName(first.ScopeName)
	return idx, first.PkgName, m.matchedOptionInScope(first.ScopeName, first.PkgName, query)
}

func (m *Model) scopeIndexByName(name string) int {
	allScopes := m.sess().Scopes()
	for pos, sessIdx := range m.unitScopeIndices() {
		if allScopes[sessIdx].Name() == name {
			return pos
		}
	}
	return m.activeUnitPos()
}

func (m *Model) switchToScopeByName(name string) bool {
	if name == "" || !m.isMultiUnit() {
		return false
	}
	allScopes := m.sess().Scopes()
	for pos, sessIdx := range m.unitScopeIndices() {
		if allScopes[sessIdx].Name() == name {
			m.SwitchScope(pos)
			return true
		}
	}
	return false
}

func (m *Model) buildMultiScopeSearchFlat(query string) []*TreeNode {
	q := strings.ToLower(query)
	if q == "" {
		return nil
	}
	active := m.ed()
	var ordered []*config.ScopeSession
	if active != nil && !active.IsShared() && active.DisabledReason() == "" {
		ordered = append(ordered, active)
	}
	for _, sc := range m.sess().Scopes() {
		if sc != active && !sc.IsShared() && sc.DisabledReason() == "" {
			ordered = append(ordered, sc)
		}
	}
	var out []*TreeNode
	for _, sc := range ordered {
		if !sc.CompilerIndependent() {
			globalProbe := &TreeNode{Name: "Global", PkgName: GlobalPkgName}
			if matched, _ := nodeMatchWithDesc(globalProbe, q, sc.Options, sc.GlobalOptions, m.pkgDescriptions); matched {
				out = append(out, &TreeNode{
					Name:      fmt.Sprintf("[@%s] Global", sc.Name()),
					PkgName:   GlobalPkgName,
					ScopeName: sc.Name(),
					Depth:     0,
				})
			}
		}
		for _, pkgName := range m.knownPackagesForScope(sc) {
			probe := &TreeNode{
				Name:       shortPkgDisplayName(pkgName, m.localPkgSet),
				PkgName:    pkgName,
				IsExternal: !m.localPkgSet[pkgName],
			}
			if matched, _ := nodeMatchWithDesc(probe, q, sc.Options, sc.GlobalOptions, m.pkgDescriptions); matched {
				out = append(out, &TreeNode{
					Name:       fmt.Sprintf("[@%s] %s", m.scopeDisplayName(sc), pkgName),
					PkgName:    pkgName,
					ScopeName:  sc.Name(),
					IsExternal: !m.localPkgSet[pkgName],
					Depth:      0,
				})
			}
		}
		if !sc.IsShared() {
			for _, pkgName := range m.exportedPackages {
				if sc.AllowedPackages() != nil && sc.AllowsPackage(pkgName) {
					continue
				}
				if sc.AllowedPackages() == nil && m.wiredPkgSet[pkgName] {
					continue
				}
				probe := &TreeNode{
					Name:       shortPkgDisplayName(pkgName, m.localPkgSet),
					PkgName:    pkgName,
					IsExternal: true,
				}
				if matched, _ := nodeMatchWithDesc(probe, q, nil, nil, m.pkgDescriptions); matched {
					out = append(out, &TreeNode{
						Name:       fmt.Sprintf("[@%s] %s", sc.Name(), pkgName),
						PkgName:    pkgName,
						ScopeName:  sc.Name(),
						IsExternal: true,
						Depth:      0,
					})
				}
			}
		}
	}
	return out
}

func searchNodeMatchWithDesc(n *TreeNode, q string, options map[string]map[string]*api.Option, globalOptions map[string]*api.Option, pkgDesc map[string]string) (pkgName, optName string) {
	if matched, opt := nodeMatchWithDesc(n, q, options, globalOptions, pkgDesc); matched {
		return n.PkgName, opt
	}
	for _, c := range n.Children {
		if p, o := searchNodeMatchWithDesc(c, q, options, globalOptions, pkgDesc); p != "" {
			return p, o
		}
	}
	return "", ""
}

func (m *Model) expandToPkg(target string) bool {
	for _, node := range m.tree {
		if m.expandToPkgRec(node, target) {
			return true
		}
	}
	return false
}

func (m *Model) expandToPkgRec(n *TreeNode, target string) bool {
	if isSyntheticGroupPkg(target) {
		if n.PkgName == target {
			n.Expanded = true
			m.recordGroupExpanded(n.PkgName, true)
			return true
		}
	} else if !n.IsGroup && n.PkgName == target {
		return true
	}
	for _, c := range n.Children {
		if m.expandToPkgRec(c, target) {
			n.Expanded = true
			if n.IsGroup {
				m.recordGroupExpanded(n.PkgName, true)
			}
			return true
		}
	}
	return false
}

func (m *Model) findFlatIndex(pred func(*TreeNode) bool) int {
	return slices.IndexFunc(m.flat, pred)
}

func (m *Model) findFlatPkg(pkgName string) int {
	return m.findFlatIndex(func(n *TreeNode) bool { return !n.IsGroup && n.PkgName == pkgName })
}

func (m *Model) jumpToMatch(pkgName, optName string) bool {
	if pkgName == "" {
		return false
	}
	locate := func() int {
		m.expandToPkg(pkgName)
		m.rebuildFlat()
		return m.findFlatPkg(pkgName)
	}
	idx := locate()
	if idx < 0 && m.treeFilter != filterAll {
		m.treeFilter = filterAll
		m.rebuildFlat()
		idx = locate()
	}
	if idx < 0 && m.hideEmptyPkgs {
		m.hideEmptyPkgs = false
		m.rebuildFlat()
		idx = locate()
	}
	if idx < 0 {
		return false
	}
	m.treeCursor = idx
	m.selectCurrentNode()
	if optName != "" {
		matchOpt := func(item OptionItem) bool { return item.Name == optName }
		i := slices.IndexFunc(m.visibleOptions(), matchOpt)
		if i < 0 && !m.showAdvanced {
			if slices.ContainsFunc(m.optItems, func(item OptionItem) bool {
				return item.Name == optName && item.Opt != nil && item.Opt.IsAdvanced()
			}) {
				m.showAdvanced = true
				i = slices.IndexFunc(m.visibleOptions(), matchOpt)
			}
		}
		if i >= 0 {
			m.optCursor = m.optionRowIndices().optionBase + i
			if m.guideAvailable() {
				m.setGuidePage(guideOptions)
			}
		}
	}
	m.focusArea = 0
	m.ensureTreeCursorVisible()
	return true
}

func (m *Model) filteredMatchCount() int {
	ed := m.ed()
	n := 0
	seen := make(map[string]bool)
	for _, node := range m.flat {
		if node.IsGroup || (node.PkgName != GlobalPkgName && !isRealPackage(node.PkgName)) {
			continue
		}
		if !m.isMultiUnit() && node.PkgName == GlobalPkgName {
			continue
		}
		key := node.ScopeName + "\x00" + node.PkgName
		if seen[key] {
			continue
		}
		sc := ed
		if node.ScopeName != "" {
			if target := m.sess().Scope(node.ScopeName); target != nil {
				sc = target
			}
		}
		if m.filterInput != "" && !nodeDirectMatchWithDesc(node, m.filterInput, sc.Options, sc.GlobalOptions, m.pkgDescriptions) {
			continue
		}
		seen[key] = true
		n++
	}
	return n
}

func (m *Model) matchedOptionIn(pkg, query string) string {
	return m.matchedOptionInScope("", pkg, query)
}

func (m *Model) matchedOptionInScope(scopeName, pkg, query string) string {
	ed := m.ed()
	if scopeName != "" {
		if sc := m.sess().Scope(scopeName); sc != nil {
			ed = sc
		}
	}
	opts := ed.Options[pkg]
	if pkg == GlobalPkgName {
		opts = ed.GlobalOptions
	}
	return matchedOptionInMap(opts, strings.ToLower(query))
}

func flattenTreeFiltered(nodes []*TreeNode, optCounts map[string]int, kconfigs map[string][]*api.KConfigEntry) []*TreeNode {
	return flattenTreeIf(nodes, func(n *TreeNode) bool {
		return isDisplayable(n, optCounts, kconfigs)
	}, true)
}

func isDisplayable(n *TreeNode, optCounts map[string]int, kconfigs map[string][]*api.KConfigEntry) bool {
	if n.PkgName == GlobalPkgName || (n.PkgName == "" && !n.IsGroup) {
		return true
	}
	if !n.IsGroup {
		if optCounts[n.PkgName] > 0 {
			return true
		}
		if len(kconfigs[n.PkgName]) > 0 {
			return true
		}
	}
	for _, c := range n.Children {
		if isDisplayable(c, optCounts, kconfigs) {
			return true
		}
	}
	return false
}

func (m *Model) collapseAll() {
	m.setExpandedAllTracked(m.tree, false, true)
	m.rebuildFlat()
	m.ensureTreeCursorVisible()
}

func (m *Model) expandAll() {
	m.setExpandedAllTracked(m.tree, true, false)
	m.rebuildFlat()
	m.ensureTreeCursorVisible()
}

func (m *Model) setExpandedAllTracked(nodes []*TreeNode, expanded, keepGlobal bool) {
	for _, n := range nodes {
		if keepGlobal && n.PkgName == GlobalPkgName {
			continue
		}
		n.Expanded = expanded
		if n.IsGroup {
			m.recordGroupExpanded(n.PkgName, expanded)
		}
		m.setExpandedAllTracked(n.Children, expanded, keepGlobal)
	}
}

func setExpandedAll(nodes []*TreeNode, expanded, keepGlobal bool) {
	for _, n := range nodes {
		if keepGlobal && n.PkgName == GlobalPkgName {
			continue
		}
		n.Expanded = expanded
		setExpandedAll(n.Children, expanded, keepGlobal)
	}
}

func isGroupBadgeNode(node *TreeNode) bool {
	return node != nil && node.IsGroup && (node.ContainerID != "" || node.PkgName == LocalGroupPkgName || node.PkgName == RemoteGroupPkgName || node.IsExternal || !node.Expanded)
}

func (m *Model) calcTreeWidth(flat []*TreeNode) int {
	maxW := 0
	for _, node := range flat {
		w := m.nodeFixedPrefixCols(node) + utf8.RuneCountInString(node.Name)
		if !node.IsGroup && node.PkgName != "" && m.hostPackages[node.PkgName] {
			w += len(" [host]")
		}
		if isGroupBadgeNode(node) {
			if c := subtreePackageCount(node); c > 0 {
				w += utf8.RuneCountInString(fmt.Sprintf(" (%d)", c))
			}
		} else if !node.IsGroup && node.PkgName != "" {
			if c := m.optCounts[node.PkgName]; c > 0 {
				w += utf8.RuneCountInString(fmt.Sprintf(" (%d)", c))
			}
		}
		if w > maxW {
			maxW = w
		}
	}
	return clamp(maxW+4, 20, 42)
}

func calcTreeWidth(flat []*TreeNode, optCounts map[string]int) int {
	return calcTreeWidthForHost(flat, optCounts, nil)
}

func calcTreeWidthForHost(flat []*TreeNode, optCounts map[string]int, hostPackages map[string]bool) int {
	maxW := 0
	for _, node := range flat {
		w := nodeFixedPrefixRunes(node) + utf8.RuneCountInString(node.Name)
		if !node.IsGroup && node.PkgName != "" && hostPackages[node.PkgName] {
			w += len(" [host]")
		}
		if isGroupBadgeNode(node) {
			if c := subtreePackageCount(node); c > 0 {
				w += utf8.RuneCountInString(fmt.Sprintf(" (%d)", c))
			}
		} else if !node.IsGroup && node.PkgName != "" {
			if c := optCounts[node.PkgName]; c > 0 {
				w += utf8.RuneCountInString(fmt.Sprintf(" (%d)", c))
			}
		}
		if w > maxW {
			maxW = w
		}
	}
	return clamp(maxW+4, 20, 40)
}

func buildRemoteGroupNode(packages []config.WorkbenchPackage, localSet map[string]bool, deps map[string][]string) *TreeNode {
	remoteSet := make(map[string]bool)
	for _, pkg := range packages {
		if !localSet[pkg.Name] && pkg.Name != "" {
			remoteSet[pkg.Name] = true
		}
	}
	for name, depList := range deps {
		if !localSet[name] && name != "" {
			remoteSet[name] = true
		}
		for _, dep := range depList {
			if !localSet[dep] && dep != "" {
				remoteSet[dep] = true
			}
		}
	}
	return buildRemoteGroupFromSet(remoteSet)
}

func buildRemoteGroupFromSet(remoteSet map[string]bool) *TreeNode {
	if len(remoteSet) == 0 {
		return nil
	}

	grouped := make(map[string][]string)
	rootSet := make(map[string]bool)
	for name := range remoteSet {
		root, rel := remoteRootAndRel(name)
		rootSet[root] = true
		if rel != "" {
			grouped[root] = append(grouped[root], rel)
		}
	}

	remoteNode := &TreeNode{
		Name:    "Remote",
		PkgName: RemoteGroupPkgName,
		IsGroup: true,
		Depth:   1,
	}

	for _, root := range slices.Sorted(maps.Keys(rootSet)) {
		trieRoot := newRemoteTrieNode(root, root)
		for _, rel := range grouped[root] {
			trieRoot.insert(rel)
		}
		rootNode := &TreeNode{
			Name:       root,
			PkgName:    root,
			IsExternal: true,
			IsGroup:    !remoteSet[root],
			Depth:      2,
			Children:   trieRoot.toTreeNodes(remoteSet, "", 3),
		}
		rootNode.Expanded = len(rootNode.Children) > 0
		remoteNode.Children = append(remoteNode.Children, rootNode)
	}
	setChildPrefixes(remoteNode.Children)
	return remoteNode
}

type remoteTrieNode struct {
	name     string
	fullPath string
	children []*remoteTrieNode
	byName   map[string]*remoteTrieNode
}

func newRemoteTrieNode(name, fullPath string) *remoteTrieNode {
	return &remoteTrieNode{name: name, fullPath: fullPath, byName: make(map[string]*remoteTrieNode)}
}

func (t *remoteTrieNode) insert(rel string) {
	cur := t
	curPath := t.fullPath
	for seg := range strings.SplitSeq(rel, "/") {
		if seg == "" {
			continue
		}
		curPath += "/" + seg
		next, ok := cur.byName[seg]
		if !ok {
			next = newRemoteTrieNode(seg, curPath)
			cur.children = append(cur.children, next)
			cur.byName[seg] = next
		}
		cur = next
	}
}

func (t *remoteTrieNode) toTreeNodes(pkgSet map[string]bool, containerID string, depth int) []*TreeNode {
	if len(t.children) == 0 {
		return nil
	}
	slices.SortFunc(t.children, func(a, b *remoteTrieNode) int { return cmp.Compare(a.name, b.name) })
	nodes := make([]*TreeNode, 0, len(t.children))
	for _, c := range t.children {
		isReal := pkgSet[c.fullPath]
		pkgName := c.fullPath
		if containerID != "" && !isReal {
			pkgName = dirGroupPkgName(containerID, strings.TrimPrefix(c.fullPath, containerID+"/"))
		}
		children := c.toTreeNodes(pkgSet, containerID, depth+1)
		nodes = append(nodes, &TreeNode{
			Name:       c.name,
			PkgName:    pkgName,
			IsExternal: true,
			IsGroup:    !isReal,
			Depth:      depth,
			Children:   children,
			Expanded:   len(children) > 0,
		})
	}
	setChildPrefixes(nodes)
	return nodes
}

func remoteRootAndRel(name string) (root, rel string) {
	parts := strings.SplitN(name, "/", 3)
	if len(parts) < 3 {
		return name, ""
	}
	return parts[0] + "/" + parts[1], parts[2]
}

func setChildPrefixes(children []*TreeNode) {
	for i, child := range children {
		if i < len(children)-1 {
			child.Prefix = "├─"
		} else {
			child.Prefix = "└─"
		}
	}
}

func flattenTree(nodes []*TreeNode) []*TreeNode {
	return flattenTreeIf(nodes, nil, true)
}

func (m *Model) selectFirstPkg() {
	if len(m.flat) > 0 && !m.flat[0].IsGroup && m.flat[0].PkgName == GlobalPkgName {
		m.treeCursor = 0
		m.selectedPkg = GlobalPkgName
		m.buildOptionItems()
		return
	}
	for i, node := range m.flat {
		if !node.IsGroup && node.PkgName != "" {
			m.treeCursor = i
			m.selectedPkg = node.PkgName
			m.buildOptionItems()
			return
		}
	}
}

func groupAndSortOptions(opts map[string]*api.Option) []OptionItem {
	groups := make(map[string][]OptionItem)
	for name, opt := range opts {
		group := opt.Group()
		if group == "" {
			if opt.IsAdvanced() {
				group = "Advanced"
			} else {
				group = "General"
			}
		}
		groups[group] = append(groups[group], OptionItem{Name: name, Group: group, Opt: opt})
	}
	groupNames := slices.Collect(maps.Keys(groups))
	slices.SortFunc(groupNames, func(a, b string) int {
		if (a == "Advanced") != (b == "Advanced") {
			if a == "Advanced" {
				return 1
			}
			return -1
		}
		return cmp.Compare(a, b)
	})
	var items []OptionItem
	for _, g := range groupNames {
		gItems := groups[g]
		slices.SortFunc(gItems, func(a, b OptionItem) int { return cmp.Compare(a.Name, b.Name) })
		items = append(items, gItems...)
	}
	return items
}

func (m *Model) buildOptionItems() {
	ed := m.ed()
	m.optItems = nil
	if m.isUnwiredExport(m.selectedPkg) {
		m.ensureExportedPreview(m.selectedPkg)
		return
	}

	if m.selectedPkg == GlobalPkgName {
		m.optItems = groupAndSortOptions(ed.GlobalOptions)
		return
	}

	opts, ok := ed.Options[m.selectedPkg]
	if !ok {
		return
	}

	isHost := m.isHostPkg(m.selectedPkg)
	filtered := make(map[string]*api.Option, len(opts))
	for name, opt := range opts {
		if opt.IsGlobal() {
			continue
		}
		if isHost && isHiddenHostOption(name) {
			continue
		}
		filtered[name] = opt
	}
	m.optItems = groupAndSortOptions(filtered)
}

func (m *Model) getValue(name string) any {
	return m.ed().Get(m.selectedPkg, name)
}

func (m *Model) setValue(name string, val any) {
	if m.isUnwiredExport(m.selectedPkg) {
		return
	}
	defer m.locateOption(m.selectedOptionName(), m.optCursor)
	ed := m.ed()
	wroteShared := ed.TargetsShared(m.selectedPkg, name)
	targetEd := ed
	if wroteShared {
		targetEd = ed.SharedScope()
	}
	st := targetEd.State(m.selectedPkg, name)
	isGlobal := m.selectedPkg == GlobalPkgName || m.selectedPkg == ""
	chipGlobal := isGlobal && (name == api.ToolchainOptionName || name == api.TargetOSOptionName || name == api.TargetTripleOptionName)
	if !st.HasInherited && !chipGlobal && !st.BaselineExplicit && config.SameValue(val, st.Baseline) {
		ed.EditReset(m.selectedPkg, name)
	} else {
		ed.EditSet(m.selectedPkg, name, val)
	}
	if wroteShared {
		m.refreshSiblingPreviews()
	}
	m.refreshPreview()
}

func (m *Model) refreshSiblingPreviews() {
	active := m.ed()
	for _, sc := range m.sess().Scopes() {
		if sc == nil || sc == active || sc.IsShared() || sc.DisabledReason() != "" {
			continue
		}
		if p, ok := sc.RefreshPreview(); ok && m.guide.enabled {
			if view := m.guide.explain[sc.Name()]; view != nil {
				view.Refresh(sc)
			}
		} else if p.Err != nil {
			m.showFailure(p.Err)
		}
	}
}

func (m *Model) toggleOptionWriteScope(name string) {
	if !m.isMultiUnit() || m.isUnwiredExport(m.selectedPkg) {
		return
	}
	defer m.locateOption(m.selectedOptionName(), m.optCursor)
	if !m.ed().ToggleWriteScope(m.selectedPkg, name) {
		if m.ed().HasUnitExtendsBinding(m.selectedPkg, name) {
			m.statusNotice = m.textf(textExtendsBlocksSharedNotice, name, m.ed().Name())
		}
		return
	}
	if m.ed().TargetsShared(m.selectedPkg, name) {
		m.statusNotice = m.textf(textSwitchedToSharedNotice, name)
	} else {
		m.statusNotice = m.textf(textSwitchedToUnitNotice, name, m.ed().Name())
	}
	m.refreshSiblingPreviews()
	m.refreshPreview()
}

func (m *Model) refreshPreview() {
	if p, ok := m.ed().RefreshPreview(); ok {
		m.refreshConditions()
	} else if p.Err != nil {
		m.showFailure(p.Err)
	}
	m.sess().RefreshUnitActivity()
	if m.focusActive() && m.filterInput == "" {
		curPkg := m.selectedPkg
		curGroup := ""
		if curPkg == "" {
			if cur := m.currentTreeNode(); cur != nil && cur.IsGroup {
				curGroup = cur.PkgName
			}
		}
		m.rebuildFlat()
		if curPkg != "" {
			idx := m.findFlatPkg(curPkg)
			if idx < 0 {
				m.expandToPkg(curPkg)
				m.rebuildFlat()
				idx = m.findFlatPkg(curPkg)
			}
			if idx >= 0 {
				m.treeCursor = idx
			}
		} else if curGroup != "" {
			if idx := m.findFlatIndex(func(n *TreeNode) bool { return n.IsGroup && n.PkgName == curGroup }); idx >= 0 {
				m.treeCursor = idx
			}
		}
		if len(m.flat) > 0 && m.treeCursor >= len(m.flat) {
			m.treeCursor = len(m.flat) - 1
		}
		m.ensureTreeCursorVisible()
	}
}

func (m *Model) visibleOptions() []OptionItem {
	var result []OptionItem
	for _, item := range m.optItems {
		if m.shouldShow(item.Opt) {
			result = append(result, item)
		}
	}
	return result
}

func (m *Model) shouldShow(opt *api.Option) bool {
	if !m.ed().Visible(m.selectedPkg, opt) {
		return false
	}
	if opt != nil && opt.IsAdvanced() && !m.showAdvanced {
		if !m.isOptionModified(opt.Name()) && !m.ed().IsExplicit(m.selectedPkg, opt.Name()) {
			return false
		}
	}
	return true
}

func (m *Model) hiddenAdvancedCount() int {
	if m.showAdvanced {
		return 0
	}
	n := 0
	for _, item := range m.optItems {
		if item.Opt != nil && item.Opt.IsAdvanced() && m.ed().Visible(m.selectedPkg, item.Opt) && !m.shouldShow(item.Opt) {
			n++
		}
	}
	return n
}

func (m *Model) hasAdvancedOptions() bool {
	return m.advancedOptionCount() > 0
}

func (m *Model) advancedOptionCount() int {
	n := 0
	for _, item := range m.optItems {
		if item.Opt != nil && item.Opt.IsAdvanced() && m.ed().Visible(m.selectedPkg, item.Opt) {
			n++
		}
	}
	return n
}

func (m *Model) hasAdvancedToggleRow() bool {
	return m.hiddenAdvancedCount() > 0 || (m.showAdvanced && m.hasAdvancedOptions())
}

func (m *Model) projectHasAdvancedOptions() bool {
	ed := m.ed()
	for _, opt := range ed.GlobalOptions {
		if opt != nil && opt.IsAdvanced() {
			return true
		}
	}
	for _, pkgOpts := range ed.Options {
		for _, opt := range pkgOpts {
			if opt != nil && opt.IsAdvanced() {
				return true
			}
		}
	}
	return false
}

func (m *Model) hasKConfig() bool {
	if m.selectedPkg == "" || m.selectedPkg == GlobalPkgName {
		return false
	}
	entries, ok := m.ed().KConfigs[m.selectedPkg]
	return ok && len(entries) > 0
}

func (m *Model) hasPresets() bool {
	if !m.hasKConfig() {
		return false
	}
	entries := m.ed().KConfigs[m.selectedPkg]
	return len(entries[0].Presets()) > 0
}

func (m *Model) currentPreset() string {
	return m.ed().CurrentPreset(m.selectedPkg)
}

func (m *Model) selectPreset(name string) {
	if m.isUnwiredExport(m.selectedPkg) {
		return
	}
	m.ed().SelectPreset(m.selectedPkg, name)
	m.refreshPreview()
}

func (m *Model) presetOptions() []string {
	entries, ok := m.ed().KConfigs[m.selectedPkg]
	if !ok || len(entries) == 0 {
		return nil
	}
	return entries[0].Presets()
}

func (m *Model) hasEnableToggleRow() bool {
	return m.guide.enabled && !m.ed().IsShared() && isRealPackage(m.selectedPkg) && m.pkgState(m.selectedPkg) == pkgStateInactive
}

type optionRowLayout struct {
	visible         []OptionItem
	enableToggleIdx int
	optionBase      int
	advToggleIdx    int
	presetIdx       int
	menuconfigIdx   int
	total           int
}

func (l optionRowLayout) optionAt(cursor int) (OptionItem, bool) {
	idx := cursor - l.optionBase
	if idx >= 0 && idx < len(l.visible) {
		return l.visible[idx], true
	}
	return OptionItem{}, false
}

func (m *Model) optionRowIndices() optionRowLayout {
	visible := m.visibleOptions()
	idx := 0
	enableToggleIdx := -1
	if m.hasEnableToggleRow() {
		enableToggleIdx = idx
		idx++
	}
	optionBase := idx
	idx += len(visible)
	advToggleIdx := -1
	if m.hasAdvancedToggleRow() {
		advToggleIdx = idx
		idx++
	}
	presetIdx := -1
	menuconfigIdx := -1
	if m.hasKConfig() {
		if m.hasPresets() {
			presetIdx = idx
			idx++
		}
		menuconfigIdx = idx
		idx++
	}
	return optionRowLayout{
		visible:         visible,
		enableToggleIdx: enableToggleIdx,
		optionBase:      optionBase,
		advToggleIdx:    advToggleIdx,
		presetIdx:       presetIdx,
		menuconfigIdx:   menuconfigIdx,
		total:           idx,
	}
}

func (m *Model) totalOptRows() int {
	return m.optionRowIndices().total
}

func (m *Model) ensureTreeCursorVisible() {
	if len(m.flat) == 0 {
		return
	}
	drawH := treeItemRows(m.chrome().contentH, m.filterActive || m.filterInput != "", len(m.flat))
	m.treeOff = scrollOffset(m.treeOff, m.treeCursor, len(m.flat), drawH)
}

func (m *Model) optCountFor(pkgName string) int {
	return m.optCounts[pkgName]
}

func (m *Model) isOptionModified(name string) bool {
	return m.ed().IsEffectiveModified(m.selectedPkg, name)
}

func (m *Model) resetOption(name string) {
	if m.isUnwiredExport(m.selectedPkg) {
		return
	}
	defer m.locateOption(m.selectedOptionName(), m.optCursor)
	wroteShared := m.ed().TargetsShared(m.selectedPkg, name)
	m.ed().EditReset(m.selectedPkg, name)
	if wroteShared {
		m.refreshSiblingPreviews()
	}
	m.refreshPreview()
}

func (m *Model) resetOptionToDefault(name string) {
	if m.isUnwiredExport(m.selectedPkg) {
		return
	}
	defer m.locateOption(m.selectedOptionName(), m.optCursor)
	wroteShared := m.ed().TargetsShared(m.selectedPkg, name)
	m.ed().EditRevert(m.selectedPkg, name)
	if wroteShared {
		m.refreshSiblingPreviews()
	}
	m.refreshPreview()
}

func (m *Model) declaredDefault(name string) any {
	return m.ed().DeclaredDefault(m.selectedPkg, name)
}

func (m *Model) displayFallback(name string) any {
	return m.ed().DisplayFallback(name)
}

func (m *Model) defaultFor(name string) any {
	return m.ed().Default(m.selectedPkg, name)
}

func (m *Model) modifiedCount() int {
	return m.sess().TotalModifiedCount()
}

func (m *Model) isOptionModifiedPkg(pkgName, name string) bool {
	return m.ed().IsEffectiveModified(pkgName, name)
}

func (m *Model) openListOverlay(kind overlayKind, opt string, values []string, cursor int) {
	m.overlay = kind
	m.choiceOpt = opt
	m.choiceValues = values
	m.choiceOff = 0
	m.choiceCursor = cursor
}

func (m *Model) openChoiceOverlay(name string, choices []string) {
	cursor := max(0, slices.Index(choices, formatValue(m.getValue(name))))
	m.openListOverlay(overlayChoice, name, choices, cursor)
}

func (m *Model) closeOverlay() {
	m.overlay = overlayNone
	m.choiceOpt = ""
	m.choiceValues = nil
	m.choiceCursor = 0
	m.choiceOff = 0
	m.detailOff = 0
}

func (m *Model) openDetailOverlay(item OptionItem) {
	m.overlay = overlayDetail
	m.choiceOpt = item.Name
	m.detailOff = 0
}

func (m *Model) detailOption() *api.Option {
	ed := m.ed()
	if m.selectedPkg == GlobalPkgName {
		return ed.GlobalOptions[m.choiceOpt]
	}
	if opts, ok := ed.Options[m.selectedPkg]; ok {
		return opts[m.choiceOpt]
	}
	return nil
}
