package pipeline

import (
	"errors"
	"fmt"
	"maps"
	"sort"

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
	globalValues := ProjectGlobalValues(ctx)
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
		if err := convergeFilterAndDerivedOptions(ctx, rootOverrides, logFilter); err != nil {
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
	globalValues := ProjectGlobalValues(ctx)
	for _, name := range ctx.Resolver.GetOrder() {
		node := ctx.DepGraph.Packages[name]
		if node == nil || node.Pkg == nil {
			continue
		}
		var entryOpts map[string]any
		if ctx.Config != nil {
			entryOpts = config.GetEntry(ctx.Config, name).Options
		}
		options := mergeCfgVals(name, node, ctx, globalValues, entryOpts)
		pkgOpts := ctx.allOptions[name]
		opts := mergedPackageAndGlobalOptions(pkgOpts, visibleGlobalOptionsFor(node, pkgOpts, ctx.globalOptions))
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

func convergeFilterAndDerivedOptions(ctx *RuntimeContext, rootOverrides []string, log bool) (err error) {
	_, err = convergeFilterAndDerivedOptionsWithOwners(ctx, rootOverrides, log)
	return err
}

func convergeFilterAndDerivedOptionsWithOwners(ctx *RuntimeContext, rootOverrides []string, log bool) (_ map[string]map[string]string, err error) {
	defer scriptcall.Recover(&err)
	if ctx == nil || ctx.DepGraph == nil || ctx.Resolver == nil {
		return nil, nil
	}
	ctx.derivedOptions = make(map[string]map[string]any)
	derivedOwners := make(map[string]map[string]string)
	globalValues := ProjectGlobalValues(ctx)
	pkgDirs := packageSourceDirs(ctx)

	initial, err := computeNeededGraph(ctx.DepGraph, rootOverrides)
	if err != nil {
		return nil, err
	}
	if len(initial.Roots) == 0 {
		return derivedOwners, ctx.Resolver.UpdateOrder()
	}
	reachable := initial.Set

	inDegree := make(map[string]int, len(reachable))
	for name := range reachable {
		inDegree[name] = 0
	}
	for name := range reachable {
		if node := ctx.DepGraph.Packages[name]; node != nil {
			for _, dep := range node.Deps {
				if reachable[dep] {
					inDegree[dep]++
				}
			}
		}
	}

	processed := make(map[string]bool, len(reachable))
	for len(processed) < len(reachable) {
		var ready []string
		for name := range reachable {
			if !processed[name] && inDegree[name] == 0 {
				ready = append(ready, name)
			}
		}
		if len(ready) == 0 {
			break
		}
		sort.Strings(ready)

		for _, name := range ready {
			processed[name] = true
			node := ctx.DepGraph.Packages[name]
			oldDeps := append([]string(nil), node.Deps...)

			if node != nil && node.Pkg != nil {
				var entryOpts map[string]any
				if ctx.Config != nil {
					entryOpts = config.GetEntry(ctx.Config, name).Options
				}
				options := mergeCfgVals(name, node, ctx, globalValues, entryOpts)
				pkgOpts := ctx.allOptions[name]
				opts := mergedPackageAndGlobalOptions(pkgOpts, visibleGlobalOptionsFor(node, pkgOpts, ctx.globalOptions))
				if err := ctx.Resolver.FilterDeps(name, options, opts); err != nil {
					return nil, fmt.Errorf("%s: filter deps: %w", name, err)
				}
				if log && len(node.Deps) > 0 {
					vlog.Verbose("  %s: deps=%v", name, node.Deps)
				}
			}

			for _, oldDep := range oldDeps {
				if reachable[oldDep] {
					inDegree[oldDep]--
				}
			}

			still, err := computeNeededGraph(ctx.DepGraph, rootOverrides)
			if err != nil {
				return nil, err
			}
			stillReachable := still.Set
			for cand := range reachable {
				if !stillReachable[cand] && !processed[cand] {
					delete(reachable, cand)
					delete(inDegree, cand)
					if cNode := ctx.DepGraph.Packages[cand]; cNode != nil {
						for _, cDep := range cNode.Deps {
							if reachable[cDep] {
								inDegree[cDep]--
							}
						}
					}
				}
			}

			if node != nil && node.Pkg != nil && api.BindPackageHasConfigureDepsFuncs(node.Pkg) {
				if err := applyNodeConfigureDeps(ctx, name, node, globalValues, pkgDirs, stillReachable, derivedOwners); err != nil {
					return nil, err
				}
			}
		}
	}

	if err := ctx.Resolver.UpdateOrder(); err != nil {
		return nil, fmt.Errorf("dependency cycle: %w", err)
	}
	return derivedOwners, nil
}

func applyNodeConfigureDeps(
	ctx *RuntimeContext,
	name string,
	node *resolver.PackageNode,
	globalValues map[string]any,
	pkgDirs map[string]*api.PkgDirs,
	needed NeededSet,
	derivedOwners map[string]map[string]string,
) error {
	vals, valErr := PackageConfigValues(ctx, name, globalValues)
	if valErr != nil {
		return valErr
	}
	pkgOpts := ctx.allOptions[name]
	opts := mergedPackageAndGlobalOptions(pkgOpts, visibleGlobalOptionsFor(node, pkgOpts, ctx.globalOptions))
	srcDir := pkgDirs[name].SourceDir
	resolveTarget := func(dep string) (string, map[string]*api.Option, error) {
		targetPkg := canonicalPkgRef(ctx, name, dep)
		if ctx.DepGraph.Packages[targetPkg] == nil || (needed != nil && !needed[targetPkg]) {
			return "", nil, fmt.Errorf("%s: OnConfigureDeps target package %q is not an active dependency", name, dep)
		}
		if targetPkg == name || !canReachDependency(ctx.DepGraph, name, targetPkg) {
			return "", nil, fmt.Errorf("%s: OnConfigureDeps cannot configure %q because %s does not depend on it", name, targetPkg, name)
		}
		if err := checkPackageVisibility(ctx, name, targetPkg); err != nil {
			return "", nil, err
		}
		targetOpts := ctx.allOptions[targetPkg]
		if targetOpts == nil {
			if tNode := ctx.DepGraph.Packages[targetPkg]; tNode != nil && tNode.Pkg != nil {
				targetOpts = tNode.Pkg.GetOptions()
			}
		}
		return targetPkg, targetOpts, nil
	}
	depCtx := api.NewDepConfigContext(name, srcDir, vals, opts)
	api.BindSetDepConfigPackage(depCtx, node.Pkg)
	api.BindSetConfigLookup(&depCtx.ConfigAccessor, newConfigLookup(ctx, name, globalValues, nil))
	api.BindSetOptionExists(depCtx, func(depPkg, option string) (bool, error) {
		targetPkg, targetOpts, err := resolveTarget(depPkg)
		if err != nil {
			return false, err
		}
		opt := targetOpts[option]
		if opt == nil || opt.IsGlobal() {
			return false, nil
		}
		if opt.IsInternal() && packageContainerID(ctx, name) != packageContainerID(ctx, targetPkg) {
			return false, nil
		}
		return true, nil
	})
	api.BindPackageExecConfigureDepsFuncs(node.Pkg, srcDir, func(fn api.ConfigureDepsFunc) {
		fn(depCtx)
	})
	for _, def := range depCtx.Defaults() {
		targetPkg, targetOpts, err := resolveTarget(def.Dep)
		if err != nil {
			return err
		}
		opt := targetOpts[def.Option]
		if opt == nil {
			return fmt.Errorf("%s: OnConfigureDeps option %q not found in package %q", name, def.Option, targetPkg)
		}
		if opt.IsGlobal() {
			return fmt.Errorf("%s: OnConfigureDeps cannot set global option %q on %q", name, def.Option, targetPkg)
		}
		if opt.IsInternal() && packageContainerID(ctx, name) != packageContainerID(ctx, targetPkg) {
			return fmt.Errorf("%s: OnConfigureDeps cannot set internal option %q on %q (internal to container %q)", name, def.Option, targetPkg, packageContainerID(ctx, targetPkg))
		}
		normVal := api.NormalizeOptionValue(opt, def.Value)
		if err := api.ValidateOptionValue(opt, normVal); err != nil {
			return fmt.Errorf("%s: OnConfigureDeps %s:%s: %w", name, targetPkg, def.Option, err)
		}
		if prevPkg, hasPrev := derivedOwners[targetPkg][def.Option]; hasPrev && prevPkg != name {
			prevVal := ctx.derivedOptions[targetPkg][def.Option]
			if !api.ValuesEqual(prevVal, normVal) {
				return fmt.Errorf("conflicting OnConfigureDeps default for %s:%s: %s sets %v, %s sets %v", targetPkg, def.Option, prevPkg, prevVal, name, normVal)
			}
		}
		if ctx.derivedOptions[targetPkg] == nil {
			ctx.derivedOptions[targetPkg] = make(map[string]any)
			derivedOwners[targetPkg] = make(map[string]string)
		}
		ctx.derivedOptions[targetPkg][def.Option] = normVal
		derivedOwners[targetPkg][def.Option] = name
	}
	return nil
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
	derivedOwners := make(map[string]map[string]string)
	globalValues := ProjectGlobalValues(ctx)
	pkgDirs := packageSourceDirs(ctx)

	order := ctx.Resolver.GetOrder()
	for i := len(order) - 1; i >= 0; i-- {
		name := order[i]
		if needed != nil && !needed.Has(name) {
			continue
		}
		node := ctx.DepGraph.Packages[name]
		if node == nil || node.Pkg == nil || !api.BindPackageHasConfigureDepsFuncs(node.Pkg) {
			continue
		}
		if err := applyNodeConfigureDeps(ctx, name, node, globalValues, pkgDirs, needed, derivedOwners); err != nil {
			return err
		}
	}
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
