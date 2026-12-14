package pipeline

import (
	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type ActivationOptions struct {
	Callbacks   api.BindBuildCallbacks
	SrcCodeDir  string
	GlobalFlags [4][]string
	Budget      *buildruntime.Budget
}

func ActivatePackage(ctx *RuntimeContext, name string, dirs api.PkgDirs, tc *toolchain.Toolchain, values map[string]any, opts ActivationOptions) (*api.BuildContext, error) {
	pkgVals, err := PackageConfigValues(ctx, name, values)
	if err != nil {
		return nil, err
	}
	var node *resolver.PackageNode
	if ctx.DepGraph != nil {
		node = ctx.DepGraph.Packages[name]
	}
	pkgOpts := ctx.facts().options[name]
	visGlobalOpts := visibleGlobalOptionsFor(ctx, node, pkgOpts, ctx.facts().globalOptions)
	visGlobalVals := visibleGlobalValuesFor(ctx, node, pkgOpts, ctx.facts().globalOptions, values)
	if node != nil && node.Pkg != nil && tc != nil {
		tcName := ctx.Values().PackageToolchainWithDefault(name, tc.Name)
		if tcName != tc.Name {
			tc, err = toolchain.GetManager().GetToolchain(tcName)
			if err != nil {
				return nil, err
			}
		}
	}

	var ensureConfig func(srcDir string, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error)
	var kconfigResults map[string]*api.KConfigResult
	if entries := ctx.facts().kconfigs[name]; len(entries) > 0 {
		claim, claimErr := newKConfigClaim(ctx.kconfigUnit(), ctx, name, entries[0], dirs.SourceDir, dirs.BuildDir)
		if claimErr != nil {
			return nil, claimErr
		}
		savedKConfig := ""
		if ctx.Config != nil {
			savedKConfig = config.GetEntry(ctx.Config, name).KConfig
		}
		ensureClaim := claim
		if planned := ctx.kconfigPlan[claim.Identity()]; planned != nil {
			savedKConfig = planned.Intent().Text
			if savedKConfig != "" && planned.Entry() != entries[0] {
				binding := *entries[0]
				entries = []*api.KConfigEntry{binding.SetKConfigPatches(planned.Entry().Patches())}
			}
			ensureClaim = planned
		}
		if savedKConfig == "" && entries[0].BuildConfigPath() != "" {
			if data, ok := claim.ReadText(); ok {
				savedKConfig = data
			}
		}
		ensureConfig = func(srcDir string, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error) {
			return ensureClaim.Ensure(srcDir, ctx.kconfigPresetFor(name), true, runMake)
		}
		kconfigResults, err = kconfig.AttachBuiltin(name, entries, savedKConfig)
		if err != nil {
			return nil, err
		}
	}

	phaseFacts, err := ctx.packagePhaseFacts(packagePhaseFactsInput{
		Phase:        api.BindPhaseBuild,
		Name:         name,
		Node:         node,
		Dirs:         dirs,
		SrcCodeDir:   opts.SrcCodeDir,
		Toolchain:    tc,
		PlatformBase: values,
		GlobalFlags:  opts.GlobalFlags,
		EnsureConfig: ensureConfig,
		Budget:       opts.Budget,
		Context:      ctx.Context,
	})
	if err != nil {
		return nil, err
	}
	res, err := api.BindEvalBuild(api.BindBuildInput{
		DraftCheck:     ctx.ws != nil && ctx.ws.draftCheck,
		WorkDir:        dirs.SourceDir,
		Options:        pkgOpts,
		VisibleGlobals: visGlobalOpts,
		Values:         pkgVals,
		GlobalValues:   visGlobalVals,
		KConfigs:       kconfigResults,
		Callbacks:      opts.Callbacks,
		Facts:          phaseFacts,
	})
	if err != nil {
		return nil, err
	}
	return res.Ctx, nil
}
