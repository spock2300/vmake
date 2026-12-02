package pipeline

import (
	"encoding/json"
	"fmt"
	"maps"
	"runtime"

	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type packageBinding struct {
	signature string
	values    map[string]any
	toolchain *toolchain.Toolchain
}

func (s *declareStage) packageBindingValues(name string, base map[string]any) (map[string]any, error) {
	if base == nil {
		base = s.rc.cfg.GlobalValues
	}
	ctx := *s.rc.ctx
	cfg := *s.rc.ctx.Config
	cfg.Entries = maps.Clone(cfg.Entries)
	if entry := cfg.Entries[name]; entry != nil {
		copy := *entry
		cfg.Entries[name] = &copy
	}
	ctx.Config = &cfg
	values, err := PackageConfigValues(&ctx, name, base)
	if err != nil {
		return nil, err
	}
	baseTC, _ := base[api.ToolchainOptionName].(string)
	if baseTC == "" {
		baseTC = s.rc.cfg.TcName
	}
	tcName := resolvePkgToolchain(&ctx, name, baseTC)
	values[api.ToolchainOptionName] = tcName
	return values, nil
}

func (s *declareStage) subGraphRequestSignature(name string, values, scope map[string]any) (string, error) {
	encoded, err := json.Marshal(struct {
		Values map[string]any
		Scope  map[string]any
		Flags  [4][]string
	}{values, scope, s.rc.globalFlags})
	if err != nil {
		return "", fmt.Errorf("subgraph package %s configuration: %w", name, err)
	}
	return string(encoded), nil
}

func (s *declareStage) packageBindingSignature(name string, values map[string]any, tc *toolchain.Toolchain) (string, error) {
	flags, _ := packageGlobalFlagsFor(s.rc, s.rc.ctx.DepGraph.Packages[name])
	encoded, err := json.Marshal(struct {
		Values    map[string]any
		Toolchain *toolchain.Toolchain
		Flags     [4][]string
	}{values, tc, flags})
	if err != nil {
		return "", fmt.Errorf("package %s configuration: %w", name, err)
	}
	return string(encoded), nil
}

func (s *declareStage) matchingPackageBinding(name string, values map[string]any) (*packageBinding, error) {
	bound := s.bindings[name]
	if bound == nil {
		return nil, nil
	}
	tcName, _ := values[api.ToolchainOptionName].(string)
	incompatible := func() error {
		return fmt.Errorf("package %s was already bound to an incompatible build configuration (toolchain %s requested as %s)", name, bound.toolchain.Name, tcName)
	}
	if bound.values[api.ToolchainOptionName] != tcName {
		return nil, incompatible()
	}
	tc := s.rc.cfg.Tc
	if tcName != s.rc.cfg.TcName {
		var err error
		tc, err = toolchain.GetManager().GetToolchain(tcName)
		if err != nil {
			return nil, err
		}
	}
	signature, err := s.packageBindingSignature(name, values, tc)
	if err != nil {
		return nil, err
	}
	if bound.signature != signature {
		return nil, incompatible()
	}
	return bound, nil
}

func (s *declareStage) bindPackage(name string) (*packageBinding, error) {
	values, err := s.packageBindingValues(name, s.scopeValues)
	if err != nil {
		return nil, err
	}
	if bound, err := s.matchingPackageBinding(name, values); bound != nil || err != nil {
		return bound, err
	}
	tcName, _ := values[api.ToolchainOptionName].(string)
	isHost := isHostPackage(s.rc.ctx, name)
	tc := s.rc.cfg.Tc
	if isHost {
		tc, err = toolchain.GetManager().GetToolchain(tcName)
		if err != nil {
			return nil, err
		}
	} else if tcName != s.rc.cfg.TcName {
		tc, err = toolchain.GetManager().SelectToolchain(tcName)
		if err != nil {
			return nil, err
		}
	}
	signature, err := s.packageBindingSignature(name, values, tc)
	if err != nil {
		return nil, err
	}
	copyTC := *tc
	bound := &packageBinding{signature: signature, values: maps.Clone(values), toolchain: &copyTC}
	s.bindings[name] = bound
	platform := platformFromValues(values)
	var tools *build.ResolvedTools
	// Always start host packages with VoidHostTools() before OnBuild so that
	// pure TargetVoid host packages get stable BuildDir = host:<GOOS>/<GOARCH>
	// even when a host C compiler is installed on the machine.
	// finalizeHostPackageBinding upgrades to real host C tools if any non-void
	// target is declared.
	if isHost {
		tools = build.VoidHostTools()
	} else {
		tools, err = s.rc.session.ResolveTools(&copyTC, platform)
		if err != nil {
			return nil, err
		}
	}
	node := s.rc.ctx.DepGraph.Packages[name]
	if s.source.layouts[name] == nil && s.source.pkgDirs[name] == nil {
		return nil, fmt.Errorf("package %s has no build directories", name)
	}
	layout, err := s.source.makeLayout(name, tools)
	if err != nil {
		return nil, err
	}
	if err := s.source.rebindLayout(name, layout); err != nil {
		return nil, err
	}
	if s.rc.budget == nil {
		s.rc.budget = &buildruntime.Budget{Jobs: runtime.NumCPU()}
	}
	if err := api.BindBuildRuntime(node.Pkg, s.rc.budget, s.rc.ctx.Context); err != nil {
		return nil, err
	}
	flags, _ := packageGlobalFlagsFor(s.rc, node)
	node.Pkg.SetGlobalFlags(flags[0], flags[1], flags[2], flags[3])
	return bound, nil
}

func (s *declareStage) finalizeHostPackageBinding(name string) error {
	bound := s.bindings[name]
	if bound == nil || bound.toolchain == nil {
		return nil
	}
	hasNonVoid := false
	for _, target := range s.allTargets[name] {
		if target != nil && target.Kind() != api.TargetVoid {
			hasNonVoid = true
			break
		}
	}
	platform := platformFromValues(bound.values)
	var tools *build.ResolvedTools
	if hasNonVoid {
		tc, err := toolchain.GetManager().SelectToolchain(bound.toolchain.Name)
		if err != nil {
			return fmt.Errorf("host package %s: %w", name, err)
		}
		copyTC := *tc
		bound.toolchain = &copyTC
		tools, err = s.rc.session.ResolveTools(&copyTC, platform)
		if err != nil {
			return fmt.Errorf("host package %s: %w", name, err)
		}
		layout, err := s.source.makeLayout(name, tools)
		if err != nil {
			return err
		}
		if err := s.source.rebindLayout(name, layout); err != nil {
			return err
		}
		if node := s.rc.ctx.DepGraph.Packages[name]; node != nil && node.Pkg != nil {
			node.Pkg.SetDirs(layout.Dirs)
			node.Pkg.SetToolchain(bound.toolchain)
		}
		// Re-run OnBuild with the upgraded host C toolchain BuildDir if the
		// BuildDir rotated from VoidHostTools to the real host C compiler key,
		// so p.BuildPath(...) captured in target declarations/closures matches
		// layout.Dirs.BuildDir.
		if err := s.redeclareHostPackage(name, bound); err != nil {
			return err
		}
	}
	return nil
}

func (s *declareStage) redeclareHostPackage(name string, bound *packageBinding) error {
	node := s.rc.ctx.DepGraph.Packages[name]
	if node == nil || node.Pkg == nil {
		return nil
	}
	lookupBase := s.scopeValues
	if lookupBase == nil {
		lookupBase = s.rc.cfg.GlobalValues
	}
	buildCtx, err := ActivatePackage(s.rc.ctx, name, *s.source.pkgDirs[name], bound.toolchain, bound.values, ActivationOptions{
		Mode: ActivationBuild,
		Configure: func(buildCtx *api.BuildContext) {
			api.BindSetConfigLookup(&buildCtx.ConfigAccessor, newConfigLookup(s.rc.ctx, name, lookupBase, func(pkg string) (map[string]any, bool) {
				binding := s.bindings[pkg]
				if binding == nil {
					return nil, false
				}
				return binding.values, true
			}))
			api.BindSetBuildSubGraphFunc(buildCtx, func(pkgName string) error { return s.buildSubGraph(name, pkgName) })
			api.BindSetDepOutputFunc(buildCtx, func(depRef string) string { return s.computeDepOutput(name, depRef) })
			api.BindSetDepBuildDirFunc(buildCtx, func(depRef string) string { return s.computeDepBuildDirFor(name, buildCtx, depRef) })
			api.BindSetDepSrcDirFunc(buildCtx, func(depRef string) string { return s.computeDepSrcDir(name, depRef) })
			api.BindSetDepPackageDirFunc(buildCtx, func(depRef string) string { return s.computeDepPackageDir(name, depRef) })
		},
	})
	if err != nil {
		return err
	}
	applyBuildContextConfig(buildCtx, node, s.rc.ctx, name, s.conf.needed)
	targets := make(map[string]*api.Target)
	for targetName, target := range buildCtx.GetTargets() {
		targets[targetName] = api.SnapshotTarget(target)
	}
	s.allTargets[name] = targets
	s.buildCtxs[name] = buildCtx
	return nil
}

func (s *declareStage) packageToolchains() map[string]*toolchain.Toolchain {
	result := make(map[string]*toolchain.Toolchain, len(s.bindings))
	for name, bound := range s.bindings {
		result[name] = bound.toolchain
	}
	return result
}
