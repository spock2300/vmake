package pipeline

import (
	"fmt"
	"maps"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func buildConfigEvalInput(ctx *RuntimeContext, needed NeededSet, roots []string) config.EvalInput {
	in := config.EvalInput{
		Roots:                   slices.Clone(roots),
		Active:                  needed,
		DefaultToolchain:        toolchain.GetManager().GetDefaultToolchain(),
		ChipTargetsApply:        chipTargetsApply,
		ToolchainTargetDefaults: toolchainTargetDefaults,
	}
	if ctx == nil {
		return in
	}
	in.Config = ctx.Config
	in.GlobalOptions = ctx.globalOptions
	in.ToolchainOverride = ctx.ToolchainOverride
	in.PreferredToolchain = ctx.PreferredToolchain
	in.ChipProfile = ctx.chipProfile
	in.ChipOwner = ctx.chipOwner
	in.DerivedOptions = ctx.derivedOptions
	in.DerivedOwners = ctx.derivedOwners

	pkgNames := make(map[string]bool)
	if ctx.DepGraph != nil {
		for name := range ctx.DepGraph.Packages {
			pkgNames[name] = true
		}
	}
	for name := range ctx.allOptions {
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
			Name:    name,
			Host:    isHostPackage(ctx, name),
			Options: ctx.allOptions[name],
		}
		if ctx.DepGraph != nil {
			if node := ctx.DepGraph.Packages[name]; node != nil {
				schema.Local = node.IsLocal()
				schema.Deps = slices.Clone(node.Deps)
			}
		} else if api.IsLocalPackageID(name) {
			schema.Local = true
		}
		pkgs[name] = schema
	}
	in.Packages = pkgs
	if ctx.Resolver != nil {
		in.Order = ctx.Resolver.GetOrder()
	}
	return in
}

func evalEffectiveConfig(ctx *RuntimeContext, needed NeededSet) *config.EffectiveConfig {
	in := buildConfigEvalInput(ctx, needed, nil)
	ec, _ := config.NewConfigEngine().Eval(in)
	return ec
}

func evalEffectiveConfigForApply(ctx *RuntimeContext, needed NeededSet) *config.EffectiveConfig {
	in := buildConfigEvalInput(ctx, needed, nil)
	profile := in.ChipProfile
	if profile.Name == "" && ctx != nil {
		resolved := false
		if needed != nil && ctx.Resolver != nil && ctx.DepGraph != nil {
			if candidate, _, err := neededChipProfile(ctx, needed); err == nil && candidate.Name != "" {
				profile, resolved = candidate, true
			}
		}
		if !resolved {
			profile, _ = selectedChipProfile(ctx)
		}
	}
	in.ChipProfile = profile
	if in.PreferredToolchain == "" {
		in.PreferredToolchain = profile.PreferredToolchain
	}
	ec, _ := config.NewConfigEngine().Eval(in)
	return ec
}

func (ctx *RuntimeContext) EffectiveConfig() *config.EffectiveConfig {
	return evalEffectiveConfig(ctx, nil)
}

func collectNodeConfigureDeps(
	ctx *RuntimeContext,
	name string,
	ec *config.EffectiveConfig,
	pkgDirs map[string]*api.PkgDirs,
	needed map[string]bool,
) ([]config.DerivedWrite, error) {
	node := ctx.DepGraph.Packages[name]
	if node == nil || node.Pkg == nil || !api.BindPackageHasConfigureDepsFuncs(node.Pkg) {
		return nil, nil
	}
	globalValues := ec.GlobalValues()
	vals, err := ec.PackageValuesWithBase(name, globalValues)
	if err != nil {
		return nil, err
	}
	pkgOpts := ctx.allOptions[name]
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
		if targetPkg == name || !canReachDependency(ctx.DepGraph, name, targetPkg) {
			return "", nil, fmt.Errorf("%s: OnConfigureDeps cannot configure %q because %s does not depend on it", name, targetPkg, name)
		}
		if err := checkPackageVisibility(ctx, name, targetPkg); err != nil {
			return "", nil, err
		}
		return targetPkg, ctx.allOptions[targetPkg], nil
	}
	depCtx := api.NewDepConfigContext(name, srcDir, vals, opts)
	api.BindSetDepConfigPackage(depCtx, node.Pkg)
	api.BindSetConfigLookup(&depCtx.ConfigAccessor, newConfigLookupWithEffective(ctx, ec, name, globalValues, nil))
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
	api.BindSetOptionExplicit(depCtx, func(depPkg, option string) (bool, error) {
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
		return ec.IsPackageOptionExplicit(targetPkg, option), nil
	})
	api.BindPackageExecConfigureDepsFuncs(node.Pkg, srcDir, func(fn api.ConfigureDepsFunc) {
		fn(depCtx)
	})
	defs := depCtx.Defaults()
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

func mergeGlobalValuesCopy(base map[string]any, fallback *config.EffectiveConfig) map[string]any {
	if base != nil {
		return maps.Clone(base)
	}
	if fallback != nil {
		return fallback.GlobalValues()
	}
	return nil
}
