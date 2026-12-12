package pipeline

import (
	"context"
	"fmt"
	"maps"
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
	draftCheck bool
	root       *RuntimeContext

	PkgOptions          map[string]map[string]*api.Option
	PkgKConfigs         map[string][]*api.KConfigEntry
	PkgChipProfiles     map[string]api.ChipProfile
	PkgHostFlags        map[string]bool
	PkgVisibilityHidden map[string]bool
	PkgLinkerScripts    map[string]string
	ConfigGlobalFlags   map[string]api.BindGlobalFlags
	ChipProfiles        map[string]api.ChipProfile
	StaticGlobalOptions map[string]*api.Option

	compilerIndependent map[string]bool
	staticCollected     bool
	kconfigSeeded       map[string]bool
}

type EvaluateOptions struct {
	Resolved  *config.ResolvedProjectConfig
	Overrides []EphemeralOverride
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
	return ws.evaluate(opts, buildTools)
}

func (ws *LoadedWorkspace) evaluate(opts EvaluateOptions, access toolchainAccess) ([]*EvaluatedUnit, error) {
	if ws == nil || ws.root == nil {
		return nil, fmt.Errorf("workspace is not initialized")
	}
	root := ws.root
	if err := CollectStaticConfig(root); err != nil {
		return nil, err
	}
	resolved := opts.Resolved
	if resolved == nil {
		resolved = root.ResolvedConfig
	}
	if resolved == nil {
		u := &config.ResolvedUnit{
			Name:    config.DefaultUnitName,
			Roots:   configRootOverrides(root),
			Install: true,
			Config:  root.Config.Clone(),
		}
		resolved = &config.ResolvedProjectConfig{
			MultiUnit: false,
			Path:      root.ConfigPath,
			Leaf:      root.Config,
			Units:     []*config.ResolvedUnit{u},
			UnitMap:   map[string]*config.ResolvedUnit{config.DefaultUnitName: u},
			UnitOrder: []string{config.DefaultUnitName},
		}
	}

	unitErr := func(unit string, err error) error {
		if !resolved.MultiUnit {
			return err
		}
		return fmt.Errorf("unit %q: %w", unit, err)
	}

	unitsByName := make(map[string]*RuntimeContext, len(resolved.Units))
	for _, uSpec := range resolved.Units {
		unitsByName[uSpec.Name] = newUnitRuntimeContext(root, uSpec)
	}

	if len(opts.Overrides) > 0 {
		if err := applyUnitOverrides(resolved, unitsByName, opts.Overrides); err != nil {
			return nil, &OverrideError{Err: err}
		}
	}

	out := make([]*EvaluatedUnit, 0, len(resolved.UnitOrder))
	for _, uName := range resolved.UnitOrder {
		uSpec := resolved.UnitMap[uName]
		uCtx := unitsByName[uName]
		if err := ApplyConfigured(uCtx); err != nil {
			return nil, unitErr(uName, err)
		}
		pre, err := prepareBuildUnit(uCtx, opts.LogFilter, access)
		if err != nil {
			return nil, unitErr(uName, err)
		}
		out = append(out, &EvaluatedUnit{
			Name:    uSpec.Name,
			Install: uSpec.Install,
			Roots:   append([]string(nil), uSpec.Roots...),
			Spec:    uSpec,
			Ctx:     uCtx,
			Prelude: pre,
		})
	}
	return out, nil
}

func applyUnitOverrides(resolved *config.ResolvedProjectConfig, units map[string]*RuntimeContext, overrides []EphemeralOverride) error {
	sessions := make(map[string]*config.ConfigSession)
	apply := func(name string, o EphemeralOverride) error {
		ctx := units[name]
		if sessions[name] == nil {
			sessions[name] = ctx.editSession()
		}
		_, err := editConfig(ctx, sessions[name], ConfigMutation{Sets: []SetItem{{Pkg: o.Pkg, Opt: o.Opt, Raw: o.Raw}}})
		if err != nil {
			return fmt.Errorf("unit %q: %w", name, err)
		}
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
		}
	}
	return nil
}

func (ctx *RuntimeContext) Workspace() *LoadedWorkspace {
	if ctx == nil {
		return nil
	}
	if ctx.ws == nil {
		ctx.ws = &LoadedWorkspace{
			root:                ctx,
			PkgOptions:          ctx.allOptions,
			PkgKConfigs:         ctx.allKConfigs,
			PkgChipProfiles:     ctx.pkgChipProfiles,
			PkgHostFlags:        ctx.pkgHostFlags,
			PkgVisibilityHidden: ctx.pkgVisibilityHidden,
			PkgLinkerScripts:    ctx.pkgLinkerScripts,
			ChipProfiles:        ctx.chipProfiles,
			StaticGlobalOptions: maps.Clone(ctx.globalOptions),
			ConfigGlobalFlags:   make(map[string]api.BindGlobalFlags),
			kconfigSeeded:       make(map[string]bool),
		}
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

func (ctx *RuntimeContext) kconfigPresetFor(pkgName string) string {
	if ctx == nil {
		return ""
	}
	if ctx.kconfigPresets != nil {
		if preset := ctx.kconfigPresets[pkgName]; preset != "" {
			return preset
		}
	}
	if ctx.Config != nil {
		if preset := config.GetEntry(ctx.Config, pkgName).SelectedPreset; preset != "" {
			return preset
		}
	}
	if entries := ctx.allKConfigs[pkgName]; len(entries) > 0 {
		if preset := entries[0].SelectedPreset(); preset != "" {
			return preset
		}
		return entries[0].DefaultPreset()
	}
	return ""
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
