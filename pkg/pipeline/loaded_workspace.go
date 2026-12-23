package pipeline

import (
	"cmp"
	"context"
	"fmt"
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
	draftCheck  bool
	strictDraft bool
	root        *RuntimeContext
	staticFacts *staticPackageFacts

	staticCollected bool
	kconfigSeeded   map[string]bool
}

type EvaluateOptions struct {
	Resolved  *config.ResolvedProjectConfig
	Overrides []EphemeralOverride
	OnlyUnits []string
	LogFilter bool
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

func (ws *LoadedWorkspace) Workbench() *config.Workbench {
	if ws == nil || ws.root == nil {
		return nil
	}
	return buildConfigWorkbench(ws.root, true)
}

func (ws *LoadedWorkspace) Evaluate(opts EvaluateOptions) ([]*EvaluatedUnit, error) {
	return ws.evaluate(opts, buildTools, false)
}

func (ws *LoadedWorkspace) evaluate(opts EvaluateOptions, access toolchainAccess, deferOptionKeys bool) ([]*EvaluatedUnit, error) {
	resolved, unitsByName, err := ws.prepareUnitContexts(opts)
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

func (ws *LoadedWorkspace) prepareUnitContexts(opts EvaluateOptions) (*config.ResolvedProjectConfig, map[string]*RuntimeContext, error) {
	if ws == nil || ws.root == nil {
		return nil, nil, fmt.Errorf("workspace is not initialized")
	}
	root := ws.root
	if err := CollectStaticConfig(root); err != nil {
		return nil, nil, err
	}
	resolved := opts.Resolved
	if resolved == nil {
		resolved = root.ResolvedConfig
	}
	if resolved == nil {
		resolved = defaultResolvedConfig(root)
	}

	if resolved.MultiUnit && slices.ContainsFunc(opts.Overrides, func(o EphemeralOverride) bool { return o.Unit == config.SharedScopeName }) {
		var sharedSets []SetItem
		var rem []EphemeralOverride
		for _, o := range opts.Overrides {
			if o.Unit == config.SharedScopeName {
				sharedSets = append(sharedSets, SetItem{Unit: config.SharedScopeName, Pkg: o.Pkg, Opt: o.Opt, Raw: o.Raw})
			} else {
				rem = append(rem, o)
			}
		}
		tmpCtx := *root
		tmpCtx.ResolvedConfig = resolved
		if resolved.Leaf != nil {
			tmpCtx.Config = resolved.Leaf.Clone()
		}
		sharedChanges, err := MutateConfig(&tmpCtx, ConfigMutation{Sets: sharedSets})
		if err != nil {
			return nil, nil, &OverrideError{Err: err}
		}
		resolved = tmpCtx.ResolvedConfig
		if sharedPatch := buildChangesConfigPatch(sharedChanges); sharedPatch != nil {
			for _, uSpec := range resolved.Units {
				insertAt := 0
				for i, t := range uSpec.Tiers {
					if t.Source == config.ProvenanceShared {
						insertAt = i + 1
					}
				}
				nextTiers := make([]config.ConfigTier, 0, len(uSpec.Tiers)+1)
				nextTiers = append(nextTiers, uSpec.Tiers[:insertAt]...)
				nextTiers = append(nextTiers, config.ConfigTier{
					Source: config.ProvenanceOverride,
					Config: sharedPatch.Clone(),
				})
				nextTiers = append(nextTiers, uSpec.Tiers[insertAt:]...)
				uSpec.Tiers = nextTiers
			}
		}
		opts.Overrides = rem
	}

	unitsByName := make(map[string]*RuntimeContext, len(resolved.Units))
	for _, uSpec := range resolved.Units {
		uCtx := newUnitRuntimeContext(root, uSpec)
		if resolved.MultiUnit {
			uCtx.filterableGlobals = ws.sharedAndBroadcastKeys(uSpec)
		}
		unitsByName[uSpec.Name] = uCtx
	}

	if len(opts.Overrides) > 0 {
		if err := applyUnitOverrides(resolved, unitsByName, opts.Overrides); err != nil {
			return nil, nil, &OverrideError{Err: err}
		}
	}
	return resolved, unitsByName, nil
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

func (ws *LoadedWorkspace) sharedAndBroadcastKeys(unit *config.ResolvedUnit) map[string]bool {
	keys := make(map[string]bool)
	for key := range ws.staticFacts.globalOptions {
		switch key {
		case api.TargetOSOptionName, api.TargetTripleOptionName, api.ToolchainOptionName:
			continue
		}
		if !unit.Config.HasExplicitOption("", key) || unit.GlobalOptionOnlyFromShared(key) {
			keys[key] = true
		}
	}
	return keys
}

func applyUnitOverrides(resolved *config.ResolvedProjectConfig, units map[string]*RuntimeContext, overrides []EphemeralOverride) error {
	sessions := make(map[string]*config.ConfigSession)
	unitChanges := make(map[string][]AppliedChange)
	apply := func(name string, o EphemeralOverride) error {
		ctx := units[name]
		if sessions[name] == nil {
			sessions[name] = ctx.editSession()
		}
		changes, err := editConfig(ctx, sessions[name], ConfigMutation{Sets: []SetItem{{Pkg: o.Pkg, Opt: o.Opt, Raw: o.Raw}}})
		if err != nil {
			return fmt.Errorf("unit %q: %w", name, err)
		}
		unitChanges[name] = append(unitChanges[name], changes...)
		return nil
	}
	for _, o := range overrides {
		if o.Unit != "" {
			if !resolved.MultiUnit {
				return fmt.Errorf("unit prefix @%s: is not valid in a single-unit configuration", o.Unit)
			}
			uCtx := units[o.Unit]
			if uCtx == nil {
				return fmt.Errorf("unknown build unit %q (available: %s)", o.Unit, strings.Join(resolved.UnitOrder, ", "))
			}
			if o.Pkg == "" {
				delete(uCtx.filterableGlobals, o.Opt)
			}
			if err := apply(o.Unit, o); err != nil {
				return err
			}
			continue
		}
		matched := 0
		var lastErr error
		for _, uName := range resolved.UnitOrder {
			uCtx := units[uName]
			if _, _, err := ResolveSetPackageOption(uCtx, o.Pkg, o.Opt); err != nil {
				lastErr = err
				continue
			}
			if err := apply(uName, o); err != nil {
				return err
			}
			matched++
		}
		if matched == 0 {
			if lastErr != nil {
				return lastErr
			}
			key := o.Opt
			if o.Pkg != "" {
				key = o.Pkg + ":" + o.Opt
			}
			return fmt.Errorf("option %q not found in any active build unit", key)
		}
	}
	for _, name := range resolved.UnitOrder {
		if session := sessions[name]; session != nil {
			if err := CommitConfig(units[name], session, nil); err != nil {
				return fmt.Errorf("unit %q: %w", name, err)
			}
			if uSpec := resolved.UnitMap[name]; uSpec != nil {
				units[name].setEvalTiers(uSpec.Tiers)
			}
			units[name].appendCLIOverrideTier(unitChanges[name])
		}
	}
	return nil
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
		return ctx.Resolver.GetOrder()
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
		scriptPreset = cmp.Or(entries[0].SelectedPreset(), entries[0].DefaultPreset())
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
