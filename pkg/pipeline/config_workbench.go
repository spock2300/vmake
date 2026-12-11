package pipeline

import (
	"slices"
	"sort"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func hostCompatibleOption(opt *api.Option) *api.Option {
	if opt == nil || opt.Type() != api.OptionChoice {
		return opt
	}
	mgr := toolchain.GetManager()
	var filtered []string
	for _, name := range opt.Values() {
		if name == "host" {
			filtered = append(filtered, name)
			continue
		}
		tc, err := mgr.GetToolchain(name)
		if err == nil && IsHostCompatibleToolchain(tc) {
			filtered = append(filtered, name)
		}
	}
	if len(filtered) == 0 {
		filtered = []string{"host"}
	}
	clone := *opt
	clone.SetValues(filtered...)
	return &clone
}

func filterVisibleDeps(ctx *RuntimeContext, deps []string) []string {
	var visible []string
	for _, dep := range deps {
		if checkPackageVisibility(ctx, "@local", dep) == nil {
			visible = append(visible, dep)
		}
	}
	return visible
}

func filterVisibleOptionMap[V any](ctx *RuntimeContext, allOptions map[string]map[string]*api.Option, raw map[string]map[string]V) map[string]map[string]V {
	out := make(map[string]map[string]V, len(raw))
	for pkgName, vals := range raw {
		if checkPackageVisibility(ctx, "@local", pkgName) != nil {
			continue
		}
		pkgOpts := allOptions[pkgName]
		filtered := make(map[string]V, len(vals))
		for optName, val := range vals {
			if opt := pkgOpts[optName]; opt != nil && isExternalInternalOption(ctx, pkgName, opt) {
				continue
			}
			filtered[optName] = val
		}
		if len(filtered) > 0 {
			out[pkgName] = filtered
		}
	}
	return out
}

func collectPlanConsumers(plan *MultiUnitPlan) map[string][]string {
	consumers := make(map[string][]string)
	if plan == nil {
		return consumers
	}
	decl := plan.newDeclarator(declaratorOptions{collectAllErrors: true})
	if err := decl.declareUnits(plan.Active); err != nil {
		return consumers
	}
	for uName, d := range decl.units {
		if d == nil {
			continue
		}
		for _, dep := range d.depUnits {
			if dep == "" || dep == uName {
				continue
			}
			consumers[dep] = append(consumers[dep], uName)
		}
	}
	for unit, list := range consumers {
		sort.Strings(list)
		consumers[unit] = slices.Compact(list)
	}
	return consumers
}

func NewConfigWorkbench(ctx *RuntimeContext) *config.Workbench {
	if ctx == nil {
		return nil
	}
	if ctx.ws == nil || ctx.ws.root == ctx {
		return ctx.Workspace().Workbench()
	}
	return buildConfigWorkbench(ctx)
}

func buildConfigWorkbench(ctx *RuntimeContext) *config.Workbench {
	if ctx == nil || ctx.Config == nil {
		return nil
	}
	if ctx.Resolver == nil || ctx.DepGraph == nil {
		return minimalWorkbench(ctx)
	}
	rawOptions := ctx.AllOptions()
	options := make(map[string]map[string]*api.Option, len(rawOptions))
	for pkgName, pkgOpts := range rawOptions {
		if checkPackageVisibility(ctx, "@local", pkgName) != nil {
			continue
		}
		isHost := isHostPackage(ctx, pkgName)
		visible := make(map[string]*api.Option, len(pkgOpts))
		for optName, opt := range pkgOpts {
			if isExternalInternalOption(ctx, pkgName, opt) {
				continue
			}
			if isHost {
				if optName == api.TargetOSOptionName || optName == api.TargetTripleOptionName {
					continue
				}
				if optName == api.ToolchainOptionName {
					opt = hostCompatibleOption(opt)
				}
			}
			visible[optName] = opt
		}
		if len(visible) == 0 {
			continue
		}
		options[pkgName] = visible
	}

	var packages []buildscript.Source
	hostPackages := make(map[string]bool)
	deps := make(map[string][]string)
	pkgContainer := make(map[string]string, len(ctx.DepGraph.Packages))
	for _, name := range ctx.Resolver.GetOrder() {
		node := ctx.DepGraph.Packages[name]
		if node == nil {
			continue
		}
		if checkPackageVisibility(ctx, "@local", name) != nil {
			continue
		}
		if isHostPackage(ctx, name) {
			hostPackages[name] = true
		}
		deps[name] = filterVisibleDeps(ctx, node.Deps)
		if node.Container != "" {
			pkgContainer[name] = node.Container
		}
		if node.IsLocal() && node.Source != nil {
			packages = append(packages, buildscript.Source{
				Name:      node.Source.Name,
				Container: node.Container,
				RelPath:   node.RelPath,
				Path:      node.Source.Path,
				Dir:       node.Source.Dir,
				Origin:    node.Source.Origin,
				Script:    node.Source.Script,
			})
		}
	}

	rawKConfigs := ctx.KConfigs()
	kconfigs := make(map[string][]*api.KConfigEntry, len(rawKConfigs))
	for pkgName, list := range rawKConfigs {
		if checkPackageVisibility(ctx, "@local", pkgName) != nil {
			continue
		}
		kconfigs[pkgName] = list
	}

	containers := make(map[string]config.WorkbenchContainer, len(ctx.DepGraph.Containers))
	for id, c := range ctx.DepGraph.Containers {
		if c == nil {
			continue
		}
		linkPath := ""
		if c.Link != nil {
			linkPath = c.Link.Path
		}
		containers[id] = config.WorkbenchContainer{
			ID:       c.ID,
			Kind:     c.Kind.String(),
			Version:  c.Version,
			Commit:   c.Commit,
			LinkPath: linkPath,
		}
	}

	configFile := ""
	if ctx.ConfigPath != "" {
		configFile = configFileFor(ctx.WorkDir, ctx.ConfigPath)
	}

	wb := &config.Workbench{
		Packages:         packages,
		HostPackages:     hostPackages,
		Deps:             deps,
		Containers:       containers,
		PackageContainer: pkgContainer,
		Options:          options,
		GlobalOptions:    ctx.GlobalOptions(),
		ChipProfiles:     ctx.ChipProfiles(),
		KConfigs:         kconfigs,
		ConfigFile:       configFile,
		Description:      ctx.Config.Description,
		DisplayDefaults:  ToolchainTargetDefaults,
	}

	if ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit {
		resolved := ctx.ResolvedConfig
		wb.MultiUnit = true
		wb.Resolved = resolved
		wb.LeafConfig = resolved.Leaf.Clone()
		wb.Description = resolved.Leaf.Description

		plan, err := buildMultiUnitPlan(ctx, BuildOptions{}, definitionOnly)
		consumers := map[string][]string{}
		if err == nil && plan != nil {
			consumers = collectPlanConsumers(plan)
		}

		wb.Scopes = make([]config.WorkbenchScope, 0, len(resolved.Units))
		for _, u := range resolved.Units {
			var uCtx *RuntimeContext
			if plan != nil && plan.Units[u.Name] != nil {
				uCtx = plan.Units[u.Name].Ctx
			} else {
				uCtx = newUnitRuntimeContext(ctx, u)
				if err := ApplyConfigured(uCtx); err != nil {
					continue
				}
			}
			ResolveActiveChipForDisplay(uCtx)
			wb.Scopes = append(wb.Scopes, buildWorkbenchScope(uCtx, rawOptions, u.Name, u.Install, u.Roots, u.Extends, consumers[u.Name], u.Inherited, u.Leaf.Clone()))
		}
		return wb
	}

	var inherited []config.ConfigTier
	var leafCfg *config.ConfigFile
	var extends string
	var roots []string

	if ctx.ResolvedConfig != nil && len(ctx.ResolvedConfig.Units) > 0 {
		u := ctx.ResolvedConfig.Units[0]
		wb.Resolved = ctx.ResolvedConfig
		wb.LeafConfig = ctx.ResolvedConfig.Leaf.Clone()
		wb.Description = ctx.ResolvedConfig.Leaf.Description
		inherited = u.Inherited
		leafCfg = u.Leaf.Clone()
		extends = u.Extends
		roots = append([]string(nil), u.Roots...)
	} else {
		wb.LeafConfig = ctx.Config.Clone()
		leafCfg = ctx.Config.Clone()
	}

	wb.Scopes = []config.WorkbenchScope{
		buildWorkbenchScope(ctx, rawOptions, config.DefaultUnitName, true, roots, extends, nil, inherited, leafCfg),
	}
	return wb
}

func buildWorkbenchScope(
	uCtx *RuntimeContext,
	rawOptions map[string]map[string]*api.Option,
	name string,
	install bool,
	roots []string,
	extends string,
	consumers []string,
	inherited []config.ConfigTier,
	leafCfg *config.ConfigFile,
) config.WorkbenchScope {
	previewer := NewConfigPreviewer(uCtx)
	var initialPreview config.Preview
	hasPreview := false
	if previewer != nil {
		if prev, ok := previewer(uCtx.Config); ok {
			initialPreview = prev
			hasPreview = true
		}
	}
	currentTC := initialPreview.Toolchain
	if !hasPreview {
		currentTC = uCtx.Values().Toolchain
	}
	return config.WorkbenchScope{
		Name:             name,
		Install:          install,
		Roots:            append([]string(nil), roots...),
		Extends:          extends,
		Consumers:        append([]string(nil), consumers...),
		Inherited:        inherited,
		LeafConfig:       leafCfg,
		DerivedOptions:   filterVisibleOptionMap(uCtx, rawOptions, uCtx.DerivedOptions()),
		CurrentToolchain: currentTC,
		InitialPreview:   initialPreview,
		FocusActive:      hasPreview,
		Preview:          previewer,
		InitialPresets:   uCtx.kconfigPresets,
	}
}

// minimalWorkbench is the shape a session gets when the context has no resolved
// dependency graph yet: same fields, no visibility filtering and no consumers.
func minimalWorkbench(ctx *RuntimeContext) *config.Workbench {
	wb := &config.Workbench{
		Options:       ctx.AllOptions(),
		GlobalOptions: ctx.GlobalOptions(),
		ChipProfiles:  ctx.ChipProfiles(),
		Description:   ctx.Config.Description,
		LeafConfig:    ctx.Config.Clone(),
	}
	leafCfg := ctx.Config.Clone()
	var inherited []config.ConfigTier
	var extends string
	var roots []string
	if ctx.ResolvedConfig != nil && len(ctx.ResolvedConfig.Units) > 0 {
		u := ctx.ResolvedConfig.Units[0]
		wb.Resolved = ctx.ResolvedConfig
		wb.LeafConfig = ctx.ResolvedConfig.Leaf.Clone()
		wb.Description = ctx.ResolvedConfig.Leaf.Description
		inherited = u.Inherited
		leafCfg = u.Leaf.Clone()
		extends = u.Extends
		roots = append([]string(nil), u.Roots...)
	}
	wb.Scopes = []config.WorkbenchScope{
		buildWorkbenchScope(ctx, wb.Options, config.DefaultUnitName, true, roots, extends, nil, inherited, leafCfg),
	}
	return wb
}
