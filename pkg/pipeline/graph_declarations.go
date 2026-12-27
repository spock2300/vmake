package pipeline

import (
	"maps"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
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
	return d.facts.clone()
}

func auditBoundaries(ctx *RuntimeContext, in *Inspection, graph *UnifiedGraph, rootDir string) []build.BoundaryViolation {
	specs := auditPackageSpecs(ctx, in.layouts)
	for name, bc := range graph.declaredCtxs {
		spec := specs[name]
		if spec.Layout == nil || !api.BindBuildContextHasExplicitStagingDir(bc) {
			continue
		}
		if dir := bc.StagingDir(); dir != "" {
			spec.Info = spec.Layout.PkgInfo()
			spec.Info.StagingDir = dir
			specs[name] = spec
		}
	}
	return build.CheckExistingBuildBoundaries(graph.buildGraph, specs, rootDir)
}

func (d *declarationSet) declaredTarget(pkgName, targetName string) *api.Target {
	if targets := d.targets[pkgName]; targets != nil {
		return targets[targetName]
	}
	return nil
}
