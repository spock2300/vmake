package pipeline

import (
	"fmt"
	"maps"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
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

type kconfigPlan map[string]*kconfig.Claim

func newKConfigClaim(unit string, ctx *RuntimeContext, pkg string, k *api.KConfigEntry, sourceDir, buildDir string) (*kconfig.Claim, error) {
	intent := kconfig.Intent{}
	if ctx != nil && ctx.Config != nil {
		intent = requestedIntent(ctx.Config.Entries[pkg])
	}
	if ctx != nil && k.BuildConfigPath() != "" && intent.Text == "" {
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

func claimKey(claim *kconfig.Claim) string {
	if claim.Artifact() && claim.Path() != "" {
		return "artifact-path\x00" + claim.Path()
	}
	return claim.Identity()
}

func (plan kconfigPlan) add(claim *kconfig.Claim) error {
	if claim == nil || claim.Identity() == "" || claim.Intent().Empty() {
		return nil
	}
	key := claimKey(claim)
	if prev := plan[key]; prev != nil {
		if !prev.SameContent(claim) {
			return fmt.Errorf("shared package %s has conflicting Kconfig .config content between unit %q and unit %q (%s, %s)", prev.Package(), prev.Unit(), claim.Unit(), claim.Package(), prev.DisplayPath())
		}
		return nil
	}
	plan[key] = claim
	return nil
}

func (p *MultiUnitPlan) planKConfigs(materialized bool) (kconfigPlan, error) {
	plan := make(kconfigPlan)
	for _, unit := range p.Active {
		u := p.Units[unit]
		var dirs map[string]*api.PkgDirs
		if materialized {
			dirs = u.Source.pkgDirs
		}
		if err := plan.addUnit(unit, u.Ctx, dirs, u.Conf.needed); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

func (plan kconfigPlan) addUnit(unit string, ctx *RuntimeContext, dirs map[string]*api.PkgDirs, needed NeededSet) error {
	for _, pkg := range ctx.Resolver.GetOrder() {
		if !needed[pkg] || len(ctx.facts().kconfigs[pkg]) == 0 {
			continue
		}
		fallback := ""
		buildDir := ""
		if d := dirs[pkg]; d != nil {
			fallback = d.SourceDir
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
		if err := plan.add(claim); err != nil {
			return err
		}
	}
	return nil
}

func checkDraftKConfigs(ctx *RuntimeContext, s *config.ConfigSession, next *config.ResolvedProjectConfig) error {
	plan := make(kconfigPlan)
	for _, unit := range next.Units {
		scope := s.Scope(unit.Name)
		var active NeededSet
		if scope != nil && scope.FocusActive() {
			active = scope.Preview().ActivePackages
		}
		for _, pkg := range slices.Sorted(maps.Keys(unit.Config.Entries)) {
			entries := ctx.facts().kconfigs[pkg]
			if len(entries) == 0 {
				continue
			}
			if requestedIntent(unit.Config.Entries[pkg]).Empty() {
				continue
			}
			if active == nil && ctx.DepGraph != nil && ctx.Resolver != nil {
				work := *ctx
				work.Config = unit.Config
				work.unitRoots = unit.Roots
				roots := configRootOverrides(&work)
				_, deps, _, err := evalTopologicalConfigPure(&work, roots, false)
				if err != nil {
					return fmt.Errorf("unit %s: %w", unit.Name, err)
				}
				needed, err := computeNeededForDeps(work.DepGraph, deps, roots)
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
			if err := plan.add(claim); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p kconfigPlan) restore() error {
	for _, key := range slices.Sorted(maps.Keys(p)) {
		claim := p[key]
		if claim.Intent().Text == "" || claim.Path() == "" {
			continue
		}
		if err := restoreKConfig(claim.Path(), claim); err != nil {
			return fmt.Errorf("restore kconfig %s: %w", claim.Package(), err)
		}
	}
	return nil
}
