package build

import (
	"fmt"

	"github.com/spock2300/vmake/pkg/api"
)

func isGroupingVoidTarget(t *api.Target) bool {
	if t == nil || t.Kind() != api.TargetVoid {
		return false
	}
	return t.BuildFunc() == nil &&
		len(t.Outputs()) == 0 &&
		len(t.ProvidedLibs()) == 0
}

func isGroupingUmbrellaTarget(t *api.Target) bool {
	return isGroupingVoidTarget(t) && len(t.PublicIncludes()) == 0
}

// cxxLinkSourceRule is the C++-link walk's dependency gate for non-object-input
// edges: a dependency only contributes its sources to the consumer's C++
// decision when it is linkable, not prebuilt, is a static archive or object,
// and the consumer's kind can absorb it.
func cxxLinkSourceRule(consumerKind, depKind api.TargetKind, dep *api.Target) bool {
	if dep == nil || !dep.IsLinkable() || dep.Prebuilt() != "" {
		return false
	}
	if depKind != api.TargetStatic && depKind != api.TargetObject {
		return false
	}
	if consumerKind == api.TargetObject {
		return false
	}
	if consumerKind == api.TargetStatic && depKind != api.TargetObject {
		return false
	}
	return true
}

func (g *BuildGraph) isCrossTargetToHost(fromPkg, toPkg string) bool {
	if g == nil || g.PkgMeta == nil {
		return false
	}
	return !g.PkgMeta[fromPkg].Host && g.PkgMeta[toPkg].Host
}

type compileSurface struct {
	Transitive   []*BuildNode
	Direct       []*BuildNode
	DeclaredPkgs []string
	DirectPkgs   []string
}

func (g *BuildGraph) walkSurface(root *BuildNode, accept func(hop int, e nodeEdge) bool, expand func(cur *BuildNode) bool) []*BuildNode {
	seen := map[string]bool{root.FullName: true}
	var out []*BuildNode
	visit := func(cur *BuildNode, hop int) {
		for _, e := range cur.outEdges() {
			if !accept(hop, e) {
				continue
			}
			dep := g.Nodes[e.to]
			if dep == nil || seen[dep.FullName] || g.isCrossTargetToHost(root.PkgName, dep.PkgName) {
				continue
			}
			seen[dep.FullName] = true
			out = append(out, dep)
		}
	}
	visit(root, 1)
	if expand != nil {
		for i := 0; i < len(out); i++ {
			if expand(out[i]) {
				visit(out[i], 2)
			}
		}
	}
	return out
}

func (g *BuildGraph) compileSurface(fullName string) (compileSurface, error) {
	node, err := g.GetNode(fullName)
	if err != nil {
		return compileSurface{}, err
	}
	var surf compileSurface

	surf.Transitive = g.walkSurface(node, func(hop int, e nodeEdge) bool {
		if hop == 1 {
			return e.kinds.has(edgePublic | edgePrivate)
		}
		return e.kinds.has(edgePublic)
	}, func(*BuildNode) bool { return true })

	surf.Direct = g.walkSurface(node, func(hop int, e nodeEdge) bool {
		if !e.direct {
			return false
		}
		if hop == 1 {
			return e.kinds.has(edgePublic | edgePrivate)
		}
		return e.kinds.has(edgePublic)
	}, func(cur *BuildNode) bool {
		return cur.PkgName == node.PkgName || isGroupingUmbrellaTarget(cur.Target)
	})

	appendUniquePkg := func(dst *[]string, seen map[string]bool, pkg string) {
		if pkg == "" || pkg == node.PkgName || seen[pkg] || g.isCrossTargetToHost(node.PkgName, pkg) {
			return
		}
		seen[pkg] = true
		*dst = append(*dst, pkg)
	}
	seenDeclaredPkg := make(map[string]bool)
	seenDirectPkg := make(map[string]bool)

	for _, pkg := range node.DeclaredDepPkgs {
		appendUniquePkg(&surf.DeclaredPkgs, seenDeclaredPkg, pkg)
		if g.PkgMeta != nil && g.PkgMeta[pkg].Unmaterialized {
			appendUniquePkg(&surf.DirectPkgs, seenDirectPkg, pkg)
		}
	}
	for _, dep := range surf.Transitive {
		appendUniquePkg(&surf.DeclaredPkgs, seenDeclaredPkg, dep.PkgName)
		for _, pubPkg := range dep.publicDeclaredPkgs {
			if g.PkgMeta != nil && g.PkgMeta[pubPkg].Unmaterialized {
				appendUniquePkg(&surf.DeclaredPkgs, seenDeclaredPkg, pubPkg)
			}
		}
	}
	for _, dep := range surf.Direct {
		appendUniquePkg(&surf.DirectPkgs, seenDirectPkg, dep.PkgName)
	}

	return surf, nil
}

type linkDep struct {
	Node     *BuildNode
	Linkable bool
}

type linkSurface struct {
	DirectLinkDeps        []linkDep
	ObjectInputs          []*BuildNode
	LinkFlagDeps          []*BuildNode
	CXXContributors       []*BuildNode
	LinkerScriptPkgLayers [][]string
}

func (g *BuildGraph) linkSurface(fullName string) (linkSurface, error) {
	node, err := g.GetNode(fullName)
	if err != nil {
		return linkSurface{}, err
	}
	var surf linkSurface

	seenLink := map[string]bool{node.FullName: true}
	var walkLink func(cur *BuildNode)
	walkLink = func(cur *BuildNode) {
		for _, e := range cur.outEdges() {
			if !e.kinds.has(edgePublic | edgePrivate) {
				continue
			}
			dep := g.Nodes[e.to]
			if dep == nil || seenLink[dep.FullName] {
				continue
			}
			if g.isCrossTargetToHost(node.PkgName, dep.PkgName) {
				continue
			}
			seenLink[dep.FullName] = true
			if isGroupingVoidTarget(dep.Target) && dep.hasAnyEdge() {
				if dep.Target.IsLinkable() {
					walkLink(dep)
				}
				continue
			}
			surf.DirectLinkDeps = append(surf.DirectLinkDeps, linkDep{
				Node:     dep,
				Linkable: dep.Target.IsLinkable(),
			})
		}
	}
	walkLink(node)

	surf.ObjectInputs = g.walkSurface(node, func(_ int, e nodeEdge) bool {
		return e.kinds.has(edgeObjectInput)
	}, nil)

	surf.LinkFlagDeps = g.walkSurface(node, func(int, nodeEdge) bool { return true }, func(*BuildNode) bool { return true })

	surf.CXXContributors = g.cxxContributors(node)

	if node.Target != nil && node.Target.Kind() == api.TargetBinary && node.Target.UseDepLinkerScript() {
		surf.LinkerScriptPkgLayers = g.dependencyPackageLayers(node)
	}

	return surf, nil
}

func (g *BuildGraph) cxxContributors(root *BuildNode) []*BuildNode {
	out := []*BuildNode{root}
	emitted := map[string]bool{root.FullName: true}

	type cxxVisitKey struct {
		name         string
		consumerKind api.TargetKind
		absorbed     bool
	}
	seen := make(map[cxxVisitKey]bool)

	var walk func(cur, consumer *BuildNode, absorbed bool)
	walk = func(cur, consumer *BuildNode, absorbed bool) {
		consumerKind := consumer.Target.Kind()
		for _, e := range cur.outEdges() {
			dep := g.Nodes[e.to]
			if dep == nil || dep.Target == nil {
				continue
			}
			if g.isCrossTargetToHost(consumer.PkgName, dep.PkgName) {
				continue
			}

			if e.kinds.has(edgeObjectInput) && dep.Target.Prebuilt() == "" {
				key := cxxVisitKey{name: dep.FullName, consumerKind: dep.Target.Kind(), absorbed: true}
				if !seen[key] {
					seen[key] = true
					if !emitted[dep.FullName] {
						emitted[dep.FullName] = true
						out = append(out, dep)
					}
					walk(dep, dep, true)
				}
			}

			if !e.kinds.has(edgePublic | edgePrivate) {
				continue
			}
			if absorbed && cur.Target.Kind() == api.TargetObject {
				continue
			}
			if isGroupingVoidTarget(dep.Target) && dep.hasAnyEdge() {
				if !dep.Target.IsLinkable() {
					continue
				}
				key := cxxVisitKey{name: dep.FullName, consumerKind: consumerKind, absorbed: false}
				if !seen[key] {
					seen[key] = true
					walk(dep, consumer, false)
				}
				continue
			}
			if !cxxLinkSourceRule(consumerKind, dep.Target.Kind(), dep.Target) {
				continue
			}
			key := cxxVisitKey{name: dep.FullName, consumerKind: consumerKind, absorbed: false}
			if !seen[key] {
				seen[key] = true
				if !emitted[dep.FullName] {
					emitted[dep.FullName] = true
					out = append(out, dep)
				}
				walk(dep, dep, false)
			}
		}
	}

	walk(root, root, false)
	return out
}

func (g *BuildGraph) dependencyPackageLayers(node *BuildNode) [][]string {
	type levelState struct {
		targets []string
		pkgs    []string
	}
	seenTargets := map[string]bool{node.FullName: true}
	seenPkgs := map[string]bool{node.PkgName: true}

	addFromNode := func(n *BuildNode, next *levelState) {
		hasStructured := len(n.DirectDeps) > 0 || (n.Target != nil && (n.Target.UsesRequires() || len(n.Target.Deps()) > 0 || len(n.Target.PrivateDeps()) > 0 || len(n.Target.ObjectInputs()) > 0))
		directTargets := n.DirectDeps
		if !hasStructured {
			directTargets = n.Deps
		}
		for _, tName := range directTargets {
			if tName == "" {
				continue
			}
			appendUnique(&next.targets, seenTargets, tName)
			if pkgName := ParseDependencyRef(tName).Package; pkgName != "" {
				appendUnique(&next.pkgs, seenPkgs, pkgName)
			}
		}
		if n.Target != nil && g.PkgMeta != nil {
			if n.Target.UsesRequires() {
				for _, depPkg := range g.PkgMeta[n.PkgName].Deps {
					if depPkg != "" {
						appendUnique(&next.pkgs, seenPkgs, depPkg)
					}
				}
			}
			for _, rawDep := range targetRawDeps(n.Target) {
				ref := ParseDependencyRef(rawDep)
				if (!ref.HasTarget && !ref.IsPackagePath()) || (ref.HasTarget && ref.Package == "") {
					continue
				}
				depPkg := canonicalizeBuildPkgRef(g.PkgMeta, n.PkgName, ref.Package)
				if depPkg != "" && depPkg != n.PkgName {
					if _, ok := g.PkgMeta[depPkg]; ok {
						appendUnique(&next.pkgs, seenPkgs, depPkg)
					}
				}
			}
		}
	}

	var layers [][]string
	var cur levelState
	addFromNode(node, &cur)

	for len(cur.targets) > 0 || len(cur.pkgs) > 0 {
		layers = append(layers, append([]string(nil), cur.pkgs...))
		var next levelState
		for _, tName := range cur.targets {
			if depNode, err := g.GetNode(tName); err == nil {
				addFromNode(depNode, &next)
			}
		}
		for _, pkgName := range cur.pkgs {
			if g.PkgMeta != nil {
				for _, depPkg := range g.PkgMeta[pkgName].Deps {
					if depPkg != "" {
						appendUnique(&next.pkgs, seenPkgs, depPkg)
					}
				}
			}
		}
		cur = next
	}
	return layers
}

func selectObjectLinkInputs(compiledObjs, objectInputs []string) ([]string, error) {
	out := appendUniqueStrings(compiledObjs, objectInputs...)
	if len(out) == 0 {
		return nil, fmt.Errorf("object target requires at least one source file or object input")
	}
	return out, nil
}

func selectStaticArchiveInputs(compiledObjs, objectInputs, depArtifacts []string) []string {
	out := make([]string, 0, len(compiledObjs)+len(objectInputs)+len(depArtifacts))
	seen := make(map[string]bool, len(compiledObjs)+len(objectInputs)+len(depArtifacts))
	for _, p := range compiledObjs {
		if p != "" {
			appendUnique(&out, seen, p)
		}
	}
	for _, p := range depArtifacts {
		if p != "" && !isLibraryArtifact(p) {
			appendUnique(&out, seen, p)
		}
	}
	for _, p := range objectInputs {
		if p != "" {
			appendUnique(&out, seen, p)
		}
	}
	return out
}
