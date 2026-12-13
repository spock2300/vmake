package build

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/spock2300/vmake/internal/pkgvis"
	"github.com/spock2300/vmake/internal/toposort"
	"github.com/spock2300/vmake/pkg/api"
)

type PkgBuildMeta struct {
	Origin              api.SourceOrigin
	Container           string
	Linked              bool
	Deps                []string
	VisPath             string
	Unmaterialized      bool
	Exported            bool
	ContainerHasExports bool
	Host                bool
	InternalRefMap      map[string]string
}

func (m PkgBuildMeta) IsRemote() bool {
	return m.Origin == api.SourceRemote
}

func (m PkgBuildMeta) IsFirstParty() bool {
	return !m.IsRemote() || m.Linked
}

type edgeKind uint8

const (
	edgePublic edgeKind = 1 << iota
	edgePrivate
	edgeObjectInput
)

func (k edgeKind) has(flag edgeKind) bool {
	return k&flag != 0
}

func (k edgeKind) names() []string {
	var out []string
	if k.has(edgePublic) {
		out = append(out, EdgeKindPublic)
	}
	if k.has(edgePrivate) {
		out = append(out, EdgeKindPrivate)
	}
	if k.has(edgeObjectInput) {
		out = append(out, EdgeKindObjectInput)
	}
	return out
}

type nodeEdge struct {
	to     string
	kinds  edgeKind
	direct bool
}

type PackageEdge struct {
	From  string   `json:"from"`
	To    string   `json:"to"`
	Kinds []string `json:"kinds"`
	Via   []string `json:"via,omitempty"`
}

type TargetEdge struct {
	From  string   `json:"from"`
	To    string   `json:"to"`
	Kinds []string `json:"kinds,omitempty"`
}

type GraphIssue struct {
	Severity string `json:"severity"`
	Kind     string `json:"kind"`
	Package  string `json:"package,omitempty"`
	Target   string `json:"target,omitempty"`
	Message  string `json:"message"`
}

// GraphAuditOptions narrows an audit projection to the packages that may be
// built and the ones already reachable from the active roots.
type GraphAuditOptions struct {
	Needed   map[string]bool
	Included map[string]bool
}

// GraphOptions selects the traversal mode of BuildTargetGraph. Strict resolves
// declared target dependencies and fails on the first resolution or cycle
// error; audit expands package/target edges and collects issues instead.
type GraphOptions struct {
	Strict bool
	GraphAuditOptions
}

type BuildGraph struct {
	Nodes        map[string]*BuildNode
	Order        []string
	PkgMeta      map[string]PkgBuildMeta
	Packages     []string
	PackageDeps  map[string][]string
	PackageEdges []PackageEdge
	Targets      []string
	TargetDeps   map[string][]string
	TargetEdges  []TargetEdge
	Issues       []GraphIssue
}

type BuildNode struct {
	FullName        string
	PkgName         string
	Target          *api.Target
	Deps            []string
	DirectDeps      []string
	DeclaredDepPkgs []string

	edges              []nodeEdge
	publicDeclaredPkgs []string
	directDeclaredPkgs []string
}

func (n *BuildNode) addEdge(to string, kind edgeKind, direct bool) {
	if to == "" {
		return
	}
	for i := range n.edges {
		if n.edges[i].to == to {
			n.edges[i].kinds |= kind
			if direct && !n.edges[i].direct {
				n.edges[i].direct = true
				if !slices.Contains(n.DirectDeps, to) {
					n.DirectDeps = append(n.DirectDeps, to)
				}
			}
			return
		}
	}
	n.edges = append(n.edges, nodeEdge{to: to, kinds: kind, direct: direct})
	n.Deps = append(n.Deps, to)
	if direct {
		n.DirectDeps = append(n.DirectDeps, to)
	}
}

func (n *BuildNode) hasAnyEdge() bool {
	return len(n.edges) > 0
}

func (n *BuildNode) outEdges() []nodeEdge {
	return n.edges
}

func (g *BuildGraph) GetNode(name string) (*BuildNode, error) {
	if g == nil {
		return nil, fmt.Errorf("target not found: %s", name)
	}
	node, ok := g.Nodes[name]
	if !ok {
		return nil, fmt.Errorf("target not found: %s", name)
	}
	return node, nil
}

func visibilityPathFor(pkgMeta map[string]PkgBuildMeta, pkg string) string {
	if m, ok := pkgMeta[pkg]; ok && m.VisPath != "" {
		return m.VisPath
	}
	return pkgvis.VisibilityPath(api.IsLocalPackageID(pkg), pkg, "", "")
}

func declaredTargetDeps(target *api.Target, meta PkgBuildMeta) []string {
	deps := target.Deps()
	if !target.UsesRequires() || len(meta.Deps) == 0 {
		return deps
	}
	reqDeps := make([]string, 0, len(meta.Deps)+len(deps))
	for _, depPkg := range meta.Deps {
		reqDeps = append(reqDeps, depPkg+":*")
	}
	return append(reqDeps, deps...)
}

func canonicalizeBuildPkgRef(pkgMeta map[string]PkgBuildMeta, fromPkg, rawPkg string) string {
	meta := pkgMeta[fromPkg]
	if len(meta.InternalRefMap) > 0 {
		if mapped, ok := meta.InternalRefMap[rawPkg]; ok {
			return mapped
		}
	}
	return api.CanonicalizePackageRef(meta.Container, rawPkg)
}

func checkInternalVisibility(pkgMeta map[string]PkgBuildMeta, fromPkg, toPkg string) error {
	if fromPkg == "" || toPkg == "" || fromPkg == toPkg {
		return nil
	}
	if err := pkgvis.CheckInternal(fromPkg, visibilityPathFor(pkgMeta, fromPkg), toPkg, visibilityPathFor(pkgMeta, toPkg)); err != nil {
		return &ResolveError{Kind: IssueKindInternalVisibility, Err: err}
	}
	if toMeta, ok := pkgMeta[toPkg]; ok && toMeta.ContainerHasExports && !toMeta.Exported {
		fromContainer := pkgMeta[fromPkg].Container
		if fromContainer == "" && api.IsLocalPackageID(fromPkg) {
			fromContainer = api.LocalContainerID
		}
		if fromContainer != toMeta.Container {
			return &ResolveError{
				Kind: IssueKindInternalVisibility,
				Err:  fmt.Errorf("use of non-exported package %q in container %q not allowed from package %q", toPkg, toMeta.Container, fromPkg),
			}
		}
	}
	return nil
}

func checkHostDirection(pkgMeta map[string]PkgBuildMeta, fromPkg, toPkg string) error {
	if fromPkg == "" || toPkg == "" || fromPkg == toPkg {
		return nil
	}
	fromMeta, okFrom := pkgMeta[fromPkg]
	toMeta, okTo := pkgMeta[toPkg]
	if okFrom && okTo && fromMeta.Host && !toMeta.Host {
		return &ResolveError{
			Kind: IssueKindHostDependency,
			Err:  fmt.Errorf("host package %q cannot depend on non-host package %q", fromPkg, toPkg),
		}
	}
	return nil
}

func checkObjectInputHostSymmetry(pkgMeta map[string]PkgBuildMeta, fromPkg, toPkg, toFull string) error {
	if fromPkg == "" || toPkg == "" || fromPkg == toPkg {
		return nil
	}
	fromMeta, okFrom := pkgMeta[fromPkg]
	toMeta, okTo := pkgMeta[toPkg]
	if !okFrom || !okTo || fromMeta.Host == toMeta.Host {
		return nil
	}
	if fromMeta.Host {
		return &ResolveError{
			Kind: IssueKindHostDependency,
			Err:  fmt.Errorf("host package %q cannot absorb non-host object %q", fromPkg, toFull),
		}
	}
	return &ResolveError{
		Kind: IssueKindHostDependency,
		Err:  fmt.Errorf("target package %q cannot absorb host object %q", fromPkg, toFull),
	}
}

func checkTestTargetDependency(fromNode, toNode *BuildNode) error {
	if fromNode == nil || toNode == nil || fromNode.Target == nil || toNode.Target == nil {
		return nil
	}
	if !fromNode.Target.IsTest() && toNode.Target.IsTest() {
		return &ResolveError{
			Kind: IssueKindTestDependency,
			Err:  fmt.Errorf("non-test target %s cannot depend on test target %s", fromNode.FullName, toNode.FullName),
		}
	}
	return nil
}

func packageCycleError(cycle []string, reasons map[[2]string][]string) error {
	errMsg := fmt.Sprintf("package circular dependency detected: %s", strings.Join(cycle, " -> "))
	details := make([]string, 0, len(cycle))
	for i := 0; i+1 < len(cycle); i++ {
		if rs := reasons[[2]string{cycle[i], cycle[i+1]}]; len(rs) > 0 {
			details = append(details, rs[0])
		}
	}
	if len(details) > 0 {
		errMsg = fmt.Sprintf("%s (%s)", errMsg, strings.Join(details, ", "))
	}
	return &ResolveError{Kind: IssueKindPackageCycle, Err: errors.New(errMsg)}
}

// newGraphNodes is the single node-construction step shared by the strict and
// audit traversals.
func newGraphNodes(targets map[string]map[string]*api.Target, pkgMeta map[string]PkgBuildMeta, included func(pkg string) bool) map[string]*BuildNode {
	nodes := make(map[string]*BuildNode)
	for pkgName, pkgTargets := range targets {
		if included != nil && !included(pkgName) {
			continue
		}
		for targetName, target := range pkgTargets {
			fullName := fmt.Sprintf("%s:%s", pkgName, targetName)
			nodes[fullName] = &BuildNode{
				FullName:   fullName,
				PkgName:    pkgName,
				Target:     target,
				Deps:       make([]string, 0),
				DirectDeps: make([]string, 0),
			}
		}
	}
	return nodes
}

// BuildTargetGraph is the single graph entry point. Strict mode returns the
// validated build graph or the first resolution/cycle error; audit mode always
// returns a graph and reports problems as issues.
func BuildTargetGraph(
	targets map[string]map[string]*api.Target,
	pkgMeta map[string]PkgBuildMeta,
	opts GraphOptions,
) (*BuildGraph, error) {
	b := newGraphBuilder(targets, pkgMeta, opts)
	return b.build()
}

func NewBuildGraph(
	targets map[string]map[string]*api.Target,
	pkgMeta map[string]PkgBuildMeta,
) (*BuildGraph, error) {
	return BuildTargetGraph(targets, pkgMeta, GraphOptions{Strict: true})
}

func AuditBuildGraph(
	targets map[string]map[string]*api.Target,
	pkgMeta map[string]PkgBuildMeta,
	opts ...GraphAuditOptions,
) *BuildGraph {
	var opt GraphAuditOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	graph, _ := BuildTargetGraph(targets, pkgMeta, GraphOptions{GraphAuditOptions: opt})
	return graph
}

type pkgEdgeAcc struct {
	kinds []string
	via   []string
}

type pkgRefTargetPair struct {
	fromFull string
	depPkg   string
	kind     edgeKind
}

type graphBuilder struct {
	targets  map[string]map[string]*api.Target
	pkgMeta  map[string]PkgBuildMeta
	opts     GraphOptions
	graph    *BuildGraph
	resolver *depResolver

	included         map[string]bool
	pkgEdgeMap       map[[2]string]*pkgEdgeAcc
	seenVis          map[[2]string]bool
	targetEdgeKinds  map[[2]string]edgeKind
	pkgRefPairs      []pkgRefTargetPair
	seenPkgRefPair   map[pkgRefTargetPair]bool
}

func newGraphBuilder(targets map[string]map[string]*api.Target, pkgMeta map[string]PkgBuildMeta, opts GraphOptions) *graphBuilder {
	g := &BuildGraph{
		Nodes:   make(map[string]*BuildNode),
		PkgMeta: pkgMeta,
	}
	b := &graphBuilder{
		targets:         targets,
		pkgMeta:         pkgMeta,
		opts:            opts,
		graph:           g,
		targetEdgeKinds: make(map[[2]string]edgeKind),
	}
	if opts.Strict {
		g.Nodes = newGraphNodes(targets, pkgMeta, nil)
		b.resolver = newDepResolver(g.Nodes, pkgMeta)
		return b
	}

	g.PackageDeps = make(map[string][]string)
	g.TargetDeps = make(map[string][]string)
	b.included = make(map[string]bool)
	b.pkgEdgeMap = make(map[[2]string]*pkgEdgeAcc)
	b.seenVis = make(map[[2]string]bool)
	b.seenPkgRefPair = make(map[pkgRefTargetPair]bool)

	if opts.Included != nil {
		for name, ok := range opts.Included {
			if ok {
				b.included[name] = true
				g.Packages = append(g.Packages, name)
			}
		}
	} else {
		for name := range pkgMeta {
			b.included[name] = true
			g.Packages = append(g.Packages, name)
		}
		for name := range targets {
			if !b.included[name] {
				b.included[name] = true
				g.Packages = append(g.Packages, name)
			}
		}
	}
	sort.Strings(g.Packages)

	g.Nodes = newGraphNodes(targets, pkgMeta, func(pkg string) bool { return b.included[pkg] })
	for _, full := range g.Nodes {
		g.Targets = append(g.Targets, full.FullName)
	}
	sort.Strings(g.Targets)
	for _, full := range g.Targets {
		g.TargetDeps[full] = nil
	}
	b.resolver = newDepResolver(g.Nodes, pkgMeta)
	return b
}

func (b *graphBuilder) emit(kind, pkg, target string, err error) error {
	if err == nil {
		return nil
	}
	if b.opts.Strict {
		var re *ResolveError
		if errors.As(err, &re) {
			return err
		}
		return &ResolveError{Kind: kind, Err: err}
	}
	b.graph.Issues = append(b.graph.Issues, GraphIssue{
		Severity: "error",
		Kind:     kind,
		Package:  pkg,
		Target:   target,
		Message:  err.Error(),
	})
	return nil
}

func (b *graphBuilder) addPkgEdge(from, to, kind, via string) {
	if b.opts.Strict || from == "" || to == "" || from == to {
		return
	}
	if !b.included[from] || !b.included[to] {
		return
	}
	key := [2]string{from, to}
	acc := b.pkgEdgeMap[key]
	if acc == nil {
		acc = &pkgEdgeAcc{}
		b.pkgEdgeMap[key] = acc
	}
	if kind != "" && !slices.Contains(acc.kinds, kind) {
		acc.kinds = append(acc.kinds, kind)
	}
	if via != "" && !slices.Contains(acc.via, via) {
		acc.via = append(acc.via, via)
	}
	if !slices.Contains(b.graph.PackageDeps[from], to) {
		b.graph.PackageDeps[from] = append(b.graph.PackageDeps[from], to)
	}
}

func (b *graphBuilder) checkAuditInternalVis(fromPkg, toPkg, targetFull string) {
	if b.opts.Strict || fromPkg == "" || toPkg == "" || fromPkg == toPkg {
		return
	}
	pair := [2]string{fromPkg, toPkg}
	if b.seenVis[pair] {
		return
	}
	if err := checkInternalVisibility(b.pkgMeta, fromPkg, toPkg); err != nil {
		b.seenVis[pair] = true
		b.graph.Issues = append(b.graph.Issues, GraphIssue{
			Severity: "error",
			Kind:     IssueKindInternalVisibility,
			Package:  fromPkg,
			Target:   targetFull,
			Message:  err.Error(),
		})
	}
}

func (b *graphBuilder) crossPkgOnBuildAllowed(fromPkg, toPkg, targetFull, refDesc string) bool {
	if b.opts.Strict || fromPkg == "" || toPkg == "" || fromPkg == toPkg {
		return true
	}
	if b.opts.Needed == nil || !b.opts.Needed[fromPkg] || b.opts.Needed[toPkg] {
		return true
	}
	b.checkAuditInternalVis(fromPkg, toPkg, targetFull)
	b.graph.Issues = append(b.graph.Issues, GraphIssue{
		Severity: "error",
		Kind:     IssueKindMissingDependency,
		Package:  fromPkg,
		Target:   targetFull,
		Message: fmt.Sprintf("package %s references %q (%s) in OnBuild without declaring AddRequires(%q) in Main",
			fromPkg, toPkg, refDesc, toPkg),
	})
	return false
}

func (b *graphBuilder) addTargetEdge(fromFull, toFull string, kind edgeKind) {
	if b.opts.Strict || fromFull == "" || toFull == "" {
		return
	}
	key := [2]string{fromFull, toFull}
	b.targetEdgeKinds[key] |= kind
	if !slices.Contains(b.graph.TargetDeps[fromFull], toFull) {
		b.graph.TargetDeps[fromFull] = append(b.graph.TargetDeps[fromFull], toFull)
	}
}

func (b *graphBuilder) recordPkgRefPair(fromFull, depPkg string, kind edgeKind) {
	if b.opts.Strict {
		return
	}
	pair := pkgRefTargetPair{fromFull: fromFull, depPkg: depPkg, kind: kind}
	if !b.seenPkgRefPair[pair] {
		b.seenPkgRefPair[pair] = true
		b.pkgRefPairs = append(b.pkgRefPairs, pair)
	}
}

func (b *graphBuilder) pkgViaLabel(fromFull, depPkg, fallbackSuffix string, expanded []string) string {
	if direct := b.resolver.defaultPkgTargets[depPkg]; len(direct) == 1 {
		return fromFull + " -> " + direct[0]
	}
	if len(expanded) == 1 {
		return fromFull + " -> " + expanded[0]
	}
	return fromFull + " -> " + depPkg + fallbackSuffix
}

func (b *graphBuilder) hasDirectPkgRequire(fromPkg, toPkg string) bool {
	if b.pkgMeta == nil {
		return true
	}
	meta, ok := b.pkgMeta[fromPkg]
	if !ok {
		return true
	}
	for _, dep := range meta.Deps {
		if b.resolver.resolveDepPkgName(fromPkg, dep) == toPkg {
			return true
		}
	}
	return false
}

func (b *graphBuilder) build() (*BuildGraph, error) {
	if !b.opts.Strict {
		for _, name := range b.graph.Packages {
			b.graph.PackageDeps[name] = nil
		}
		for _, name := range b.graph.Packages {
			meta := b.pkgMeta[name]
			for _, dep := range meta.Deps {
				resolved := b.resolver.resolveDepPkgName(name, dep)
				if !b.resolver.hasPkg(resolved) {
					b.checkAuditInternalVis(name, resolved, "")
					b.graph.Issues = append(b.graph.Issues, GraphIssue{
						Severity: "error",
						Kind:     IssueKindMissingDependency,
						Package:  name,
						Message:  fmt.Sprintf("package %s requires unknown package %q", name, dep),
					})
					continue
				}
				b.addPkgEdge(name, resolved, "require", "OnRequire")
			}
		}
	}

	pkgNames := b.graph.Packages
	if b.opts.Strict {
		pkgNames = make([]string, 0, len(b.targets))
		for pkgName := range b.targets {
			pkgNames = append(pkgNames, pkgName)
		}
		sort.Strings(pkgNames)
	}

	for _, pkgName := range pkgNames {
		tMap := b.targets[pkgName]
		tNames := make([]string, 0, len(tMap))
		for tName := range tMap {
			tNames = append(tNames, tName)
		}
		sort.Strings(tNames)

		for _, tName := range tNames {
			target := tMap[tName]
			fullName := pkgName + ":" + tName
			node := b.graph.Nodes[fullName]
			if node == nil {
				continue
			}

			pubRaw := declaredTargetDeps(target, b.pkgMeta[pkgName])
			privRaw := target.PrivateDeps()
			objRaw := target.ObjectInputs()

			pubAll, pubDirect := b.resolver.resolveDeclaredPkgs(pubRaw, pkgName)
			privAll, privDirect := b.resolver.resolveDeclaredPkgs(privRaw, pkgName)
			node.publicDeclaredPkgs = pubAll
			node.DeclaredDepPkgs = appendUniqueStrings(pubAll, privAll...)
			node.directDeclaredPkgs = appendUniqueStrings(pubDirect, privDirect...)

			if err := b.resolveDepList(node, pubRaw, edgePublic); err != nil {
				return nil, err
			}
			if err := b.resolveDepList(node, privRaw, edgePrivate); err != nil {
				return nil, err
			}
			if err := b.resolveObjectInputs(node, objRaw); err != nil {
				return nil, err
			}
		}
	}

	if b.opts.Strict {
		if err := validatePackageGraph(b.targets, b.graph.Nodes, b.pkgMeta, b.resolver); err != nil {
			return nil, err
		}
		order, err := topologicalSort(b.graph.Nodes)
		if err != nil {
			return nil, err
		}
		b.graph.Order = order
		return b.graph, nil
	}

	b.finalizeAuditGraph()
	return b.graph, nil
}

func (b *graphBuilder) emitMissingDep(pkgName, fullName, dep string) error {
	var err error
	if b.opts.Strict {
		err = fmt.Errorf("dependency not found: %s", dep)
	} else {
		err = fmt.Errorf("dependency not found: %s (from %s)", dep, fullName)
	}
	return b.emit(IssueKindMissingDependency, pkgName, fullName, err)
}

func (b *graphBuilder) resolveTargetNode(node *BuildNode, dep string, c classifiedDep, pkgKnown bool) (*BuildNode, bool, error) {
	pkgName := node.PkgName
	fullName := node.FullName
	toNode, exists := b.graph.Nodes[c.targetFull]
	if !exists {
		sourceMaterialized := pkgKnown && !b.pkgMeta[c.pkg].Unmaterialized
		if b.opts.Strict || !pkgKnown || sourceMaterialized {
			err := fmt.Errorf("dependency not found: %s (resolved: %s)", dep, c.targetFull)
			if stop := b.emit(IssueKindMissingDependency, pkgName, fullName, err); stop != nil {
				return nil, false, stop
			}
		}
		return nil, false, nil
	}
	if err := checkTestTargetDependency(node, toNode); err != nil {
		if stop := b.emit(IssueKindTestDependency, pkgName, fullName, err); stop != nil {
			return nil, false, stop
		}
		return nil, false, nil
	}
	return toNode, true, nil
}

func (b *graphBuilder) addValidatedObjectInput(node, toNode *BuildNode, dep string) error {
	if toNode.Target.Kind() != api.TargetObject {
		err := fmt.Errorf("target %s: AddObjectInputs(%q) references %s (%s), expected TargetObject", node.FullName, dep, toNode.FullName, toNode.Target.Kind())
		return b.emit(IssueKindInvalidObjectInput, node.PkgName, node.FullName, err)
	}
	node.addEdge(toNode.FullName, edgeObjectInput, true)
	b.addTargetEdge(node.FullName, toNode.FullName, edgeObjectInput)
	return nil
}

func (b *graphBuilder) resolveDepList(node *BuildNode, rawDeps []string, kind edgeKind) error {
	pkgName := node.PkgName
	fullName := node.FullName

	for _, dep := range rawDeps {
		c := b.resolver.classifyDep(pkgName, dep)
		switch c.kind {
		case depKindSamePkgTarget:
			toNode, ok, err := b.resolveTargetNode(node, dep, c, true)
			if err != nil {
				return err
			}
			if ok {
				node.addEdge(toNode.FullName, kind, true)
				b.addTargetEdge(fullName, toNode.FullName, kind)
			}

		case depKindCrossTarget:
			pkgKnown := b.resolver.hasPkg(c.pkg)
			if !pkgKnown {
				b.checkAuditInternalVis(pkgName, c.pkg, fullName)
			}
			if pkgKnown && !b.crossPkgOnBuildAllowed(pkgName, c.pkg, fullName, dep) {
				if c.pkg != pkgName {
					b.addPkgEdge(pkgName, c.pkg, "target", fullName+" -> "+c.targetFull)
				}
				continue
			}
			if c.pkg != pkgName {
				b.addPkgEdge(pkgName, c.pkg, "target", fullName+" -> "+c.targetFull)
			}
			toNode, ok, err := b.resolveTargetNode(node, dep, c, pkgKnown)
			if err != nil {
				return err
			}
			if ok {
				node.addEdge(toNode.FullName, kind, true)
				b.addTargetEdge(fullName, toNode.FullName, kind)
			}

		case depKindPackageRef:
			suffix := ""
			if c.wildcard {
				suffix = ":*"
			}
			if !b.resolver.hasPkg(c.pkg) {
				b.checkAuditInternalVis(pkgName, c.pkg, fullName)
				var err error
				if b.opts.Strict {
					err = fmt.Errorf("package not found in build graph: %s", c.pkg)
				} else {
					err = fmt.Errorf("dependency not found: %s (from %s)", dep, fullName)
				}
				if stop := b.emit(IssueKindMissingDependency, pkgName, fullName, err); stop != nil {
					return stop
				}
				continue
			}
			if !b.crossPkgOnBuildAllowed(pkgName, c.pkg, fullName, dep) {
				b.addPkgEdge(pkgName, c.pkg, "target", fullName+" -> "+c.pkg+suffix)
				continue
			}
			var expandedAll, expandedDirect []string
			if b.opts.Strict {
				var err error
				expandedAll, err = b.resolver.resolvePackageRef(c.pkg, nil)
				if err != nil {
					return err
				}
				expandedDirect, err = b.resolver.resolveDirectPackageRef(c.pkg, nil)
				if err != nil {
					return err
				}
			} else {
				expandedDirect = b.resolver.expandDirectPkgTargets(c.pkg)
				expandedAll = b.resolver.expandAllPkgTargets(c.pkg)
				if c.pkg != pkgName {
					b.addPkgEdge(pkgName, c.pkg, "target", b.pkgViaLabel(fullName, c.pkg, suffix, expandedDirect))
				}
				for _, depFull := range expandedDirect {
					b.addTargetEdge(fullName, depFull, kind)
				}
				b.recordPkgRefPair(fullName, c.pkg, kind)
			}
			directSet := make(map[string]bool, len(expandedDirect))
			for _, d := range expandedDirect {
				directSet[d] = true
			}
			for _, depFull := range expandedAll {
				node.addEdge(depFull, kind, directSet[depFull])
			}
			for _, depFull := range expandedDirect {
				node.addEdge(depFull, kind, true)
			}

		default:
			if stop := b.emitMissingDep(pkgName, fullName, dep); stop != nil {
				return stop
			}
		}
	}
	return nil
}

func (b *graphBuilder) resolveObjectInputs(node *BuildNode, objRaw []string) error {
	if len(objRaw) == 0 {
		return nil
	}
	pkgName := node.PkgName
	fullName := node.FullName
	target := node.Target

	if target.Kind() != api.TargetObject && target.Kind() != api.TargetStatic {
		err := fmt.Errorf("target %s (%s): AddObjectInputs is only allowed on TargetObject and TargetStatic", fullName, target.Kind())
		return b.emit(IssueKindInvalidObjectInput, pkgName, fullName, err)
	}

	for _, dep := range objRaw {
		c := b.resolver.classifyDep(pkgName, dep)
		switch c.kind {
		case depKindPackageRef:
			err := fmt.Errorf("target %s: AddObjectInputs(%q) must reference a concrete TargetObject, not a package or wildcard", fullName, dep)
			if stop := b.emit(IssueKindInvalidObjectInput, pkgName, fullName, err); stop != nil {
				return stop
			}

		case depKindSamePkgTarget:
			toNode, ok, err := b.resolveTargetNode(node, dep, c, true)
			if err != nil {
				return err
			}
			if ok {
				if stop := b.addValidatedObjectInput(node, toNode, dep); stop != nil {
					return stop
				}
			}

		case depKindCrossTarget:
			pkgKnown := b.resolver.hasPkg(c.pkg)
			if !pkgKnown {
				b.checkAuditInternalVis(pkgName, c.pkg, fullName)
			}
			if c.pkg != pkgName {
				if pkgKnown && !b.crossPkgOnBuildAllowed(pkgName, c.pkg, fullName, dep) {
					b.addPkgEdge(pkgName, c.pkg, "target", fullName+" -> "+c.targetFull)
					continue
				}
				if !b.hasDirectPkgRequire(pkgName, c.pkg) {
					b.checkAuditInternalVis(pkgName, c.pkg, fullName)
					err := fmt.Errorf("target %s: AddObjectInputs(%q): package %q is not a direct dependency of %q (add AddRequires(%q))", fullName, dep, c.pkg, pkgName, c.pkg)
					if stop := b.emit(IssueKindMissingDependency, pkgName, fullName, err); stop != nil {
						return stop
					}
					continue
				}
				if err := checkInternalVisibility(b.pkgMeta, pkgName, c.pkg); err != nil {
					if b.opts.Strict {
						return err
					}
					b.checkAuditInternalVis(pkgName, c.pkg, fullName)
				}
				if err := checkObjectInputHostSymmetry(b.pkgMeta, pkgName, c.pkg, c.targetFull); err != nil {
					if stop := b.emit(IssueKindHostDependency, pkgName, fullName, err); stop != nil {
						return stop
					}
					continue
				}
				b.addPkgEdge(pkgName, c.pkg, "target", fullName+" -> "+c.targetFull)
			}
			toNode, ok, err := b.resolveTargetNode(node, dep, c, pkgKnown)
			if err != nil {
				return err
			}
			if ok {
				if stop := b.addValidatedObjectInput(node, toNode, dep); stop != nil {
					return stop
				}
			}

		default:
			if stop := b.emitMissingDep(pkgName, fullName, dep); stop != nil {
				return stop
			}
		}
	}
	return nil
}

func (b *graphBuilder) finalizeAuditGraph() {
	g := b.graph

	for _, pair := range b.pkgRefPairs {
		allTransTargets := b.resolver.expandAllPkgTargets(pair.depPkg)
		if len(allTransTargets) == 0 {
			continue
		}
		reachable := make(map[string]bool)
		queue := append([]string(nil), g.TargetDeps[pair.fromFull]...)
		for _, q := range queue {
			reachable[q] = true
		}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, nxt := range g.TargetDeps[cur] {
				if !reachable[nxt] {
					reachable[nxt] = true
					queue = append(queue, nxt)
				}
			}
		}
		for _, tFull := range allTransTargets {
			if !reachable[tFull] {
				b.addTargetEdge(pair.fromFull, tFull, pair.kind)
			}
		}
	}

	for _, name := range g.Packages {
		sort.Strings(g.PackageDeps[name])
	}
	for _, full := range g.Targets {
		sort.Strings(g.TargetDeps[full])
	}

	teKeys := make([][2]string, 0, len(b.targetEdgeKinds))
	for k := range b.targetEdgeKinds {
		teKeys = append(teKeys, k)
	}
	sort.Slice(teKeys, func(i, j int) bool {
		if teKeys[i][0] != teKeys[j][0] {
			return teKeys[i][0] < teKeys[j][0]
		}
		return teKeys[i][1] < teKeys[j][1]
	})
	for _, k := range teKeys {
		g.TargetEdges = append(g.TargetEdges, TargetEdge{
			From:  k[0],
			To:    k[1],
			Kinds: b.targetEdgeKinds[k].names(),
		})
	}

	edgeKeys := make([][2]string, 0, len(b.pkgEdgeMap))
	for k := range b.pkgEdgeMap {
		edgeKeys = append(edgeKeys, k)
	}
	sort.Slice(edgeKeys, func(i, j int) bool {
		if edgeKeys[i][0] != edgeKeys[j][0] {
			return edgeKeys[i][0] < edgeKeys[j][0]
		}
		return edgeKeys[i][1] < edgeKeys[j][1]
	})
	for _, k := range edgeKeys {
		acc := b.pkgEdgeMap[k]
		g.PackageEdges = append(g.PackageEdges, PackageEdge{
			From:  k[0],
			To:    k[1],
			Kinds: acc.kinds,
			Via:   acc.via,
		})
	}

	for _, pe := range g.PackageEdges {
		b.checkAuditInternalVis(pe.From, pe.To, "")
		if err := checkHostDirection(b.pkgMeta, pe.From, pe.To); err != nil {
			g.Issues = append(g.Issues, GraphIssue{
				Severity: "error",
				Kind:     IssueKindHostDependency,
				Package:  pe.From,
				Message:  err.Error(),
			})
		}
	}

	identity := func(deps []string) []string { return deps }
	if _, err := toposort.TopologicalSort(g.PackageDeps, identity); err != nil {
		cycle := toposort.FindCycle(g.PackageDeps, identity)
		if len(cycle) > 0 {
			reasons := make(map[[2]string][]string, len(b.pkgEdgeMap))
			for key, acc := range b.pkgEdgeMap {
				reasons[key] = acc.via
			}
			g.Issues = append(g.Issues, GraphIssue{
				Severity: "error",
				Kind:     IssueKindPackageCycle,
				Package:  cycle[0],
				Message:  packageCycleError(cycle, reasons).Error(),
			})
		}
	}

	if order, err := toposort.TopologicalSort(g.TargetDeps, identity); err != nil {
		cycle := toposort.FindCycle(g.TargetDeps, identity)
		if len(cycle) > 0 {
			ownerPkg, _, _ := strings.Cut(cycle[0], ":")
			g.Issues = append(g.Issues, GraphIssue{
				Severity: "error",
				Kind:     IssueKindTargetCycle,
				Package:  ownerPkg,
				Target:   cycle[0],
				Message:  fmt.Sprintf("target circular dependency detected: %s", strings.Join(cycle, " -> ")),
			})
		}
	} else {
		g.Order = order
	}
}

func appendUniqueStrings(base []string, extra ...string) []string {
	out := make([]string, 0, len(base)+len(extra))
	seen := make(map[string]bool, len(base)+len(extra))
	for _, s := range base {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range extra {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func validatePackageGraph(
	targets map[string]map[string]*api.Target,
	nodes map[string]*BuildNode,
	pkgMeta map[string]PkgBuildMeta,
	resolver *depResolver,
) error {
	pkgNodes := make(map[string][]string)
	edgeReasons := make(map[[2]string][]string)

	ensurePkg := func(p string) {
		if p == "" {
			return
		}
		if _, ok := pkgNodes[p]; !ok {
			pkgNodes[p] = nil
		}
	}
	for p := range pkgMeta {
		ensurePkg(p)
	}
	for p := range targets {
		ensurePkg(p)
	}

	addEdge := func(fromPkg, toPkg, reason string) error {
		if fromPkg == "" || toPkg == "" || fromPkg == toPkg {
			return nil
		}
		if err := checkInternalVisibility(pkgMeta, fromPkg, toPkg); err != nil {
			return err
		}
		if err := checkHostDirection(pkgMeta, fromPkg, toPkg); err != nil {
			return err
		}
		ensurePkg(fromPkg)
		ensurePkg(toPkg)
		if !slices.Contains(pkgNodes[fromPkg], toPkg) {
			pkgNodes[fromPkg] = append(pkgNodes[fromPkg], toPkg)
		}
		key := [2]string{fromPkg, toPkg}
		if reason != "" && !slices.Contains(edgeReasons[key], reason) {
			edgeReasons[key] = append(edgeReasons[key], reason)
		}
		return nil
	}

	metaNames := make([]string, 0, len(pkgMeta))
	for p := range pkgMeta {
		metaNames = append(metaNames, p)
	}
	sort.Strings(metaNames)

	for _, fromPkg := range metaNames {
		meta := pkgMeta[fromPkg]
		for _, dep := range meta.Deps {
			resolved := resolver.resolveDepPkgName(fromPkg, dep)
			if err := addEdge(fromPkg, resolved, fmt.Sprintf("%s -> %s (OnRequire)", fromPkg, resolved)); err != nil {
				return err
			}
		}
	}

	nodeNames := make([]string, 0, len(nodes))
	for fullName := range nodes {
		nodeNames = append(nodeNames, fullName)
	}
	sort.Strings(nodeNames)

	for _, fullName := range nodeNames {
		node := nodes[fullName]
		for _, rawDep := range targetRawDeps(node.Target) {
			depPkg := resolver.resolveRawCrossPkg(node.PkgName, rawDep)
			if depPkg != "" && depPkg != node.PkgName {
				reasonTarget := depPkg
				if ref := ParseDependencyRef(rawDep); ref.HasTarget && ref.Target != "" && ref.Target != "*" {
					reasonTarget = depPkg + ":" + ref.Target
				}
				if err := addEdge(node.PkgName, depPkg, fmt.Sprintf("%s -> %s", node.FullName, reasonTarget)); err != nil {
					return err
				}
			}
		}
	}

	if _, err := toposort.TopologicalSort(pkgNodes, func(deps []string) []string { return deps }); err != nil {
		cycle := toposort.FindCycle(pkgNodes, func(deps []string) []string { return deps })
		if len(cycle) == 0 {
			return err
		}
		return packageCycleError(cycle, edgeReasons)
	}
	return nil
}

type depResolver struct {
	nodes             map[string]*BuildNode
	pkgMeta           map[string]PkgBuildMeta
	allPkgTargets     map[string][]string
	defaultPkgTargets map[string][]string
	memo              map[string][]string
}

func newDepResolver(nodes map[string]*BuildNode, pkgMeta map[string]PkgBuildMeta) *depResolver {
	allPkgTargets := make(map[string][]string)
	defaultPkgTargets := make(map[string][]string)
	for fullName, node := range nodes {
		if ref := ParseDependencyRef(fullName); ref.HasTarget {
			allPkgTargets[ref.Package] = append(allPkgTargets[ref.Package], fullName)
			if node != nil && node.Target != nil && node.Target.IsDefault() && !node.Target.IsTest() {
				defaultPkgTargets[ref.Package] = append(defaultPkgTargets[ref.Package], fullName)
			}
		}
	}
	for _, names := range allPkgTargets {
		sort.Strings(names)
	}
	for _, names := range defaultPkgTargets {
		sort.Strings(names)
	}
	return &depResolver{
		nodes:             nodes,
		pkgMeta:           pkgMeta,
		allPkgTargets:     allPkgTargets,
		defaultPkgTargets: defaultPkgTargets,
		memo:              make(map[string][]string),
	}
}

func (d *depResolver) hasPkg(name string) bool {
	if _, ok := d.pkgMeta[name]; ok {
		return true
	}
	return len(d.allPkgTargets[name]) > 0
}

type depKind int

const (
	depKindUnknown depKind = iota
	depKindSamePkgTarget
	depKindCrossTarget
	depKindPackageRef
)

type classifiedDep struct {
	kind       depKind
	rawPkg     string
	pkg        string
	targetFull string
	wildcard   bool
}

func (d *depResolver) classifyDep(currentPkg, dep string) classifiedDep {
	ref := ParseDependencyRef(dep)
	if ref.HasTarget {
		if ref.Package == "" {
			if ref.Target == "" || ref.Target == "*" {
				return classifiedDep{kind: depKindUnknown, rawPkg: ref.Package}
			}
			qualified := currentPkg + ":" + ref.Target
			if _, exists := d.nodes[qualified]; exists {
				return classifiedDep{kind: depKindSamePkgTarget, rawPkg: "", pkg: currentPkg, targetFull: qualified}
			}
			return classifiedDep{kind: depKindUnknown, rawPkg: "", pkg: currentPkg, targetFull: qualified}
		}
		resolvedPkg := d.resolveDepPkgName(currentPkg, ref.Package)
		if ref.Target == "*" {
			return classifiedDep{kind: depKindPackageRef, rawPkg: ref.Package, pkg: resolvedPkg, wildcard: true}
		}
		return classifiedDep{
			kind:       depKindCrossTarget,
			rawPkg:     ref.Package,
			pkg:        resolvedPkg,
			targetFull: resolvedPkg + ":" + ref.Target,
		}
	}
	if ref.IsPackagePath() {
		resolvedPkg := d.resolveDepPkgName(currentPkg, ref.Package)
		return classifiedDep{kind: depKindPackageRef, rawPkg: ref.Package, pkg: resolvedPkg}
	}
	qualified := currentPkg + ":" + ref.Package
	if _, exists := d.nodes[qualified]; exists {
		return classifiedDep{kind: depKindSamePkgTarget, rawPkg: ref.Package, pkg: currentPkg, targetFull: qualified}
	}
	return classifiedDep{kind: depKindUnknown, rawPkg: ref.Package}
}

func (d *depResolver) expandDirectPkgTargets(depPkg string) []string {
	visited := make(map[string]bool)
	var out []string
	var walk func(p string)
	walk = func(p string) {
		if p == "" || visited[p] {
			return
		}
		visited[p] = true
		if ts := d.defaultPkgTargets[p]; len(ts) > 0 {
			for _, full := range ts {
				if !slices.Contains(out, full) {
					out = append(out, full)
				}
			}
			return
		}
		for _, trans := range d.pkgMeta[p].Deps {
			walk(d.resolveDepPkgName(p, trans))
		}
	}
	walk(depPkg)
	return out
}

func (d *depResolver) expandAllPkgTargets(depPkg string) []string {
	visited := make(map[string]bool)
	var out []string
	var walk func(p string)
	walk = func(p string) {
		if p == "" || visited[p] {
			return
		}
		visited[p] = true
		for _, trans := range d.pkgMeta[p].Deps {
			walk(d.resolveDepPkgName(p, trans))
		}
		for _, full := range d.defaultPkgTargets[p] {
			if !slices.Contains(out, full) {
				out = append(out, full)
			}
		}
	}
	walk(depPkg)
	return out
}

func (d *depResolver) resolveDeclaredPkgs(deps []string, currentPkg string) (all, direct []string) {
	seenAll := make(map[string]bool)
	seenDirect := make(map[string]bool)
	addDirect := func(pkg string) {
		if pkg == "" || pkg == currentPkg || seenDirect[pkg] {
			return
		}
		seenDirect[pkg] = true
		direct = append(direct, pkg)
	}
	var addTransitive func(pkg string)
	addTransitive = func(pkg string) {
		if pkg == "" || pkg == currentPkg || seenAll[pkg] {
			return
		}
		seenAll[pkg] = true
		all = append(all, pkg)
		if meta, ok := d.pkgMeta[pkg]; ok {
			for _, trans := range meta.Deps {
				addTransitive(d.resolveDepPkgName(pkg, trans))
			}
		}
	}
	for _, dep := range deps {
		c := d.classifyDep(currentPkg, dep)
		switch c.kind {
		case depKindPackageRef:
			addDirect(c.pkg)
			addTransitive(c.pkg)
		case depKindCrossTarget:
			addDirect(c.pkg)
			if c.pkg != "" && c.pkg != currentPkg && !seenAll[c.pkg] {
				seenAll[c.pkg] = true
				all = append(all, c.pkg)
			}
		}
	}
	return all, direct
}

func (d *depResolver) resolveRawCrossPkg(currentPkg, dep string) string {
	c := d.classifyDep(currentPkg, dep)
	switch c.kind {
	case depKindCrossTarget, depKindPackageRef:
		return c.pkg
	default:
		return ""
	}
}

func targetRawDeps(t *api.Target) []string {
	if t == nil {
		return nil
	}
	out := make([]string, 0, len(t.Deps())+len(t.PrivateDeps())+len(t.ObjectInputs()))
	out = append(out, t.Deps()...)
	out = append(out, t.PrivateDeps()...)
	out = append(out, t.ObjectInputs()...)
	return out
}

func (d *depResolver) resolveDirectPackageRef(pkgRef string, path []string) ([]string, error) {
	if err := api.CheckCycle(path, pkgRef); err != nil {
		return nil, err
	}
	if pkgTargetNodes := d.defaultPkgTargets[pkgRef]; len(pkgTargetNodes) > 0 {
		return pkgTargetNodes, nil
	}
	meta, ok := d.pkgMeta[pkgRef]
	if !ok {
		if len(d.allPkgTargets[pkgRef]) > 0 {
			return nil, nil
		}
		return nil, fmt.Errorf("package not found in build graph: %s", pkgRef)
	}
	var result []string
	for _, transDep := range meta.Deps {
		transDep = d.resolveDepPkgName(pkgRef, transDep)
		expanded, err := d.resolveDirectPackageRef(transDep, append(path, pkgRef))
		if err != nil {
			return nil, err
		}
		result = append(result, expanded...)
	}
	return result, nil
}

func (d *depResolver) resolveDepPkgName(currentPkg, depName string) string {
	return canonicalizeBuildPkgRef(d.pkgMeta, currentPkg, depName)
}

func (d *depResolver) resolvePackageRef(pkgRef string, path []string) ([]string, error) {
	if err := api.CheckCycle(path, pkgRef); err != nil {
		return nil, err
	}

	if cached, ok := d.memo[pkgRef]; ok {
		return cached, nil
	}

	var result []string

	hasMeta := false
	if meta, ok := d.pkgMeta[pkgRef]; ok {
		hasMeta = true
		for _, transDep := range meta.Deps {
			transDep = d.resolveDepPkgName(pkgRef, transDep)
			expanded, err := d.resolvePackageRef(transDep, append(path, pkgRef))
			if err != nil {
				return nil, err
			}
			result = append(result, expanded...)
		}
	}

	if len(d.allPkgTargets[pkgRef]) == 0 && !hasMeta {
		return nil, fmt.Errorf("package not found in build graph: %s", pkgRef)
	}
	result = append(result, d.defaultPkgTargets[pkgRef]...)

	d.memo[pkgRef] = result
	return result, nil
}

func topologicalSort(nodes map[string]*BuildNode) ([]string, error) {
	return toposort.TopologicalSort(nodes, func(n *BuildNode) []string { return n.Deps })
}
