package pipeline

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/spock2300/vmake/internal/quiet"
	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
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

func collectPlanActivity(plan *MultiUnitPlan) (map[string]bool, map[string][]string) {
	inactive := make(map[string]bool)
	consumers := make(map[string][]string)
	if plan == nil {
		return inactive, consumers
	}
	decl := plan.newDeclarator(declaratorOptions{collectAllErrors: true})
	if err := plan.resolveActiveClosure(decl); err != nil {
		return inactive, consumers
	}
	for _, uName := range plan.Inactive {
		inactive[uName] = true
	}
	for _, uName := range plan.Active {
		d := decl.units[uName]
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
	return inactive, consumers
}

func collectPlanConsumers(plan *MultiUnitPlan) map[string][]string {
	_, consumers := collectPlanActivity(plan)
	return consumers
}

func hasConfigurablePkgOptions(pkgOpts map[string]*api.Option, pkgKConfigs []*api.KConfigEntry) bool {
	if len(pkgKConfigs) > 0 {
		return true
	}
	for _, opt := range pkgOpts {
		if opt != nil && !opt.IsGlobal() {
			return true
		}
	}
	return false
}

func pkgHasConditionalRequires(node *resolver.PackageNode) bool {
	if node == nil || node.Pkg == nil {
		return false
	}
	conditional := false
	api.BindVisitRequires(node.Pkg, func(_ string, c api.Condition, branch string) {
		if conditional {
			return
		}
		if branch != "" {
			conditional = true
			return
		}
		if res, err := api.BindCondition(c, nil, nil); err != nil || res.Op != "" {
			conditional = true
		}
	})
	return conditional
}

func unitStaticVisiblePackages(ctx *RuntimeContext, roots []string) map[string]bool {
	if ctx == nil || ctx.DepGraph == nil {
		return nil
	}
	needed, err := computeNeededForDeps(ctx.DepGraph, nil, roots)
	if err != nil {
		return nil
	}
	allowed := make(map[string]bool, len(needed.Set))
	for pkg := range needed.Set {
		if checkPackageVisibility(ctx, "@local", pkg) == nil {
			allowed[pkg] = true
		}
	}
	return allowed
}

func unitActivityRefresher(root *RuntimeContext) config.UnitActivityRefresher {
	template := newUnitRuntimeContext(root, &config.ResolvedUnit{})
	template.Resolver = root.Resolver.EvaluationView()
	static := *template.ws
	static.root = nil
	template.ws = &static
	return func(next *config.ResolvedProjectConfig) (inactive map[string]bool, consumers map[string][]string) {
		defer func() {
			if recover() != nil {
				inactive = make(map[string]bool)
				consumers = make(map[string][]string)
			}
		}()
		defer quiet.ProbeScope(true, true)()
		if next == nil || !next.MultiUnit {
			return nil, nil
		}
		work := newUnitRuntimeContext(template, &config.ResolvedUnit{Config: next.Leaf})
		bindDraftWorkspace(work)
		work.Context, work.ResolvedConfig = context.Background(), next
		if err := ApplyConfigured(work); err != nil {
			return nil, nil
		}
		plan, err := buildMultiUnitPlan(work, BuildOptions{}, definitionOnly)
		if err != nil {
			return nil, nil
		}
		return collectPlanActivity(plan)
	}
}

func (ctx *RuntimeContext) editSession() *config.ConfigSession {
	return config.NewSession(buildConfigWorkbench(ctx, false).SessionInput())
}

func mentionsPrivate(message, key string, public map[string][]string) bool {
	if key == "" {
		return true
	}
	for {
		before, rest, found := strings.Cut(message, key)
		if !found {
			return false
		}
		if !strings.Contains(key, "/") {
			const ident = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_"
			if (before == "" || strings.IndexByte(ident, before[len(before)-1]) < 0) && (rest == "" || strings.IndexByte(ident, rest[0]) < 0) {
				return true
			}
			message = rest
			continue
		}
		suffix := rest
		if n := strings.IndexAny(rest, " \t\r\n:,;()[]{}'\"="); n >= 0 {
			suffix = rest[:n]
		}
		if _, ok := public[key+suffix]; suffix == "" || !ok {
			return true
		}
		message = rest
	}
}

func buildConfigWorkbench(ctx *RuntimeContext, interactive bool) *config.Workbench {
	if ctx == nil || ctx.Config == nil {
		return nil
	}
	if !interactive || ctx.Resolver == nil || ctx.DepGraph == nil {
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

	var packages []config.WorkbenchPackage
	pkgDescriptions := make(map[string]string, len(ctx.DepGraph.Packages))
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
		if node.Pkg != nil && node.Pkg.Description() != "" {
			pkgDescriptions[name] = node.Pkg.Description()
		}
		if isHostPackage(ctx, name) {
			hostPackages[name] = true
		}
		deps[name] = filterVisibleDeps(ctx, node.Deps)
		if node.Container != "" {
			pkgContainer[name] = node.Container
		}
		if node.IsLocal() && node.Source != nil {
			packages = append(packages, config.WorkbenchPackage{
				Name:   node.Source.Name,
				Origin: node.Source.Origin,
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
	var exportedPackages []string
	seenExports := make(map[string]bool)
	for _, id := range slices.Sorted(maps.Keys(ctx.DepGraph.Containers)) {
		c := ctx.DepGraph.Containers[id]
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
		if !c.IsLocal() && c.Manifest != nil && c.Manifest.HasExports() {
			for _, expKey := range c.Manifest.ExportNames() {
				pkgID := id
				if expKey != "." && expKey != "" {
					pkgID = id + "/" + expKey
				}
				if !seenExports[pkgID] {
					seenExports[pkgID] = true
					exportedPackages = append(exportedPackages, pkgID)
				}
				if pkgContainer[pkgID] == "" {
					pkgContainer[pkgID] = id
				}
			}
		}
	}
	slices.Sort(exportedPackages)

	configFile := ""
	if ctx.ConfigPath != "" {
		configFile = configFileFor(ctx.WorkDir, ctx.ConfigPath)
	}

	graph := ctx.DepGraph
	var private []string
	for pkg, node := range graph.Packages {
		if _, ok := deps[pkg]; !ok {
			private = append(private, pkg)
			if node != nil && node.RelPath != "" {
				private = append(private, "//"+node.RelPath)
			}
			continue
		}
		for key, opt := range rawOptions[pkg] {
			if isExternalInternalOption(ctx, pkg, opt) {
				private = append(private, key)
			}
		}
	}
	wb := &config.Workbench{
		PublicDiagnostic: func(message string) string {
			for _, key := range private {
				if mentionsPrivate(message, key, deps) {
					if strings.HasSuffix(message, ": cannot check without a materialized source tree") {
						return "cannot check a private package without a materialized source tree"
					}
					if target, _, ok := strings.Cut(message, ": "); ok && strings.HasPrefix(target, "conflicting OnConfigureDeps default for ") {
						if !slices.ContainsFunc(private, func(k string) bool { return mentionsPrivate(target, k, deps) }) {
							return target + ": private dependency involved"
						}
					}
					return "configuration issue in a private package or option"
				}
			}
			return message
		},
		ValidateEdit: func(pkg, key string, value any) error {
			if hostPackages[pkg] {
				return checkHostOption(pkg, key, value)
			}
			return nil
		},
		Check:               draftChecker(ctx),
		RefreshUnitActivity: unitActivityRefresher(ctx),
		LoadExportedPackage: exportedPackageLoader(ctx, pkgContainer, pkgDescriptions, options),
		Dependencies: sync.OnceValue(func() *config.DependencyIndex {
			return config.NewDependencyIndex(deps, func(name string, add func(string, api.Condition, string)) {
				node := graph.Packages[name]
				api.BindVisitRequires(node.Pkg, func(ref string, c api.Condition, branch string) {
					add(graph.CanonicalPackageRef(node.Container, ref), c, branch)
				})
			})
		}),
		Packages:            packages,
		ExportedPackages:    exportedPackages,
		PackageDescriptions: pkgDescriptions,
		HostPackages:        hostPackages,
		Deps:                deps,
		Containers:          containers,
		PackageContainer:    pkgContainer,
		Options:             options,
		GlobalOptions:       ctx.GlobalOptions(),
		ChipProfiles:        ctx.ChipProfiles(),
		KConfigs:            kconfigs,
		ConfigFile:          configFile,
		Description:         ctx.Config.Description,
		DisplayDefaults:     ToolchainTargetDefaults,
		Eval:                workbenchEvaluator(ctx, options),
	}

	if ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit {
		resolved := ctx.ResolvedConfig
		wb.MultiUnit = true
		wb.Resolved = resolved
		wb.LeafConfig = resolved.Leaf.Clone()
		wb.Description = resolved.Leaf.Description

		work := *ctx
		bindDraftWorkspace(&work)
		plan, _ := buildMultiUnitPlan(&work, BuildOptions{}, definitionOnly)
		inactiveUnits, consumers := collectPlanActivity(plan)
		absorbingUnits := make(map[string][]string)
		derivedWarningUnits := make(map[string][]string)
		derivedWarningOptUnits := make(map[string]map[string][]string)

		wb.Scopes = make([]config.WorkbenchScope, 0, len(resolved.Units)+1)
		for _, u := range resolved.Units {
			allowed := unitStaticVisiblePackages(ctx, u.Roots)
			var uCtx *RuntimeContext
			if plan != nil && plan.Units[u.Name] != nil {
				uCtx = plan.Units[u.Name].Ctx
			} else {
				uCtx = newUnitRuntimeContext(ctx, u)
				if err := ApplyConfigured(uCtx); err != nil {
					for _, pkg := range slices.Sorted(maps.Keys(allowed)) {
						absorbingUnits[pkg] = append(absorbingUnits[pkg], u.Name)
					}
					wb.Scopes = append(wb.Scopes, config.WorkbenchScope{
						Name:            u.Name,
						InactiveUnit:    inactiveUnits[u.Name],
						Install:         u.Install,
						Roots:           u.Roots,
						Extends:         u.Extends,
						AllowedPackages: allowed,
						Inherited:       u.Inherited,
						LeafConfig:      u.Leaf,
						DisabledReason:  err.Error(),
					})
					continue
				}
			}
			ResolveActiveChipForDisplay(uCtx)
			scope := buildWorkbenchScope(uCtx, rawOptions, u.Name, u.Install, u.Roots, u.Extends, u.Inherited, u.Leaf.Clone())
			scope.InactiveUnit = inactiveUnits[u.Name]
			scope.Consumers = consumers[u.Name]
			scope.AllowedPackages = allowed
			activeInUnit := scope.InitialPreview.ActivePackages
			if len(activeInUnit) == 0 {
				activeInUnit = allowed
			}
			for _, pkg := range slices.Sorted(maps.Keys(activeInUnit)) {
				if allowed != nil && !allowed[pkg] {
					continue
				}
				absorbingUnits[pkg] = append(absorbingUnits[pkg], u.Name)
			}
			derivedMap := scope.InitialPreview.DerivedOptions
			if derivedMap == nil {
				derivedMap = scope.DerivedOptions
			}
			for pkg, pkgDerived := range derivedMap {
				if (allowed != nil && !allowed[pkg]) || (len(activeInUnit) > 0 && !activeInUnit[pkg]) {
					continue
				}
				hasAny := false
				for optName, dv := range pkgDerived {
					if dv == nil {
						continue
					}
					hasAny = true
					if derivedWarningOptUnits[pkg] == nil {
						derivedWarningOptUnits[pkg] = make(map[string][]string)
					}
					derivedWarningOptUnits[pkg][optName] = append(derivedWarningOptUnits[pkg][optName], u.Name)
				}
				if hasAny {
					derivedWarningUnits[pkg] = append(derivedWarningUnits[pkg], u.Name)
				}
			}
			wb.Scopes = append(wb.Scopes, scope)
		}

		for pkg, list := range absorbingUnits {
			sort.Strings(list)
			absorbingUnits[pkg] = slices.Compact(list)
		}
		for pkg, list := range derivedWarningUnits {
			sort.Strings(list)
			derivedWarningUnits[pkg] = slices.Compact(list)
		}
		for pkg, sub := range derivedWarningOptUnits {
			for optName, list := range sub {
				sort.Strings(list)
				derivedWarningOptUnits[pkg][optName] = slices.Compact(list)
			}
		}

		sharedAllowed := make(map[string]bool)
		for pkg, units := range absorbingUnits {
			if len(units) >= 2 && hasConfigurablePkgOptions(options[pkg], kconfigs[pkg]) && !pkgHasConditionalRequires(graph.Packages[pkg]) {
				sharedAllowed[pkg] = true
			}
		}
		if resolved.Shared != nil {
			for _, cfg := range []*config.ConfigFile{resolved.Shared.Config, resolved.Shared.Leaf} {
				if cfg == nil {
					continue
				}
				for pkg := range cfg.Entries {
					if checkPackageVisibility(ctx, "@local", pkg) == nil {
						sharedAllowed[pkg] = true
					}
				}
			}
		}
		var sharedInherited []config.ConfigTier
		var sharedLeaf *config.ConfigFile
		sharedDisabled := ""
		if resolved.Shared != nil {
			sharedInherited = resolved.Shared.Inherited
			sharedLeaf = resolved.Shared.Leaf.Clone()
			sharedCheckCtx := *ctx
			sharedCheckCtx.Config = resolved.Shared.Config
			if err := validateConfigVisibility(&sharedCheckCtx); err != nil {
				sharedDisabled = err.Error()
			}
		}
		if sharedDisabled == "" && len(wb.Scopes) > 0 && !slices.ContainsFunc(wb.Scopes, func(sc config.WorkbenchScope) bool { return sc.DisabledReason == "" }) {
			sharedDisabled = wb.Scopes[0].DisabledReason
		}
		wb.Scopes = append(wb.Scopes, config.WorkbenchScope{
			DisabledReason:            sharedDisabled,
			Name:                      config.SharedScopeName,
			IsShared:                  true,
			Inherited:                 sharedInherited,
			LeafConfig:                sharedLeaf,
			AllowedPackages:           sharedAllowed,
			AbsorbingUnits:            absorbingUnits,
			DerivedWarningUnits:       derivedWarningUnits,
			DerivedWarningOptionUnits: derivedWarningOptUnits,
			FocusActive:               true,
		})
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
		buildWorkbenchScope(ctx, rawOptions, config.DefaultUnitName, true, roots, extends, inherited, leafCfg),
	}
	return wb
}

func exportedPackageLoader(
	ctx *RuntimeContext,
	pkgContainer map[string]string,
	pkgDescriptions map[string]string,
	loadedOptions map[string]map[string]*api.Option,
) func(string) config.ExportedPackagePreview {
	graph := ctx.DepGraph
	res := ctx.Resolver
	trustChecker := ctx.TrustChecker
	var mu sync.Mutex
	cache := make(map[string]config.ExportedPackagePreview)

	return func(pkgID string) (out config.ExportedPackagePreview) {
		mu.Lock()
		if cached, ok := cache[pkgID]; ok {
			mu.Unlock()
			return cached
		}
		mu.Unlock()

		cID := pkgContainer[pkgID]
		out = config.ExportedPackagePreview{
			Package:    pkgID,
			Container:  cID,
			AddSnippet: fmt.Sprintf("p.AddRequires(%q)", pkgID),
		}
		defer func() {
			mu.Lock()
			cache[pkgID] = out
			mu.Unlock()
		}()

		if graph == nil || res == nil {
			out.Err = fmt.Errorf("dependency graph unavailable")
			return out
		}
		if graph.Packages[pkgID] != nil {
			out.Description = pkgDescriptions[pkgID]
			out.Options = loadedOptions[pkgID]
			return out
		}
		src, err := res.LoadExportedPackageSource(cID, pkgID)
		if err != nil {
			out.Err = err
			return out
		}

		defer scriptcall.Recover(&out.Err)
		defer quiet.ProbeScope(true, true)()
		pkg, err := buildscript.InspectBuildScript(src, trustChecker)
		if err != nil {
			out.Err = err
			return out
		}
		out.Description = pkg.Description()
		cfgRes, err := api.BindEvalConfig(pkg, pkgID, src.Dir)
		if err != nil {
			out.Err = err
			return out
		}
		if len(cfgRes.Options) > 0 {
			opts := make(map[string]*api.Option, len(cfgRes.Options))
			for k, opt := range cfgRes.Options {
				if opt == nil || opt.IsGlobal() || opt.IsInternal() {
					continue
				}
				opts[k] = opt
			}
			if len(opts) > 0 {
				out.Options = opts
			}
		}
		return out
	}
}

func workbenchEvaluator(ctx *RuntimeContext, options map[string]map[string]*api.Option) config.EvalFunc {
	base := buildConfigEvalInput(ctx, nil, nil)
	for name, schema := range base.Packages {
		if checkPackageVisibility(ctx, "@local", name) != nil {
			delete(base.Packages, name)
			continue
		}
		schema.Options = options[name]
		base.Packages[name] = schema
	}
	input := config.EvalInput{Packages: base.Packages, LookupToolchain: base.LookupToolchain, DefaultToolchain: base.DefaultToolchain, ToolchainOverride: base.ToolchainOverride}
	return func(leaf *config.ConfigFile, scope config.ScopeInput) (*config.EffectiveConfig, error) {
		return scope.Evaluate(leaf, input)
	}
}

func buildWorkbenchScope(
	uCtx *RuntimeContext,
	rawOptions map[string]map[string]*api.Option,
	name string,
	install bool,
	roots []string,
	extends string,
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
		currentTC = uCtx.Values().Toolchain()
	}
	return config.WorkbenchScope{
		Name:             name,
		Install:          install,
		Roots:            append([]string(nil), roots...),
		Extends:          extends,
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

func bindDraftWorkspace(work *RuntimeContext) {
	static := work.Workspace()
	ws := *static
	ws.draftCheck = true
	facts := cloneStaticFacts(static.staticFacts)
	facts.kconfigs = make(map[string][]*api.KConfigEntry, len(static.staticFacts.kconfigs))
	for pkg, entries := range static.staticFacts.kconfigs {
		facts.kconfigs[pkg] = api.BindCloneKConfigs(entries)
	}
	ws.staticFacts = facts
	ws.root = work
	work.ws = &ws
	work.staticFacts = facts
}

func draftChecker(root *RuntimeContext) config.DraftChecker {
	template := newUnitRuntimeContext(root, &config.ResolvedUnit{})
	template.Resolver = root.Resolver.EvaluationView()
	static := *template.ws
	static.root = nil
	template.ws = &static
	return func(ctx context.Context, next *config.ResolvedProjectConfig) (_ []string, err error) {
		defer scriptcall.Recover(&err)
		defer quiet.ProbeScope(true, true)()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if next == nil || len(next.Units) == 0 {
			return nil, fmt.Errorf("no units to validate")
		}
		spec := next.Units[0]
		if next.MultiUnit {
			spec = &config.ResolvedUnit{Config: next.Leaf}
		}
		work := newUnitRuntimeContext(template, spec)
		bindDraftWorkspace(work)
		work.Context, work.ResolvedConfig = ctx, next
		if err := ApplyConfigured(work); err != nil {
			return []string{err.Error()}, nil
		}
		if next.MultiUnit {
			return validateMultiUnitConfigStrict(work, installedTools)
		}
		return ValidateConfigStrict(work)
	}
}

func minimalWorkbench(ctx *RuntimeContext) *config.Workbench {
	options := ctx.AllOptions()
	wb := &config.Workbench{
		Options:       options,
		Eval:          workbenchEvaluator(ctx, options),
		GlobalOptions: ctx.GlobalOptions(),
		ChipProfiles:  ctx.ChipProfiles(),
		Description:   ctx.Config.Description,
		LeafConfig:    ctx.Config.Clone(),
	}
	wb.DisplayDefaults = ToolchainTargetDefaults
	if r := ctx.ResolvedConfig; r != nil {
		wb.Resolved, wb.MultiUnit, wb.LeafConfig, wb.Description = r, r.MultiUnit, r.Leaf, r.Leaf.Description
		for _, u := range r.Units {
			scope := config.WorkbenchScope{Name: u.Name, Install: u.Install, Roots: u.Roots, Extends: u.Extends, Inherited: u.Inherited, LeafConfig: u.Leaf}
			if r.MultiUnit {
				scope.AllowedPackages = unitStaticVisiblePackages(ctx, u.Roots)
			} else {
				scope.DerivedOptions = ctx.DerivedOptions()
			}
			wb.Scopes = append(wb.Scopes, scope)
		}
		if r.MultiUnit {
			var sharedInherited []config.ConfigTier
			var sharedLeaf *config.ConfigFile
			if r.Shared != nil {
				sharedInherited = r.Shared.Inherited
				sharedLeaf = r.Shared.Leaf
			}
			wb.Scopes = append(wb.Scopes, config.WorkbenchScope{
				Name:       config.SharedScopeName,
				IsShared:   true,
				Inherited:  sharedInherited,
				LeafConfig: sharedLeaf,
			})
		}
	} else {
		wb.Scopes = []config.WorkbenchScope{{Name: config.DefaultUnitName, Install: true, LeafConfig: ctx.Config, DerivedOptions: ctx.DerivedOptions()}}
	}
	return wb
}
