package pipeline

import (
	"fmt"
	"sort"

	"github.com/spock2300/vmake/pkg/config"
)

type UnitInspection struct {
	Name       string
	Install    bool
	Roots      []string
	DependsOn  []string
	Ctx        *RuntimeContext
	Inspection *Inspection
	Graph      *UnifiedGraph
	GraphErr   error
}

type MultiUnitInspection struct {
	RootCtx   *RuntimeContext
	Resolved  *config.ResolvedProjectConfig
	MultiUnit bool
	Units     []*UnitInspection
	UnitMap   map[string]*UnitInspection
}

func InspectMultiUnit(ctx *RuntimeContext, unitsFilter []string, overrides []EphemeralOverride, opts InspectOptions, includeTargets bool) (*MultiUnitInspection, error) {
	plan, err := BuildMultiUnitPlan(ctx, BuildOptions{
		Units:     unitsFilter,
		Overrides: overrides,
	})
	if err != nil {
		return nil, err
	}

	if len(unitsFilter) > 0 {
		closure, err := plan.computeUnitClosure(unitsFilter)
		if err != nil {
			return nil, err
		}
		plan.Active = closure
	}

	unitDeps := make(map[string][]string, len(plan.Active))
	var declCache *unitDeclCache
	if includeTargets {
		cache, err := plan.declareAllUnits(plan.Active, false)
		if err != nil {
			return nil, err
		}
		declCache = cache
		for _, uName := range plan.Active {
			decl := cache.units[uName]
			if decl == nil {
				continue
			}
			if len(decl.errs) > 0 {
				return nil, decl.errs[0]
			}
			unitDeps[uName] = decl.depUnits
		}
	}

	ordered, err := topoSortUnits(plan.Active, unitDeps)
	if err != nil {
		return nil, err
	}
	plan.Active = ordered

	res := &MultiUnitInspection{
		RootCtx:   ctx,
		Resolved:  plan.Resolved,
		MultiUnit: plan.MultiUnit,
		Units:     make([]*UnitInspection, 0, len(plan.Active)),
		UnitMap:   make(map[string]*UnitInspection, len(plan.Active)),
	}

	for _, uName := range plan.Active {
		u := plan.Units[uName]
		uInsp, err := InspectWithOptions(u.Ctx, opts)
		if err != nil {
			return nil, fmt.Errorf("unit %q: %w", uName, err)
		}
		graphOpts := GraphOptions{
			IncludeAll:     opts.IncludeAll,
			DeclareTargets: includeTargets,
		}
		if declCache != nil {
			graphOpts.crossUnitOutputResolver = declCache.crossUnitOutputResolverFor(u, nil)
			graphOpts.crossUnitMetaResolver = declCache.crossUnitMetaResolverFor(u, nil)
		}
		uGraph, uGraphErr := BuildUnifiedGraph(u.Ctx, uInsp, graphOpts)
		uInsp.AttachGraph(u.Ctx, uGraph, uGraphErr)

		deps := append([]string(nil), unitDeps[uName]...)
		sort.Strings(deps)
		ui := &UnitInspection{
			Name:       uName,
			Install:    u.Install,
			Roots:      append([]string(nil), u.Roots...),
			DependsOn:  deps,
			Ctx:        u.Ctx,
			Inspection: uInsp,
			Graph:      uGraph,
			GraphErr:   uGraphErr,
		}
		res.Units = append(res.Units, ui)
		res.UnitMap[uName] = ui
	}

	return res, nil
}
