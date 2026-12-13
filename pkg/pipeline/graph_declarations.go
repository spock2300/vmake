package pipeline

import (
	"fmt"
	"maps"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type declarationSet struct {
	facts         GraphFacts
	targets       map[string]map[string]*api.Target
	audit         []GraphIssue
	inspection    *Inspection
	activeClosure build.TargetClosure
	testClosure   build.TargetClosure
}

func newDeclarationSet(ctx *RuntimeContext, graph *UnifiedGraph, in *Inspection, audit bool) *declarationSet {
	facts := graph.Facts()
	d := &declarationSet{
		facts:      facts,
		targets:    maps.Clone(graph.declaredTargets),
		inspection: in,
	}
	if graph.buildGraph != nil {
		d.activeClosure = graph.buildGraph.ActiveClosure(build.ClosureOptions{IncludeTests: false})
		d.testClosure = graph.buildGraph.ActiveClosure(build.ClosureOptions{IncludeTests: true})
	}
	if audit && len(facts.Issues) == 0 && len(graph.declaredTargets) > 0 && graph.buildGraph != nil {
		rootDir := ctx.WorkDir
		if ctx.Paths != nil && ctx.Paths.ProjectDir != "" {
			rootDir = ctx.Paths.ProjectDir
		}
		for _, v := range auditBoundaries(ctx, in, graph, rootDir) {
			d.audit = append(d.audit, GraphIssue{
				Severity: "error",
				Kind:     v.Kind,
				Package:  v.Package,
				Target:   v.Target,
				Message:  v.Message,
			})
		}
	}
	return d
}

func (d *declarationSet) snapshot() GraphFacts {
	facts := d.facts
	facts.Packages = append([]string(nil), facts.Packages...)
	facts.Roots = append([]string(nil), facts.Roots...)
	facts.Targets = append([]string(nil), facts.Targets...)
	facts.PackageEdges = append([]PackageEdge(nil), facts.PackageEdges...)
	facts.TargetEdges = append([]TargetEdge(nil), facts.TargetEdges...)
	facts.Issues = append([]GraphIssue(nil), facts.Issues...)
	facts.Needed = facts.Needed.Clone()
	facts.PackageDeps = make(map[string][]string, len(d.facts.PackageDeps))
	for k, v := range d.facts.PackageDeps {
		facts.PackageDeps[k] = append([]string(nil), v...)
	}
	facts.TargetDeps = make(map[string][]string, len(d.facts.TargetDeps))
	for k, v := range d.facts.TargetDeps {
		facts.TargetDeps[k] = append([]string(nil), v...)
	}
	return facts
}

func auditBoundaries(ctx *RuntimeContext, in *Inspection, graph *UnifiedGraph, rootDir string) []build.BoundaryViolation {
	return build.CheckExistingBuildBoundaries(graph.buildGraph, auditPackageSpecs(ctx, in.layouts), rootDir)
}

func (d *declarationSet) addIssue(issue GraphIssue) {
	d.facts.Issues = append(d.facts.Issues, issue)
}

func (d *declarationSet) declaredTarget(pkgName, targetName string) *api.Target {
	if targets := d.targets[pkgName]; targets != nil {
		return targets[targetName]
	}
	return nil
}

func (d *declarationSet) hasDeclaredPackage(pkgName string) bool {
	_, ok := d.targets[pkgName]
	return ok
}

func (d *declarationSet) declareProbe(ctx *RuntimeContext, pkgName string) (*api.BuildContext, error) {
	node := ctx.DepGraph.Packages[pkgName]
	dirs := &api.PkgDirs{SourceDir: ExpectedPackageSourceDir(ctx, pkgName, node)}
	var tc *toolchain.Toolchain
	var globalVals map[string]any
	if d.inspection != nil {
		if view, ok := d.inspection.Package(pkgName); ok && !view.Skipped {
			dirs = view.Dirs
			tc = view.Toolchain
		}
		globalVals = d.inspection.GlobalValues
	}
	return DeclareTargets(ctx, pkgName, dirs, tc, globalVals)
}

func (d *declarationSet) probeReason(pkgName string, err error) string {
	return fmt.Sprintf("cannot declare targets for %s: %v", pkgName, err)
}
