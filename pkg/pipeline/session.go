package pipeline

import (
	"fmt"
	"maps"
	"runtime"

	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type packageBinding struct {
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
	var needed NeededSet
	if s.source != nil && s.source.conf != nil {
		needed = s.source.conf.needed
	}
	tcName := evaluateForPackages(&ctx, needed).PackageToolchainWithDefault(name, baseTC)
	values[api.ToolchainOptionName] = tcName
	return values, nil
}

func (s *declareStage) bindPackage(name string) (*packageBinding, error) {
	values, err := s.packageBindingValues(name, nil)
	if err != nil {
		return nil, err
	}
	tcName, _ := values[api.ToolchainOptionName].(string)
	tc, tools, err := s.rc.bindPackageTools(name, tcName, platformFromValues(values))
	if err != nil {
		return nil, err
	}
	copyTC := *tc
	bound := &packageBinding{values: maps.Clone(values), toolchain: &copyTC}
	s.bindings[name] = bound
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
		s.rc.budget = buildruntime.NewBudget(runtime.NumCPU())
	}
	return bound, nil
}

func (s *declareStage) finalizeHostPackageBinding(name string) error {
	bound := s.bindings[name]
	if bound == nil || bound.toolchain == nil {
		return nil
	}
	demand := build.HostCompilerOptional.WithTargets(s.allTargets[name])
	if demand == build.HostCompilerOptional {
		return nil
	}
	tc, err := buildTools.bind(s.rc.ctx.toolchains(), bound.toolchain.Name, demand)
	if err != nil {
		return fmt.Errorf("host package %s: %w", name, err)
	}
	copyTC := *tc
	bound.toolchain = &copyTC
	tools, err := demand.Resolve(s.rc.session, &copyTC, platformFromValues(bound.values))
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
	return s.redeclareHostPackage(name, bound)
}

func (s *declareStage) redeclareHostPackage(name string, bound *packageBinding) error {
	node := s.rc.ctx.DepGraph.Packages[name]
	if node == nil || node.Pkg == nil {
		return nil
	}
	_, err := s.activateAndDeclarePackage(name, node, bound)
	return err
}

func (s *declareStage) packageToolchains() map[string]*toolchain.Toolchain {
	result := make(map[string]*toolchain.Toolchain, len(s.bindings))
	for name, bound := range s.bindings {
		result[name] = bound.toolchain
	}
	return result
}
