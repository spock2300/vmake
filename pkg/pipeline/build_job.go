package pipeline

import (
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
)

// packageSourceDirs projects the resolved nodes onto the recipe-root
// directories the configuration and inspection stages consume.
func packageSourceDirs(ctx *RuntimeContext) map[string]*api.PkgDirs {
	dirs := make(map[string]*api.PkgDirs)
	if ctx == nil || ctx.DepGraph == nil {
		return dirs
	}
	for name, node := range ctx.DepGraph.Packages {
		if node == nil || node.Source == nil {
			continue
		}
		dirs[name] = &api.PkgDirs{SourceDir: node.Source.Dir}
	}
	return dirs
}

func workspacePackageDirs(ctx *RuntimeContext) map[string]string {
	if ctx == nil || ctx.DepGraph == nil {
		return nil
	}
	dirs := make(map[string]string, len(ctx.DepGraph.Packages))
	for name, node := range ctx.DepGraph.Packages {
		if node == nil || node.Source == nil {
			continue
		}
		if tree := packageSourceTree(ctx, name, node); tree != "" {
			dirs[name] = tree
		}
	}
	return dirs
}

func buildEnvironment(rc *runContext, src *sourceStage, decl *declareStage) *build.BuildEnv {
	wsDirs := workspacePackageDirs(rc.ctx)
	toolchains := decl.packageToolchains()

	names := make(map[string]bool, len(rc.ctx.DepGraph.Packages)+len(src.layouts)+len(decl.buildCtxs))
	for name := range rc.ctx.DepGraph.Packages {
		names[name] = true
	}
	for name := range src.layouts {
		names[name] = true
	}
	for name := range decl.buildCtxs {
		names[name] = true
	}

	specs := make(map[string]build.PackageSpec, len(names))
	for name := range names {
		spec := build.PackageSpec{
			Layout:                  src.layouts[name],
			BuildCtx:                decl.buildCtxs[name],
			SrcCodeDir:              src.srcCodeDirs[name],
			WorkspaceDir:            wsDirs[name],
			Toolchain:               toolchains[name],
			Host:                    isHostPackage(rc.ctx, name),
			CompilerIndependent:     isCompilerIndependent(rc.ctx, name),
			DefaultVisibilityHidden: packageVisibilityHidden(rc.ctx, name),
		}
		if node := rc.ctx.DepGraph.Packages[name]; node != nil {
			spec.Pkg = node.Pkg
		}
		if spec.BuildCtx != nil {
			spec.Platform = api.Platform{OS: spec.BuildCtx.TargetOS(), Triple: spec.BuildCtx.TargetTriple()}
			spec.LinkerScript = api.BindBuildContextProvidedLinkerScript(spec.BuildCtx)
		} else if spec.Layout != nil && (spec.Layout.Platform.OS != "" || spec.Layout.Platform.Triple != "") {
			spec.Platform = spec.Layout.Platform
		}
		if spec.LinkerScript == "" {
			spec.LinkerScript = packageLinkerScript(rc.ctx, name)
		}
		specs[name] = spec
	}

	hostFlags, _ := hostGlobalFlags()
	return &build.BuildEnv{
		Packages:        specs,
		GlobalFlags:     rc.globalFlags,
		HostGlobalFlags: hostFlags,
		Session:         rc.session,
		RootDir:         rc.ctx.Paths.ProjectDir,
		Jobs:            rc.opts.Jobs,
		KeepGoing:       rc.opts.KeepGoing,
		Budget:          rc.budget,
	}
}
