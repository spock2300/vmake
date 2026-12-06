package pipeline

import (
	"errors"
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

func allNeededAreHostPackages(ctx *RuntimeContext, needed NeededSet) bool {
	if ctx == nil || ctx.DepGraph == nil || len(needed) == 0 {
		return false
	}
	for name := range needed {
		if !isHostPackage(ctx, name) {
			return false
		}
	}
	return true
}

func resolveBuildConfigForNeeded(ctx *RuntimeContext, needed NeededSet, validate bool) (*buildConfig, error) {
	if _, err := ProjectPlatform(ctx); err != nil {
		return nil, err
	}
	tcName := ResolveToolchainName(ctx.Config, ctx.ToolchainOverride, ctx.PreferredToolchain)
	if allNeededAreHostPackages(ctx, needed) {
		tc, err := toolchain.GetManager().GetToolchain(tcName)
		if err != nil {
			if validate {
				return nil, fmt.Errorf("%w; run 'vmake build --toolchain %s' first", err, tcName)
			}
			return nil, err
		}
		return makeBuildConfig(ctx, tc, tcName), nil
	}
	return resolveBuildConfig(ctx, validate)
}

func resolveBuildConfig(ctx *RuntimeContext, validate bool) (*buildConfig, error) {
	if _, err := ProjectPlatform(ctx); err != nil {
		return nil, err
	}
	if !validate {
		tc, tcName, err := GetToolchain(ctx.Config, ctx.ToolchainOverride, ctx.PreferredToolchain)
		if err != nil {
			return nil, err
		}
		return makeBuildConfig(ctx, tc, tcName), nil
	}
	tcName := ResolveToolchainName(ctx.Config, ctx.ToolchainOverride, ctx.PreferredToolchain)
	tc, err := toolchain.GetManager().GetToolchain(tcName)
	if err != nil {
		return nil, fmt.Errorf("%w; run 'vmake build --toolchain %s' first", err, tcName)
	}
	if errs := toolchain.ValidateToolchain(tc); len(errs) > 0 {
		return nil, fmt.Errorf("invalid toolchain %q: %w; run 'vmake build --toolchain %s' first", tcName, errors.Join(errs...), tcName)
	}
	return makeBuildConfig(ctx, tc, tcName), nil
}

func makeBuildConfig(ctx *RuntimeContext, tc *toolchain.Toolchain, tcName string) *buildConfig {
	ec := evalEffectiveConfig(ctx, nil)
	globalValues := ec.GlobalValues()
	globalValues[api.ToolchainOptionName] = tcName
	platformValues := maps.Clone(globalValues)
	if ctx.chipProfile.Name != "" && chipTargetsApply(ctx.chipProfile, tcName) {
		fillTargetDefaults(platformValues, ctx.chipProfile.TargetOS, ctx.chipProfile.TargetTriple)
	}
	fillTargetDefaults(platformValues, tc.TargetOS, tc.TargetTriple)

	return &buildConfig{
		Axes:         api.ResolveBuildAxes(globalValues),
		TcName:       tcName,
		Tc:           tc,
		Platform:     platformFromValues(platformValues),
		GlobalValues: globalValues,
	}
}

func resolveNeeded(ctx *RuntimeContext, logFilter, freeze bool) (map[string]bool, error) {
	if logFilter {
		vlog.Info("")
		vlog.Info("Filtering dependencies...")
	}
	rootOverrides := configRootOverrides(ctx)
	if ctx != nil && ctx.DepGraph != nil && ctx.Resolver != nil && !ctx.DepGraph.IsFrozen() {
		if _, err := evalTopologicalConfig(ctx, rootOverrides, logFilter); err != nil {
			return nil, err
		}
	}

	if freeze && ctx != nil && ctx.DepGraph != nil {
		ctx.DepGraph.Freeze()
	}

	neededSet, err := computeNeededGraph(ctx.DepGraph, rootOverrides)
	if err != nil {
		return nil, err
	}
	return neededSet.Set, nil
}

func filterDependencies(ctx *RuntimeContext, log bool) error {
	if ctx == nil || ctx.DepGraph == nil || ctx.Resolver == nil || ctx.DepGraph.IsFrozen() {
		return nil
	}
	ec := evalEffectiveConfig(ctx, nil)
	globalValues := ec.GlobalValues()
	for _, name := range ctx.Resolver.GetOrder() {
		node := ctx.DepGraph.Packages[name]
		if node == nil || node.Pkg == nil {
			continue
		}
		options, err := ec.PackageValuesWithBase(name, globalValues)
		if err != nil {
			return err
		}
		pkgOpts := ctx.allOptions[name]
		opts := mergedPackageAndGlobalOptions(pkgOpts, ec.VisibleGlobalOptions(name))
		if err := ctx.Resolver.FilterDeps(name, options, opts); err != nil {
			return fmt.Errorf("%s: filter deps: %w", name, err)
		}
		if log && len(node.Deps) > 0 {
			vlog.Verbose("  %s: deps=%v", name, node.Deps)
		}
	}
	if err := ctx.Resolver.UpdateOrder(); err != nil {
		return fmt.Errorf("dependency cycle: %w", err)
	}
	return nil
}

func evalTopologicalConfig(ctx *RuntimeContext, rootOverrides []string, log bool) (_ *config.EffectiveConfig, err error) {
	defer scriptcall.Recover(&err)
	if ctx == nil || ctx.DepGraph == nil || ctx.Resolver == nil {
		return nil, nil
	}
	ctx.derivedOptions = make(map[string]map[string]any)
	ctx.derivedOwners = make(map[string]map[string]string)

	initial, err := computeNeededGraph(ctx.DepGraph, rootOverrides)
	if err != nil {
		return nil, err
	}
	if len(initial.Roots) == 0 {
		if err := ctx.Resolver.UpdateOrder(); err != nil {
			return nil, fmt.Errorf("dependency cycle: %w", err)
		}
		ec := evalEffectiveConfig(ctx, nil)
		ctx.effectiveConfig = ec
		return ec, nil
	}

	pkgDirs := packageSourceDirs(ctx)
	in := buildConfigEvalInput(ctx, nil, initial.Roots)
	in.FilterDeps = func(name string, values map[string]any, opts map[string]*api.Option) ([]string, error) {
		node := ctx.DepGraph.Packages[name]
		if node == nil || node.Pkg == nil {
			if node == nil {
				return nil, nil
			}
			return node.Deps, nil
		}
		if err := ctx.Resolver.FilterDeps(name, values, opts); err != nil {
			return nil, fmt.Errorf("%s: filter deps: %w", name, err)
		}
		if log && len(node.Deps) > 0 {
			vlog.Verbose("  %s: deps=%v", name, node.Deps)
		}
		return node.Deps, nil
	}
	in.ConfigureDeps = func(name string, ec *config.EffectiveConfig, active map[string]bool) ([]config.DerivedWrite, error) {
		return collectNodeConfigureDeps(ctx, name, ec, pkgDirs, active)
	}

	ec, err := config.NewConfigEngine().Eval(in)
	if err != nil {
		return nil, err
	}
	ctx.derivedOptions, ctx.derivedOwners = cloneEffectiveDerived(ec)
	ctx.effectiveConfig = ec
	if err := ctx.Resolver.UpdateOrder(); err != nil {
		return nil, fmt.Errorf("dependency cycle: %w", err)
	}
	return ec, nil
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
	tcName := resolvePkgToolchain(r.ctx, name, r.cfg.TcName)
	if isHostPackage(r.ctx, name) {
		return build.VoidHostTools(), nil
	}
	tc := r.cfg.Tc
	if tcName != r.cfg.TcName {
		var err error
		tc, err = toolchain.GetManager().SelectToolchain(tcName)
		if err != nil {
			return nil, err
		}
	}
	platform, err := PackagePlatform(r.ctx, name)
	if err != nil {
		return nil, err
	}
	return r.session.ResolveTools(tc, platform)
}

func canReachDependency(graph *resolver.Graph, from, target string) bool {
	if graph == nil || from == "" || target == "" || from == target {
		return false
	}
	visited := map[string]bool{from: true}
	queue := []string{from}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		node := graph.Packages[cur]
		if node == nil {
			continue
		}
		for _, dep := range node.Deps {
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

	pkgDirs := packageSourceDirs(ctx)
	in := buildConfigEvalInput(ctx, needed, nil)
	in.ConfigureDeps = func(name string, ec *config.EffectiveConfig, active map[string]bool) ([]config.DerivedWrite, error) {
		return collectNodeConfigureDeps(ctx, name, ec, pkgDirs, active)
	}
	ec, err := config.NewConfigEngine().Eval(in)
	if err != nil {
		return err
	}
	ctx.derivedOptions, ctx.derivedOwners = cloneEffectiveDerived(ec)
	ctx.effectiveConfig = ec
	return nil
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
