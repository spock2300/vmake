package pipeline

import (
	"fmt"
	"maps"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
	vlog "github.com/spock2300/vmake/pkg/log"
)

func requestedIntent(entry *config.EntryConfig) kconfig.Intent {
	if entry == nil {
		return kconfig.Intent{}
	}
	if entry.KConfig != "" {
		return kconfig.Intent{Text: entry.KConfig}
	}
	return kconfig.Intent{Preset: entry.SelectedPreset}
}

func newKConfigClaim(unit string, ctx *RuntimeContext, pkg string, k *api.KConfigEntry, sourceDir, buildDir string) (*kconfig.Claim, error) {
	intent := kconfig.Intent{}
	if ctx != nil && ctx.Config != nil {
		intent = requestedIntent(ctx.Config.Entries[pkg])
	}
	if ctx != nil && api.BindKConfigSpec(k).BuildConfigPath != "" && intent.Text == "" {
		intent.Preset = ctx.kconfigPresetFor(pkg)
	}
	claim, err := kconfig.NewClaim(kconfig.ClaimOptions{
		Entry:     k,
		Unit:      unit,
		Package:   pkg,
		Intent:    intent,
		SourceDir: sourceDir,
		BuildDir:  buildDir,
	})
	if err != nil {
		return nil, fmt.Errorf("package %s: %w", pkg, err)
	}
	return claim, nil
}

func (p *MultiUnitPlan) planKConfigs(materialized bool) (*kconfig.Plan, error) {
	plan := kconfig.NewPlan()
	for _, unit := range p.Active {
		u := p.Units[unit]
		var dirs map[string]*api.PkgDirs
		if materialized {
			dirs = u.Source.pkgDirs
		}
		if err := addUnitKConfigClaims(plan, unit, u.Ctx, dirs, u.Conf.needed); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

func addUnitKConfigClaims(plan *kconfig.Plan, unit string, ctx *RuntimeContext, dirs map[string]*api.PkgDirs, needed NeededSet) error {
	for _, pkg := range ctx.Resolver.GetOrder() {
		if !needed[pkg] || len(ctx.facts().kconfigs[pkg]) == 0 {
			continue
		}
		fallback := ""
		buildDir := ""
		if d := dirs[pkg]; d != nil {
			fallback = d.RecipeDir
			buildDir = d.BuildDir
			if ctx.DepGraph != nil {
				if node := ctx.DepGraph.Packages[pkg]; node != nil && node.Source != nil && fallback != "" && (!node.IsLocal() || node.HasOwnGit()) {
					if err := rebaseKConfigSourceDirs(ctx, pkg, node.Source.Dir, fallback); err != nil {
						return err
					}
				}
			}
		}
		k := ctx.facts().kconfigs[pkg][0]
		claim, err := newKConfigClaim(unit, ctx, pkg, k, fallback, buildDir)
		if err != nil {
			return err
		}
		if err := plan.Add(claim); err != nil {
			return err
		}
	}
	return nil
}

func checkDraftKConfigs(ctx *RuntimeContext, next *config.ResolvedProjectConfig) error {
	var preparedUnits map[string]*RuntimeContext
	if ctx != nil && ctx.DepGraph != nil && ctx.Resolver != nil && next != nil {
		tmpl := newDraftTemplate(ctx)
		work := newUnitRuntimeContext(tmpl, &config.ResolvedUnit{Config: next.Leaf})
		bindDraftWorkspace(work, false)
		work.ResolvedConfig = next
		_, unitsByName, _, err := work.Workspace().prepareUnitContexts(EvaluateOptions{
			Resolved: next,
		})
		if err != nil {
			return err
		}
		preparedUnits = unitsByName
	}

	var claims []*kconfig.Claim
	for _, unit := range next.Units {
		var active NeededSet
		for _, pkg := range slices.Sorted(maps.Keys(unit.Config.Entries)) {
			entries := ctx.facts().kconfigs[pkg]
			if len(entries) == 0 {
				continue
			}
			if requestedIntent(unit.Config.Entries[pkg]).Empty() {
				continue
			}
			if active == nil && preparedUnits != nil {
				uCtx := preparedUnits[unit.Name]
				if uCtx == nil {
					work := *ctx
					work.Config = unit.Config
					work.unitRoots = unit.Roots
					uCtx = &work
				}
				roots := configRootOverrides(uCtx)
				_, deps, _, err := evalTopologicalConfigPure(uCtx, roots, false)
				if err != nil {
					return fmt.Errorf("unit %s: %w", unit.Name, err)
				}
				needed, err := computeNeededForDeps(uCtx.DepGraph, deps, roots)
				if err != nil {
					return err
				}
				active = needed.Set
			}
			if active != nil && !active[pkg] {
				continue
			}
			k := entries[0]
			claim, err := kconfig.NewClaim(kconfig.ClaimOptions{
				Entry:   k,
				Unit:    unit.Name,
				Package: pkg,
				Intent:  requestedIntent(unit.Config.Entries[pkg]),
			})
			if err != nil {
				return fmt.Errorf("unit %s package %s: %w", unit.Name, pkg, err)
			}
			claims = append(claims, claim)
		}
	}
	_, err := kconfig.BuildPlan(claims...)
	return err
}

func restoreKConfigPlan(plan *kconfig.Plan) error {
	return plan.Restore(func(pkg string, size int) {
		vlog.Info("Restored .config for %s (%d bytes)", pkg, size)
	})
}

func (s *sourceStage) restoreKConfigs() error {
	return restoreKConfigFiles(s.rc.ctx, s.pkgDirs, s.conf.needed)
}

func restoreKConfigFiles(ctx *RuntimeContext, pkgDirs map[string]*api.PkgDirs, needed NeededSet) error {
	plan := kconfig.NewPlan()
	if err := addUnitKConfigClaims(plan, ctx.effectiveUnitName(), ctx, pkgDirs, needed); err != nil {
		return err
	}
	if ctx.kconfigPlan != nil {
		if err := ctx.kconfigPlan.Merge(plan); err != nil {
			return err
		}
	}
	return restoreKConfigPlan(plan)
}
