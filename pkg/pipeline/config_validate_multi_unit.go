package pipeline

import (
	"fmt"

	"github.com/spock2300/vmake/pkg/build"
)

func validateMultiUnitConfigStrict(ctx *RuntimeContext, access toolchainAccess) ([]string, error) {
	plan, err := buildMultiUnitPlan(ctx, BuildOptions{}, access)
	if err != nil {
		return []string{err.Error()}, nil
	}
	return validateMultiUnitPlanStrict(plan, nil, true), nil
}

func validateMultiUnitPlanStrict(plan *MultiUnitPlan, decl *unitDeclarator, includeVisibility bool) []string {
	var issues []string
	if plan.MultiUnit {
		if _, err := plan.deliveryUnits(); err != nil {
			return []string{err.Error()}
		}
	}
	unitsForOptions := plan.Active
	if plan.MultiUnit && len(plan.Opts.Units) == 0 && plan.Resolved != nil {
		unitsForOptions = plan.Resolved.UnitOrder
	}
	for _, uName := range unitsForOptions {
		u := plan.Units[uName]
		if u == nil {
			continue
		}
		for _, iss := range validateUnitOptionsStrict(u.Ctx, u.Spec, u.Conf.needed) {
			issues = append(issues, fmt.Sprintf("unit %s: %s", uName, iss))
		}
	}

	if plan.MultiUnit && decl == nil {
		strictDraft := plan.RootCtx != nil && plan.RootCtx.ws != nil && plan.RootCtx.ws.strictDraft
		decl = plan.newDeclarator(declaratorOptions{collectAllErrors: true, strictDraft: strictDraft})
		if err := plan.resolveActiveClosure(decl); err != nil {
			issues = append(issues, err.Error())
			return issues
		}
	}

	if err := plan.checkSharedSourceConsistency(); err != nil {
		issues = append(issues, err.Error())
	}

	if dryIssues := validateMultiUnitDeclarations(plan, decl, includeVisibility); len(dryIssues) > 0 {
		issues = append(issues, dryIssues...)
	}

	return issues
}

func validateMultiUnitDeclarations(plan *MultiUnitPlan, decl *unitDeclarator, includeVisibility bool) []string {
	var issues []string
	if decl == nil {
		strictDraft := plan.RootCtx != nil && plan.RootCtx.ws != nil && plan.RootCtx.ws.strictDraft
		decl = plan.newDeclarator(declaratorOptions{collectAllErrors: true, strictDraft: strictDraft})
		if err := decl.declareUnits(plan.Active); err != nil {
			issues = append(issues, err.Error())
		}
	}
	unitDeps := make(map[string][]string, len(plan.Active))
	var visViolations []VisibilityViolation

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
		if includeVisibility && u != nil && u.Ctx != nil && u.Conf != nil {
			visViolations = append(visViolations, evaluateUnitVisibility(u.Ctx, uName, u.Conf.needed, d.targets, true)...)
		}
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

	if includeVisibility && len(visViolations) > 0 {
		sortVisibilityViolations(visViolations)
		for _, v := range visViolations {
			if plan.MultiUnit {
				issues = append(issues, fmt.Sprintf("unit %s: %s", v.Unit, v.Message))
			} else {
				issues = append(issues, v.Message)
			}
		}
	}

	if _, err := topoSortUnits(plan.Active, unitDeps); err != nil {
		issues = append(issues, err.Error())
	}

	return issues
}
