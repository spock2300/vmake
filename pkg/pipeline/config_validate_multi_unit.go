package pipeline

import (
	"fmt"

	"github.com/spock2300/vmake/pkg/build"
)

func validateMultiUnitConfigStrict(ctx *RuntimeContext, access toolchainAccess) ([]string, error) {
	return validateMultiUnitConfig(ctx, access, true)
}

func validateMultiUnitConfig(ctx *RuntimeContext, access toolchainAccess, strict bool) ([]string, error) {
	plan, err := buildMultiUnitPlanLazy(ctx, BuildOptions{}, access, !strict)
	if err != nil {
		return []string{err.Error()}, nil
	}
	return validateMultiUnitPlan(plan, nil, true, strict), nil
}

func validateMultiUnitPlanStrict(plan *MultiUnitPlan, decl *unitDeclarator, includeVisibility bool) []string {
	return validateMultiUnitPlan(plan, decl, includeVisibility, true)
}

func validateMultiUnitPlan(plan *MultiUnitPlan, decl *unitDeclarator, includeVisibility bool, strict bool) []string {
	var issues []string
	if plan.MultiUnit {
		if _, err := plan.deliveryUnits(); err != nil {
			return []string{err.Error()}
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
	unitsForOptions := plan.Active
	if strict && plan.MultiUnit && len(plan.Opts.Units) == 0 && plan.Resolved != nil {
		unitsForOptions = plan.Resolved.UnitOrder
	}
	for _, uName := range unitsForOptions {
		u := plan.Units[uName]
		if u == nil && strict {
			var evalErr error
			u, evalErr = plan.ensureEvaluatedUnit(uName)
			if evalErr != nil {
				issues = append(issues, evalErr.Error())
				continue
			}
		}
		if u == nil {
			continue
		}
		for _, iss := range validateUnitOptions(u.Ctx, u.Spec, u.Conf.needed, strict) {
			issues = append(issues, fmt.Sprintf("unit %s: %s", uName, iss))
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
	for _, uName := range plan.Active {
		if d := decl.units[uName]; d != nil {
			unitDeps[uName] = d.depUnits
		}
	}
	orderedUnits := plan.Active
	if ordered, err := topoSortUnits(plan.Active, unitDeps); err == nil {
		orderedUnits = ordered
	}
	var visViolations []VisibilityViolation

	for _, uName := range orderedUnits {
		u := plan.Units[uName]
		d := decl.units[uName]
		if d == nil {
			continue
		}
		for _, err := range d.errs {
			issues = append(issues, err.Error())
		}
		if includeVisibility && u != nil && u.Ctx != nil && u.Conf != nil {
			violations, visErr := evaluateUnitVisibilityE(u.Ctx, uName, u.Conf.needed, d.targets, true)
			if visErr != nil {
				issues = append(issues, visErr.Error())
			} else {
				visViolations = append(visViolations, violations...)
			}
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
