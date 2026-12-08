package pipeline

import (
	"slices"
	"sort"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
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

func collectUnitConsumers(ctx *RuntimeContext) map[string][]string {
	consumers := make(map[string][]string)
	plan, err := BuildMultiUnitPlan(ctx, BuildOptions{})
	if err != nil || plan == nil {
		return consumers
	}
	cache, err := plan.declareAllUnits(plan.Active, true)
	if err != nil || cache == nil {
		return consumers
	}
	for uName, decl := range cache.units {
		if decl == nil {
			continue
		}
		for _, dep := range decl.depUnits {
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
	if ctx == nil || ctx.Resolver == nil || ctx.DepGraph == nil || ctx.Config == nil {
		return nil
	}
	rawOptions := ctx.AllOptions()
	options := make(map[string]map[string]*api.Option, len(rawOptions))
	values := make(map[string]map[string]any, len(rawOptions))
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
		rawVals := config.GetEntry(ctx.Config, pkgName).Options
		if len(rawVals) > 0 {
			filtered := make(map[string]any, len(rawVals))
			for k, v := range rawVals {
				if _, ok := visible[k]; ok {
					filtered[k] = v
				}
			}
			values[pkgName] = filtered
		} else {
			values[pkgName] = map[string]any{}
		}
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
		if isHostPackageNode(node) {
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
		hasText := config.GetEntry(ctx.Config, pkgName).KConfig != ""
		for _, entry := range list {
			kconfig.InstallBuiltin(entry, hasText)
		}
		kconfigs[pkgName] = list
	}
	derived := filterVisibleOptionMap(ctx, rawOptions, ctx.DerivedOptions())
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
	var initialPreview config.Preview
	hasInitialPreview := false
	previewer := NewConfigPreviewer(ctx)
	if previewer != nil {
		if preview, ok := previewer(ctx.Config); ok {
			initialPreview = preview
			hasInitialPreview = true
		}
	}
	workbench := &config.Workbench{
		Packages:         packages,
		HostPackages:     hostPackages,
		Deps:             deps,
		Containers:       containers,
		PackageContainer: pkgContainer,
		Options:          options,
		Values:           values,
		DerivedOptions:   derived,
		BaseConfig:       ctx.Config.Clone(),
		CurrentToolchain: workbenchToolchain(ctx.Config, ctx.PreferredToolchain, initialPreview, hasInitialPreview),
		GlobalOptions:    ctx.GlobalOptions(),
		GlobalValues:     config.BuildGlobalValues(ctx.Config),
		ChipProfiles:     ctx.ChipProfiles(),
		KConfigs:         kconfigs,
		ConfigFile:       configFile,
		Description:      ctx.Config.Description,
		DisplayDefaults:  ToolchainTargetDefaults,
	}
	if previewer != nil {
		workbench.Preview = previewer
		if hasInitialPreview {
			workbench.FocusActive = true
			workbench.InitialPreview = initialPreview
		}
	}
	if ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit {
		resolved := ctx.ResolvedConfig
		workbench.MultiUnit = true
		workbench.Resolved = resolved
		workbench.BaseConfig = resolved.Leaf.Clone()
		workbench.Description = resolved.Leaf.Description
		workbench.Units = make([]*config.WorkbenchUnit, 0, len(resolved.Units))
		consumers := collectUnitConsumers(ctx)
		for _, u := range resolved.Units {
			uCtx := newUnitRuntimeContext(ctx, u)
			if err := Configure(uCtx); err != nil {
				continue
			}
			ResolveActiveChipForDisplay(uCtx)
			uWb := NewConfigWorkbench(uCtx)
			if uWb == nil {
				continue
			}
			uWb.Provenance = u.Provenance
			workbench.Units = append(workbench.Units, &config.WorkbenchUnit{
				Name:                u.Name,
				Install:             u.Install,
				Roots:               append([]string(nil), u.Roots...),
				Extends:             u.Extends,
				Consumers:           append([]string(nil), consumers[u.Name]...),
				Inherited:           u.Inherited,
				InheritedProvenance: u.InheritedProvenance,
				Workbench:           uWb,
				Provenance:          u.Provenance,
			})
		}
	}
	return workbench
}

func workbenchToolchain(cfg *config.ConfigFile, preferred string, preview config.Preview, hasPreview bool) string {
	var state config.ActiveChipState
	if hasPreview {
		state = preview.ActiveChip
	}
	tcName, _ := resolveToolchainFromChipState(cfg, "", preferred, state)
	return tcName
}
