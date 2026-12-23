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

func collectPlanActivity(plan *MultiUnitPlan) (map[string]bool, map[string][]string) {
	inactive := make(map[string]bool)
	consumers := make(map[string][]string)
	if plan == nil {
		return inactive, consumers
	}
	addEdge := func(from, dep string) {
		if dep == "" || dep == from {
			return
		}
		consumers[dep] = append(consumers[dep], from)
	}
	decl := plan.newDeclarator(declaratorOptions{collectAllErrors: true})
	if err := plan.resolveActiveClosure(decl); err != nil {
		if plan.Resolved != nil {
			if seeds, sErr := plan.deliveryUnits(); sErr == nil {
				if closure, cErr := walkUnitDepsClosure(seeds, plan.UnitDeps); cErr == nil {
					activeSet := make(map[string]bool, len(closure))
					for _, uName := range closure {
						activeSet[uName] = true
						for _, dep := range plan.UnitDeps[uName] {
							addEdge(uName, dep)
						}
					}
					for _, uName := range plan.Resolved.UnitOrder {
						if !activeSet[uName] {
							inactive[uName] = true
						}
					}
				}
			}
		}
	} else {
		for _, uName := range plan.Inactive {
			inactive[uName] = true
		}
		for _, uName := range plan.Active {
			for _, dep := range plan.UnitDeps[uName] {
				addEdge(uName, dep)
			}
			if d := decl.units[uName]; d != nil {
				for _, dep := range d.depUnits {
					addEdge(uName, dep)
				}
			}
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

func isScopeCompilerIndependent(ctx *RuntimeContext, allowed map[string]bool) bool {
	if ctx == nil || len(allowed) == 0 {
		return false
	}
	for pkg := range allowed {
		if !isCompilerIndependent(ctx, pkg) {
			return false
		}
	}
	return true
}

func sharedPolicyPackages(ctx *RuntimeContext, unitAllowed []map[string]bool) map[string]bool {
	if ctx == nil || len(unitAllowed) < 2 {
		return nil
	}
	counts := make(map[string]int)
	for _, allowed := range unitAllowed {
		for pkg := range allowed {
			if isCompilerIndependent(ctx, pkg) {
				counts[pkg]++
			}
		}
	}
	var out map[string]bool
	for pkg, n := range counts {
		if n >= 2 {
			if out == nil {
				out = make(map[string]bool)
			}
			out[pkg] = true
		}
	}
	return out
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

func orderedUnitsForWorkbench(units []*config.ResolvedUnit) []*config.ResolvedUnit {
	ordered := slices.Clone(units)
	slices.SortStableFunc(ordered, func(a, b *config.ResolvedUnit) int {
		aInst := a != nil && a.Install
		bInst := b != nil && b.Install
		if aInst != bInst {
			if aInst {
				return -1
			}
			return 1
		}
		return 0
	})
	return ordered
}

type sharedUnitSeeds struct {
	mu     sync.RWMutex
	opts   map[string]map[string]map[string]any
	owners map[string]map[string]map[string]string
}

func (s *sharedUnitSeeds) set(uName string, opts map[string]map[string]any, owners map[string]map[string]string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.opts == nil {
		s.opts = make(map[string]map[string]map[string]any)
		s.owners = make(map[string]map[string]map[string]string)
	}
	s.opts[uName] = config.CloneNestedMap(opts)
	s.owners[uName] = config.CloneNestedMap(owners)
}

func (s *sharedUnitSeeds) get(uName string) (map[string]map[string]any, map[string]map[string]string) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return config.CloneNestedMap(s.opts[uName]), config.CloneNestedMap(s.owners[uName])
}

func newDraftTemplate(root *RuntimeContext) *RuntimeContext {
	template := newUnitRuntimeContext(root, &config.ResolvedUnit{})
	template.Resolver = root.Resolver.EvaluationView()
	static := *template.ws
	static.root = nil
	template.ws = &static
	return template
}

func openDraftMultiUnit(template *RuntimeContext, next *config.ResolvedProjectConfig) *RuntimeContext {
	if next == nil || !next.MultiUnit {
		return nil
	}
	work := newUnitRuntimeContext(template, &config.ResolvedUnit{Config: next.Leaf})
	bindDraftWorkspace(work, false)
	work.Context, work.ResolvedConfig = context.Background(), next
	if err := ApplyConfigured(work); err != nil {
		return nil
	}
	return work
}

func visibleUnitRequires(ctx *RuntimeContext) map[string][]api.BindUnitRequire {
	unitRequires := make(map[string][]api.BindUnitRequire)
	for name, reqs := range ctx.facts().unitRequires {
		if len(reqs) > 0 && checkPackageVisibility(ctx, "@local", name) == nil {
			unitRequires[name] = api.BindCloneUnitRequires(reqs)
		}
	}
	return unitRequires
}

func unitPreviewRefresher(root *RuntimeContext, seeds *sharedUnitSeeds) config.UnitPreviewRefresher {
	template := newDraftTemplate(root)
	return func(next *config.ResolvedProjectConfig) (previews map[string]config.Preview) {
		defer func() {
			if recover() != nil {
				previews = nil
			}
		}()
		defer quiet.ProbeScope(true, true)()
		work := openDraftMultiUnit(template, next)
		if work == nil {
			return nil
		}
		_, unitsByName, _, err := work.Workspace().prepareUnitContexts(EvaluateOptions{
			Resolved: next,
		})
		if err != nil {
			return nil
		}
		out := make(map[string]config.Preview, len(unitsByName))
		for uName, uCtx := range unitsByName {
			seeds.set(uName, uCtx.seedDerivedOptions, uCtx.seedDerivedOwners)
			if prev, ok := evalPreviewOnce(uCtx, nil); ok {
				out[uName] = prev
			}
		}
		return out
	}
}

func unitActivityRefresher(root *RuntimeContext) config.UnitActivityRefresher {
	template := newDraftTemplate(root)
	return func(next *config.ResolvedProjectConfig) (inactive map[string]bool, consumers map[string][]string) {
		defer func() {
			if recover() != nil {
				inactive = make(map[string]bool)
				consumers = make(map[string][]string)
			}
		}()
		defer quiet.ProbeScope(true, true)()
		work := openDraftMultiUnit(template, next)
		if work == nil {
			return nil, nil
		}
		plan, err := buildMultiUnitPlanLazy(work, BuildOptions{}, definitionOnly, true)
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

func publicDiagnosticForContext(ctx *RuntimeContext) func(string) string {
	if ctx == nil || ctx.Resolver == nil || ctx.DepGraph == nil {
		return func(s string) string { return s }
	}
	deps := make(map[string][]string, len(ctx.DepGraph.Packages))
	for _, name := range ctx.Resolver.GetOrder() {
		node := ctx.DepGraph.Packages[name]
		if node == nil || checkPackageVisibility(ctx, "@local", name) != nil {
			continue
		}
		deps[name] = filterVisibleDeps(ctx, node.Deps)
	}
	return publicDiagnosticSanitizer(ctx, ctx.AllOptions(), deps)
}

func publicDiagnosticSanitizer(ctx *RuntimeContext, rawOptions map[string]map[string]*api.Option, deps map[string][]string) func(string) string {
	if ctx == nil || ctx.DepGraph == nil {
		return func(s string) string { return s }
	}
	var private []string
	for pkg, node := range ctx.DepGraph.Packages {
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
	return func(message string) string {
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
	}

	configFile := ""
	if ctx.ConfigPath != "" {
		configFile = configFileFor(ctx.WorkDir, ctx.ConfigPath)
	}

	unitRequires := visibleUnitRequires(ctx)

	graph := ctx.DepGraph
	wb := &config.Workbench{
		PublicDiagnostic: publicDiagnosticSanitizer(ctx, rawOptions, deps),
		ValidateEdit: func(pkg, key string, value any) error {
			if hostPackages[pkg] {
				return checkHostOption(pkg, key, value)
			}
			return nil
		},
		Check:               draftChecker(ctx, true),
		RefreshUnitActivity: unitActivityRefresher(ctx),
		Dependencies: sync.OnceValue(func() *config.DependencyIndex {
			return config.NewDependencyIndex(deps, func(name string, add func(string, api.Condition, string)) {
				node := graph.Packages[name]
				api.BindVisitRequires(node.Pkg, func(ref string, c api.Condition, branch string) {
					add(graph.CanonicalPackageRef(node.Container, ref), c, branch)
				})
			})
		}),
		Packages:            packages,
		PackageDescriptions: pkgDescriptions,
		HostPackages:        hostPackages,
		Deps:                deps,
		Containers:          containers,
		PackageContainer:    pkgContainer,
		Options:             options,
		UnitRequires:        unitRequires,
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
		bindDraftWorkspace(&work, false)
		plan, _ := buildMultiUnitPlan(&work, BuildOptions{}, definitionOnly)
		inactiveUnits, consumers := collectPlanActivity(plan)
		unitAllowed := make([]map[string]bool, 0, len(resolved.Units))
		liveSeeds := &sharedUnitSeeds{}
		wb.RefreshUnitPreviews = unitPreviewRefresher(ctx, liveSeeds)

		var fallbackPeers map[string]*RuntimeContext
		ensureFallbackPeers := func() map[string]*RuntimeContext {
			if fallbackPeers != nil {
				return fallbackPeers
			}
			fallbackPeers = make(map[string]*RuntimeContext, len(resolved.Units))
			avail := slices.Clone(resolved.UnitOrder)
			for _, peerSpec := range resolved.Units {
				pCtx := newUnitRuntimeContext(ctx, peerSpec)
				pCtx.availUnitNames = avail
				fallbackPeers[peerSpec.Name] = pCtx
			}
			for _, pCtx := range fallbackPeers {
				pCtx.peerUnits = fallbackPeers
			}
			return fallbackPeers
		}

		wb.Scopes = make([]config.WorkbenchScope, 0, len(resolved.Units)+1)
		for _, u := range orderedUnitsForWorkbench(resolved.Units) {
			allowed := unitStaticVisiblePackages(ctx, u.Roots)
			unitAllowed = append(unitAllowed, allowed)
			var uCtx *RuntimeContext
			if plan != nil && plan.Units[u.Name] != nil {
				uCtx = plan.Units[u.Name].Ctx
			} else if plan != nil && plan.lazyCtxs[u.Name] != nil {
				uCtx = plan.lazyCtxs[u.Name]
				if err := ApplyConfigured(uCtx); err != nil {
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
			} else {
				uCtx = ensureFallbackPeers()[u.Name]
				if err := ApplyConfigured(uCtx); err != nil {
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
			liveSeeds.set(u.Name, uCtx.seedDerivedOptions, uCtx.seedDerivedOwners)
			ResolveActiveChipForDisplay(uCtx)
			scope := buildWorkbenchScopeWithSeeds(uCtx, rawOptions, u.Name, u.Install, u.Roots, u.Extends, u.Inherited, u.Leaf.Clone(), liveSeeds)
			scope.InactiveUnit = inactiveUnits[u.Name]
			scope.Consumers = consumers[u.Name]
			scope.AllowedPackages = allowed
			scope.CompilerIndependent = isScopeCompilerIndependent(ctx, allowed)
			wb.Scopes = append(wb.Scopes, scope)
		}
		wb.SharedPackages = sharedPolicyPackages(ctx, unitAllowed)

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
			DisabledReason: sharedDisabled,
			Name:           config.SharedScopeName,
			IsShared:       true,
			Inherited:      sharedInherited,
			LeafConfig:     sharedLeaf,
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

	singleScope := buildWorkbenchScope(ctx, rawOptions, config.DefaultUnitName, true, roots, extends, inherited, leafCfg)
	singleScope.CompilerIndependent = isScopeCompilerIndependent(ctx, unitStaticVisiblePackages(ctx, roots))
	wb.Scopes = []config.WorkbenchScope{singleScope}
	return wb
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
	return buildWorkbenchScopeWithSeeds(uCtx, rawOptions, name, install, roots, extends, inherited, leafCfg, nil)
}

func buildWorkbenchScopeWithSeeds(
	uCtx *RuntimeContext,
	rawOptions map[string]map[string]*api.Option,
	name string,
	install bool,
	roots []string,
	extends string,
	inherited []config.ConfigTier,
	leafCfg *config.ConfigFile,
	seeds *sharedUnitSeeds,
) config.WorkbenchScope {
	previewer := NewConfigPreviewer(uCtx)
	if previewer != nil && seeds != nil {
		base := *uCtx
		base.Resolver = uCtx.Resolver.EvaluationView()
		base.staticFacts = uCtx.Workspace().staticFacts
		previewer = func(draft *config.ConfigFile) (config.Preview, bool) {
			cur := base
			cur.seedDerivedOptions, cur.seedDerivedOwners = seeds.get(name)
			return evalPreviewOnce(&cur, draft)
		}
	}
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

func bindDraftWorkspace(work *RuntimeContext, strictDraft bool) {
	static := work.Workspace()
	ws := *static
	ws.draftCheck = true
	ws.strictDraft = strictDraft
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

func draftChecker(root *RuntimeContext, strictDraft bool) config.DraftChecker {
	template := newDraftTemplate(root)
	access := definitionOnly
	if strictDraft {
		access = installedTools
	}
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
		bindDraftWorkspace(work, strictDraft)
		work.Context, work.ResolvedConfig = ctx, next
		if err := ApplyConfigured(work); err != nil {
			return []string{err.Error()}, nil
		}
		if next.MultiUnit {
			return validateMultiUnitConfig(work, access, strictDraft)
		}
		return validateSingleUnitConfig(work, access, strictDraft)
	}
}

func minimalWorkbench(ctx *RuntimeContext) *config.Workbench {
	options := ctx.AllOptions()
	unitRequires := visibleUnitRequires(ctx)
	wb := &config.Workbench{
		Options:       options,
		UnitRequires:  unitRequires,
		Eval:          workbenchEvaluator(ctx, options),
		GlobalOptions: ctx.GlobalOptions(),
		ChipProfiles:  ctx.ChipProfiles(),
		Description:   ctx.Config.Description,
		LeafConfig:    ctx.Config.Clone(),
	}
	wb.DisplayDefaults = ToolchainTargetDefaults
	if r := ctx.ResolvedConfig; r != nil {
		wb.Resolved, wb.MultiUnit, wb.LeafConfig, wb.Description = r, r.MultiUnit, r.Leaf, r.Leaf.Description
		var unitAllowed []map[string]bool
		orderedUnits := r.Units
		if r.MultiUnit {
			orderedUnits = orderedUnitsForWorkbench(r.Units)
		}
		for _, u := range orderedUnits {
			scope := config.WorkbenchScope{Name: u.Name, Install: u.Install, Roots: u.Roots, Extends: u.Extends, Inherited: u.Inherited, LeafConfig: u.Leaf}
			if r.MultiUnit {
				scope.AllowedPackages = unitStaticVisiblePackages(ctx, u.Roots)
				unitAllowed = append(unitAllowed, scope.AllowedPackages)
			} else {
				scope.DerivedOptions = ctx.DerivedOptions()
			}
			wb.Scopes = append(wb.Scopes, scope)
		}
		if r.MultiUnit {
			wb.SharedPackages = sharedPolicyPackages(ctx, unitAllowed)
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
