package pipeline

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spock2300/vmake/internal/storage"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

type ResolveError struct {
	Err error
}

func (e *ResolveError) Error() string { return e.Err.Error() }
func (e *ResolveError) Unwrap() error { return e.Err }

type LoadedWorkspace struct {
	draftCheck         bool
	strictDraft        bool
	root               *RuntimeContext
	staticFacts        *staticPackageFacts
	ephemeralOverrides []EphemeralOverride
	appliedOverrides   map[string]any

	staticCollected bool
	kconfigSeeded   map[string]bool
	timings         *workspaceScriptTimings
}

type EvaluateOptions struct {
	Resolved       *config.ResolvedProjectConfig
	Overrides      []EphemeralOverride
	OnlyUnits      []string
	RequestedUnits []string
	LogFilter      bool
}

type EvaluatedUnit struct {
	Name    string
	Install bool
	Roots   []string
	Spec    *config.ResolvedUnit
	Ctx     *RuntimeContext
	Prelude *buildPrelude
}

func LoadWorkspace(ctx context.Context, p ResolveParams, locks *storage.Session) (*LoadedWorkspace, error) {
	rc := NewContext(p)
	if ctx == nil {
		ctx = context.Background()
	}
	rc.Context = ctx
	rc.Locks = locks
	if err := Require(rc); err != nil {
		rc.Close()
		return rc.Workspace(), &ResolveError{Err: err}
	}
	if err := CollectStaticConfig(rc); err != nil {
		rc.Close()
		return nil, err
	}
	return rc.Workspace(), nil
}

func (ws *LoadedWorkspace) Close() {
	if ws == nil || ws.root == nil {
		return
	}
	if ws.root.Resolver != nil {
		ws.root.Resolver.Close()
	}
}

func (ws *LoadedWorkspace) RootContext() *RuntimeContext {
	if ws == nil {
		return nil
	}
	return ws.root
}

func (ws *LoadedWorkspace) ConfigSession() *config.ConfigSession {
	if ws == nil || ws.root == nil {
		return nil
	}
	return ws.root.editSession()
}

func (ws *LoadedWorkspace) SessionSpec(interactive bool) config.SessionSpec {
	if ws == nil || ws.root == nil {
		return config.SessionSpec{}
	}
	return buildSessionSpec(ws.root, interactive)
}

func (ws *LoadedWorkspace) InteractiveSession() *config.ConfigSession {
	if ws == nil || ws.root == nil || ws.root.Config == nil {
		return nil
	}
	return config.NewSession(buildSessionSpec(ws.root, true))
}

func (ws *LoadedWorkspace) AppliedOverrides() map[string]any {
	if ws == nil || len(ws.appliedOverrides) == 0 {
		return nil
	}
	return maps.Clone(ws.appliedOverrides)
}

func (ws *LoadedWorkspace) ApplyEphemeralOverrides(overrides []EphemeralOverride) (map[string]any, error) {
	if ws == nil || ws.root == nil {
		return nil, fmt.Errorf("workspace is not initialized")
	}
	if len(overrides) == 0 {
		ws.ephemeralOverrides = nil
		ws.appliedOverrides = nil
		return nil, nil
	}
	root := ws.root
	if err := CollectStaticConfig(root); err != nil {
		return nil, err
	}
	resolved := root.ResolvedConfig
	if resolved == nil {
		resolved = defaultResolvedConfig(root)
	}
	unitsByName := make(map[string]*RuntimeContext, len(resolved.Units))
	for _, uSpec := range resolved.Units {
		uCtx := newUnitRuntimeContext(root, uSpec)
		if resolved.MultiUnit {
			uCtx.filterableGlobals = ws.broadcastGlobalKeys(uSpec)
		}
		unitsByName[uSpec.Name] = uCtx
	}
	applied, err := applyUnitOverrides(resolved, unitsByName, overrides)
	if err != nil {
		return nil, &OverrideError{Err: err}
	}
	ws.ephemeralOverrides = slices.Clone(overrides)
	ws.appliedOverrides = applied
	if !resolved.MultiUnit {
		uCtx := unitsByName[config.DefaultUnitName]
		root.Config = uCtx.Config.Clone()
		root.setEvalTiers(uCtx.evalTiers)
		if root.ResolvedConfig != nil && len(root.ResolvedConfig.Units) == 1 {
			u := root.ResolvedConfig.Units[0]
			u.Config = root.Config.Clone()
			u.Tiers = slices.Clone(root.evalTiers)
		}
		root.invalidateConfigValues()
	}
	return maps.Clone(applied), nil
}

func (ws *LoadedWorkspace) Evaluate(opts EvaluateOptions) ([]*EvaluatedUnit, error) {
	return ws.evaluate(opts, buildTools, false)
}

func (ws *LoadedWorkspace) evaluate(opts EvaluateOptions, access toolchainAccess, deferOptionKeys bool) ([]*EvaluatedUnit, error) {
	if len(opts.RequestedUnits) == 0 && len(opts.OnlyUnits) > 0 {
		opts.RequestedUnits = opts.OnlyUnits
	}
	resolved, unitsByName, _, err := ws.prepareUnitContexts(opts)
	if err != nil {
		return nil, err
	}
	order := resolved.UnitOrder
	if len(opts.OnlyUnits) > 0 {
		allowed := make(map[string]bool, len(opts.OnlyUnits))
		for _, uName := range opts.OnlyUnits {
			allowed[uName] = true
		}
		order = make([]string, 0, len(opts.OnlyUnits))
		for _, uName := range resolved.UnitOrder {
			if allowed[uName] {
				order = append(order, uName)
			}
		}
	}
	out := make([]*EvaluatedUnit, 0, len(order))
	for _, uName := range order {
		ev, err := ws.evaluatePreparedUnit(resolved, uName, unitsByName[uName], opts.LogFilter, access, deferOptionKeys)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, nil
}

type crossUnitGraph struct {
	unitDeps map[string][]string
	closure  []string
	hasEdges bool
}

func (ws *LoadedWorkspace) prepareUnitContexts(opts EvaluateOptions) (*config.ResolvedProjectConfig, map[string]*RuntimeContext, crossUnitGraph, error) {
	if ws == nil || ws.root == nil {
		return nil, nil, crossUnitGraph{}, fmt.Errorf("workspace is not initialized")
	}
	root := ws.root
	if err := CollectStaticConfig(root); err != nil {
		return nil, nil, crossUnitGraph{}, err
	}
	resolved := opts.Resolved
	fromWorkspaceRoot := resolved == nil || resolved == root.ResolvedConfig
	if resolved == nil {
		resolved = root.ResolvedConfig
	}
	if resolved == nil {
		resolved = defaultResolvedConfig(root)
	}

	unitsByName := make(map[string]*RuntimeContext, len(resolved.Units))
	for _, uSpec := range resolved.Units {
		specCopy := *uSpec
		if !resolved.MultiUnit && fromWorkspaceRoot && root.Config != nil {
			specCopy.Config = root.Config.Clone()
			if len(root.evalTiers) > 0 && root.evalTiersCfg == root.Config {
				specCopy.Tiers = slices.Clone(root.evalTiers)
			}
		}
		uCtx := newUnitRuntimeContext(root, &specCopy)
		if resolved.MultiUnit {
			uCtx.filterableGlobals = ws.broadcastGlobalKeys(&specCopy)
		}
		unitsByName[uSpec.Name] = uCtx
	}

	overrides := opts.Overrides
	if len(overrides) == 0 && len(ws.ephemeralOverrides) > 0 && resolved.MultiUnit && fromWorkspaceRoot {
		overrides = ws.ephemeralOverrides
	}
	if len(overrides) > 0 {
		if _, err := applyUnitOverrides(resolved, unitsByName, overrides); err != nil {
			return nil, nil, crossUnitGraph{}, &OverrideError{Err: err}
		}
	}
	var cg crossUnitGraph
	if resolved.MultiUnit {
		avail := slices.Clone(resolved.UnitOrder)
		for _, uCtx := range unitsByName {
			uCtx.peerUnits = unitsByName
			uCtx.availUnitNames = avail
		}
		pass := ws.beginTimingPass("OnConfigureDeps")
		var err error
		cg, err = seedMultiUnitCrossConfig(resolved, unitsByName, opts.RequestedUnits)
		if err != nil {
			pass.discard()
			return nil, nil, crossUnitGraph{}, err
		}
		pass.emit("", "cross-unit", "callbacks", false)
	}
	return resolved, unitsByName, cg, nil
}

func mergeCrossUnitWrites(uName string, writes []crossUnitDerivedWrite) (map[string]map[string]any, map[string]map[string]string, error) {
	if len(writes) == 0 {
		return nil, nil, nil
	}
	opts := make(map[string]map[string]any)
	owners := make(map[string]map[string]string)
	for _, w := range writes {
		if prevOwner, hasPrev := owners[w.TargetPkg][w.Option]; hasPrev && prevOwner != w.Owner {
			prevVal := opts[w.TargetPkg][w.Option]
			if !api.ValuesEqual(prevVal, w.Value) {
				return nil, nil, fmt.Errorf("unit %q: conflicting OnConfigureDeps default for %s:%s: %s sets %v, %s sets %v",
					uName, w.TargetPkg, w.Option, prevOwner, prevVal, w.Owner, w.Value)
			}
			continue
		}
		if opts[w.TargetPkg] == nil {
			opts[w.TargetPkg] = make(map[string]any)
			owners[w.TargetPkg] = make(map[string]string)
		}
		opts[w.TargetPkg][w.Option] = w.Value
		owners[w.TargetPkg][w.Option] = w.Owner
	}
	return opts, owners, nil
}

func sameCrossUnitWrites(a, b []crossUnitDerivedWrite) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].TargetUnit != b[i].TargetUnit || a[i].TargetPkg != b[i].TargetPkg || a[i].Option != b[i].Option || a[i].Owner != b[i].Owner || !api.ValuesEqual(a[i].Value, b[i].Value) {
			return false
		}
	}
	return true
}

func walkUnitDepsClosure(seeds []string, unitDeps map[string][]string) ([]string, error) {
	state := make(map[string]visitState, len(seeds))
	var stack []string
	var order []string
	var visit func(string) error
	visit = func(uName string) error {
		switch state[uName] {
		case visitDone:
			return nil
		case visitActive:
			return formatUnitCycleError(stack, uName)
		}
		state[uName] = visitActive
		stack = append(stack, uName)
		defer func() {
			stack = stack[:len(stack)-1]
		}()
		for _, dep := range unitDeps[uName] {
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[uName] = visitDone
		order = append(order, uName)
		return nil
	}
	sorted := append([]string(nil), seeds...)
	slices.Sort(sorted)
	for _, s := range sorted {
		if err := visit(s); err != nil {
			return nil, err
		}
	}
	return order, nil
}

func seedMultiUnitCrossConfig(
	resolved *config.ResolvedProjectConfig,
	unitsByName map[string]*RuntimeContext,
	requestedUnits []string,
) (crossUnitGraph, error) {
	var deliverySeeds []string
	for _, uName := range resolved.UnitOrder {
		if u := resolved.UnitMap[uName]; u != nil && u.Install {
			deliverySeeds = append(deliverySeeds, uName)
		}
	}
	seeds := deliverySeeds
	if len(seeds) == 0 && len(requestedUnits) > 0 {
		for _, uName := range requestedUnits {
			if unitsByName[uName] != nil {
				seeds = appendUniqueString(seeds, uName)
			}
		}
	}
	if len(seeds) == 0 {
		return crossUnitGraph{unitDeps: make(map[string][]string)}, nil
	}

	reqSet := make(map[string]bool, len(requestedUnits))
	for _, uName := range requestedUnits {
		reqSet[uName] = true
	}

	unitDeps := make(map[string][]string)
	unitHasDecls := make(map[string]bool)
	outWrites := make(map[string][]crossUnitDerivedWrite)
	evaluated := make(map[string]bool)
	appliedIncoming := make(map[string][]crossUnitDerivedWrite)
	seedOptsByUnit := make(map[string]map[string]map[string]any)
	seedOwnersByUnit := make(map[string]map[string]map[string]string)

	evalPure := func(uName string, incoming []crossUnitDerivedWrite) error {
		base := unitsByName[uName]
		if base == nil {
			return fmt.Errorf("unknown build unit %q", uName)
		}
		sOpts, sOwners, err := mergeCrossUnitWrites(uName, incoming)
		if err != nil {
			return err
		}
		work := *base
		work.Config = base.Config.Clone()
		if base.evalTiersCfg == base.Config {
			work.evalTiersCfg = work.Config
		}
		work.seedDerivedOptions = sOpts
		work.seedDerivedOwners = sOwners
		work.derivedOptions, work.derivedOwners = nil, nil
		work.activeDeps, work.activeOrder, work.activeNeeded = nil, nil, nil
		work.depsFiltered, work.configSettled, work.settledConfig = false, false, nil
		work.configDepUnits, work.crossUnitWrites = nil, nil

		ec, err := evalTopologicalConfig(&work, configRootOverrides(&work), false)
		if err != nil {
			if len(reqSet) > 0 && !reqSet[uName] {
				evaluated[uName] = true
				appliedIncoming[uName] = slices.Clone(incoming)
				unitDeps[uName] = nil
				unitHasDecls[uName] = false
				outWrites[uName] = nil
				return nil
			}
			return fmt.Errorf("unit %q: %w", uName, err)
		}
		hasDecl := false
		for pkg, active := range ec.ActivePackages() {
			if active && len(work.facts().unitRequires[pkg]) > 0 {
				hasDecl = true
				break
			}
		}
		evaluated[uName] = true
		appliedIncoming[uName] = slices.Clone(incoming)
		unitDeps[uName] = slices.Clone(work.configDepUnits)
		unitHasDecls[uName] = hasDecl
		outWrites[uName] = slices.Clone(work.crossUnitWrites)
		seedOptsByUnit[uName] = sOpts
		seedOwnersByUnit[uName] = sOwners
		return nil
	}

	maxSteps := len(resolved.Units)*len(resolved.Units) + len(resolved.Units) + 2
	for step := 0; step < maxSteps; step++ {
		closure, err := walkUnitDepsClosure(seeds, unitDeps)
		if err != nil {
			return crossUnitGraph{}, err
		}
		topDown := slices.Clone(closure)
		slices.Reverse(topDown)

		desiredIncoming := make(map[string][]crossUnitDerivedWrite)
		for _, uName := range topDown {
			for _, w := range outWrites[uName] {
				desiredIncoming[w.TargetUnit] = append(desiredIncoming[w.TargetUnit], w)
			}
		}

		progressed := false
		for _, uName := range topDown {
			inc := desiredIncoming[uName]
			if !evaluated[uName] || !sameCrossUnitWrites(appliedIncoming[uName], inc) {
				if err := evalPure(uName, inc); err != nil {
					return crossUnitGraph{}, err
				}
				progressed = true
				break
			}
		}
		if !progressed {
			hasEdges := false
			activeDepsMap := make(map[string][]string)
			inClosure := make(map[string]bool, len(closure))
			for _, uName := range closure {
				inClosure[uName] = true
				uCtx := unitsByName[uName]
				uCtx.seedDerivedOptions = seedOptsByUnit[uName]
				uCtx.seedDerivedOwners = seedOwnersByUnit[uName]
				uCtx.configDepUnits = slices.Clone(unitDeps[uName])
				if unitHasDecls[uName] || len(unitDeps[uName]) > 0 {
					hasEdges = true
				}
				if len(unitDeps[uName]) > 0 {
					activeDepsMap[uName] = slices.Clone(unitDeps[uName])
				}
			}
			for _, req := range requestedUnits {
				if !evaluated[req] && unitsByName[req] != nil {
					if err := evalPure(req, desiredIncoming[req]); err != nil {
						return crossUnitGraph{}, err
					}
					uCtx := unitsByName[req]
					uCtx.seedDerivedOptions = seedOptsByUnit[req]
					uCtx.seedDerivedOwners = seedOwnersByUnit[req]
					uCtx.configDepUnits = slices.Clone(unitDeps[req])
					if unitHasDecls[req] || len(unitDeps[req]) > 0 {
						hasEdges = true
					}
					if len(unitDeps[req]) > 0 {
						activeDepsMap[req] = slices.Clone(unitDeps[req])
					}
				}
			}
			for _, uName := range resolved.UnitOrder {
				if inClosure[uName] || evaluated[uName] || len(desiredIncoming[uName]) == 0 {
					continue
				}
				uCtx := unitsByName[uName]
				if uCtx == nil {
					continue
				}
				sOpts, sOwners, err := mergeCrossUnitWrites(uName, desiredIncoming[uName])
				if err != nil {
					return crossUnitGraph{}, err
				}
				uCtx.seedDerivedOptions = sOpts
				uCtx.seedDerivedOwners = sOwners
			}
			return crossUnitGraph{
				unitDeps: activeDepsMap,
				closure:  closure,
				hasEdges: hasEdges,
			}, nil
		}
	}
	return crossUnitGraph{}, fmt.Errorf("multi-unit OnConfigureDeps did not converge")
}

func (ws *LoadedWorkspace) evaluatePreparedUnit(
	resolved *config.ResolvedProjectConfig,
	uName string,
	uCtx *RuntimeContext,
	logFilter bool,
	access toolchainAccess,
	deferOptionKeys bool,
) (*EvaluatedUnit, error) {
	unitErr := func(err error) error {
		if !resolved.MultiUnit {
			return err
		}
		return fmt.Errorf("unit %q: %w", uName, err)
	}
	uSpec := resolved.UnitMap[uName]
	if uSpec == nil || uCtx == nil {
		return nil, fmt.Errorf("unknown build unit %q", uName)
	}
	if err := ApplyConfigured(uCtx); err != nil {
		return nil, unitErr(err)
	}
	pre, err := prepareBuildUnit(uCtx, logFilter, access, deferOptionKeys)
	if err != nil {
		return nil, unitErr(err)
	}
	return &EvaluatedUnit{
		Name:    uSpec.Name,
		Install: uSpec.Install,
		Roots:   append([]string(nil), uSpec.Roots...),
		Spec:    uSpec,
		Ctx:     uCtx,
		Prelude: pre,
	}, nil
}

func (ws *LoadedWorkspace) evaluatePreparedInspectUnit(
	resolved *config.ResolvedProjectConfig,
	uName string,
	uCtx *RuntimeContext,
	opts InspectOptions,
) (*EvaluatedUnit, error) {
	unitErr := func(err error) error {
		if !resolved.MultiUnit {
			return err
		}
		return fmt.Errorf("unit %q: %w", uName, err)
	}
	uSpec := resolved.UnitMap[uName]
	if uSpec == nil || uCtx == nil {
		return nil, fmt.Errorf("unknown build unit %q", uName)
	}
	if resolved.MultiUnit {
		if err := ApplyConfigured(uCtx); err != nil {
			return nil, unitErr(err)
		}
	}
	pre, err := prepareInspectUnitWithKeyPolicy(uCtx, opts, resolved.MultiUnit)
	if err != nil {
		return nil, unitErr(err)
	}
	return &EvaluatedUnit{
		Name:    uSpec.Name,
		Install: uSpec.Install,
		Roots:   append([]string(nil), uSpec.Roots...),
		Spec:    uSpec,
		Ctx:     uCtx,
		Prelude: pre,
	}, nil
}

func (ws *LoadedWorkspace) broadcastGlobalKeys(unit *config.ResolvedUnit) map[string]bool {
	keys := make(map[string]bool)
	for key := range ws.staticFacts.globalOptions {
		switch key {
		case api.TargetOSOptionName, api.TargetTripleOptionName, api.ToolchainOptionName:
			continue
		}
		if !unit.Config.HasExplicitOption("", key) {
			keys[key] = true
		}
	}
	return keys
}

func applyUnitOverrides(resolved *config.ResolvedProjectConfig, units map[string]*RuntimeContext, overrides []EphemeralOverride) (map[string]any, error) {
	sessions := make(map[string]*config.ConfigSession)
	unitChanges := make(map[string][]AppliedChange)
	applied := make(map[string]any, len(overrides))
	unitErr := func(name string, err error) error {
		if !resolved.MultiUnit {
			return err
		}
		return fmt.Errorf("unit %q: %w", name, err)
	}
	apply := func(name string, o EphemeralOverride) ([]AppliedChange, error) {
		ctx := units[name]
		if sessions[name] == nil {
			sessions[name] = ctx.editSession()
		}
		changes, err := editConfig(ctx, sessions[name], ConfigMutation{Sets: []SetItem{{Pkg: o.Pkg, Opt: o.Opt, Raw: o.Raw}}})
		if err != nil {
			return nil, unitErr(name, err)
		}
		unitChanges[name] = append(unitChanges[name], changes...)
		return changes, nil
	}
	for _, o := range overrides {
		if o.Unit != "" {
			if !resolved.MultiUnit {
				return nil, fmt.Errorf("unit prefix @%s: is not valid in a single-unit configuration", o.Unit)
			}
			uCtx := units[o.Unit]
			if uCtx == nil {
				return nil, fmt.Errorf("unknown build unit %q (available: %s)", o.Unit, strings.Join(resolved.UnitOrder, ", "))
			}
			if o.Pkg == "" {
				delete(uCtx.filterableGlobals, o.Opt)
			}
			changes, err := apply(o.Unit, o)
			if err != nil {
				return nil, err
			}
			for _, ch := range changes {
				applied[EphemeralOverride{Unit: o.Unit, Pkg: ch.Pkg, Opt: ch.Opt}.Key()] = ch.Value
			}
			continue
		}
		matched := 0
		var lastErr error
		var unreachablePkg string
		for _, uName := range resolved.UnitOrder {
			uCtx := units[uName]
			resolvedPkg, _, err := ResolveSetPackageOption(uCtx, o.Pkg, o.Opt)
			if err != nil {
				lastErr = err
				continue
			}
			if resolved.MultiUnit && resolvedPkg != "" {
				var roots []string
				if uSpec := resolved.UnitMap[uName]; uSpec != nil {
					roots = uSpec.Roots
				}
				if allowed := unitStaticVisiblePackages(uCtx, roots); allowed != nil && !allowed[resolvedPkg] {
					unreachablePkg = resolvedPkg
					continue
				}
			}
			changes, err := apply(uName, o)
			if err != nil {
				return nil, err
			}
			for _, ch := range changes {
				applied[EphemeralOverride{Pkg: ch.Pkg, Opt: ch.Opt}.Key()] = ch.Value
			}
			matched++
		}
		if matched == 0 {
			if unreachablePkg != "" {
				return nil, fmt.Errorf("package %q is not reachable in any build unit", unreachablePkg)
			}
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, fmt.Errorf("option %q not found in any active build unit", o.Key())
		}
	}
	for _, name := range resolved.UnitOrder {
		if session := sessions[name]; session != nil {
			if err := CommitConfig(units[name], session, nil); err != nil {
				return nil, unitErr(name, err)
			}
			if uSpec := resolved.UnitMap[name]; uSpec != nil && len(uSpec.Tiers) > 0 {
				units[name].setEvalTiers(uSpec.Tiers)
			}
			units[name].appendCLIOverrideTier(unitChanges[name])
		}
	}
	return applied, nil
}

func (ctx *RuntimeContext) Workspace() *LoadedWorkspace {
	if ctx == nil {
		return nil
	}
	if ctx.ws == nil {
		if ctx.staticFacts == nil {
			ctx.staticFacts = newStaticPackageFacts()
		}
		ctx.ws = &LoadedWorkspace{
			root:          ctx,
			staticFacts:   ctx.staticFacts,
			kconfigSeeded: make(map[string]bool),
		}
	}
	if ctx.ws.staticFacts == nil {
		if ctx.staticFacts == nil {
			ctx.staticFacts = newStaticPackageFacts()
		}
		ctx.ws.staticFacts = ctx.staticFacts
	}
	if ctx.staticFacts == nil {
		ctx.staticFacts = ctx.ws.staticFacts
	}
	return ctx.ws
}

func (ctx *RuntimeContext) Close() {
	if ctx == nil {
		return
	}
	if ctx.ws != nil {
		ctx.ws.Close()
		return
	}
	if ctx.Resolver != nil {
		ctx.Resolver.Close()
	}
}

func (ctx *RuntimeContext) packageDeps(name string) []string {
	if ctx == nil {
		return nil
	}
	return depsForNode(ctx.DepGraph, ctx.activeDeps, name)
}

func (ctx *RuntimeContext) packageOrder() []string {
	if ctx == nil {
		return nil
	}
	if len(ctx.activeOrder) > 0 {
		return ctx.activeOrder
	}
	if ctx.Resolver != nil {
		if ord := ctx.Resolver.GetOrder(); len(ord) > 0 {
			return ord
		}
	}
	if ctx.DepGraph != nil {
		return ctx.DepGraph.Order
	}
	return nil
}

func defaultResolvedConfig(ctx *RuntimeContext) *config.ResolvedProjectConfig {
	u := &config.ResolvedUnit{
		Name:    config.DefaultUnitName,
		Roots:   configRootOverrides(ctx),
		Install: true,
		Config:  ctx.Config.Clone(),
	}
	return &config.ResolvedProjectConfig{
		MultiUnit: false,
		Path:      ctx.ConfigPath,
		Leaf:      ctx.Config,
		Units:     []*config.ResolvedUnit{u},
		UnitMap:   map[string]*config.ResolvedUnit{config.DefaultUnitName: u},
		UnitOrder: []string{config.DefaultUnitName},
	}
}

func (ctx *RuntimeContext) kconfigPresetFor(pkgName string) string {
	if ctx == nil {
		return ""
	}
	var configPreset, scriptPreset string
	if ctx.Config != nil {
		configPreset = config.GetEntry(ctx.Config, pkgName).SelectedPreset
	}
	if entries := ctx.facts().kconfigs[pkgName]; len(entries) > 0 {
		scriptPreset = api.BindKConfigSpec(entries[0]).DefaultPreset
	}
	return cmp.Or(ctx.kconfigPresets[pkgName], configPreset, scriptPreset)
}

func depsForNode(graph *resolver.Graph, activeDeps map[string][]string, name string) []string {
	if activeDeps != nil {
		if deps, ok := activeDeps[name]; ok {
			return deps
		}
	}
	if graph != nil {
		if node := graph.Packages[name]; node != nil {
			return node.Deps
		}
	}
	return nil
}
