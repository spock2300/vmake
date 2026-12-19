package pipeline

import (
	"context"
	"strings"

	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type packagePhaseFactsInput struct {
	Phase        api.BindPhase
	Name         string
	Node         *resolver.PackageNode
	Dirs         api.PkgDirs
	SrcCodeDir   string
	Toolchain    *toolchain.Toolchain
	Platform     api.Platform
	PlatformBase map[string]any
	GlobalFlags  [4][]string
	EnsureConfig api.BindEnsureConfigFunc
	Budget       *buildruntime.Budget
	Context      context.Context
}

func (ctx *RuntimeContext) packagePhaseFacts(in packagePhaseFactsInput) (api.BindPhaseFacts, error) {
	platform := in.Platform
	if platform.OS == "" {
		var err error
		if in.PlatformBase != nil {
			platform, err = ctx.Values().PackagePlatformWithBase(in.Name, in.PlatformBase)
		} else {
			platform, err = ctx.Values().PackagePlatform(in.Name)
		}
		if err != nil {
			return api.BindPhaseFacts{}, err
		}
	}
	node := in.Node
	if node == nil && ctx != nil && ctx.DepGraph != nil {
		node = ctx.DepGraph.Packages[in.Name]
	}
	var pkg *api.Package
	if node != nil {
		pkg = node.Pkg
	}
	facts := api.BindPhaseFacts{
		Phase:               in.Phase,
		Name:                in.Name,
		Package:             pkg,
		Dirs:                in.Dirs,
		SrcCodeDir:          in.SrcCodeDir,
		Platform:            platform,
		Toolchain:           in.Toolchain,
		GlobalFlags:         in.GlobalFlags,
		VisibilityHidden:    packageVisibilityHidden(ctx, in.Name),
		HostPackage:         isHostPackage(ctx, in.Name),
		CompilerIndependent: isCompilerIndependent(ctx, in.Name),
		ReadOnlyScripts:     ctx.effectiveLockPolicy().ReadOnlyScripts,
		EnsureConfig:        in.EnsureConfig,
		Budget:              in.Budget,
		Context:             in.Context,
		Host:                hostFactsFor(ctx, in.Name),
	}
	return facts, nil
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

func hostFactsFor(ctx *RuntimeContext, name string) api.BindHostFacts {
	if ctx == nil {
		return api.BindHostFacts{}
	}
	ec := ctx.Values()
	graph := ctx.DepGraph
	canonical := func(ref string) string { return canonicalPkgRefInGraph(graph, name, ref) }
	return api.BindHostFacts{
		ActiveProfile: ctx.ProfileName,
		ProjectRoot:   projectRootFor(ctx),
		OptionSource: func(raw string) string {
			if ref, opt, qualified := strings.Cut(strings.TrimSpace(raw), ":"); qualified {
				if err := checkOptionAccess(ctx, name, canonical(ref), opt); err != nil {
					return ""
				}
			}
			return ec.OptionSource(name, raw, canonical)
		},
	}
}
