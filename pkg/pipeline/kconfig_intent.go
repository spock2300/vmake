package pipeline

import (
	"fmt"
	"maps"
	"os"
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
	for range 40 {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			return real
		}
		link, err := os.Readlink(path)
		if err != nil {
			break
		}
		if !filepath.IsAbs(link) {
			parent, err := filepath.EvalSymlinks(filepath.Dir(path))
			if err != nil {
				break
			}
			link = parent + string(filepath.Separator) + link
		}
		dir, base := filepath.Split(link)
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			link = filepath.Join(real, base)
		}
		path = link
	}
	for p := filepath.Dir(path); ; p = filepath.Dir(p) {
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

func kconfigArtifactPath(entry *api.KConfigEntry, buildDir, fallback string) string {
	if entry != nil && entry.BuildConfigPath() != "" && buildDir != "" {
		path := entry.BuildConfigPath()
		if filepath.IsAbs(path) {
			return filepath.Clean(path)
		}
		return filepath.Join(buildDir, filepath.FromSlash(path))
	}
	return kconfigPath(entry, fallback)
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
		path := kconfigArtifactPath(k, buildDir, fallback)
		if k.BuildConfigPath() != "" && buildDir == "" {
			path = "@artifact:" + unit + ":" + filepath.ToSlash(k.BuildConfigPath())
		}
		if err := plan.add(path, unit, pkg, k, ctx.Config.Entries[pkg]); err != nil {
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
			if requestedKConfig(unit.Config.Entries[pkg]) == (kconfigIntent{}) {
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
			path := kconfigPath(k, "")
			if k.BuildConfigPath() != "" {
				path = "@unit:" + unit.Name + ":" + k.BuildConfigPath()
			}
			if err := plan.add(path, unit.Name, pkg, k, unit.Config.Entries[pkg]); err != nil {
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
