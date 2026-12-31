package pipeline

import (
	"slices"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type buildPrelude struct {
	cfg             *buildConfig
	tools           *build.ResolvedTools
	needed          NeededSet
	sourceNeeded    NeededSet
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
	if opts.StaticReadiness {
		return readinessTools
	}
	if opts.ReadOnly {
		return definitionOnly
	}
	return installedTools
}

func prepareInspectUnit(ctx *RuntimeContext, opts InspectOptions) (*buildPrelude, error) {
	return prepareInspectUnitWithKeyPolicy(ctx, opts, false)
}

func prepareInspectUnitWithKeyPolicy(ctx *RuntimeContext, opts InspectOptions, deferOptionKeys bool) (*buildPrelude, error) {
	validate := ValidateConfigValues
	if deferOptionKeys {
		validate = validateConfigValueTypes
	}
	return evalUnitPrelude(ctx, opts.FilterDeps, false, opts.FreezeDeps, opts.toolchainAccess(), validate)
}

func evalUnitPrelude(ctx *RuntimeContext, filterDeps, logFilter, sealDeps bool, access toolchainAccess, validate func(*RuntimeContext, NeededSet) error) (*buildPrelude, error) {
	pass := ctx.beginScriptTimingPass("OnConfigureDeps")
	defer pass.discard()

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
		out, err := finishFilteredUnitPrelude(ctx, needed, access)
		if err != nil {
			return nil, err
		}
		pass.emit(ctx.timingUnitLabel(), "", "callbacks", false)
		return out, nil
	}
	ResolveActiveChipForDisplay(ctx)
	out, err := finishResolvedUnitPrelude(ctx, pre, needed, access)
	if err != nil {
		return nil, err
	}
	pass.emit(ctx.timingUnitLabel(), "", "callbacks", false)
	return out, nil
}

func finishFilteredUnitPrelude(ctx *RuntimeContext, needed NeededSet, access toolchainAccess) (*buildPrelude, error) {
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
	return finishResolvedUnitPrelude(ctx, &buildPrelude{needed: needed}, needed, access)
}

func finishResolvedUnitPrelude(ctx *RuntimeContext, pre *buildPrelude, needed NeededSet, access toolchainAccess) (*buildPrelude, error) {
	cfg, err := resolveBuildConfigForNeeded(ctx, needed, access)
	if err != nil {
		return nil, err
	}
	pre.cfg = cfg
	pre.rawGlobalFlags, pre.effectiveFlags, pre.globalFlagsHash = aggregateGlobalFlags(ctx, needed)
	ctx.markConfigSettled()
	sourceNeeded, err := resolveSourceNeeded(ctx, needed)
	if err != nil {
		return nil, err
	}
	pre.sourceNeeded = sourceNeeded
	return pre, nil
}

func canonicalizePkgDeps(ctx *RuntimeContext, fromPkg string, rawDeps []string) []string {
	if len(rawDeps) == 0 {
		return nil
	}
	out := make([]string, 0, len(rawDeps))
	for _, raw := range rawDeps {
		if toPkg := canonicalPkgRef(ctx, fromPkg, raw); toPkg != "" && !slices.Contains(out, toPkg) {
			out = append(out, toPkg)
		}
	}
	return out
}

func activePackageSourceDeps(ctx *RuntimeContext, pkgName string) ([]string, error) {
	if ctx == nil || ctx.DepGraph == nil {
		return nil, nil
	}
	node := ctx.DepGraph.Packages[pkgName]
	if node == nil {
		return nil, nil
	}
	if node.Pkg == nil || !api.BindPackageInfo(node.Pkg).HasSourceRequires || ctx.Resolver == nil {
		return canonicalizePkgDeps(ctx, pkgName, node.SourceDeps), nil
	}
	vals, err := ctx.PackageValues(pkgName)
	if err != nil {
		return nil, err
	}
	var mergedOpts map[string]*api.Option
	if node.SourceOnly {
		mergedOpts = mergedPackageAndGlobalOptions(
			ctx.facts().sourceOnlyOptions[pkgName],
			visibleGlobalOptionsFor(ctx, node, nil, ctx.facts().globalOptions),
		)
	} else {
		mergedOpts = mergedPackageAndGlobalOptions(ctx.facts().options[pkgName], ctx.facts().globalOptions)
	}
	filtered, err := ctx.Resolver.FilterPackageSourceDeps(pkgName, vals, mergedOpts)
	if err != nil {
		return nil, err
	}
	return canonicalizePkgDeps(ctx, pkgName, filtered), nil
}

func collectActiveSourceEdges(ctx *RuntimeContext, needed NeededSet) ([][2]string, NeededSet, error) {
	out := make(NeededSet)
	var edges [][2]string
	visited := make(map[string]bool, len(needed))
	var queue []string
	for _, pkgName := range needed.Names() {
		visited[pkgName] = true
		queue = append(queue, pkgName)
	}
	for i := 0; i < len(queue); i++ {
		fromPkg := queue[i]
		deps, err := activePackageSourceDeps(ctx, fromPkg)
		if err != nil {
			return nil, nil, err
		}
		for _, toPkg := range deps {
			edges = append(edges, [2]string{fromPkg, toPkg})
			out[toPkg] = true
			if !visited[toPkg] {
				visited[toPkg] = true
				queue = append(queue, toPkg)
			}
		}
	}
	return edges, out, nil
}

func resolveSourceNeeded(ctx *RuntimeContext, needed NeededSet) (NeededSet, error) {
	_, out, err := collectActiveSourceEdges(ctx, needed)
	return out, err
}

func unionNeededSets(sets ...NeededSet) NeededSet {
	out := make(NeededSet)
	for _, s := range sets {
		for k, v := range s {
			if v {
				out[k] = true
			}
		}
	}
	return out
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
		var f api.BindGlobalFlags
		if ctx != nil && len(ctx.facts().flagRules[name]) > 0 && ctx.ruleGlobalFlags != nil {
			f = ctx.ruleGlobalFlags[name]
		} else {
			f = staticFlags[name]
		}
		cflags = append(cflags, f.CFlags...)
		cxxflags = append(cxxflags, f.CxxFlags...)
		ldflags = append(ldflags, f.LdFlags...)
		links = append(links, f.Links...)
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

	toolchainFlags := toolchain.BindToolchainGlobalFlags(ctx.toolchains())
	for i := range effective {
		merged := make([]string, 0, len(toolchainFlags[i])+len(effective[i]))
		merged = append(merged, toolchainFlags[i]...)
		merged = append(merged, effective[i]...)
		effective[i] = merged
	}
	return raw, effective, build.HashGlobalFlags(effective)
}

func hostGlobalFlagsFor(mgr *toolchain.Manager) (effective [4][]string, hash string) {
	toolchainFlags := toolchain.BindToolchainGlobalFlags(mgr)
	for i := range effective {
		if len(toolchainFlags[i]) > 0 {
			effective[i] = append([]string(nil), toolchainFlags[i]...)
		}
	}
	return effective, build.HashGlobalFlags(effective)
}

func packageGlobalFlagsFor(rc *runContext, node *resolver.PackageNode) ([4][]string, string) {
	if node != nil && isHostPackage(rc.ctx, node.ID) {
		return hostGlobalFlagsFor(rc.ctx.toolchains())
	}
	return rc.globalFlags, rc.globalFlagsHash
}
