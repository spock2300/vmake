package pipeline

import (
	"fmt"
	"slices"
	"sort"

	"github.com/spock2300/vmake/pkg/api"
)

func collectChipProfiles(ctx *RuntimeContext) error {
	profiles := make(map[string]api.ChipProfile)
	if ctx == nil || ctx.Resolver == nil || ctx.DepGraph == nil {
		if ctx != nil {
			ctx.facts().chipProfiles = profiles
		}
		return nil
	}
	owners := make(map[string]string)
	for _, name := range ctx.Resolver.GetOrder() {
		node := ctx.DepGraph.Packages[name]
		if node == nil || node.Pkg == nil {
			continue
		}
		profile, ok := packageChipProfileFor(ctx, name, node)
		if !ok {
			continue
		}
		if existing, exists := profiles[profile.Name]; exists {
			if existing != profile {
				return fmt.Errorf("chip profile %q is declared by both %s and %s with different values",
					profile.Name, owners[profile.Name], name)
			}
			continue
		}
		profiles[profile.Name] = profile
		owners[profile.Name] = name
	}
	ctx.facts().chipProfiles = profiles
	return nil
}

func extendChipChoice(ctx *RuntimeContext, needed NeededSet) {
	if ctx == nil || ctx.facts().globalOptions == nil {
		return
	}
	facts := ctx.detachFacts()
	gOpt := facts.globalOptions[api.ChipOptionName]
	if gOpt == nil || gOpt.Type() != api.OptionChoice {
		return
	}
	values := append([]string(nil), gOpt.Values()...)
	var profileCount int
	if needed != nil && ctx.DepGraph != nil && len(ctx.DepGraph.Packages) > 0 {
		for pkgName, node := range ctx.DepGraph.Packages {
			if !needed[pkgName] || node == nil || node.Pkg == nil {
				continue
			}
			if profile, ok := packageChipProfileFor(ctx, pkgName, node); ok {
				profileCount++
				if !slices.Contains(values, profile.Name) {
					values = append(values, profile.Name)
				}
			}
		}
	} else {
		profileCount = len(ctx.facts().chipProfiles)
		for chip := range ctx.facts().chipProfiles {
			if !slices.Contains(values, chip) {
				values = append(values, chip)
			}
		}
	}
	if profileCount > 0 {
		sort.Strings(values)
	}
	if len(values) > 0 && !slices.Equal(values, gOpt.Values()) {
		clone := *gOpt
		clone.SetValues(values...)
		facts.globalOptions[api.ChipOptionName] = &clone
	}
}

func resolveActiveChip(ctx *RuntimeContext, needed NeededSet) error {
	if ctx == nil {
		return nil
	}
	ctx.chipProfile = api.ChipProfile{}
	ctx.chipOwner = ""
	ctx.PreferredToolchain = ""
	if ctx.Resolver == nil || ctx.DepGraph == nil || len(ctx.facts().chipProfiles) == 0 {
		return nil
	}
	ec := evaluateForPackages(ctx, needed)
	if err := ec.BlockingError(); err != nil {
		return err
	}
	ctx.chipProfile = ec.ActiveChipProfile()
	ctx.chipOwner = ec.ActiveChipOwner()
	ctx.PreferredToolchain = ec.ActiveChipProfile().PreferredToolchain
	return nil
}

func ResolveActiveChipForDisplay(ctx *RuntimeContext) {
	if ctx == nil {
		return
	}
	ec := evalDisplayEffectiveConfig(ctx)
	if ec == nil {
		return
	}
	ctx.chipProfile = ec.ActiveChipProfile()
	ctx.chipOwner = ec.ActiveChipOwner()
	ctx.PreferredToolchain = ec.ActiveChipProfile().PreferredToolchain
}
