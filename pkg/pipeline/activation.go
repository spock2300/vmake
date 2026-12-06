package pipeline

import (
	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

// ActivationMode selects the effect level of a package activation.
type ActivationMode int

const (
	// ActivationBuild performs real OnBuild wiring: config lookup with bound
	// package values, real dependency callbacks and config defines.
	ActivationBuild ActivationMode = iota
	// ActivationDeclarative performs dry-run OnBuild wiring used by inspect,
	// query, check-symbols, config check and deps graph.
	ActivationDeclarative
)

// ActivationOptions carries the parts that necessarily differ between the two
// activation paths. Configure runs after the shared wiring and before
// ExecBuildFuncs, so callers can install their config lookup and dependency
// callbacks.
type ActivationOptions struct {
	Mode         ActivationMode
	Configure    func(*api.BuildContext)
	KnownTargets map[string]map[string]*api.Target
	SrcCodeDir   string
	GlobalFlags  [4][]string
	Budget       *buildruntime.Budget
}

// ActivatePackage is the single package-activation path for build and
// declarative phases. It populates the per-invocation BuildContext runtime
// environment without mutating the shared Package definition.
func ActivatePackage(ctx *RuntimeContext, name string, dirs api.PkgDirs, tc *toolchain.Toolchain, values map[string]any, opts ActivationOptions) (*api.BuildContext, error) {
	buildCtx, err := newBuildContext(ctx, name, values)
	if err != nil {
		return nil, err
	}
	platform := platformFromValues(api.BindCfgVals(&buildCtx.ConfigAccessor))
	if opts.Mode == ActivationDeclarative {
		buildCtx.SetDryRun(true)
		api.BindSetConfigLookup(&buildCtx.ConfigAccessor, newConfigLookup(ctx, name, values, nil))
		api.BindSetDepOutputFunc(buildCtx, func(string) string { return "" })
		api.BindSetDepBuildDirFunc(buildCtx, func(string) string { return "" })
		api.BindTargetOutputResolver(buildCtx, func(ref, outName string) (string, error) {
			return resolveDryRunTargetOutput(ctx, name, buildCtx, opts.KnownTargets, ref, outName)
		})
		api.BindSetDepSrcDirFunc(buildCtx, func(string) string { return "" })
		api.BindSetDepPackageDirFunc(buildCtx, func(depRef string) string {
			validateDirectDepPackageRef(ctx, name, depRef)
			return ""
		})
	}

	var node = ctx.DepGraph.Packages[name]
	if node != nil && node.Pkg != nil {
		pkg := node.Pkg
		if tc != nil {
			tcName := resolvePkgToolchain(ctx, name, tc.Name)
			if tcName != tc.Name {
				tc, err = toolchain.GetManager().GetToolchain(tcName)
				if err != nil {
					return nil, err
				}
			}
			flags := api.DefaultBuildFlags(tc.Name, platform.OSOrHost())
			buildCtx.SetDefaultFlags(flags.CFlags, flags.CxxFlags, flags.LdFlags)
		}
		api.BindSetPackage(buildCtx, pkg)
		api.BindBuildContextRuntime(buildCtx, api.BindRuntimeConfig{
			Dirs:                    dirs,
			SrcCodeDir:              opts.SrcCodeDir,
			Toolchain:               tc,
			Platform:                platform,
			GlobalFlags:             opts.GlobalFlags,
			DefaultVisibilityHidden: packageVisibilityHidden(ctx, name),
			HostPackage:             isHostPackage(ctx, name),
			DryRun:                  opts.Mode == ActivationDeclarative,
			KConfigEntries:          ctx.allKConfigs[name],
			Budget:                  opts.Budget,
			Context:                 ctx.Context,
		})
		if opts.Configure != nil {
			opts.Configure(buildCtx)
		}
		api.BindPackageExecBuildFuncs(pkg, dirs.SourceDir, func(fn api.BuildFunc) {
			fn(buildCtx)
		})
		return buildCtx, nil
	}
	if opts.Configure != nil {
		opts.Configure(buildCtx)
	}
	return buildCtx, nil
}
