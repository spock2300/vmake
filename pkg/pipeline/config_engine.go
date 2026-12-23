package pipeline

import (
	"fmt"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func buildConfigEvalInput(ctx *RuntimeContext, needed NeededSet, roots []string) config.EvalInput {
	return buildConfigEvalInputFor(ctx, needed, roots, false)
}

func buildConfigEvalInputFor(ctx *RuntimeContext, needed NeededSet, roots []string, useEagerDeps bool) config.EvalInput {
	if needed == nil && len(roots) == 0 && !useEagerDeps && ctx != nil && len(ctx.activeNeeded) > 0 {
		needed = ctx.activeNeeded
	}
	in := config.EvalInput{
		Roots:            slices.Clone(roots),
		Active:           needed,
		DefaultToolchain: toolchain.GetManager().GetDefaultToolchain(),
		LookupToolchain:  lookupToolchainInfo,
	}
	if ctx == nil {
		return in
	}
	if len(ctx.evalTiers) > 0 && ctx.evalTiersCfg == ctx.Config {
		in.Tiers = ctx.evalTiers
	} else {
		in.Config = ctx.Config
	}
	in.GlobalOptions = ctx.facts().globalOptions
	in.ToolchainOverride = ctx.ToolchainOverride
	in.ChipProfiles = ctx.facts().chipProfiles
	in.DerivedOptions = ctx.derivedOptions
	in.DerivedOwners = ctx.derivedOwners

	pkgNames := make(map[string]bool)
	if ctx.DepGraph != nil {
		for name := range ctx.DepGraph.Packages {
			pkgNames[name] = true
		}
	}
	for name := range ctx.facts().options {
		pkgNames[name] = true
	}
	for name := range ctx.facts().rejectRules {
		pkgNames[name] = true
	}
	for name := range ctx.facts().pkgChipProfiles {
		pkgNames[name] = true
	}
	if ctx.Config != nil {
		for name := range ctx.Config.Entries {
			pkgNames[name] = true
		}
	}
	for name := range ctx.derivedOptions {
		pkgNames[name] = true
	}

	pkgs := make(map[string]config.PackageSchema, len(pkgNames))
	for name := range pkgNames {
		schema := config.PackageSchema{
			Name:        name,
			Host:        isHostPackage(ctx, name),
			Options:     ctx.facts().options[name],
			RejectRules: ctx.facts().rejectRules[name],
			ChipProfile: ctx.facts().pkgChipProfiles[name],
		}
		if ctx.DepGraph != nil {
			if node := ctx.DepGraph.Packages[name]; node != nil {
				schema.Local = node.IsLocal()
				if useEagerDeps {
					schema.Deps = slices.Clone(node.Deps)
				} else {
					schema.Deps = slices.Clone(ctx.packageDeps(name))
				}
			}
		} else if api.IsLocalPackageID(name) {
			schema.Local = true
		}
		pkgs[name] = schema
	}
	in.Packages = pkgs
	if useEagerDeps {
		if ctx.Resolver != nil {
			in.Order = ctx.Resolver.GetOrder()
		}
	} else {
		in.Order = ctx.packageOrder()
	}
	return in
}

func evaluateForPackages(ctx *RuntimeContext, needed NeededSet) *config.EffectiveConfig {
	in := buildConfigEvalInput(ctx, needed, nil)
	ec, _ := config.NewConfigEngine().Eval(in)
	return ec
}

func evalDisplayEffectiveConfig(ctx *RuntimeContext) *config.EffectiveConfig {
	if ctx == nil {
		return evaluateForPackages(nil, nil)
	}
	if ctx.Resolver != nil && ctx.DepGraph != nil {
		if ec, err := evalPreviewEffectiveConfig(*ctx, nil); err == nil && ec != nil {
			return ec
		}
	}
	return ctx.Values()
}

func (ctx *RuntimeContext) EffectiveConfig() *config.EffectiveConfig {
	return ctx.Values()
}

func collectNodeConfigureDeps(
	ctx *RuntimeContext,
	name string,
	ec *config.EffectiveConfig,
	pkgDirs map[string]*api.PkgDirs,
	needed map[string]bool,
) ([]config.DerivedWrite, error) {
	node := ctx.DepGraph.Packages[name]
	if node == nil || node.Pkg == nil || !api.BindPackageInfo(node.Pkg).HasConfigureDeps {
		return nil, nil
	}
	globalValues := ec.GlobalValues()
	vals, err := ec.PackageValuesWithBase(name, globalValues)
	if err != nil {
		return nil, err
	}
	pkgOpts := ctx.facts().options[name]
	opts := mergedPackageAndGlobalOptions(pkgOpts, ec.VisibleGlobalOptions(name))
	srcDir := ""
	if d := pkgDirs[name]; d != nil {
		srcDir = d.SourceDir
	}
	resolveTarget := func(dep string) (string, map[string]*api.Option, error) {
		targetPkg := canonicalPkgRef(ctx, name, dep)
		if ctx.DepGraph.Packages[targetPkg] == nil || (needed != nil && !needed[targetPkg]) {
			return "", nil, fmt.Errorf("%s: OnConfigureDeps target package %q is not an active dependency", name, dep)
		}
		if targetPkg == name || !canReachDependency(ctx.DepGraph, ec.ActiveDeps(), name, targetPkg) {
			return "", nil, fmt.Errorf("%s: OnConfigureDeps cannot configure %q because %s does not depend on it", name, targetPkg, name)
		}
		if err := checkPackageVisibility(ctx, name, targetPkg); err != nil {
			return "", nil, err
		}
		return targetPkg, ctx.facts().options[targetPkg], nil
	}
	platform, _ := ec.PackagePlatformWithBase(name, globalValues)
	phaseFacts, err := ctx.packagePhaseFacts(packagePhaseFactsInput{
		Phase:    api.BindPhaseConfigureDeps,
		Name:     name,
		Node:     node,
		Dirs:     api.PkgDirs{SourceDir: srcDir},
		Platform: platform,
	})
	if err != nil {
		return nil, err
	}
	resolveVisibleDepOption := func(depPkg, option string) (string, bool, error) {
		targetPkg, targetOpts, err := resolveTarget(depPkg)
		if err != nil {
			return "", false, err
		}
		opt := targetOpts[option]
		if opt == nil || opt.IsGlobal() || (opt.IsInternal() && packageContainerID(ctx, name) != packageContainerID(ctx, targetPkg)) {
			return "", false, nil
		}
		return targetPkg, true, nil
	}
	defs, err := api.BindEvalConfigureDeps(api.BindConfigureDepsInput{
		Facts:     phaseFacts,
		RecipeDir: srcDir,
		Values:    vals,
		Options:   opts,
		Lookup:    newConfigLookupWithEffective(ctx, ec, name, globalValues, nil),
		OptionExists: func(depPkg, option string) (bool, error) {
			_, ok, err := resolveVisibleDepOption(depPkg, option)
			return ok, err
		},
		OptionExplicit: func(depPkg, option string) (bool, error) {
			targetPkg, ok, err := resolveVisibleDepOption(depPkg, option)
			if err != nil || !ok {
				return false, err
			}
			return ec.IsPackageOptionExplicit(targetPkg, option), nil
		},
	})
	if err != nil {
		return nil, err
	}
	writes := make([]config.DerivedWrite, 0, len(defs))
	for _, def := range defs {
		targetPkg, targetOpts, err := resolveTarget(def.Dep)
		if err != nil {
			return nil, err
		}
		opt := targetOpts[def.Option]
		if opt == nil {
			return nil, fmt.Errorf("%s: OnConfigureDeps option %q not found in package %q", name, def.Option, targetPkg)
		}
		if opt.IsGlobal() {
			return nil, fmt.Errorf("%s: OnConfigureDeps cannot set global option %q on %q", name, def.Option, targetPkg)
		}
		if opt.IsInternal() && packageContainerID(ctx, name) != packageContainerID(ctx, targetPkg) {
			return nil, fmt.Errorf("%s: OnConfigureDeps cannot set internal option %q on %q (internal to container %q)", name, def.Option, targetPkg, packageContainerID(ctx, targetPkg))
		}
		normVal := api.NormalizeOptionValue(opt, def.Value)
		if err := api.ValidateOptionValue(opt, normVal); err != nil {
			return nil, fmt.Errorf("%s: OnConfigureDeps %s:%s: %w", name, targetPkg, def.Option, err)
		}
		writes = append(writes, config.DerivedWrite{
			TargetPkg: targetPkg,
			Option:    def.Option,
			Value:     normVal,
		})
	}
	return writes, nil
}

func cloneEffectiveDerived(ec *config.EffectiveConfig) (map[string]map[string]any, map[string]map[string]string) {
	if ec == nil {
		return nil, nil
	}
	return ec.DerivedOptions(), ec.DerivedOwners()
}
