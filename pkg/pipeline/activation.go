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
	pkgOpts := ctx.allOptions[name]
	visGlobalOpts := visibleGlobalOptionsFor(ctx, node, pkgOpts, ctx.globalOptions)
	visGlobalVals := visibleGlobalValuesFor(ctx, node, pkgOpts, ctx.globalOptions, values)
	platformVals := make(map[string]any, len(pkgVals)+len(visGlobalVals))
	for k, v := range visGlobalVals {
		platformVals[k] = v
	}
	for k, v := range pkgVals {
		platformVals[k] = v
	}
	platform := platformFromValues(platformVals)

	var pkg *api.Package
	if node != nil && node.Pkg != nil {
		pkg = node.Pkg
		if tc != nil {
			tcName := ctx.Values().PackageToolchainWithDefault(name, tc.Name)
			if tcName != tc.Name {
				tc, err = toolchain.GetManager().GetToolchain(tcName)
				if err != nil {
					return nil, err
				}
			}
		}
	}

	var ensureConfig func(srcDir string, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error)
	var kconfigResults map[string]*api.KConfigResult
	if entries := ctx.allKConfigs[name]; len(entries) > 0 {
		ensureConfig = kconfig.EnsurePresetFunc(entries[0], ctx.kconfigPresetFor(name), true)
		savedKConfig := ""
		if ctx.Config != nil {
			savedKConfig = config.GetEntry(ctx.Config, name).KConfig
		}
		if claim := ctx.kconfigPlan[kconfigPath(entries[0], dirs.SourceDir)]; claim != nil {
			savedKConfig = claim.intent.text
			if savedKConfig != "" && claim.entry != entries[0] {
				binding := *entries[0]
				entries = []*api.KConfigEntry{binding.SetKConfigPatches(claim.entry.Patches())}
			}
			ensureConfig = claim.ensure
		}
		kconfigResults, err = kconfig.AttachBuiltin(name, entries, savedKConfig)
		if err != nil {
			return nil, err
		}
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
		Facts: api.BindPhaseFacts{
			Phase:               api.BindPhaseBuild,
			Name:                name,
			Package:             pkg,
			Dirs:                dirs,
			SrcCodeDir:          opts.SrcCodeDir,
			Toolchain:           tc,
			Platform:            platform,
			GlobalFlags:         opts.GlobalFlags,
			VisibilityHidden:    packageVisibilityHidden(ctx, name),
			HostPackage:         isHostPackage(ctx, name),
			CompilerIndependent: isCompilerIndependent(ctx, name),
			EnsureConfig:        ensureConfig,
			Budget:              opts.Budget,
			Context:             ctx.Context,
		},
	})
	if err != nil {
		return nil, err
	}
	return res.Ctx, nil
}
