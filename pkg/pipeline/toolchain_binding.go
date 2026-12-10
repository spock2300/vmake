package pipeline

import (
	"errors"
	"fmt"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type toolchainAccess uint8

const (
	definitionOnly toolchainAccess = iota
	installedTools
	buildTools
)

func (access toolchainAccess) bind(name string, demand build.ToolDemand) (*toolchain.Toolchain, error) {
	mgr := toolchain.GetManager()
	if access == buildTools && demand == build.CompilerTools {
		return mgr.SelectToolchain(name)
	}
	tc, err := mgr.GetToolchain(name)
	if err != nil || access != installedTools || demand == build.HostCompilerOptional {
		return tc, err
	}
	if err := errors.Join(toolchain.ValidateToolchain(tc)...); err != nil {
		return nil, fmt.Errorf("invalid toolchain %q: %w", name, err)
	}
	return tc, nil
}

func (r *runContext) bindPackageTools(name, tcName string, platform api.Platform) (*toolchain.Toolchain, *build.ResolvedTools, error) {
	demand := build.PackageToolDemand(isHostPackage(r.ctx, name), nil)
	tc := r.cfg.Tc
	if demand == build.HostCompilerOptional || tcName != r.cfg.TcName {
		var err error
		tc, err = buildTools.bind(tcName, demand)
		if err != nil {
			return nil, nil, err
		}
	}
	tools, err := demand.Resolve(r.session, tc, platform)
	return tc, tools, err
}

func probeInspectionTools(session *build.Session, tc *toolchain.Toolchain, platform api.Platform, demand build.ToolDemand) (*build.ResolvedTools, error) {
	tools, err := session.ResolveTools(tc, platform)
	if err != nil && demand == build.HostCompilerOptional {
		return build.VoidHostTools(), nil
	}
	return tools, err
}

func (opts InspectOptions) inspectPackageTools(session *build.Session, name, tcName string, platform api.Platform, demand build.ToolDemand) (*toolchain.Toolchain, *build.ResolvedTools, error) {
	tc, err := opts.toolchainAccess().bind(tcName, demand)
	if err != nil {
		return nil, nil, fmt.Errorf("package %s: %w; run 'vmake build --toolchain %s' first", name, err, tcName)
	}
	if opts.ConfigOnly {
		return tc, nil, nil
	}
	if demand == build.HostCompilerOptional && len(toolchain.ValidateToolchain(tc)) != 0 {
		return tc, build.VoidHostTools(), nil
	}
	tools, err := probeInspectionTools(session, tc, platform, demand)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve tools for %s: %w", name, err)
	}
	return tc, tools, nil
}
