package pipeline

import (
	"slices"

	"github.com/spock2300/vmake/internal/quiet"
	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/config"
)

func evalPreviewEffectiveConfig(base *RuntimeContext, draft *config.ConfigFile) (_ *config.EffectiveConfig, ok bool) {
	var recErr error
	defer func() {
		if recErr != nil {
			ok = false
		}
	}()
	defer scriptcall.Recover(&recErr)

	restoreScope := quiet.ProbeScope(true, true)
	defer restoreScope()

	work := *base
	work.activeDeps = nil
	work.activeOrder = nil
	work.depsFiltered = false
	if draft != nil {
		work.Config = draft.Clone()
	} else if base.Config != nil {
		work.Config = base.Config.Clone()
	} else {
		work.Config = &config.ConfigFile{}
	}

	rootOverrides := configRootOverrides(&work)
	ec, _, _, err := evalTopologicalConfigPure(&work, rootOverrides, false)
	if err != nil || ec == nil {
		return nil, false
	}
	return ec, true
}

func evalPreviewOnce(base *RuntimeContext, draft *config.ConfigFile) (_ config.Preview, ok bool) {
	var recErr error
	defer func() {
		if recErr != nil {
			ok = false
		}
	}()
	defer scriptcall.Recover(&recErr)

	restoreScope := quiet.ProbeScope(true, true)
	defer restoreScope()

	work := *base
	work.activeDeps = nil
	work.activeOrder = nil
	work.depsFiltered = false
	if draft != nil {
		work.Config = draft.Clone()
	} else if base.Config != nil {
		work.Config = base.Config.Clone()
	} else {
		work.Config = &config.ConfigFile{}
	}

	rootOverrides := configRootOverrides(&work)
	ec, activeDeps, _, err := evalTopologicalConfigPure(&work, rootOverrides, false)
	if err != nil {
		return config.Preview{}, false
	}
	needed, err := computeNeededForDeps(work.DepGraph, activeDeps, rootOverrides)
	if err != nil {
		return config.Preview{}, false
	}

	visDeps := make(map[string][]string, len(work.DepGraph.Packages))
	for name, node := range work.DepGraph.Packages {
		if node == nil || checkPackageVisibility(&work, "@local", name) != nil {
			continue
		}
		visDeps[name] = filterVisibleDeps(&work, depsForNode(work.DepGraph, activeDeps, name))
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
		activeChip = ec.ActiveChipState()
	}

	return config.Preview{
		Roots:          slices.Clone(needed.Roots),
		ActivePackages: activePackages,
		ActiveDeps:     visDeps,
		DerivedOptions: derivedOpts,
		DerivedOwners:  derivedOwners,
		ActiveChip:     activeChip,
		Toolchain:      ec.Toolchain,
	}, true
}

func NewConfigPreviewer(ctx *RuntimeContext) func(*config.ConfigFile) (config.Preview, bool) {
	if ctx == nil || ctx.DepGraph == nil || ctx.Resolver == nil {
		return nil
	}
	base := *ctx
	return func(draft *config.ConfigFile) (config.Preview, bool) {
		return evalPreviewOnce(&base, draft)
	}
}
