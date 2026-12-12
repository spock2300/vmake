package pipeline

import (
	"fmt"

	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/config"
)

func validateMultiUnitConfigStrict(ctx *RuntimeContext, access toolchainAccess) ([]string, error) {
	plan, err := buildMultiUnitPlan(ctx, BuildOptions{}, access)
	if err != nil {
		return []string{err.Error()}, nil
	}
	return validateMultiUnitPlanStrict(plan, nil), nil
}

func validateMultiUnitPlanStrict(plan *MultiUnitPlan, decl *unitDeclarator) []string {
	var issues []string
	for _, uName := range plan.Resolved.UnitOrder {
		u := plan.Units[uName]
		if u == nil {
			continue
		}
		for _, iss := range validateUnitOptionsStrict(u.Ctx, u.Spec, u.Conf.needed) {
			issues = append(issues, fmt.Sprintf("unit %s: %s", uName, iss))
		}
	}

	if err := plan.checkSharedSourceConsistency(); err != nil {
		issues = append(issues, err.Error())
	}

	if dryIssues := validateMultiUnitDeclarations(plan, decl); len(dryIssues) > 0 {
		issues = append(issues, dryIssues...)
	}

	return issues
}

func validateMultiUnitDeclarations(plan *MultiUnitPlan, decl *unitDeclarator) []string {
	var issues []string
	if decl == nil {
		strictDraft := plan.RootCtx != nil && plan.RootCtx.ws != nil && plan.RootCtx.ws.draftCheck
		decl = plan.newDeclarator(declaratorOptions{collectAllErrors: true, strictDraft: strictDraft})
		if err := decl.declareUnits(plan.Active); err != nil {
			issues = append(issues, err.Error())
		}
	}
	unitDeps := make(map[string][]string, len(plan.Active))

	for _, uName := range plan.Active {
		u := plan.Units[uName]
		d := decl.units[uName]
		if d == nil {
			continue
		}
		for _, err := range d.errs {
			issues = append(issues, err.Error())
		}
		unitDeps[uName] = d.depUnits
		if len(d.errs) == 0 && len(d.pkgMeta) > 0 {
			bg := build.AuditBuildGraph(d.targets, d.pkgMeta, build.GraphAuditOptions{
				Needed:   u.Conf.needed,
				Included: u.Conf.needed,
			})
			for _, iss := range bg.Issues {
				if iss.Kind == build.IssueKindHostDependency {
					if plan.MultiUnit {
						issues = append(issues, fmt.Sprintf("unit %s: %s", uName, iss.Message))
					} else {
						issues = append(issues, iss.Message)
					}
				}
			}
		}
	}

	if _, err := topoSortUnits(plan.Active, unitDeps); err != nil {
		issues = append(issues, err.Error())
	}

	return issues
}

func isEntryPurelyShared(spec *config.ResolvedUnit, pkgName string, entry *config.EntryConfig) bool {
	if spec == nil || entry == nil {
		return false
	}
	return spec.EntryOnlyFromShared(pkgName)
}
