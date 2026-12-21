package pipeline

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/resolver"
)

// Diagnostic is one finding of the project model.
type Diagnostic struct {
	Severity string
	Code     string
	Kind     string
	Unit     string
	Message  string
	Fix      string
	Package  string
	From     string
	To       string
	Rule     string
}

const CodeTargetDeclare = "VMAKE_W_TARGET_DECLARE"

// ContainerFacts describes one resolved module container.
type ContainerFacts struct {
	ID           string
	Kind         string
	Repo         string
	Version      string
	Commit       string
	URL          string
	Dir          string
	Linked       bool
	LinkPath     string
	ScriptModule string
	Usages       []string
}

// PackageFacts is the per-package identity and source state of the model.
type PackageFacts struct {
	Kind          string
	Container     string
	Repo          string
	Version       string
	NativeVersion string
	Commit        string
	URL           string
	Path          string
	PackageDir    string
	SrcDir        string
	SourcePresent bool
	Linked        bool
	LinkPath      string
	Description   string
	Host          bool
	Deps          []string
}

// TargetFacts is one declared target plus the values the graph computes.
type TargetFacts struct {
	Target            *api.Target
	Output            string
	OutputPath        string
	VersionScriptPath string
	InstallPath       string
	InstallPaths      []string
	Deps              []string
	PrivateDeps       []string
	ObjectInputs      []string
	Active            bool
	CFlags            []string
	CxxFlags          []string
	LdFlags           []string
}

func (in *Inspection) Facts(name string) (PackageFacts, bool) {
	if in == nil {
		return PackageFacts{}, false
	}
	facts, ok := in.packageFacts[name]
	return facts, ok
}

func (in *Inspection) Containers() []ContainerFacts {
	if in == nil {
		return nil
	}
	return append([]ContainerFacts(nil), in.containers...)
}

func (in *Inspection) Diagnostics() []Diagnostic {
	if in == nil {
		return nil
	}
	return append([]Diagnostic(nil), in.diagnostics...)
}

func (in *Inspection) VisibilityViolations() []VisibilityViolation {
	if in == nil {
		return nil
	}
	return append([]VisibilityViolation(nil), in.visibilityViolations...)
}

func (in *Inspection) evaluateVisibility(ctx *RuntimeContext, unitName string, includeTargets bool) {
	if in == nil || ctx == nil {
		return
	}
	var targets map[string]map[string]*api.Target
	if includeTargets && in.declarations != nil {
		targets = in.declarations.targets
	}
	violations := evaluateUnitVisibility(ctx, unitName, in.needed, targets, includeTargets)
	in.visibilityViolations = violations
	for _, v := range violations {
		in.diagnostics = append(in.diagnostics, v.Diagnostic())
	}
}

func (in *Inspection) GraphError() error {
	if in == nil {
		return nil
	}
	return in.graphErr
}

func (in *Inspection) GraphFacts() GraphFacts {
	if in == nil || in.declarations == nil {
		return GraphFacts{}
	}
	return in.declarations.snapshot()
}

func (in *Inspection) GraphRoots() []string {
	if in == nil || in.declarations == nil {
		return nil
	}
	return append([]string(nil), in.declarations.facts.Roots...)
}

func (in *Inspection) GraphEdges() []PackageEdge {
	if in == nil || in.declarations == nil {
		return nil
	}
	return append([]PackageEdge(nil), in.declarations.facts.PackageEdges...)
}

func (in *Inspection) PackageDeps(name string) []string {
	if in == nil || in.declarations == nil {
		return nil
	}
	if deps, ok := in.declarations.facts.PackageDeps[name]; ok {
		return append([]string(nil), deps...)
	}
	return nil
}

// Issues reports the declaration conclusions, including the ones the why probe
// produced after the graph was frozen.
func (in *Inspection) Issues() []GraphIssue {
	if in == nil || in.declarations == nil {
		return nil
	}
	return append([]GraphIssue(nil), in.declarations.facts.Issues...)
}

// AuditIssues reports the build-boundary audit if requested by deps check.
func (in *Inspection) AuditIssues() []GraphIssue {
	if in == nil || in.declarations == nil {
		return nil
	}
	return append([]GraphIssue(nil), in.declarations.audit...)
}

// Why answers a package, container or target query from the declaration set.
func (in *Inspection) Why(ctx *RuntimeContext, query string, allPaths bool) *WhyResult {
	if in == nil || in.declarations == nil {
		return &WhyResult{Query: query, Reason: "no declared graph is available for this package set"}
	}
	return whyQuery(ctx, in.declarations, query, allPaths)
}

func (in *Inspection) Targets(name string) []TargetFacts {
	if in == nil {
		return nil
	}
	return append([]TargetFacts(nil), in.packageTargets[name]...)
}

func (in *Inspection) Installs(name string) []api.InstallItem {
	if in == nil {
		return nil
	}
	return append([]api.InstallItem(nil), in.packageInstalls[name]...)
}

// AttachGraph records the graph the command layer built, so the model can
// report its facts, targets and diagnostics.
func (in *Inspection) AttachGraph(ctx *RuntimeContext, graph *UnifiedGraph, err error, auditBoundaries bool) error {
	if in == nil {
		return nil
	}
	in.graphErr = err
	if err != nil || graph == nil {
		return nil
	}
	in.declarations = newDeclarationSet(ctx, graph, in, auditBoundaries)
	facts := in.declarations.facts
	for _, issue := range facts.Issues {
		if issue.Kind == build.IssueKindTargetDeclare && facts.Needed.Has(issue.Package) {
			in.diagnostics = append(in.diagnostics, graphDiagnostic(issue))
		}
	}
	in.packageTargets = make(map[string][]TargetFacts)
	in.packageInstalls = make(map[string][]api.InstallItem)
	for _, name := range in.Packages() {
		view, ok := in.Package(name)
		if !ok || !view.Needed || !in.sourcePresent(ctx, name) {
			continue
		}
		buildCtx, ok := graph.BuildContext(name)
		if !ok {
			continue
		}
		facts, factsErr := targetFactsOf(ctx, name, view, buildCtx, in.declarations.activeClosure)
		if factsErr != nil {
			return factsErr
		}
		in.packageTargets[name] = facts
		in.packageInstalls[name] = append([]api.InstallItem(nil), buildCtx.GetInstallItems()...)
	}
	return nil
}

func (in *Inspection) applyActiveClosures(activeClosure, testClosure build.TargetClosure) {
	if in == nil {
		return
	}
	if in.declarations != nil {
		in.declarations.activeClosure = activeClosure
		in.declarations.testClosure = testClosure
	}
	for pkgName, list := range in.packageTargets {
		for i := range list {
			list[i].Active = activeClosure.Has(pkgName + ":" + list[i].Target.Name())
		}
		in.packageTargets[pkgName] = list
	}
}

func (in *Inspection) sourcePresent(ctx *RuntimeContext, name string) bool {
	if facts, ok := in.packageFacts[name]; ok {
		return facts.SourcePresent
	}
	if ctx == nil || ctx.DepGraph == nil {
		return false
	}
	node := ctx.DepGraph.Packages[name]
	if node == nil {
		return false
	}
	return IsPackageSourcePresent(ctx, name, node)
}

func targetFactsOf(ctx *RuntimeContext, name string, view PackageView, buildCtx *api.BuildContext, activeClosure build.TargetClosure) ([]TargetFacts, error) {
	registered := buildCtx.GetTargets()
	if len(registered) == 0 {
		return nil, nil
	}
	var node *resolver.PackageNode
	if ctx != nil && ctx.DepGraph != nil {
		node = ctx.DepGraph.Packages[name]
	}
	targetOS := ""
	if buildCtx != nil {
		targetOS = buildCtx.TargetOS()
	}
	if targetOS == "" {
		targetOS = view.Platform.OSOrHost()
	}
	defaults := api.DefaultFlags{}
	if view.Toolchain != nil {
		defaults = api.DefaultBuildFlags(view.Toolchain.Name, targetOS)
	}
	pkgInfo := view.PkgInfo()
	out := make([]TargetFacts, 0, len(registered))
	for _, target := range registered {
		placement, placeErr := build.PlacementFor(target, pkgInfo, targetOS)
		if placeErr != nil {
			return nil, fmt.Errorf("package %s: %w", name, placeErr)
		}
		active := target.IsDefault() && !target.IsTest()
		if activeClosure.Active != nil {
			active = activeClosure.Has(name + ":" + target.Name())
		}
		facts := TargetFacts{
			Target:       target,
			OutputPath:   placement.OutputPath,
			Deps:         targetDepsOf(ctx, name, target, node),
			PrivateDeps:  targetRefListOf(ctx, name, target.PrivateDeps()),
			ObjectInputs: targetRefListOf(ctx, name, target.ObjectInputs()),
			Active:       active,
			CFlags:       declaredFlags(target.CFlags(), defaults.CFlags),
			CxxFlags:     declaredFlags(target.CxxFlags(), defaults.CxxFlags),
			LdFlags:      declaredFlags(target.LdFlags(), defaults.LdFlags),
			InstallPath:  installPathOf(placement),
			InstallPaths: installPathsOf(placement),
		}
		if vs := target.VersionScript(); vs != "" {
			if !strings.HasPrefix(filepath.ToSlash(vs), api.BindBuildDirToken()) || pkgInfo.BuildDir != "" || pkgInfo.BuildKey != "" {
				facts.VersionScriptPath = pkgInfo.ResolvePath(vs)
			}
		}
		if target.Kind() != api.TargetVoid {
			facts.Output = api.TargetFilename(target.Kind(), target.Name(), targetOS)
		}
		out = append(out, facts)
	}
	slices.SortFunc(out, func(a, b TargetFacts) int {
		return cmp.Compare(a.Target.Name(), b.Target.Name())
	})
	return out, nil
}

func canonicalDepRef(ctx *RuntimeContext, fromPkg, raw string) string {
	ref := build.ParseDependencyRef(raw)
	if ref.HasTarget {
		if ref.Package == "" {
			return ":" + ref.Target
		}
		pkg := canonicalPkgRef(ctx, fromPkg, ref.Package)
		return pkg + ":" + ref.Target
	}
	if ref.IsPackagePath() {
		return canonicalPkgRef(ctx, fromPkg, ref.Package)
	}
	return raw
}

func targetRefListOf(ctx *RuntimeContext, fromPkg string, raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, len(raw))
	for i, dep := range raw {
		out[i] = canonicalDepRef(ctx, fromPkg, dep)
	}
	return out
}

func targetDepsOf(ctx *RuntimeContext, fromPkg string, target *api.Target, node *resolver.PackageNode) []string {
	deps := targetRefListOf(ctx, fromPkg, target.Deps())
	if deps == nil {
		deps = []string{}
	}
	pkgDeps := ctx.packageDeps(fromPkg)
	if !target.UsesRequires() || node == nil || len(pkgDeps) == 0 {
		return deps
	}
	combined := make([]string, 0, len(pkgDeps)+len(deps))
	for _, depPkg := range pkgDeps {
		combined = append(combined, depPkg+":*")
	}
	return dedupeStrings(append(combined, deps...))
}

func declaredFlags(flags, seeded []string) []string {
	if len(seeded) > 0 && len(flags) >= len(seeded) && slices.Equal(flags[:len(seeded)], seeded) {
		flags = flags[len(seeded):]
	}
	return append([]string{}, flags...)
}

func installPathOf(placement build.ArtifactPlacement) string {
	if placement.InstallName == "" || placement.NoInstall || placement.IsTest ||
		placement.Kind == api.TargetVoid || placement.Kind == api.TargetObject {
		return ""
	}
	return placement.RelInstallPath()
}

func installPathsOf(placement build.ArtifactPlacement) []string {
	if placement.NoInstall || placement.IsTest || placement.Kind != api.TargetVoid {
		return nil
	}
	var raw []string
	for _, outFile := range slices.Concat(placement.VoidOutputs, placement.PostLinkOutputs) {
		base := filepath.Base(outFile)
		if base == "" || base == "." || base == string(filepath.Separator) {
			continue
		}
		raw = append(raw, filepath.ToSlash(filepath.Join(placement.InstallDirPath("."), base)))
	}
	if len(raw) == 0 {
		return nil
	}
	slices.Sort(raw)
	return slices.Compact(raw)
}

func graphDiagnostic(issue GraphIssue) Diagnostic {
	return Diagnostic{
		Severity: "warning",
		Code:     CodeTargetDeclare,
		Kind:     issue.Kind,
		Message:  issue.Message,
		Fix:      "Fix the package OnBuild callback, then rerun vmake inspect.",
		Package:  issue.Package,
	}
}

func containerUsages(graph *resolver.Graph, needed NeededSet) map[string][]string {
	if graph == nil {
		return nil
	}
	pkgUsed := make(map[string]bool)
	scriptUsed := make(map[string]bool)
	for name, node := range graph.Packages {
		if node == nil {
			continue
		}
		if needed != nil && !needed.Has(name) {
			continue
		}
		if node.Container != "" {
			pkgUsed[node.Container] = true
		}
		for _, cID := range node.ScriptContainers {
			if cID != "" {
				scriptUsed[cID] = true
			}
		}
	}
	out := make(map[string][]string, len(graph.Containers))
	for id := range graph.Containers {
		var u []string
		if pkgUsed[id] {
			u = append(u, "packages")
		}
		if scriptUsed[id] {
			u = append(u, "scripts")
		}
		if len(u) > 0 {
			out[id] = u
		}
	}
	return out
}

func collectContainerFacts(ctx *RuntimeContext, needed NeededSet) []ContainerFacts {
	if ctx == nil || ctx.DepGraph == nil || len(ctx.DepGraph.Containers) == 0 {
		return nil
	}
	usages := containerUsages(ctx.DepGraph, needed)
	ids := slices.Sorted(maps.Keys(ctx.DepGraph.Containers))
	out := make([]ContainerFacts, 0, len(ids))
	for _, id := range ids {
		c := ctx.DepGraph.Containers[id]
		if c == nil {
			continue
		}
		scriptMod := ""
		if c.Manifest != nil && c.Manifest.Script != nil {
			scriptMod = strings.TrimSpace(c.Manifest.Script.Module)
		}
		cf := ContainerFacts{
			ID:           c.ID,
			Kind:         c.Kind.String(),
			Repo:         c.Repo,
			Version:      c.Version,
			Commit:       c.Commit,
			URL:          repo.RedactURL(c.URL),
			Dir:          c.Dir,
			ScriptModule: scriptMod,
			Usages:       usages[id],
		}
		if c.IsLinked() {
			cf.Linked = true
			cf.LinkPath = c.Link.Path
			cf.Commit = c.Link.Commit
			cf.Version = resolver.LocalLinkVersion
		}
		out = append(out, cf)
	}
	return out
}

func nativeSelected(ctx *RuntimeContext, node *resolver.PackageNode) string {
	if node == nil || !node.IsNative() || ctx == nil || ctx.DepGraph == nil {
		return ""
	}
	if c := ctx.DepGraph.Containers[node.Container]; c != nil {
		return c.Version
	}
	return ""
}

func applyLinkFacts(facts *PackageFacts, link *buildscript.SourceLink) {
	facts.Linked = true
	facts.LinkPath = link.Path
	facts.Commit = link.Commit
	facts.Version = resolver.LocalLinkVersion
}

func applyOwnGitMetadata(ctx *RuntimeContext, name string, node *resolver.PackageNode, facts *PackageFacts, overwriteEmptyCommit bool) {
	if node.Pkg != nil {
		if urls := node.Pkg.GitURLs(); len(urls) > 0 {
			facts.URL = repo.RedactURL(urls[0])
		}
	}
	if isLocalSourceLink(node) {
		applyLinkFacts(facts, node.Source.Link)
		return
	}
	query := resolver.LockQuery{Pins: ctx.Pins, Lock: ctx.Lock, Section: resolver.LockSectionSource}
	decision := query.Decide(name, "", "")
	facts.Version = decision.Version
	if overwriteEmptyCommit || decision.Commit != "" {
		facts.Commit = decision.Commit
	}
}

func remoteMetadata(ctx *RuntimeContext, name string, node *resolver.PackageNode, facts *PackageFacts) {
	facts.Repo = node.Source.Repo
	facts.Commit = node.Source.Commit
	facts.URL = repo.RedactURL(node.Source.URL)

	if node.IsNative() {
		c := ctx.DepGraph.Containers[node.Container]
		if c != nil && facts.URL == "" {
			facts.URL = repo.RedactURL(c.URL)
		}
		if node.HasOwnGit() {
			applyOwnGitMetadata(ctx, name, node, facts, false)
			return
		}
		if node.Source.Link != nil {
			applyLinkFacts(facts, node.Source.Link)
			return
		}
		cVer, cCommit := "", ""
		if c != nil {
			cVer, cCommit = c.Version, c.Commit
		}
		query := resolver.LockQuery{Pins: ctx.Pins, Lock: ctx.Lock, Section: resolver.LockSectionContainer}
		decision := query.Decide(node.Container, cVer, cCommit)
		facts.Version = decision.Version
		if facts.Commit == "" {
			facts.Commit = decision.Commit
		}
		return
	}

	applyOwnGitMetadata(ctx, name, node, facts, false)
}

func sourceReference(ctx *RuntimeContext, name string, node *resolver.PackageNode, facts PackageFacts) (string, string) {
	url, version := facts.URL, facts.Version
	if node.Pkg == nil {
		return url, version
	}
	if urls := node.Pkg.GitURLs(); url == "" && len(urls) > 0 {
		url = urls[0]
	}
	if version != "" {
		return url, version
	}
	if node.IsLocal() || len(node.Constraints) > 0 {
		if selected, err := node.Pkg.SelectVersionMulti(node.Constraints); err == nil {
			version = selected
		}
		return url, version
	}
	if selected, err := node.Pkg.SelectVersion(""); err == nil {
		version = selected
	}
	return url, version
}

func sourceMissingMessage(name, url, version string) string {
	url = repo.RedactURL(url)
	message := fmt.Sprintf("package %s source is not materialized; the next build will fetch", name)
	switch {
	case url != "" && version != "":
		return fmt.Sprintf("%s %s (version %s)", message, url, version)
	case url != "":
		return message + " " + url
	case version != "":
		return message + " version " + version
	default:
		return message + " it"
	}
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func configFileFor(root, configPath string) string {
	name := filepath.Base(configPath)
	if rel, err := filepath.Rel(root, configPath); err == nil {
		name = filepath.ToSlash(rel)
	}
	return name
}

func dedupeStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
