package pipeline

import (
	"fmt"
	"slices"

	"github.com/spock2300/vmake/pkg/build"
)

func validateProjectConfig(ctx *RuntimeContext, access toolchainAccess, strict, reportInitAsIssue bool) ([]string, error) {
	if ctx == nil || ctx.Config == nil || ctx.DepGraph == nil {
		return nil, fmt.Errorf("project context is not initialized")
	}
	isMulti := isMultiUnitContext(ctx)
	ws := ctx.Workspace()
	resolved, unitsByName, cg, err := ws.prepareUnitContexts(EvaluateOptions{
		Resolved: ctx.ResolvedConfig,
	})
	if err != nil {
		if isMulti || reportInitAsIssue {
			return []string{err.Error()}, nil
		}
		return nil, err
	}

	unitDeps := make(map[string][]string, len(cg.unitDeps))
	for k, v := range cg.unitDeps {
		unitDeps[k] = slices.Clone(v)
	}
	plan := &MultiUnitPlan{
		RootCtx:       ctx,
		Resolved:      resolved,
		MultiUnit:     resolved.MultiUnit,
		Session:       build.NewSession(ctx.Context),
		Units:         make(map[string]*BuildUnitState, len(resolved.Units)),
		Active:        slices.Clone(resolved.UnitOrder),
		UnitDeps:      unitDeps,
		hasConfigDeps: cg.hasEdges,
		lazyCtxs:      unitsByName,
		lazyAccess:    access,
	}

	initialUnits := resolved.UnitOrder
	if resolved.MultiUnit && !strict {
		seeds, dErr := plan.deliveryUnits()
		if dErr != nil {
			return []string{dErr.Error()}, nil
		}
		if cg.hasEdges && len(cg.closure) > 0 {
			initialUnits = cg.closure
		} else {
			initialUnits = seeds
		}
	}

	for _, uName := range initialUnits {
		st, optIssues, initErr, evalErr := evaluateValidatedUnit(plan, uName, access, strict)
		if initErr != nil {
			if plan.MultiUnit || reportInitAsIssue {
				return []string{plan.unitError(uName, initErr).Error()}, nil
			}
			return nil, initErr
		}
		if len(optIssues) > 0 {
			return optIssues, nil
		}
		if evalErr != nil {
			return []string{plan.unitError(uName, evalErr).Error()}, nil
		}
		plan.Units[uName] = st
	}

	return validateMultiUnitPlan(plan, nil, true, strict), nil
}

func evaluateValidatedUnit(plan *MultiUnitPlan, uName string, access toolchainAccess, strict bool) (*BuildUnitState, []string, error, error) {
	uCtx := plan.lazyCtxs[uName]
	uSpec := plan.Resolved.UnitMap[uName]
	if uSpec == nil && len(plan.Resolved.Units) > 0 {
		uSpec = plan.Resolved.Units[0]
	}
	if uCtx == nil && uSpec != nil {
		uCtx = plan.lazyCtxs[uSpec.Name]
	}
	if uCtx == nil || uSpec == nil {
		return nil, nil, fmt.Errorf("unknown build unit %q", uName), nil
	}

	needed, err := resolveNeeded(uCtx, false, plan.MultiUnit)
	if err != nil {
		return nil, nil, err, nil
	}
	if err := mergeGlobalOptionsFiltered(uCtx, needed); err != nil {
		return nil, nil, err, nil
	}
	extendChipChoice(uCtx, needed)

	if !plan.MultiUnit {
		if issues := validateUnitOptions(uCtx, nil, needed, strict); len(issues) > 0 {
			return nil, issues, nil, nil
		}
	} else if err := validateConfigValueTypes(uCtx, needed); err != nil {
		return nil, nil, nil, err
	}

	pre, err := finishFilteredUnitPrelude(uCtx, needed, access)
	if err != nil {
		return nil, nil, nil, err
	}

	return &BuildUnitState{
		Name:    uName,
		Install: uSpec.Install,
		Roots:   slices.Clone(uSpec.Roots),
		Spec:    uSpec,
		Ctx:     uCtx,
		Conf:    &configStage{needed: pre.needed, sourceNeeded: pre.sourceNeeded},
		Prelude: pre,
	}, nil, nil, nil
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
	if !plan.MultiUnit {
		unitsForOptions = nil
	} else if strict && len(plan.Opts.Units) == 0 && plan.Resolved != nil {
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
