package pipeline

import (
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type preludeOptions struct {
	filterDeps        bool
	freezeDeps        bool
	logFilter         bool
	resolveChip       bool
	resolveConfig     bool
	validateToolchain bool
	resolveTools      bool
}

type buildPrelude struct {
	cfg             *buildConfig
	tools           *build.ResolvedTools
	needed          NeededSet
	rawGlobalFlags  [4][]string
	effectiveFlags  [4][]string
	globalFlagsHash string
}

func prepareBuild(ctx *RuntimeContext, opts preludeOptions) (*buildPrelude, error) {
	var needed NeededSet
	var err error
	if opts.filterDeps {
		needed, err = resolveNeeded(ctx, opts.logFilter, opts.freezeDeps)
	} else {
		needed, err = computeReachable(ctx.DepGraph, configRootOverrides(ctx)...)
	}
	if err != nil {
		return nil, err
	}

	pre := &buildPrelude{needed: needed}
	if opts.filterDeps {
		if err := mergeGlobalOptionsFiltered(ctx, needed); err != nil {
			return nil, err
		}
		extendChipChoice(ctx, needed)
		if err := ValidateConfigValues(ctx, needed); err != nil {
			return nil, err
		}
		if err := resolveDerivedOptions(ctx, needed); err != nil {
			return nil, err
		}
		applyConfigCallbacksForNeeded(ctx, needed, false)
		if err := updateGlobalMacroDefines(ctx); err != nil {
			return nil, err
		}
	}
	if opts.resolveChip {
		if opts.filterDeps {
			if err := resolveActiveChip(ctx, needed); err != nil {
				return nil, err
			}
		} else {
			ResolveActiveChipForDisplay(ctx)
		}
	}
	if opts.resolveConfig {
		cfg, err := resolveBuildConfigForNeeded(ctx, needed, opts.validateToolchain)
		if err != nil {
			return nil, err
		}
		pre.cfg = cfg
		if opts.resolveTools {
			if allNeededAreHostPackages(ctx, needed) {
				if tools, err := build.ResolveTools(cfg.Tc, cfg.Platform); err == nil {
					pre.tools = tools
				} else {
					pre.tools = build.VoidHostTools()
				}
			} else {
				tools, err := build.ResolveTools(cfg.Tc, cfg.Platform)
				if err != nil {
					return nil, err
				}
				pre.tools = tools
			}
		}
	}
	pre.rawGlobalFlags, pre.effectiveFlags, pre.globalFlagsHash = aggregateGlobalFlags(ctx, needed)
	return pre, nil
}

func neededGlobalFlags(ctx *RuntimeContext, needed NeededSet) (cflags, cxxflags, ldflags, links []string) {
	for _, name := range ctx.Resolver.GetOrder() {
		if !needed[name] {
			continue
		}
		if isHostPackage(ctx, name) {
			continue
		}
		buf := ctx.bufferedGlobalFlags[name]
		if buf == nil {
			continue
		}
		cflags = append(cflags, buf.allCFlags()...)
		cxxflags = append(cxxflags, buf.allCxxFlags()...)
		ldflags = append(ldflags, buf.allLdFlags()...)
		links = append(links, buf.allLinks()...)
	}
	return cflags, cxxflags, ldflags, links
}

func aggregateGlobalFlags(ctx *RuntimeContext, needed NeededSet) (raw, effective [4][]string, hash string) {
	raw = [4][]string{}
	raw[0], raw[1], raw[2], raw[3] = neededGlobalFlags(ctx, needed)

	effective = [4][]string{
		append([]string(nil), raw[0]...),
		append([]string(nil), raw[1]...),
		append([]string(nil), raw[2]...),
		append([]string(nil), raw[3]...),
	}
	for _, define := range ctx.globalMacroDefines {
		effective[0] = append(effective[0], "-D"+define)
		effective[1] = append(effective[1], "-D"+define)
	}

	toolchainFlags := toolchain.GetManager().ToolchainGlobalFlags()
	for i := range effective {
		merged := make([]string, 0, len(toolchainFlags[i])+len(effective[i]))
		merged = append(merged, toolchainFlags[i]...)
		merged = append(merged, effective[i]...)
		effective[i] = merged
	}
	return raw, effective, build.HashGlobalFlags(effective)
}

func hostGlobalFlags() (effective [4][]string, hash string) {
	toolchainFlags := toolchain.GetManager().ToolchainGlobalFlags()
	for i := range effective {
		if len(toolchainFlags[i]) > 0 {
			effective[i] = append([]string(nil), toolchainFlags[i]...)
		}
	}
	return effective, build.HashGlobalFlags(effective)
}

func packageGlobalFlagsFor(rc *runContext, node *resolver.PackageNode) ([4][]string, string) {
	if isHostPackageNode(node) {
		return hostGlobalFlags()
	}
	return rc.globalFlags, rc.globalFlagsHash
}
