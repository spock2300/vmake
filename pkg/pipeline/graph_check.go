package pipeline

import (
	"github.com/spock2300/vmake/pkg/build"
)

func CheckProjectDeps(ctx *RuntimeContext, proj *ProjectInspection) (*DepsCheckReport, error) {
	if proj == nil {
		var err error
		proj, err = InspectProject(ctx, ProjectInspectOptions{
			Inspect:        InspectOptions{FilterDeps: true, Facts: true},
			IncludeTargets: true,
			IncludeGraph:   true,
		})
		if err != nil {
			return nil, err
		}
	}

	report := &DepsCheckReport{}
	rootSeen := make(map[string]bool)
	for _, u := range proj.Units {
		g, gErr := u.Graph, u.GraphErr
		if g != nil {
			for _, r := range g.Roots {
				if !rootSeen[r] {
					rootSeen[r] = true
					report.Roots = append(report.Roots, r)
				}
			}
			report.PackageCount += len(g.Packages)
			report.TargetCount += len(g.Targets)
			report.PackageEdgeCount += len(g.PackageEdges)
			report.TargetEdgeCount += len(g.TargetEdges)
			for _, iss := range g.Issues {
				if proj.MultiUnit {
					iss.Message = "[" + u.Name + "] " + iss.Message
				}
				report.Issues = append(report.Issues, iss)
			}
			if len(g.Issues) == 0 && len(g.declaredTargets) > 0 && g.buildGraph != nil {
				unitCtx := u.Ctx
				if unitCtx == nil {
					unitCtx = ctx
				}
				rootDir := unitCtx.WorkDir
				if unitCtx.Paths != nil && unitCtx.Paths.ProjectDir != "" {
					rootDir = unitCtx.Paths.ProjectDir
				}
				specs := auditPackageSpecs(unitCtx, u.Inspection.layouts)
				for _, v := range build.CheckExistingBuildBoundaries(g.buildGraph, specs, rootDir) {
					msg := v.Message
					if proj.MultiUnit {
						msg = "[" + u.Name + "] " + msg
					}
					report.Issues = append(report.Issues, GraphIssue{
						Severity: "error",
						Kind:     v.Kind,
						Package:  v.Package,
						Target:   v.Target,
						Message:  msg,
					})
				}
			}
		} else if len(u.Roots) > 0 {
			for _, r := range u.Roots {
				if !rootSeen[r] {
					rootSeen[r] = true
					report.Roots = append(report.Roots, r)
				}
			}
		}
		if gErr != nil {
			msg := gErr.Error()
			if proj.MultiUnit {
				msg = "[" + u.Name + "] " + msg
			}
			report.Issues = append(report.Issues, GraphIssue{
				Severity: "error",
				Kind:     "graph",
				Message:  msg,
			})
		}
	}

	if proj.MultiUnit && proj.plan != nil {
		for _, msg := range validateMultiUnitPlanStrict(proj.plan, proj.declarator) {
			report.Issues = append(report.Issues, GraphIssue{
				Severity: "error",
				Kind:     "multi-unit",
				Message:  msg,
			})
		}
	}

	return report, nil
}

func auditPackageSpecs(ctx *RuntimeContext, layouts map[string]*build.PackageLayout) map[string]build.PackageSpec {
	wsDirs := workspacePackageDirs(ctx)
	specs := make(map[string]build.PackageSpec, len(ctx.DepGraph.Packages)+len(layouts))
	for name, node := range ctx.DepGraph.Packages {
		spec := build.PackageSpec{
			Layout:       layouts[name],
			WorkspaceDir: wsDirs[name],
			Host:         isHostPackage(ctx, name),
		}
		if node != nil {
			spec.Pkg = node.Pkg
		}
		specs[name] = spec
	}
	for name, layout := range layouts {
		if _, ok := specs[name]; !ok {
			specs[name] = build.PackageSpec{
				Layout:       layout,
				WorkspaceDir: wsDirs[name],
			}
		}
	}
	return specs
}
