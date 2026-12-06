package pipeline

import (
	"maps"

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

func buildEnvironment(rc *runContext, cfg *configStage, src *sourceStage, decl *declareStage) *build.BuildEnv {
	packages := make(map[string]*api.Package)
	packagePlatforms := make(map[string]api.Platform)
	visibilityHidden := make(map[string]bool)
	linkerScripts := make(map[string]string)
	for _, name := range rc.ctx.Resolver.GetOrder() {
		node := rc.ctx.DepGraph.Packages[name]
		if node != nil && node.Pkg != nil {
			packages[name] = node.Pkg
		}
		if bctx := decl.buildCtxs[name]; bctx != nil {
			packagePlatforms[name] = api.Platform{OS: bctx.TargetOS(), Triple: bctx.TargetTriple()}
			if ld := api.BindBuildContextProvidedLinkerScript(bctx); ld != "" {
				linkerScripts[name] = ld
			}
		} else if layout := src.layouts[name]; layout != nil && (layout.Platform.OS != "" || layout.Platform.Triple != "") {
			packagePlatforms[name] = layout.Platform
		}
		if packageVisibilityHidden(rc.ctx, name) {
			visibilityHidden[name] = true
		}
		if linkerScripts[name] == "" {
			if ld := packageLinkerScript(rc.ctx, name); ld != "" {
				linkerScripts[name] = ld
			}
		}
	}
	hostFlags, _ := hostGlobalFlags()
	return &build.BuildEnv{
		Layouts:          src.layouts,
		Packages:         packages,
		BuildCtxs:        decl.buildCtxs,
		PackageSrcDirs:   maps.Clone(src.srcCodeDirs),
		PackagePlatforms: packagePlatforms,
		VisibilityHidden: visibilityHidden,
		LinkerScripts:    linkerScripts,
		WorkspaceDirs:    workspacePackageDirs(rc.ctx),
		Toolchains:       decl.packageToolchains(),
		Options:          cfg.allPkgOptions,
		GlobalFlags:      rc.globalFlags,
		HostGlobalFlags:  hostFlags,
		Session:          rc.session,
		RootDir:          rc.ctx.Paths.ProjectDir,
		Jobs:             rc.opts.Jobs,
		KeepGoing:        rc.opts.KeepGoing,
	}
}
