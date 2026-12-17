package pipeline

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
)

func whyQuery(ctx *RuntimeContext, d *declarationSet, query string, allPaths bool) *WhyResult {
	if strings.Contains(query, ":") {
		return d.whyTarget(ctx, query, allPaths)
	}
	if ctx != nil && ctx.DepGraph != nil && ctx.DepGraph.Packages[query] == nil {
		if c := ctx.DepGraph.Containers[query]; c != nil && !c.IsLocal() {
			return whyContainer(ctx, d.facts, query, allPaths)
		}
	}
	return whyPackage(ctx, d.facts, query, allPaths)
}

func whyContainer(ctx *RuntimeContext, g GraphFacts, containerID string, allPaths bool) *WhyResult {
	res := &WhyResult{
		Query: containerID,
		Kind:  "container",
	}
	if ctx == nil || ctx.DepGraph == nil {
		res.Reason = fmt.Sprintf("container %q not found in workspace", containerID)
		return res
	}
	c := ctx.DepGraph.Containers[containerID]
	if c == nil || c.IsLocal() {
		res.Reason = fmt.Sprintf("container %q not found in workspace", containerID)
		return res
	}
	res.Exists = true
	neededContainers := NeededContainers(ctx.DepGraph, g.Needed)
	if !neededContainers[containerID] {
		res.Reason = fmt.Sprintf("container %q is resolved in workspace but not needed by active root(s): %s", containerID, strings.Join(g.Roots, ", "))
		return res
	}
	res.Needed = true

	// Build a combined adjacency graph from active packages and container script.imports edges.
	adj := make(map[string][]string, len(g.PackageDeps)+len(ctx.DepGraph.Containers))
	viaLookup := make(map[[2]string][]string, len(g.PackageEdges))
	addEdge := func(from, to, via string) {
		if from == "" || to == "" || from == to {
			return
		}
		if !slices.Contains(adj[from], to) {
			adj[from] = append(adj[from], to)
		}
		if via != "" {
			key := [2]string{from, to}
			if !slices.Contains(viaLookup[key], via) {
				viaLookup[key] = append(viaLookup[key], via)
			}
		}
	}

	for _, pe := range g.PackageEdges {
		if !g.Needed[pe.From] || !g.Needed[pe.To] {
			continue
		}
		if !slices.Contains(adj[pe.From], pe.To) {
			adj[pe.From] = append(adj[pe.From], pe.To)
		}
		key := [2]string{pe.From, pe.To}
		for _, v := range pe.Via {
			if !slices.Contains(viaLookup[key], v) {
				viaLookup[key] = append(viaLookup[key], v)
			}
		}
	}

	// Add package -> container edges for packages belonging to the target container
	// and for direct script.imports from a package's container.
	pkgNames := make([]string, 0, len(ctx.DepGraph.Packages))
	for name := range ctx.DepGraph.Packages {
		if g.Needed[name] {
			pkgNames = append(pkgNames, name)
		}
	}
	sort.Strings(pkgNames)
	for _, name := range pkgNames {
		node := ctx.DepGraph.Packages[name]
		if node == nil {
			continue
		}
		if node.Container == containerID {
			addEdge(name, containerID, fmt.Sprintf("package %s in container %s", name, containerID))
		}
		if len(node.ScriptContainers) == 0 {
			continue
		}
		pkgContainer := ctx.DepGraph.Containers[node.Container]
		directImports := map[string]bool{}
		if pkgContainer != nil && pkgContainer.Manifest != nil {
			for _, imp := range pkgContainer.Manifest.ScriptImports() {
				directImports[imp] = true
			}
		}
		for _, scID := range node.ScriptContainers {
			if directImports[scID] || len(directImports) == 0 {
				addEdge(name, scID, fmt.Sprintf("script.imports (%s -> %s)", name, scID))
			}
		}
	}

	// Add container -> container edges along declared script.imports.
	containerIDs := make([]string, 0, len(ctx.DepGraph.Containers))
	for cid := range ctx.DepGraph.Containers {
		containerIDs = append(containerIDs, cid)
	}
	sort.Strings(containerIDs)
	for _, cid := range containerIDs {
		cn := ctx.DepGraph.Containers[cid]
		if cn == nil || cn.IsLocal() || cn.Manifest == nil {
			continue
		}
		for _, imp := range cn.Manifest.ScriptImports() {
			if ctx.DepGraph.Containers[imp] != nil {
				addEdge(cid, imp, fmt.Sprintf("script.imports (%s -> %s)", cid, imp))
			}
		}
	}

	for k := range adj {
		sort.Strings(adj[k])
	}

	paths := findGraphPaths(g.Roots, containerID, adj, allPaths)
	if len(paths) == 0 {
		// Fallback: link any needed package that directly records containerID in ScriptContainers.
		for _, name := range pkgNames {
			node := ctx.DepGraph.Packages[name]
			if node != nil && slices.Contains(node.ScriptContainers, containerID) {
				addEdge(name, containerID, fmt.Sprintf("script.imports (%s -> %s)", name, containerID))
			}
		}
		for k := range adj {
			sort.Strings(adj[k])
		}
		paths = findGraphPaths(g.Roots, containerID, adj, allPaths)
	}
	if len(paths) == 0 {
		res.Paths = [][]string{{containerID}}
		res.Reason = "needed external container"
		return res
	}
	res.Paths = paths
	for _, p := range paths {
		steps := make([]WhyStep, 0, len(p)-1)
		for i := 0; i+1 < len(p); i++ {
			steps = append(steps, WhyStep{
				From: p[i],
				To:   p[i+1],
				Via:  viaLookup[[2]string{p[i], p[i+1]}],
			})
		}
		res.Steps = append(res.Steps, steps)
	}
	return res
}

func whyPackage(ctx *RuntimeContext, g GraphFacts, targetPkg string, allPaths bool) *WhyResult {
	res := &WhyResult{
		Query: targetPkg,
		Kind:  "package",
	}
	if ctx == nil || ctx.DepGraph == nil || ctx.DepGraph.Packages[targetPkg] == nil {
		res.Reason = fmt.Sprintf("package %q not found in workspace", targetPkg)
		return res
	}
	res.Exists = true
	if !g.Needed[targetPkg] {
		res.Reason = fmt.Sprintf("package %q is resolved in workspace but not reachable from active root(s): %s", targetPkg, strings.Join(g.Roots, ", "))
		return res
	}
	res.Needed = true
	if slices.Contains(g.Roots, targetPkg) {
		res.IsRoot = true
		res.Paths = [][]string{{targetPkg}}
		res.Reason = "root package"
		return res
	}

	viaLookup := make(map[[2]string][]string, len(g.PackageEdges))
	for _, pe := range g.PackageEdges {
		viaLookup[[2]string{pe.From, pe.To}] = pe.Via
	}

	paths := findGraphPaths(g.Roots, targetPkg, g.PackageDeps, allPaths)
	if len(paths) == 0 {
		res.Paths = [][]string{{targetPkg}}
		res.Reason = "needed local package (no incoming dependency edge)"
		return res
	}
	res.Paths = paths
	for _, p := range paths {
		steps := make([]WhyStep, 0, len(p)-1)
		for i := 0; i+1 < len(p); i++ {
			steps = append(steps, WhyStep{
				From: p[i],
				To:   p[i+1],
				Via:  viaLookup[[2]string{p[i], p[i+1]}],
			})
		}
		res.Steps = append(res.Steps, steps)
	}
	return res
}

func (d *declarationSet) whyTarget(ctx *RuntimeContext, targetFull string, allPaths bool) *WhyResult {
	g := d.facts
	res := &WhyResult{
		Query: targetFull,
		Kind:  "target",
	}
	pkgName, targetName, ok := strings.Cut(targetFull, ":")
	if !ok || pkgName == "" || targetName == "" {
		res.Reason = fmt.Sprintf("invalid target reference %q (expected <pkg>:<target>)", targetFull)
		return res
	}
	if ctx == nil || ctx.DepGraph == nil || ctx.DepGraph.Packages[pkgName] == nil {
		res.Reason = fmt.Sprintf("package %q not found in workspace", pkgName)
		return res
	}
	node := ctx.DepGraph.Packages[pkgName]
	present := IsPackageSourcePresent(ctx, pkgName, node)
	if !g.Needed[pkgName] {
		if d.hasDeclaredPackage(pkgName) {
			if d.declaredTarget(pkgName, targetName) == nil {
				res.Reason = fmt.Sprintf("target %q not found in package %q", targetFull, pkgName)
				return res
			}
			res.Exists = true
		} else if present && node.Pkg != nil {
			// The package is reachable in the workspace but not needed, so the
			// graph did not declare it. The inspection does not resolve toolchains
			// for filtered packages, so the probe may run with a nil toolchain; the
			// declared targets are still the ones the package would report.
			buildCtx, declErr := d.declareProbe(ctx, pkgName)
			if declErr != nil {
				message := d.probeReason(pkgName, declErr)
				d.addIssue(GraphIssue{
					Severity: "error",
					Kind:     build.IssueKindTargetDeclare,
					Package:  pkgName,
					Target:   targetFull,
					Message:  message,
				})
				res.Reason = message
				return res
			}
			if buildCtx != nil {
				if _, exists := buildCtx.GetTargets()[targetName]; !exists {
					res.Reason = fmt.Sprintf("target %q not found in package %q", targetFull, pkgName)
					return res
				}
				res.Exists = true
			}
		}
		if !present {
			res.Reason = fmt.Sprintf("package %q is not reachable from active root(s): %s (and source tree is not materialized)", pkgName, strings.Join(g.Roots, ", "))
			return res
		}
		res.Reason = fmt.Sprintf("package %q is not reachable from active root(s): %s", pkgName, strings.Join(g.Roots, ", "))
		return res
	}
	if !present {
		res.Needed = true
		res.Reason = fmt.Sprintf("source tree for needed package %q is not materialized yet; cannot inspect target %q", pkgName, targetFull)
		return res
	}
	if !slices.Contains(g.Targets, targetFull) {
		res.Reason = fmt.Sprintf("target %q not found in package %q", targetFull, pkgName)
		return res
	}
	res.Exists = true

	edgeVia := make(map[[2]string][]string, len(g.TargetEdges))
	for _, e := range g.TargetEdges {
		if len(e.Kinds) > 0 {
			edgeVia[[2]string{e.From, e.To}] = append([]string(nil), e.Kinds...)
		}
	}
	buildSteps := func(paths [][]string) [][]WhyStep {
		out := make([][]WhyStep, 0, len(paths))
		for _, p := range paths {
			steps := make([]WhyStep, 0, len(p)-1)
			for i := 0; i+1 < len(p); i++ {
				steps = append(steps, WhyStep{
					From: p[i],
					To:   p[i+1],
					Via:  edgeVia[[2]string{p[i], p[i+1]}],
				})
			}
			out = append(out, steps)
		}
		return out
	}

	targetOf := func(full string) *api.Target {
		owner, tName, ok := strings.Cut(full, ":")
		if !ok {
			return nil
		}
		return d.declaredTarget(owner, tName)
	}
	isDefaultTarget := func(full string) bool {
		t := targetOf(full)
		return t != nil && t.IsDefault() && !t.IsTest()
	}

	allInDeg := make(map[string]int, len(g.Targets))
	defaultInDeg := make(map[string]int, len(g.Targets))
	for _, e := range g.TargetEdges {
		allInDeg[e.To]++
		if isDefaultTarget(e.From) {
			defaultInDeg[e.To]++
		}
	}

	hasClosure := d.activeClosure.Active != nil
	selectRoots := func(closure build.TargetClosure, match func(string, build.ActivationKind) bool) []string {
		var roots []string
		for _, tFull := range closure.Roots {
			if match(tFull, closure.Activation[tFull]) {
				roots = append(roots, tFull)
			}
		}
		sort.Strings(roots)
		return roots
	}
	tryPaths := func(roots []string, reason string) bool {
		paths := findGraphPaths(roots, targetFull, g.TargetDeps, allPaths)
		if len(paths) == 0 {
			return false
		}
		res.Paths = paths
		res.Steps = buildSteps(paths)
		if reason != "" {
			res.Reason = reason
		}
		return true
	}

	if hasClosure && !d.activeClosure.Has(targetFull) {
		if d.testClosure.Has(targetFull) {
			res.Needed = true
			testStarts := selectRoots(d.testClosure, func(_ string, kind build.ActivationKind) bool {
				return kind == build.ActivationTestRoot
			})
			if slices.Contains(testStarts, targetFull) && allInDeg[targetFull] == 0 {
				res.Paths = [][]string{{targetFull}}
				res.Reason = "test target (built by 'vmake test' or 'vmake build --tests')"
				return res
			}
			if tryPaths(testStarts, "reachable from test target (built by 'vmake test' or 'vmake build --tests')") {
				return res
			}
			cuTestStarts := selectRoots(d.testClosure, func(tFull string, kind build.ActivationKind) bool {
				return kind == build.ActivationCrossUnit && !d.activeClosure.Has(tFull)
			})
			if slices.Contains(cuTestStarts, targetFull) {
				res.Paths = [][]string{{targetFull}}
				res.Reason = "on-demand target activated by cross-unit test reference (built by 'vmake test' or 'vmake build --tests')"
				return res
			}
			if tryPaths(cuTestStarts, "reachable from cross-unit test reference (built by 'vmake test' or 'vmake build --tests')") {
				return res
			}
			res.Paths = [][]string{{targetFull}}
			res.Reason = "test target (built by 'vmake test' or 'vmake build --tests')"
			return res
		}
		if t := targetOf(targetFull); t != nil && !t.IsDefault() {
			res.Reason = fmt.Sprintf("on-demand target %q (SetDefault(false)) is not referenced by any active target", targetFull)
			return res
		}
		res.Reason = "declared target in needed package (not referenced by any active target)"
		return res
	}

	res.Needed = true

	rootSet := make(map[string]bool, len(g.Roots))
	for _, r := range g.Roots {
		rootSet[r] = true
	}

	var startTargets []string
	for _, tFull := range g.Targets {
		owner, _, _ := strings.Cut(tFull, ":")
		if rootSet[owner] && isDefaultTarget(tFull) && defaultInDeg[tFull] == 0 {
			startTargets = append(startTargets, tFull)
		}
	}
	if len(startTargets) == 0 {
		for _, tFull := range g.Targets {
			owner, _, _ := strings.Cut(tFull, ":")
			if g.Needed[owner] && isDefaultTarget(tFull) && defaultInDeg[tFull] == 0 {
				startTargets = append(startTargets, tFull)
			}
		}
	}
	if len(startTargets) == 0 {
		for _, tFull := range g.Targets {
			owner, _, _ := strings.Cut(tFull, ":")
			if rootSet[owner] && isDefaultTarget(tFull) {
				startTargets = append(startTargets, tFull)
			}
		}
	}
	if len(startTargets) == 0 && !hasClosure {
		for _, tFull := range g.Targets {
			owner, _, _ := strings.Cut(tFull, ":")
			if (rootSet[owner] || g.Needed[owner]) && allInDeg[tFull] == 0 {
				startTargets = append(startTargets, tFull)
			}
		}
	}
	if len(startTargets) == 0 && !hasClosure {
		for _, tFull := range g.Targets {
			owner, _, _ := strings.Cut(tFull, ":")
			if rootSet[owner] || g.Needed[owner] {
				startTargets = append(startTargets, tFull)
			}
		}
	}
	sort.Strings(startTargets)

	if slices.Contains(startTargets, targetFull) {
		res.IsRoot = true
		res.Paths = [][]string{{targetFull}}
		res.Reason = "root target"
		return res
	}

	if tryPaths(startTargets, "") {
		return res
	}
	if hasClosure {
		crossUnitStarts := selectRoots(d.activeClosure, func(_ string, kind build.ActivationKind) bool {
			return kind == build.ActivationCrossUnit
		})
		if slices.Contains(crossUnitStarts, targetFull) {
			res.Paths = [][]string{{targetFull}}
			res.Reason = "on-demand target activated by cross-unit reference"
			return res
		}
		if tryPaths(crossUnitStarts, "") {
			return res
		}
		if rootPaths := findGraphPaths(d.activeClosure.Roots, targetFull, g.TargetDeps, allPaths); len(rootPaths) > 0 {
			if len(rootPaths) == 1 && len(rootPaths[0]) == 1 {
				res.IsRoot = true
				res.Paths = rootPaths
				res.Reason = "root target"
				return res
			}
			res.Paths = rootPaths
			res.Steps = buildSteps(rootPaths)
			return res
		}
	}
	res.Paths = [][]string{{targetFull}}
	res.Reason = "declared target in needed package (not referenced by root target)"
	return res
}

func findGraphPaths(roots []string, goal string, adj map[string][]string, allPaths bool) [][]string {
	if !allPaths {
		type item struct {
			node string
			path []string
		}
		visited := make(map[string]bool)
		var queue []item
		for _, r := range roots {
			if r == goal {
				return [][]string{{goal}}
			}
			visited[r] = true
			queue = append(queue, item{node: r, path: []string{r}})
		}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, next := range adj[cur.node] {
				nextPath := append(append([]string(nil), cur.path...), next)
				if next == goal {
					return [][]string{nextPath}
				}
				if !visited[next] {
					visited[next] = true
					queue = append(queue, item{node: next, path: nextPath})
				}
			}
		}
		return nil
	}

	const maxPaths = 16
	var results [][]string
	onStack := make(map[string]bool)
	var dfs func(u string, path []string)
	dfs = func(u string, path []string) {
		if len(results) >= maxPaths {
			return
		}
		if u == goal {
			results = append(results, append([]string(nil), path...))
			return
		}
		onStack[u] = true
		for _, v := range adj[u] {
			if !onStack[v] {
				dfs(v, append(path, v))
				if len(results) >= maxPaths {
					break
				}
			}
		}
		onStack[u] = false
	}
	for _, r := range roots {
		dfs(r, []string{r})
		if len(results) >= maxPaths {
			break
		}
	}
	return results
}
