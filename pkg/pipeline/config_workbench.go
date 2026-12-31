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
	"github.com/spock2300/vmake/pkg/kconfig"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func hostCompatibleOption(mgr *toolchain.Manager, opt *api.Option) *api.Option {
	if opt == nil || opt.Type() != api.OptionChoice {
		return opt
	}
	if mgr == nil {
		mgr = toolchain.GetManager()
	}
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

func orderedUnitsForSession(units []*config.ResolvedUnit) []*config.ResolvedUnit {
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

func newDraftTemplate(root *RuntimeContext) *RuntimeContext {
	template := newUnitRuntimeContext(root, &config.ResolvedUnit{})
	template.Resolver = root.Resolver.EvaluationView()
	static := *template.ws
	static.root = nil
	static.ephemeralOverrides = nil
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

func draftEvaluator(root *RuntimeContext) func(*config.ResolvedProjectConfig, bool) (config.DraftSnapshot, error) {
	if root == nil || root.Resolver == nil || root.DepGraph == nil {
		return nil
	}
	singleBase := *root
	singleBase.Resolver = root.Resolver.EvaluationView()
	singleBase.staticFacts = root.Workspace().staticFacts
	multiTemplate := newDraftTemplate(root)

	return func(next *config.ResolvedProjectConfig, includeActivity bool) (snap config.DraftSnapshot, err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("draft evaluation failed: %v", r)
			}
		}()
		defer quiet.ProbeScope(true, true)()
		if next == nil || len(next.Units) == 0 {
			return config.DraftSnapshot{}, nil
		}
		if !next.MultiUnit {
			u := next.Units[0]
			prev, ok := evalPreviewOnce(&singleBase, u.Config)
			return config.DraftSnapshot{
				Units: map[string]config.UnitSnapshot{
					u.Name: {Preview: prev, HasPreview: ok},
				},
			}, nil
		}

		work := openDraftMultiUnit(multiTemplate, next)
		if work == nil {
			return config.DraftSnapshot{}, fmt.Errorf("cannot evaluate multi-unit configuration draft")
		}
		_, unitsByName, _, prepErr := work.Workspace().prepareUnitContexts(EvaluateOptions{
			Resolved: next,
		})
		if prepErr != nil {
			return config.DraftSnapshot{}, prepErr
		}
		var inactive map[string]bool
		var consumers map[string][]string
		if includeActivity {
			if plan, pErr := buildMultiUnitPlanLazy(work, BuildOptions{}, definitionOnly, true); pErr == nil {
				inactive, consumers = collectPlanActivity(plan)
			}
		}
		units := make(map[string]config.UnitSnapshot, len(unitsByName))
		for uName, uCtx := range unitsByName {
			prev, ok := evalPreviewOnce(uCtx, nil)
			units[uName] = config.UnitSnapshot{
				Preview:      prev,
				HasPreview:   ok,
				InactiveUnit: inactive[uName],
				Consumers:    consumers[uName],
			}
		}
		return config.DraftSnapshot{Units: units}, nil
	}
}

func (ctx *RuntimeContext) editSession() *config.ConfigSession {
	return config.NewSession(buildSessionSpec(ctx, false))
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

func buildCatalogMetadata(ctx *RuntimeContext, interactive bool) (*config.Catalog, map[string]map[string]*api.Option) {
	rawOptions := ctx.AllOptions()
	visErrors := make(map[string]error)
	inGraph := make(map[string]bool)
	hostPackages := make(map[string]bool)
	compilerIndep := make(map[string]bool)
	internalOpts := make(map[string]map[string]string)

	allPkgNames := make(map[string]bool, len(rawOptions))
	for name := range rawOptions {
		allPkgNames[name] = true
	}
	if ctx.DepGraph != nil {
		for name := range ctx.DepGraph.Packages {
			allPkgNames[name] = true
			inGraph[name] = true
		}
	}
	for name := range allPkgNames {
		if err := checkPackageVisibility(ctx, "@local", name); err != nil {
			visErrors[name] = err
		}
		if isHostPackage(ctx, name) {
			hostPackages[name] = true
		}
		if isCompilerIndependent(ctx, name) {
			compilerIndep[name] = true
		}
		for optName, opt := range rawOptions[name] {
			if isExternalInternalOption(ctx, name, opt) {
				if internalOpts[name] == nil {
					internalOpts[name] = make(map[string]string)
				}
				internalOpts[name][optName] = packageContainerID(ctx, name)
			}
		}
	}

	options := rawOptions
	var packages []config.CatalogPackage
	pkgDescriptions := make(map[string]string)
	deps := make(map[string][]string)
	pkgContainer := make(map[string]string)
	containers := make(map[string]config.CatalogContainer)
	var kconfigs map[string][]*api.KConfigEntry
	var depIdxFn func() *config.DependencyIndex

	if interactive && ctx.Resolver != nil && ctx.DepGraph != nil {
		options = make(map[string]map[string]*api.Option, len(rawOptions))
		for pkgName, pkgOpts := range rawOptions {
			if visErrors[pkgName] != nil {
				continue
			}
			isHost := hostPackages[pkgName]
			visible := make(map[string]*api.Option, len(pkgOpts))
			for optName, opt := range pkgOpts {
				if internalOpts[pkgName][optName] != "" {
					continue
				}
				if isHost {
					if optName == api.TargetOSOptionName || optName == api.TargetTripleOptionName {
						continue
					}
					if optName == api.ToolchainOptionName {
						opt = hostCompatibleOption(ctx.toolchains(), opt)
					}
				}
				visible[optName] = opt
			}
			if len(visible) > 0 {
				options[pkgName] = visible
			}
		}

		for _, name := range ctx.Resolver.GetOrder() {
			node := ctx.DepGraph.Packages[name]
			if node == nil || visErrors[name] != nil {
				continue
			}
			if desc := api.BindPackageDescription(node.Pkg); desc != "" {
				pkgDescriptions[name] = desc
			}
			deps[name] = filterVisibleDeps(ctx, node.Deps)
			if node.Container != "" {
				pkgContainer[name] = node.Container
			}
			if node.IsLocal() && node.Source != nil {
				packages = append(packages, config.CatalogPackage{
					Name:   node.Source.Name,
					Remote: node.Source.Remote,
				})
			}
		}

		rawKConfigs := ctx.KConfigs()
		kconfigs = make(map[string][]*api.KConfigEntry, len(rawKConfigs))
		for pkgName, list := range rawKConfigs {
			if visErrors[pkgName] == nil {
				kconfigs[pkgName] = list
			}
		}

		for _, id := range slices.Sorted(maps.Keys(ctx.DepGraph.Containers)) {
			c := ctx.DepGraph.Containers[id]
			if c == nil {
				continue
			}
			linkPath := ""
			if c.Link != nil {
				linkPath = c.Link.Path
			}
			containers[id] = config.CatalogContainer{
				ID:       c.ID,
				Kind:     c.Kind.String(),
				Version:  c.Version,
				Commit:   c.Commit,
				LinkPath: linkPath,
			}
		}

		graph := ctx.DepGraph
		depIdxFn = sync.OnceValue(func() *config.DependencyIndex {
			return config.NewDependencyIndex(deps, func(name string, add func(string, api.Condition, string)) {
				node := graph.Packages[name]
				api.BindVisitRequires(node.Pkg, func(ref string, c api.Condition, branch string) {
					add(graph.CanonicalPackageRef(node.Container, ref), c, branch)
				})
			})
		})
	}

	baseEval := buildConfigEvalInput(ctx, nil, nil)
	for name, schema := range baseEval.Packages {
		if interactive && ctx.Resolver != nil && ctx.DepGraph != nil && visErrors[name] != nil {
			delete(baseEval.Packages, name)
			continue
		}
		schema.Options = options[name]
		baseEval.Packages[name] = schema
	}

	configFile := ""
	if ctx.ConfigPath != "" {
		configFile = configFileFor(ctx.WorkDir, ctx.ConfigPath)
	}

	cat := config.NormalizeCatalog(&config.Catalog{
		ConfigFile:          configFile,
		DefaultToolchain:    baseEval.DefaultToolchain,
		ToolchainOverride:   baseEval.ToolchainOverride,
		Packages:            packages,
		PackageDescriptions: pkgDescriptions,
		VisibilityErrors:    visErrors,
		InGraph:             inGraph,
		HostPackages:        hostPackages,
		CompilerIndependent: compilerIndep,
		Containers:          containers,
		PackageContainer:    pkgContainer,
		Deps:                deps,
		Schemas:             baseEval.Packages,
		Options:             options,
		AllOptions:          rawOptions,
		InternalOptions:     internalOpts,
		GlobalOptions:       ctx.GlobalOptions(),
		ChipProfiles:        ctx.ChipProfiles(),
		KConfigs:            kconfigs,
		UnitRequires:        visibleUnitRequires(ctx),
		Dependencies:        depIdxFn,
	})
	return cat, rawOptions
}

func buildSessionSpec(ctx *RuntimeContext, interactive bool) config.SessionSpec {
	if ctx == nil || ctx.Config == nil {
		return config.SessionSpec{}
	}
	cat, rawOptions := buildCatalogMetadata(ctx, interactive)
	mgr := ctx.toolchains()
	lookupTC := func(name string) config.ToolchainInfo {
		return lookupToolchainInfoFor(mgr, name)
	}

	if !interactive || ctx.Resolver == nil || ctx.DepGraph == nil {
		return buildMinimalSessionSpec(ctx, cat, lookupTC)
	}

	ports := config.Ports{
		EvaluateDraft:      draftEvaluator(ctx),
		CheckDraft:         sessionDraftChecker(ctx),
		LookupToolchain:    lookupTC,
		SanitizeDiagnostic: publicDiagnosticSanitizer(ctx, rawOptions, cat.Deps),
	}

	spec := config.SessionSpec{
		Catalog:     cat,
		Ports:       ports,
		Description: ctx.Config.Description,
		BaseLeaf:    ctx.Config.Clone(),
	}

	if ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit {
		resolved := ctx.ResolvedConfig
		spec.MultiUnit = true
		spec.Resolved = resolved
		spec.BaseLeaf = resolved.Leaf.Clone()
		spec.Description = resolved.Leaf.Description

		work := *ctx
		bindDraftWorkspace(&work, false)
		plan, _ := buildMultiUnitPlan(&work, BuildOptions{Overrides: ctx.Workspace().ephemeralOverrides}, definitionOnly)
		inactiveUnits, consumers := collectPlanActivity(plan)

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

		spec.Scopes = make([]config.ScopeSpec, 0, len(resolved.Units))
		for _, u := range orderedUnitsForSession(resolved.Units) {
			allowed := unitStaticVisiblePackages(ctx, u.Roots)
			var uCtx *RuntimeContext
			if plan != nil && plan.Units[u.Name] != nil {
				uCtx = plan.Units[u.Name].Ctx
			} else if plan != nil && plan.lazyCtxs[u.Name] != nil {
				uCtx = plan.lazyCtxs[u.Name]
				if err := ApplyConfigured(uCtx); err != nil {
					spec.Scopes = append(spec.Scopes, config.ScopeSpec{
						Name:            u.Name,
						InactiveUnit:    inactiveUnits[u.Name],
						Install:         u.Install,
						Roots:           u.Roots,
						Extends:         u.Extends,
						AllowedPackages: allowed,
						Inherited:       u.Inherited,
						LeafConfig:      u.Leaf,
						OverrideConfig:  uCtx.overrideConfigPatch(),
						DisabledReason:  err.Error(),
					})
					continue
				}
			} else {
				uCtx = ensureFallbackPeers()[u.Name]
				if err := ApplyConfigured(uCtx); err != nil {
					spec.Scopes = append(spec.Scopes, config.ScopeSpec{
						Name:            u.Name,
						InactiveUnit:    inactiveUnits[u.Name],
						Install:         u.Install,
						Roots:           u.Roots,
						Extends:         u.Extends,
						AllowedPackages: allowed,
						Inherited:       u.Inherited,
						LeafConfig:      u.Leaf,
						OverrideConfig:  uCtx.overrideConfigPatch(),
						DisabledReason:  err.Error(),
					})
					continue
				}
			}
			ResolveActiveChipForDisplay(uCtx)
			scope := buildScopeSpec(uCtx, rawOptions, u.Name, u.Install, u.Roots, u.Extends, u.Inherited, u.Leaf.Clone())
			scope.InactiveUnit = inactiveUnits[u.Name]
			scope.Consumers = consumers[u.Name]
			scope.AllowedPackages = allowed
			scope.CompilerIndependent = isScopeCompilerIndependent(ctx, allowed)
			spec.Scopes = append(spec.Scopes, scope)
		}
		return spec
	}

	var inherited []config.ConfigTier
	var leafCfg *config.ConfigFile
	var extends string
	var roots []string

	if ctx.ResolvedConfig != nil && len(ctx.ResolvedConfig.Units) > 0 {
		u := ctx.ResolvedConfig.Units[0]
		spec.Resolved = ctx.ResolvedConfig
		spec.BaseLeaf = ctx.ResolvedConfig.Leaf.Clone()
		spec.Description = ctx.ResolvedConfig.Leaf.Description
		inherited = u.Inherited
		leafCfg = u.Leaf.Clone()
		extends = u.Extends
		roots = append([]string(nil), u.Roots...)
	} else {
		spec.BaseLeaf = ctx.Config.Clone()
		leafCfg = ctx.Config.Clone()
	}

	singleScope := buildScopeSpec(ctx, rawOptions, config.DefaultUnitName, true, roots, extends, inherited, leafCfg)
	singleScope.CompilerIndependent = isScopeCompilerIndependent(ctx, unitStaticVisiblePackages(ctx, roots))
	spec.Scopes = []config.ScopeSpec{singleScope}
	return spec
}

func buildScopeSpec(
	uCtx *RuntimeContext,
	rawOptions map[string]map[string]*api.Option,
	name string,
	install bool,
	roots []string,
	extends string,
	inherited []config.ConfigTier,
	leafCfg *config.ConfigFile,
) config.ScopeSpec {
	var initialPreview config.Preview
	hasPreview := false
	if previewer := NewConfigPreviewer(uCtx); previewer != nil {
		if prev, ok := previewer(uCtx.Config); ok {
			initialPreview = prev
			hasPreview = true
		}
	}
	currentTC := initialPreview.Toolchain
	if !hasPreview {
		currentTC = uCtx.Values().Toolchain()
	}
	return config.ScopeSpec{
		Name:             name,
		Install:          install,
		Roots:            append([]string(nil), roots...),
		Extends:          extends,
		Inherited:        inherited,
		LeafConfig:       leafCfg,
		OverrideConfig:   uCtx.overrideConfigPatch(),
		DerivedOptions:   filterVisibleOptionMap(uCtx, rawOptions, uCtx.DerivedOptions()),
		CurrentToolchain: currentTC,
		InitialPreview:   initialPreview,
		FocusActive:      hasPreview,
		InitialPresets:   uCtx.kconfigPresets,
	}
}

func bindDraftWorkspace(work *RuntimeContext, strictDraft bool) {
	static := work.Workspace()
	ws := *static
	ws.draftCheck = true
	ws.strictDraft = strictDraft
	ws.ephemeralOverrides = nil
	ws.timings = nil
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

func sessionDraftChecker(root *RuntimeContext) func(context.Context, *config.ResolvedProjectConfig, config.CheckMode) ([]string, error) {
	var strictTemplate *RuntimeContext
	var commitTemplate *RuntimeContext
	if root != nil && root.Resolver != nil && root.DepGraph != nil {
		strictTemplate = newDraftTemplate(root)
		commitTemplate = newDraftTemplate(root)
	}
	runValidation := func(ctx context.Context, template *RuntimeContext, next *config.ResolvedProjectConfig, strictDraft bool) (_ []string, err error) {
		defer scriptcall.Recover(&err)
		defer quiet.ProbeScope(true, true)()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if next == nil || len(next.Units) == 0 {
			return nil, fmt.Errorf("no units to validate")
		}
		access := definitionOnly
		if strictDraft {
			access = installedTools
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
		return validateProjectConfig(work, access, strictDraft, true)
	}

	return func(ctx context.Context, next *config.ResolvedProjectConfig, mode config.CheckMode) ([]string, error) {
		if mode == config.CheckCommit {
			if err := kconfig.CheckRecovery(root.WorkDir); err != nil {
				return nil, err
			}
			if len(root.facts().kconfigs) != 0 {
				if err := checkDraftKConfigs(root, next); err != nil {
					return nil, err
				}
			}
			if commitTemplate == nil {
				return nil, nil
			}
			return runValidation(ctx, commitTemplate, next, false)
		}
		if strictTemplate == nil {
			return nil, fmt.Errorf("strict configuration check unavailable")
		}
		return runValidation(ctx, strictTemplate, next, true)
	}
}

func buildMinimalSessionSpec(ctx *RuntimeContext, cat *config.Catalog, lookupTC func(string) config.ToolchainInfo) config.SessionSpec {
	spec := config.SessionSpec{
		Catalog: cat,
		Ports: config.Ports{
			CheckDraft:         sessionDraftChecker(ctx),
			LookupToolchain:    lookupTC,
			SanitizeDiagnostic: publicDiagnosticForContext(ctx),
		},
		Description: ctx.Config.Description,
		BaseLeaf:    ctx.Config.Clone(),
	}
	if r := ctx.ResolvedConfig; r != nil {
		spec.Resolved, spec.MultiUnit, spec.BaseLeaf, spec.Description = r, r.MultiUnit, r.Leaf, r.Leaf.Description
		orderedUnits := r.Units
		if r.MultiUnit {
			orderedUnits = orderedUnitsForSession(r.Units)
		}
		for _, u := range orderedUnits {
			scope := config.ScopeSpec{
				Name:           u.Name,
				Install:        u.Install,
				Roots:          u.Roots,
				Extends:        u.Extends,
				Inherited:      u.Inherited,
				LeafConfig:     u.Leaf,
				OverrideConfig: ctx.overrideConfigPatch(),
			}
			if r.MultiUnit {
				scope.AllowedPackages = unitStaticVisiblePackages(ctx, u.Roots)
			} else {
				scope.DerivedOptions = ctx.DerivedOptions()
			}
			spec.Scopes = append(spec.Scopes, scope)
		}
	} else {
		spec.Scopes = []config.ScopeSpec{{
			Name:           config.DefaultUnitName,
			Install:        true,
			LeafConfig:     ctx.Config,
			OverrideConfig: ctx.overrideConfigPatch(),
			DerivedOptions: ctx.DerivedOptions(),
		}}
	}
	return spec
}
