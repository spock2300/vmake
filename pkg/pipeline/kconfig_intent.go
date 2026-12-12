package pipeline

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
)

type kconfigIntent struct{ preset, text string }

func requestedKConfig(entry *config.EntryConfig) kconfigIntent {
	if entry == nil {
		return kconfigIntent{}
	}
	if entry.KConfig != "" {
		return kconfigIntent{text: entry.KConfig}
	}
	return kconfigIntent{preset: entry.SelectedPreset}
}

type kconfigClaim struct {
	unit, pkg string
	intent    kconfigIntent
	entry     *api.KConfigEntry
	generated bool
}

func (c *kconfigClaim) ensure(srcDir string, runMake func(string, map[string]string, ...string) error) (bool, error) {
	if c.intent.text != "" || c.generated {
		return false, nil
	}
	if c.entry.SrcDir() != "" {
		srcDir = c.entry.SrcDir()
	}
	generated, err := kconfig.GeneratePreset(c.entry, c.intent.preset, srcDir, true, runMake)
	if err == nil {
		c.generated = generated
	}
	return generated, err
}

type kconfigPlan map[string]*kconfigClaim

func kconfigPath(entry *api.KConfigEntry, fallback string) string {
	dir := entry.SrcDir()
	if dir == "" {
		dir = fallback
	}
	if dir == "" {
		return ""
	}
	name := entry.ConfigPath()
	if name == "" {
		name = ".config"
	}
	path := filepath.Join(dir, name)
	for p := path; ; p = filepath.Dir(p) {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			rel, err := filepath.Rel(p, path)
			if err == nil {
				return filepath.Join(real, rel)
			}
		}
		if filepath.Dir(p) == p {
			return path
		}
	}
}

func (plan kconfigPlan) add(path, unit, pkg string, k *api.KConfigEntry, entry *config.EntryConfig) error {
	intent := requestedKConfig(entry)
	if intent == (kconfigIntent{}) || path == "" {
		return nil
	}
	if prev := plan[path]; prev != nil {
		if prev.intent != intent || !maps.Equal(prev.entry.Patches(), k.Patches()) {
			return fmt.Errorf("shared package %s has conflicting Kconfig .config content between unit %q and unit %q (%s, %s)", prev.pkg, prev.unit, unit, pkg, path)
		}
		return nil
	}
	plan[path] = &kconfigClaim{unit: unit, pkg: pkg, entry: k, intent: intent}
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
		if !needed[pkg] || len(ctx.allKConfigs[pkg]) == 0 {
			continue
		}
		fallback := ""
		if d := dirs[pkg]; d != nil {
			fallback = d.SourceDir
			if ctx.DepGraph != nil {
				if node := ctx.DepGraph.Packages[pkg]; node != nil && !node.IsLocal() && node.Source != nil && fallback != "" {
					if err := rebaseKConfigSourceDirs(ctx, pkg, node.Source.Dir, fallback); err != nil {
						return err
					}
				}
			}
		}
		k := ctx.allKConfigs[pkg][0]
		if err := plan.add(kconfigPath(k, fallback), unit, pkg, k, ctx.Config.Entries[pkg]); err != nil {
			return err
		}
	}
	return nil
}

func checkDraftKConfigs(ctx *RuntimeContext, s *config.ConfigSession, next *config.ResolvedProjectConfig) error {
	plan := make(kconfigPlan)
	for _, unit := range next.Units {
		scope := s.Scope(unit.Name)
		for _, pkg := range slices.Sorted(maps.Keys(unit.Config.Entries)) {
			entries := ctx.allKConfigs[pkg]
			if len(entries) == 0 {
				continue
			}
			if scope != nil && scope.FocusActive() && !scope.Preview().ActivePackages[pkg] {
				continue
			}
			k := entries[0]
			if err := plan.add(kconfigPath(k, ""), unit.Name, pkg, k, unit.Config.Entries[pkg]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p kconfigPlan) restore() error {
	for _, path := range slices.Sorted(maps.Keys(p)) {
		claim := p[path]
		if claim.intent.text == "" {
			continue
		}
		if err := restoreKConfig(path, claim); err != nil {
			return fmt.Errorf("restore kconfig %s: %w", claim.pkg, err)
		}
	}
	return nil
}
