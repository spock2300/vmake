package pipeline

import (
	"slices"
	"strings"

	"github.com/spock2300/vmake/internal/quiet"
	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/config"
)

func evalPreviewEffectiveConfig(work RuntimeContext, preview *config.Preview) (_ *config.EffectiveConfig, err error) {
	defer scriptcall.Recover(&err)

	restoreScope := quiet.ProbeScope(true, true)
	defer restoreScope()

	work.activeDeps, work.activeOrder, work.activeNeeded = nil, nil, nil
	work.configSettled, work.settledConfig, work.depsFiltered = false, nil, false
	work.configDepUnits, work.crossUnitWrites = nil, nil
	sameTiers := work.evalTiersCfg == work.Config
	work.Config = work.Config.Clone()
	if sameTiers {
		work.evalTiersCfg = work.Config
	}

	rootOverrides := configRootOverrides(&work)
	ec, _, _, err := evaluateTopology(&work, rootOverrides, false, preview)
	return ec, err
}

func evalPreviewOnce(base *RuntimeContext, draft *config.ConfigFile) (config.Preview, bool) {
	work := *base
	sameBase := draft == nil || draft == base.Config
	if draft != nil {
		work.Config = draft
	}
	if sameBase && base.evalTiersCfg == base.Config {
		work.evalTiersCfg = work.Config
	}
	rootOverrides := configRootOverrides(&work)
	var result config.Preview
	ec, err := evalPreviewEffectiveConfig(work, &result)
	if err != nil || ec == nil {
		return config.Preview{Err: err}, false
	}
	activeDeps := ec.ActiveDeps()
	needed, err := computeNeededForDeps(work.DepGraph, activeDeps, rootOverrides)
	if err != nil {
		return config.Preview{Err: err}, false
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
	derivedOpts := filterVisibleOptionMap(&work, work.facts().options, ec.DerivedOptions())
	derivedOwners := filterVisibleOptionMap(&work, work.facts().options, ec.DerivedOwners())
	for _, owners := range derivedOwners {
		for key, owner := range owners {
			ownerPkg := owner
			if strings.HasPrefix(ownerPkg, "@") {
				if _, rest, ok := strings.Cut(ownerPkg[1:], ":"); ok {
					ownerPkg = rest
				}
			}
			if _, visible := visDeps[ownerPkg]; !visible {
				delete(owners, key)
			}
		}
	}

	var activeChip config.ActiveChipState
	if len(needed.Roots) > 0 {
		activeChip = ec.ActiveChipState()
	}

	result.Diagnostics = ec.Diagnostics()
	result.Roots = slices.Clone(needed.Roots)
	result.ActivePackages = activePackages
	result.ActiveDeps = visDeps
	result.DerivedOptions = derivedOpts
	result.DerivedOwners = derivedOwners
	result.ActiveChip = activeChip
	result.Toolchain = ec.Toolchain()
	return result, true
}

func NewConfigPreviewer(ctx *RuntimeContext) func(*config.ConfigFile) (config.Preview, bool) {
	if ctx == nil || ctx.DepGraph == nil || ctx.Resolver == nil {
		return nil
	}
	base := *ctx
	base.Resolver = ctx.Resolver.EvaluationView()
	base.staticFacts = ctx.Workspace().staticFacts
	return func(draft *config.ConfigFile) (config.Preview, bool) {
		return evalPreviewOnce(&base, draft)
	}
}
