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
			for _, iss := range append(u.Inspection.Issues(), u.Inspection.AuditIssues()...) {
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

	if p.MultiUnit && p.plan != nil {
		for _, msg := range validateMultiUnitPlanStrict(p.plan, p.declarator) {
			report.Issues = append(report.Issues, GraphIssue{
				Severity: "error",
				Kind:     "multi-unit",
				Message:  msg,
			})
		}
	}

	return report
}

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
	return proj.CheckDeps(), nil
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
