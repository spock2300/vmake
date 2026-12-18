package pipeline

import (
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type buildPrelude struct {
	cfg             *buildConfig
	tools           *build.ResolvedTools
	needed          NeededSet
	rawGlobalFlags  [4][]string
	effectiveFlags  [4][]string
	globalFlagsHash string
}

func prepareBuildUnit(ctx *RuntimeContext, logFilter bool, access toolchainAccess, deferOptionKeys bool) (*buildPrelude, error) {
	validate := ValidateConfigValues
	if deferOptionKeys {
		validate = validateConfigValueTypes
	}
	return evalUnitPrelude(ctx, true, logFilter, true, access, validate)
}

func (opts InspectOptions) toolchainAccess() toolchainAccess {
	if opts.ConfigOnly || opts.ReadOnly {
		return definitionOnly
	}
	return installedTools
}

func prepareInspectUnit(ctx *RuntimeContext, opts InspectOptions, session *build.Session) (*buildPrelude, error) {
	pre, err := evalUnitPrelude(ctx, opts.FilterDeps, false, opts.FreezeDeps, opts.toolchainAccess(), ValidateConfigValues)
	if err != nil || opts.ConfigOnly || opts.ReadOnly {
		return pre, err
	}
	pre.tools, err = opts.probeInspectionTools(session, pre.cfg.Tc, pre.cfg.Platform, pre.cfg.toolDemand)
	return pre, err
}

func evalUnitPrelude(ctx *RuntimeContext, filterDeps, logFilter, sealDeps bool, access toolchainAccess, validate func(*RuntimeContext, NeededSet) error) (*buildPrelude, error) {
	var needed NeededSet
	var err error
	if filterDeps {
		needed, err = resolveNeeded(ctx, logFilter, sealDeps)
	} else {
		needed, err = computeReachableForDeps(ctx.DepGraph, ctx.activeDeps, configRootOverrides(ctx)...)
	}
	if err != nil {
		return nil, err
	}

	pre := &buildPrelude{needed: needed}
	if filterDeps {
		if err := mergeGlobalOptionsFiltered(ctx, needed); err != nil {
			return nil, err
		}
		extendChipChoice(ctx, needed)
		if err := validate(ctx, needed); err != nil {
			return nil, err
		}
		if err := resolveDerivedOptions(ctx, needed); err != nil {
			return nil, err
		}
		if err := applyConfigCallbacksForNeeded(ctx, needed, false); err != nil {
			return nil, err
		}
		if err := updateGlobalMacroDefines(ctx); err != nil {
			return nil, err
		}
		if err := resolveActiveChip(ctx, needed); err != nil {
			return nil, err
		}
	} else {
		ResolveActiveChipForDisplay(ctx)
	}

	cfg, err := resolveBuildConfigForNeeded(ctx, needed, access)
	if err != nil {
		return nil, err
	}
	pre.cfg = cfg
	pre.rawGlobalFlags, pre.effectiveFlags, pre.globalFlagsHash = aggregateGlobalFlags(ctx, needed)
	ctx.markConfigSettled()
	return pre, nil
}

func neededGlobalFlags(ctx *RuntimeContext, needed NeededSet) (cflags, cxxflags, ldflags, links []string) {
	var staticFlags map[string]api.BindGlobalFlags
	if ctx != nil && ctx.ws != nil {
		staticFlags = ctx.facts().configGlobalFlags
	}
	for _, name := range ctx.packageOrder() {
		if !needed[name] {
			continue
		}
		if isHostPackage(ctx, name) {
			continue
		}
		for _, f := range [2]api.BindGlobalFlags{staticFlags[name], ctx.applyGlobalFlags[name]} {
			cflags = append(cflags, f.CFlags...)
			cxxflags = append(cxxflags, f.CxxFlags...)
			ldflags = append(ldflags, f.LdFlags...)
			links = append(links, f.Links...)
		}
	}
	return cflags, cxxflags, ldflags, links
}

func aggregateGlobalFlags(ctx *RuntimeContext, needed NeededSet) (raw, effective [4][]string, hash string) {
	raw = [4][]string{}
	raw[0], raw[1], raw[2], raw[3] = neededGlobalFlags(ctx, needed)

	effective = [4][]string{
		append([]string(nil), raw[0]...),
		append([]string(nil), raw[1]...),
		append([]string(nil), raw[2]...),
		append([]string(nil), raw[3]...),
	}
	for _, define := range ctx.globalMacroDefines {
		effective[0] = append(effective[0], "-D"+define)
		effective[1] = append(effective[1], "-D"+define)
	}

	toolchainFlags := toolchain.GetManager().ToolchainGlobalFlags()
	for i := range effective {
		merged := make([]string, 0, len(toolchainFlags[i])+len(effective[i]))
		merged = append(merged, toolchainFlags[i]...)
		merged = append(merged, effective[i]...)
		effective[i] = merged
	}
	return raw, effective, build.HashGlobalFlags(effective)
}

func hostGlobalFlags() (effective [4][]string, hash string) {
	toolchainFlags := toolchain.GetManager().ToolchainGlobalFlags()
	for i := range effective {
		if len(toolchainFlags[i]) > 0 {
			effective[i] = append([]string(nil), toolchainFlags[i]...)
		}
	}
	return effective, build.HashGlobalFlags(effective)
}

func packageGlobalFlagsFor(rc *runContext, node *resolver.PackageNode) ([4][]string, string) {
	if node != nil && isHostPackage(rc.ctx, node.ID) {
		return hostGlobalFlags()
	}
	return rc.globalFlags, rc.globalFlagsHash
}
