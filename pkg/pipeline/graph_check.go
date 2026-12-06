package pipeline

import (
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
)

func CheckProjectDeps(ctx *RuntimeContext, inspection *Inspection) (*DepsCheckReport, error) {
	if ctx != nil && ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit {
		return checkMultiUnitProjectDeps(ctx)
	}
	var err error
	if inspection == nil {
		inspection, err = InspectWithOptions(ctx, InspectOptions{FilterDeps: true})
		if err != nil {
			return nil, err
		}
	}
	g, err := BuildUnifiedGraph(ctx, inspection, GraphOptions{DeclareTargets: true})
	if err != nil {
		return nil, err
	}

	report := &DepsCheckReport{
		Roots:            g.Roots,
		PackageCount:     len(g.Packages),
		TargetCount:      len(g.Targets),
		PackageEdgeCount: len(g.PackageEdges),
		TargetEdgeCount:  len(g.TargetEdges),
		Issues:           append([]GraphIssue{}, g.Issues...),
	}

	if len(report.Issues) == 0 && len(g.declaredTargets) > 0 && g.buildGraph != nil {
		packages := make(map[string]*api.Package, len(ctx.DepGraph.Packages))
		for name, node := range ctx.DepGraph.Packages {
			if node != nil && node.Pkg != nil {
				packages[name] = node.Pkg
			}
		}
		rootDir := ctx.WorkDir
		if ctx.Paths != nil && ctx.Paths.ProjectDir != "" {
			rootDir = ctx.Paths.ProjectDir
		}
		for _, v := range build.CheckExistingBuildBoundaries(g.buildGraph, inspection.layouts, packages, workspacePackageDirs(ctx), rootDir) {
			report.Issues = append(report.Issues, GraphIssue{
				Severity: "error",
				Kind:     v.Kind,
				Package:  v.Package,
				Target:   v.Target,
				Message:  v.Message,
			})
		}
	}

	return report, nil
}

func checkMultiUnitProjectDeps(ctx *RuntimeContext) (*DepsCheckReport, error) {
	mu, err := InspectMultiUnit(ctx, nil, nil, InspectOptions{FilterDeps: true, Facts: true}, true)
	if err != nil {
		return nil, err
	}
	report := &DepsCheckReport{}
	rootSeen := make(map[string]bool)
	for _, u := range mu.Units {
		for _, r := range u.Roots {
			if !rootSeen[r] {
				rootSeen[r] = true
				report.Roots = append(report.Roots, r)
			}
		}
		// Audit only needed packages for each unit (matching single-unit CheckProjectDeps).
		g, gErr := BuildUnifiedGraph(u.Ctx, u.Inspection, GraphOptions{
			IncludeAll:     false,
			DeclareTargets: true,
		})
		if g != nil {
			report.PackageCount += len(g.Packages)
			report.TargetCount += len(g.Targets)
			report.PackageEdgeCount += len(g.PackageEdges)
			report.TargetEdgeCount += len(g.TargetEdges)
			for _, iss := range g.Issues {
				iss.Message = "[" + u.Name + "] " + iss.Message
				report.Issues = append(report.Issues, iss)
			}
		}
		if gErr != nil {
			report.Issues = append(report.Issues, GraphIssue{
				Severity: "error",
				Kind:     "graph",
				Message:  "[" + u.Name + "] " + gErr.Error(),
			})
		}
	}
	// Run full multi-unit static validation (dead shared keys, cycles, visibility, host directionality, shared source conflicts).
	strictIssues, err := ValidateConfigStrict(ctx)
	if err != nil {
		return nil, err
	}
	for _, msg := range strictIssues {
		report.Issues = append(report.Issues, GraphIssue{
			Severity: "error",
			Kind:     "multi-unit",
			Message:  msg,
		})
	}
	return report, nil
}

