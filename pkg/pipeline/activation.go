package pipeline

import (
	"os"
	"strings"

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

func projectRootFor(ctx *RuntimeContext) string {
	if ctx == nil {
		return ""
	}
	if ctx.Paths != nil && ctx.Paths.ProjectDir != "" {
		return ctx.Paths.ProjectDir
	}
	return ctx.WorkDir
}

func optionSourceFor(ctx *RuntimeContext, pkg string) func(string) string {
	return func(raw string) string {
		name := strings.TrimSpace(raw)
		if name == "" {
			return ""
		}
		ec := ctx.Values()
		if ref, opt, ok := strings.Cut(name, ":"); ok {
			target := canonicalPkgRef(ctx, pkg, ref)
			if resolved, found := ec.PackageOption(target, opt); found {
				return formatOptionSource(resolved, pkg)
			}
			if resolved, found := ec.GlobalOption(opt); found {
				return formatOptionSource(resolved, pkg)
			}
			return ""
		}
		if resolved, found := ec.PackageOption(pkg, name); found {
			return formatOptionSource(resolved, pkg)
		}
		if resolved, found := ec.GlobalOption(name); found {
			return formatOptionSource(resolved, pkg)
		}
		return ""
	}
}

func formatOptionSource(resolved config.ResolvedOption, pkg string) string {
	source := string(resolved.Provenance)
	if resolved.Owner != "" && resolved.Owner != pkg {
		return source + ":" + resolved.Owner
	}
	return source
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
		configPath := kconfigArtifactPath(entries[0], dirs.BuildDir, dirs.SourceDir)
		ensureConfig = kconfig.EnsurePresetFunc(entries[0], ctx.kconfigPresetFor(name), true)
		if entries[0].BuildConfigPath() != "" {
			ensureConfig = kconfig.EnsurePresetAtFunc(entries[0], ctx.kconfigPresetFor(name), configPath, true)
		}
		savedKConfig := ""
		if ctx.Config != nil {
			savedKConfig = config.GetEntry(ctx.Config, name).KConfig
		}
		if claim := ctx.kconfigPlan[configPath]; claim != nil {
			savedKConfig = claim.intent.text
			if savedKConfig != "" && claim.entry != entries[0] {
				binding := *entries[0]
				entries = []*api.KConfigEntry{binding.SetKConfigPatches(claim.entry.Patches())}
			}
			ensureConfig = claim.ensure
		}
		if savedKConfig == "" && entries[0].BuildConfigPath() != "" {
			if data, readErr := os.ReadFile(configPath); readErr == nil {
				savedKConfig = string(data)
			}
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
		ProfileName:    ctx.ProfileName,
		UnitName:       ctx.UnitName,
		ProjectRoot:    projectRootFor(ctx),
		OptionSource:   optionSourceFor(ctx, name),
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
