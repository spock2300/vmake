package pipeline

import (
	"cmp"
	"fmt"
	"maps"

	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/config"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func packageToolDemand(ctx *RuntimeContext, name string) build.ToolDemand {
	return build.PackageToolDemand(isHostPackage(ctx, name), isCompilerIndependent(ctx, name))
}

func unitToolDemand(ctx *RuntimeContext, needed NeededSet, ec *config.EffectiveConfig, defaultTC string) (binding, graphLimit build.ToolDemand) {
	if len(needed) == 0 {
		return build.CompilerTools, build.CompilerTools
	}
	allPackages, defaultToolchainPackages := build.NoCompilerTools, build.NoCompilerTools
	var hasIndependent bool
	for name := range needed {
		demand := packageToolDemand(ctx, name)
		hasIndependent = hasIndependent || demand == build.NoCompilerTools
		allPackages = allPackages.Including(demand)
		if ec.PackageToolchainWithDefault(name, defaultTC) == defaultTC {
			defaultToolchainPackages = defaultToolchainPackages.Including(demand)
		}
	}
	if hasIndependent {
		return defaultToolchainPackages, defaultToolchainPackages
	}
	return allPackages, build.CompilerTools
}

type unitToolchainBinding struct {
	Name       string
	Demand     build.ToolDemand
	GraphLimit build.ToolDemand
}

func resolveUnitToolchainBinding(ctx *RuntimeContext, needed NeededSet, ec *config.EffectiveConfig) unitToolchainBinding {
	tcName := ec.Toolchain()
	if tcName == "" {
		tcName = ResolveToolchainName(ctx.Config, ctx.ToolchainOverride, ctx.PreferredToolchain)
	}
	demand, graphLimit := unitToolDemand(ctx, needed, ec, tcName)
	return unitToolchainBinding{Name: tcName, Demand: demand, GraphLimit: graphLimit}
}

func unitToolchainBindingFromConfig(cfg *buildConfig) unitToolchainBinding {
	if cfg == nil {
		return unitToolchainBinding{Name: "host", Demand: build.CompilerTools, GraphLimit: build.CompilerTools}
	}
	return unitToolchainBinding{
		Name:       cmp.Or(cfg.TcName, "host"),
		Demand:     cfg.toolDemand,
		GraphLimit: cfg.defaultCompilerLimit,
	}
}

func resolveBuildConfigForNeeded(ctx *RuntimeContext, needed NeededSet, access toolchainAccess) (*buildConfig, error) {
	ec := evaluateForPackages(ctx, needed)
	if err := ec.BlockingError(); err != nil {
		return nil, err
	}
	if _, err := ec.ProjectPlatform(); err != nil {
		return nil, err
	}
	binding := resolveUnitToolchainBinding(ctx, needed, ec)
	tc, err := access.bind(ctx.toolchains(), binding.Name, binding.Demand)
	if err != nil {
		if access == installedTools {
			return nil, fmt.Errorf("%w; run 'vmake build --toolchain %s' first", err, binding.Name)
		}
		return nil, err
	}
	cfg := makeBuildConfig(ec, tc, binding.Name)
	cfg.toolDemand, cfg.defaultCompilerLimit = binding.Demand, binding.GraphLimit
	return cfg, nil
}

func makeBuildConfig(ec *config.EffectiveConfig, tc *toolchain.Toolchain, tcName string) *buildConfig {
	globalValues := ec.BuildGlobalValues()
	globalValues[api.ToolchainOptionName] = tcName
	platform, _ := ec.ProjectPlatform()

	return &buildConfig{
		Axes:         ec.BuildAxes(),
		TcName:       tcName,
		Tc:           tc,
		Platform:     platform,
		GlobalValues: globalValues,
	}
}

func resolveNeeded(ctx *RuntimeContext, logFilter, seal bool) (map[string]bool, error) {
	if logFilter {
		vlog.Info("")
		vlog.Info("Filtering dependencies...")
	}
	rootOverrides := configRootOverrides(ctx)
	if ctx != nil && ctx.DepGraph != nil && ctx.Resolver != nil && !ctx.depsFiltered {
		if _, err := evalTopologicalConfig(ctx, rootOverrides, logFilter); err != nil {
			return nil, err
		}
		if seal {
			ctx.depsFiltered = true
		}
	}

	neededSet, err := computeNeededForDeps(ctx.DepGraph, ctx.activeDeps, rootOverrides)
	if err != nil {
		return nil, err
	}
	if ctx != nil {
		ctx.activeNeeded = neededSet.Set
		ctx.invalidateConfigValues()
	}
	return neededSet.Set, nil
}

func evalTopologicalConfig(ctx *RuntimeContext, rootOverrides []string, log bool) (*config.EffectiveConfig, error) {
	ec, activeDeps, order, err := evalTopologicalConfigPure(ctx, rootOverrides, log)
	if err != nil {
		return nil, err
	}
	if ctx != nil {
		ctx.derivedOptions, ctx.derivedOwners = cloneEffectiveDerived(ec)
		ctx.activeDeps = activeDeps
		ctx.activeOrder = order
		ctx.invalidateConfigValues()
	}
	return ec, nil
}

func evalTopologicalConfigPure(ctx *RuntimeContext, rootOverrides []string, log bool) (*config.EffectiveConfig, map[string][]string, []string, error) {
	return evaluateTopology(ctx, rootOverrides, log, nil)
}
func evaluateTopology(ctx *RuntimeContext, rootOverrides []string, log bool, preview *config.Preview) (_ *config.EffectiveConfig, _ map[string][]string, _ []string, err error) {
	defer scriptcall.Recover(&err)
	if ctx == nil || ctx.DepGraph == nil || ctx.Resolver == nil {
		return nil, nil, nil, nil
	}

	initial, err := computeNeededForDeps(ctx.DepGraph, nil, rootOverrides)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(initial.Roots) == 0 {
		order, err := ctx.DepGraph.OrderWithDeps(nil)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("dependency cycle: %w", err)
		}
		return evaluateForPackages(ctx, nil), nil, order, nil
	}

	pkgDirs := packageSourceDirs(ctx)
	in := buildConfigEvalInputFor(ctx, nil, initial.Roots, true)
	in.Preview = preview
	in.DerivedOptions = nil
	in.DerivedOwners = nil
	in.FilterDeps = func(name string, values map[string]any, opts map[string]*api.Option) ([]string, error) {
		node := ctx.DepGraph.Packages[name]
		if node == nil || node.Pkg == nil {
			if node == nil {
				return nil, nil
			}
			return node.Deps, nil
		}
		deps, err := ctx.Resolver.FilterPackageDeps(name, values, opts)
		if err != nil {
			if valueErr := validateConditionConfig(ctx, name); valueErr != nil {
				return nil, valueErr
			}
			return nil, fmt.Errorf("%s: filter deps: %w", name, err)
		}
		if log && len(deps) > 0 {
			vlog.Verbose("  %s: deps=%v", name, deps)
		}
		return deps, nil
	}
	rawReqUnits := make(map[string][]string)
	rawCrossWrites := make(map[string][]crossUnitDerivedWrite)
	in.ConfigureDeps = func(name string, ec *config.EffectiveConfig, active map[string]bool) ([]config.DerivedWrite, error) {
		writes, units, cross, err := collectNodeConfigureDeps(ctx, name, ec, pkgDirs, active)
		if err != nil {
			return nil, err
		}
		if len(units) > 0 {
			rawReqUnits[name] = units
		}
		if len(cross) > 0 {
			rawCrossWrites[name] = cross
		}
		return writes, nil
	}

	ec, err := config.NewConfigEngine().Eval(in)
	if err != nil {
		return nil, nil, nil, err
	}
	activeDeps := ec.ActiveDeps()
	order, err := ctx.DepGraph.OrderWithDeps(activeDeps)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("dependency cycle: %w", err)
	}
	recordActiveCrossUnitFacts(ctx, ec, order, rawReqUnits, rawCrossWrites)
	return ec, activeDeps, order, nil
}

func mergedPackageAndGlobalOptions(pkgOpts, globalOpts map[string]*api.Option) map[string]*api.Option {
	if len(globalOpts) == 0 {
		return pkgOpts
	}
	merged := make(map[string]*api.Option, len(globalOpts)+len(pkgOpts))
	maps.Copy(merged, globalOpts)
	for k, opt := range pkgOpts {
		if opt != nil && opt.IsGlobal() {
			if _, ok := globalOpts[k]; ok {
				continue
			}
		}
		merged[k] = opt
	}
	return merged
}

func (r *runContext) toolsForPackage(name string) (*build.ResolvedTools, error) {
	if r.cfg == nil {
		return nil, nil
	}
	ec := r.ctx.Values()
	platform, err := ec.PackagePlatform(name)
	if err != nil {
		return nil, err
	}
	_, tools, err := r.bindPackageTools(name, ec.PackageToolchainWithDefault(name, r.cfg.TcName), platform)
	return tools, err
}

func canReachDependency(graph *resolver.Graph, activeDeps map[string][]string, from, target string) bool {
	if graph == nil || from == "" || target == "" || from == target {
		return false
	}
	visited := map[string]bool{from: true}
	queue := []string{from}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if graph.Packages[cur] == nil {
			continue
		}
		for _, dep := range depsForNode(graph, activeDeps, cur) {
			if dep == target {
				return true
			}
			if !visited[dep] {
				visited[dep] = true
				queue = append(queue, dep)
			}
		}
	}
	return false
}

func resolveDerivedOptions(ctx *RuntimeContext, needed NeededSet) (err error) {
	defer scriptcall.Recover(&err)
	if ctx == nil || ctx.DepGraph == nil || ctx.Resolver == nil {
		return nil
	}
	ctx.derivedOptions = make(map[string]map[string]any)
	ctx.derivedOwners = make(map[string]map[string]string)
	ctx.invalidateConfigValues()

	pkgDirs := packageSourceDirs(ctx)
	in := buildConfigEvalInput(ctx, needed, nil)
	rawReqUnits := make(map[string][]string)
	rawCrossWrites := make(map[string][]crossUnitDerivedWrite)
	in.ConfigureDeps = func(name string, ec *config.EffectiveConfig, active map[string]bool) ([]config.DerivedWrite, error) {
		writes, units, cross, err := collectNodeConfigureDeps(ctx, name, ec, pkgDirs, active)
		if err != nil {
			return nil, err
		}
		if len(units) > 0 {
			rawReqUnits[name] = units
		}
		if len(cross) > 0 {
			rawCrossWrites[name] = cross
		}
		return writes, nil
	}
	ec, err := config.NewConfigEngine().Eval(in)
	if err != nil {
		return err
	}
	recordActiveCrossUnitFacts(ctx, ec, ctx.packageOrder(), rawReqUnits, rawCrossWrites)
	ctx.derivedOptions, ctx.derivedOwners = cloneEffectiveDerived(ec)
	ctx.invalidateConfigValues()
	return nil
}

func recordActiveCrossUnitFacts(
	ctx *RuntimeContext,
	ec *config.EffectiveConfig,
	order []string,
	rawReqUnits map[string][]string,
	rawCrossWrites map[string][]crossUnitDerivedWrite,
) {
	if ctx == nil || ec == nil {
		return
	}
	activePkgs := ec.ActivePackages()
	var depUnits []string
	var crossWrites []crossUnitDerivedWrite
	for _, pkgName := range order {
		if activePkgs != nil && !activePkgs[pkgName] {
			continue
		}
		for _, u := range rawReqUnits[pkgName] {
			depUnits = appendUniqueString(depUnits, u)
		}
		crossWrites = append(crossWrites, rawCrossWrites[pkgName]...)
	}
	ctx.configDepUnits = depUnits
	ctx.crossUnitWrites = crossWrites
}

func resolvePreviewDerivedOptions(ctx *RuntimeContext) {
	if ctx == nil || ctx.DepGraph == nil || ctx.Resolver == nil {
		return
	}
	needed, err := computeReachable(ctx.DepGraph, configRootOverrides(ctx)...)
	if err != nil {
		return
	}
	_ = resolveDerivedOptions(ctx, needed)
}
