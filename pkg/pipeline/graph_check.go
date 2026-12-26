package pipeline

import (
	"github.com/spock2300/vmake/pkg/build"
)

func (p *ProjectInspection) CheckDeps() *DepsCheckReport {
	report := &DepsCheckReport{}
	rootSeen := make(map[string]bool)
	addRoot := func(root string) {
		if !rootSeen[root] {
			rootSeen[root] = true
			report.Roots = append(report.Roots, root)
		}
	}
	for _, u := range p.Units {
		graphErr := u.Inspection.GraphError()
		facts := u.Inspection.GraphFacts()
		if u.Inspection.declarations != nil {
			for _, r := range facts.Roots {
				addRoot(r)
			}
			report.PackageCount += len(facts.Packages)
			report.TargetCount += len(facts.Targets)
			report.PackageEdgeCount += len(facts.PackageEdges)
			report.TargetEdgeCount += len(facts.TargetEdges)
			for _, iss := range append(facts.Issues, u.Inspection.AuditIssues()...) {
				if p.MultiUnit {
					iss.Message = "[" + u.Name + "] " + iss.Message
				}
				report.Issues = append(report.Issues, iss)
			}
		} else if len(u.Roots) > 0 {
			for _, r := range u.Roots {
				addRoot(r)
			}
		}
		if graphErr != nil {
			msg := graphErr.Error()
			if p.MultiUnit {
				msg = "[" + u.Name + "] " + msg
			}
			report.Issues = append(report.Issues, GraphIssue{
				Severity: "error",
				Kind:     "graph",
				Message:  msg,
			})
		}
	}

	var visViolations []VisibilityViolation
	for _, u := range p.Units {
		visViolations = append(visViolations, u.Inspection.VisibilityViolations()...)
	}
	sortVisibilityViolations(visViolations)
	for _, v := range visViolations {
		report.Issues = append(report.Issues, v.GraphIssue(p.MultiUnit))
	}

	if p.MultiUnit && p.plan != nil {
		for _, msg := range validateMultiUnitPlanStrict(p.plan, p.declarator, false) {
			report.Issues = append(report.Issues, GraphIssue{
				Severity: "error",
				Kind:     "multi-unit",
				Message:  msg,
			})
		}
	}

	return report
}

func auditPackageSpecs(ctx *RuntimeContext, layouts map[string]*build.PackageLayout) map[string]build.PackageSpec {
	wsDirs := workspacePackageDirs(ctx)
	specs := make(map[string]build.PackageSpec, len(ctx.DepGraph.Packages)+len(layouts))
	for name, node := range ctx.DepGraph.Packages {
		spec := build.PackageSpec{
			Layout:       layouts[name],
			SrcCodeDir:   wsDirs[name],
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
				SrcCodeDir:   wsDirs[name],
				WorkspaceDir: wsDirs[name],
			}
		}
	}
	return specs
}
