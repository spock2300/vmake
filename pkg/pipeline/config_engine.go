package pipeline

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

type crossUnitDerivedWrite struct {
	TargetUnit string
	TargetPkg  string
	Option     string
	Value      any
	Owner      string
}

func buildConfigEvalInput(ctx *RuntimeContext, needed NeededSet, roots []string) config.EvalInput {
	return buildConfigEvalInputFor(ctx, needed, roots, false)
}

func buildConfigEvalInputFor(ctx *RuntimeContext, needed NeededSet, roots []string, useEagerDeps bool) config.EvalInput {
	if needed == nil && len(roots) == 0 && !useEagerDeps && ctx != nil && len(ctx.activeNeeded) > 0 {
		needed = ctx.activeNeeded
	}
	mgr := ctx.toolchains()
	in := config.EvalInput{
		Roots:            slices.Clone(roots),
		Active:           needed,
		DefaultToolchain: mgr.GetDefaultToolchain(),
		LookupToolchain: func(name string) config.ToolchainInfo {
			return lookupToolchainInfoFor(mgr, name)
		},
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
	in.SeedDerivedOptions = ctx.seedDerivedOptions
	in.SeedDerivedOwners = ctx.seedDerivedOwners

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
	for name := range ctx.seedDerivedOptions {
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

func isExplicitInUnitContext(targetCtx *RuntimeContext, pkgName, option string) bool {
	if targetCtx == nil {
		return false
	}
	if len(targetCtx.evalTiers) > 0 && targetCtx.evalTiersCfg == targetCtx.Config {
		for _, t := range targetCtx.evalTiers {
			if t.Config != nil && t.Config.HasExplicitOption(pkgName, option) {
				return true
			}
		}
		return false
	}
	return targetCtx.Config != nil && targetCtx.Config.HasExplicitOption(pkgName, option)
}

func collectNodeConfigureDeps(
	ctx *RuntimeContext,
	name string,
	ec *config.EffectiveConfig,
	pkgDirs map[string]*api.PkgDirs,
	needed map[string]bool,
) ([]config.DerivedWrite, []string, []crossUnitDerivedWrite, error) {
	node := ctx.DepGraph.Packages[name]
	if node == nil || node.Pkg == nil {
		return nil, nil, nil, nil
	}
	unitReqs := ctx.facts().unitRequires[name]
	hasCfgDeps := api.BindPackageInfo(node.Pkg).HasConfigureDeps
	if !hasCfgDeps && len(unitReqs) == 0 {
		return nil, nil, nil, nil
	}
	globalValues := ec.GlobalValues()
	vals, err := ec.PackageValuesWithBase(name, globalValues)
	if err != nil {
		return nil, nil, nil, err
	}
	pkgOpts := ctx.facts().options[name]
	opts := mergedPackageAndGlobalOptions(pkgOpts, ec.VisibleGlobalOptions(name))
	srcDir := ""
	if d := pkgDirs[name]; d != nil {
		srcDir = d.RecipeDir
	}

	var reqUnits []string
	reqUnitSet := make(map[string]bool)
	declaredUnitSet := make(map[string]bool)
	unitReachableCache := make(map[string]map[string]bool)
	for _, req := range unitReqs {
		for _, u := range req.Units {
			if u != "" && u != ctx.unitName {
				declaredUnitSet[u] = true
			}
		}
	}

	validateRequiredUnit := func(u string) error {
		if ctx.unitName == "" || ctx.peerUnits == nil {
			return fmt.Errorf("RequireUnit is only valid in multi-unit configurations")
		}
		if u == ctx.unitName {
			return fmt.Errorf("unit %q cannot require itself", u)
		}
		if ctx.peerUnits[u] == nil {
			return fmt.Errorf("unknown build unit %q (available: %s)", u, strings.Join(ctx.availUnitNames, ", "))
		}
		if !reqUnitSet[u] {
			reqUnitSet[u] = true
			reqUnits = append(reqUnits, u)
		}
		return nil
	}

	for _, req := range unitReqs {
		condRes, condErr := api.BindCondition(req.Condition, vals, opts)
		if condErr != nil {
			return nil, nil, nil, fmt.Errorf("package %s: RequireUnit: %w", name, condErr)
		}
		if !condRes.Matched {
			continue
		}
		for _, u := range req.Units {
			if err := validateRequiredUnit(u); err != nil {
				return nil, nil, nil, fmt.Errorf("package %s (RequireUnit): %w", name, err)
			}
		}
	}
	if !hasCfgDeps {
		return nil, reqUnits, nil, nil
	}

	resolveCrossTarget := func(dep string, allowMissingDeclaredPeer bool) (string, string, map[string]*api.Option, error) {
		if ctx.unitName == "" || ctx.peerUnits == nil {
			return "", "", nil, fmt.Errorf("%s: OnConfigureDeps cross-unit target %q is only valid in multi-unit configurations", name, dep)
		}
		rest := strings.TrimPrefix(dep, "@")
		targetUnit, rawPkg, ok := strings.Cut(rest, ":")
		targetUnit = strings.TrimSpace(targetUnit)
		rawPkg = strings.TrimSpace(rawPkg)
		if !ok || targetUnit == "" || rawPkg == "" {
			return "", "", nil, fmt.Errorf("%s: OnConfigureDeps invalid cross-unit package reference %q (expected @<unit>:<package>)", name, dep)
		}
		if !reqUnitSet[targetUnit] && !declaredUnitSet[targetUnit] {
			return "", "", nil, fmt.Errorf("%s: OnConfigureDeps cannot target unit %q without calling ctx.RequireUnit(%q) first", name, targetUnit, targetUnit)
		}
		peer := ctx.peerUnits[targetUnit]
		if peer == nil {
			if allowMissingDeclaredPeer && !reqUnitSet[targetUnit] && declaredUnitSet[targetUnit] {
				return "", "", nil, nil
			}
			return "", "", nil, fmt.Errorf("%s: OnConfigureDeps unknown build unit %q", name, targetUnit)
		}
		reach := unitReachableCache[targetUnit]
		if reach == nil {
			if n, rErr := computeNeededForDeps(ctx.DepGraph, nil, configRootOverrides(peer)); rErr == nil {
				reach = n.Set
			} else {
				reach = make(map[string]bool)
			}
			unitReachableCache[targetUnit] = reach
		}
		targetPkg := canonicalPkgRef(ctx, name, rawPkg)
		if ctx.DepGraph.Packages[targetPkg] == nil || !reach[targetPkg] {
			return "", "", nil, fmt.Errorf("%s: OnConfigureDeps target package %q is not reachable in unit %q", name, dep, targetUnit)
		}
		if err := checkPackageVisibility(ctx, name, targetPkg); err != nil {
			return "", "", nil, err
		}
		return targetUnit, targetPkg, ctx.facts().options[targetPkg], nil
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
		Phase:     api.BindPhaseConfigureDeps,
		Name:      name,
		Node:      node,
		Dirs:      api.PkgDirs{RecipeDir: srcDir},
		SourceDir: packageSourceTree(ctx, name, node),
		Platform:  platform,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	resolveVisibleDepOption := func(depPkg, option string) (string, string, bool, error) {
		var targetUnit, targetPkg string
		var targetOpts map[string]*api.Option
		var err error
		if strings.HasPrefix(depPkg, "@") {
			targetUnit, targetPkg, targetOpts, err = resolveCrossTarget(depPkg, true)
			if err == nil && targetPkg == "" {
				return "", "", false, nil
			}
		} else {
			targetPkg, targetOpts, err = resolveTarget(depPkg)
		}
		if err != nil {
			return "", "", false, err
		}
		opt := targetOpts[option]
		if opt == nil || opt.IsGlobal() || (opt.IsInternal() && packageContainerID(ctx, name) != packageContainerID(ctx, targetPkg)) {
			return "", "", false, nil
		}
		return targetUnit, targetPkg, true, nil
	}
	evalStart := time.Now()
	defs, err := api.BindEvalConfigureDeps(api.BindConfigureDepsInput{
		Facts:           phaseFacts,
		RecipeDir:       srcDir,
		Values:          vals,
		Options:         opts,
		Lookup:          newConfigLookupWithEffective(ctx, ec, name, globalValues, nil),
		CanonicalizeDep: func(dep string) string { return canonicalPkgRef(ctx, name, dep) },
		OptionExists: func(depPkg, option string) (bool, error) {
			_, _, ok, err := resolveVisibleDepOption(depPkg, option)
			return ok, err
		},
		OptionExplicit: func(depPkg, option string) (bool, error) {
			targetUnit, targetPkg, ok, err := resolveVisibleDepOption(depPkg, option)
			if err != nil || !ok {
				return false, err
			}
			if targetUnit != "" {
				return isExplicitInUnitContext(ctx.peerUnits[targetUnit], targetPkg, option), nil
			}
			return ec.IsPackageOptionExplicit(targetPkg, option), nil
		},
		RequireUnit: validateRequiredUnit,
	})
	if !ctx.isDraftTrial() {
		ctx.Workspace().ensureTimings().recordPhaseCallback("OnConfigureDeps", ctx.timingUnitLabel(), name, time.Since(evalStart))
	}
	if err != nil {
		return nil, nil, nil, err
	}
	writes := make([]config.DerivedWrite, 0, len(defs))
	var crossWrites []crossUnitDerivedWrite
	for _, def := range defs {
		var targetUnit, targetPkg string
		var targetOpts map[string]*api.Option
		if strings.HasPrefix(def.Dep, "@") {
			targetUnit, targetPkg, targetOpts, err = resolveCrossTarget(def.Dep, false)
		} else {
			targetPkg, targetOpts, err = resolveTarget(def.Dep)
		}
		if err != nil {
			return nil, nil, nil, err
		}
		opt := targetOpts[def.Option]
		if opt == nil {
			return nil, nil, nil, fmt.Errorf("%s: OnConfigureDeps option %q not found in package %q", name, def.Option, targetPkg)
		}
		if opt.IsGlobal() {
			return nil, nil, nil, fmt.Errorf("%s: OnConfigureDeps cannot set global option %q on %q", name, def.Option, targetPkg)
		}
		if opt.IsInternal() && packageContainerID(ctx, name) != packageContainerID(ctx, targetPkg) {
			return nil, nil, nil, fmt.Errorf("%s: OnConfigureDeps cannot set internal option %q on %q (internal to container %q)", name, def.Option, targetPkg, packageContainerID(ctx, targetPkg))
		}
		normVal := api.NormalizeOptionValue(opt, def.Value)
		if err := api.ValidateOptionValue(opt, normVal); err != nil {
			return nil, nil, nil, fmt.Errorf("%s: OnConfigureDeps %s:%s: %w", name, targetPkg, def.Option, err)
		}
		if targetUnit != "" {
			crossWrites = append(crossWrites, crossUnitDerivedWrite{
				TargetUnit: targetUnit,
				TargetPkg:  targetPkg,
				Option:     def.Option,
				Value:      normVal,
				Owner:      "@" + ctx.unitName + ":" + name,
			})
			continue
		}
		writes = append(writes, config.DerivedWrite{
			TargetPkg: targetPkg,
			Option:    def.Option,
			Value:     normVal,
		})
	}
	return writes, reqUnits, crossWrites, nil
}

func cloneEffectiveDerived(ec *config.EffectiveConfig) (map[string]map[string]any, map[string]map[string]string) {
	if ec == nil {
		return nil, nil
	}
	return ec.DerivedOptions(), ec.DerivedOwners()
}
