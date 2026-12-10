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

func prepareBuildUnit(ctx *RuntimeContext, logFilter bool, access toolchainAccess) (*buildPrelude, error) {
	return evalUnitPrelude(ctx, true, logFilter, true, access)
}

func (opts InspectOptions) toolchainAccess() toolchainAccess {
	if opts.ConfigOnly {
		return definitionOnly
	}
	return installedTools
}

func prepareInspectUnit(ctx *RuntimeContext, opts InspectOptions, session *build.Session) (*buildPrelude, error) {
	pre, err := evalUnitPrelude(ctx, opts.FilterDeps, false, opts.FreezeDeps, opts.toolchainAccess())
	if err != nil || opts.ConfigOnly {
		return pre, err
	}
	demand := build.PackageToolDemand(allNeededAreHostPackages(ctx, pre.needed), nil)
	pre.tools, err = opts.probeInspectionTools(session, pre.cfg.Tc, pre.cfg.Platform, demand)
	return pre, err
}

func evalUnitPrelude(ctx *RuntimeContext, filterDeps, logFilter, sealDeps bool, access toolchainAccess) (*buildPrelude, error) {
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
		if err := ValidateConfigValues(ctx, needed); err != nil {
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
	return pre, nil
}

func neededGlobalFlags(ctx *RuntimeContext, needed NeededSet) (cflags, cxxflags, ldflags, links []string) {
	var staticFlags map[string]api.BindGlobalFlags
	if ctx != nil && ctx.ws != nil {
		staticFlags = ctx.ws.ConfigGlobalFlags
	}
	for _, name := range ctx.packageOrder() {
		if !needed[name] {
			continue
		}
		if isHostPackage(ctx, name) {
			continue
		}
		if cf, ok := staticFlags[name]; ok {
			cflags = append(cflags, cf.CFlags...)
			cxxflags = append(cxxflags, cf.CxxFlags...)
			ldflags = append(ldflags, cf.LdFlags...)
			links = append(links, cf.Links...)
		}
		if af, ok := ctx.applyGlobalFlags[name]; ok {
			cflags = append(cflags, af.CFlags...)
			cxxflags = append(cxxflags, af.CxxFlags...)
			ldflags = append(ldflags, af.LdFlags...)
			links = append(links, af.Links...)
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
