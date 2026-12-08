package pipeline

import (
	"slices"

	"github.com/spock2300/vmake/internal/quiet"
	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

func snapshotEagerDeps(graph *resolver.Graph) map[string][]string {
	eagerDeps := make(map[string][]string, len(graph.Packages))
	for name, node := range graph.Packages {
		if node != nil {
			eagerDeps[name] = slices.Clone(node.Deps)
		}
	}
	return eagerDeps
}

func restoreEagerDeps(graph *resolver.Graph, r *resolver.Resolver, eagerDeps map[string][]string) {
	for name, deps := range eagerDeps {
		if node := graph.Packages[name]; node != nil {
			node.Deps = slices.Clone(deps)
		}
	}
	_ = r.UpdateOrder()
}

func evalPreviewOnce(base *RuntimeContext, eagerDeps map[string][]string, draft *config.ConfigFile) (_ config.Preview, ok bool) {
	var recErr error
	defer func() {
		restoreEagerDeps(base.DepGraph, base.Resolver, eagerDeps)
		if recErr != nil {
			ok = false
		}
	}()
	defer scriptcall.Recover(&recErr)

	restoreScope := quiet.ProbeScope(true, true)
	defer restoreScope()

	restoreEagerDeps(base.DepGraph, base.Resolver, eagerDeps)
	work := *base
	if draft != nil {
		work.Config = draft.Clone()
	} else if base.Config != nil {
		work.Config = base.Config.Clone()
	} else {
		work.Config = &config.ConfigFile{}
	}

	rootOverrides := configRootOverrides(&work)
	ec, err := evalTopologicalConfig(&work, rootOverrides, false)
	if err != nil {
		return config.Preview{}, false
	}
	needed, err := computeNeededGraph(work.DepGraph, rootOverrides)
	if err != nil {
		return config.Preview{}, false
	}

	activeDeps := make(map[string][]string, len(work.DepGraph.Packages))
	for name, node := range work.DepGraph.Packages {
		if node == nil || checkPackageVisibility(&work, "@local", name) != nil {
			continue
		}
		activeDeps[name] = filterVisibleDeps(&work, node.Deps)
	}
	activePackages := make(map[string]bool, len(needed.Set))
	for name, active := range needed.Set {
		if active && checkPackageVisibility(&work, "@local", name) == nil {
			activePackages[name] = true
		}
	}
	derivedOpts := filterVisibleOptionMap(&work, work.allOptions, ec.DerivedOptions())
	derivedOwners := filterVisibleOptionMap(&work, work.allOptions, ec.DerivedOwners())

	var activeChip config.ActiveChipState
	if len(needed.Roots) > 0 {
		activeChip = activeChipStateForNeeded(&work, needed.Set)
	}

	return config.Preview{
		Roots:          slices.Clone(needed.Roots),
		ActivePackages: activePackages,
		ActiveDeps:     activeDeps,
		DerivedOptions: derivedOpts,
		DerivedOwners:  derivedOwners,
		ActiveChip:     activeChip,
	}, true
}

func NewConfigPreviewer(ctx *RuntimeContext) func(*config.ConfigFile) (config.Preview, bool) {
	if ctx == nil || ctx.DepGraph == nil || ctx.Resolver == nil {
		return nil
	}
	base := *ctx
	eagerDeps := snapshotEagerDeps(base.DepGraph)

	return func(draft *config.ConfigFile) (config.Preview, bool) {
		return evalPreviewOnce(&base, eagerDeps, draft)
	}
}
