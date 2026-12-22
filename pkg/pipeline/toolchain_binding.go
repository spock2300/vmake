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
	readinessTools
)

// toolchainGate classifies the validation the build binding performs for a
// toolchain demand. Readiness renders the same gate statically instead of
// duplicating a separate rule set.
type toolchainGate uint8

const (
	gateLoadable toolchainGate = iota
	gateDefinition
	gateValidateToolchain
	gateResolveTools
)

func bindingGate(access toolchainAccess, demand build.ToolDemand) toolchainGate {
	switch {
	case access == readinessTools:
		return gateLoadable
	case access == buildTools && demand == build.CompilerTools:
		return gateValidateToolchain
	case demand == build.NoCompilerTools:
		return gateDefinition
	case access == installedTools && demand == build.CompilerTools:
		return gateValidateToolchain
	default:
		return gateLoadable
	}
}

func (access toolchainAccess) bind(name string, demand build.ToolDemand) (*toolchain.Toolchain, error) {
	mgr := toolchain.GetManager()
	if access == buildTools && demand == build.CompilerTools {
		return mgr.SelectToolchain(name)
	}
	tc, err := mgr.GetToolchain(name)
	if err != nil {
		return nil, err
	}
	switch bindingGate(access, demand) {
	case gateDefinition:
		err = toolchain.ValidateToolchainDefinition(tc)
	case gateValidateToolchain:
		err = errors.Join(toolchain.ValidateToolchain(tc)...)
	}
	if err != nil {
		return nil, fmt.Errorf("invalid toolchain %q: %w", name, err)
	}
	return tc, nil
}

func (r *runContext) bindPackageTools(name, tcName string, platform api.Platform) (*toolchain.Toolchain, *build.ResolvedTools, error) {
	demand := packageToolDemand(r.ctx, name)
	tc := r.cfg.Tc
	if demand != r.cfg.toolDemand || tcName != r.cfg.TcName {
		var err error
		tc, err = buildTools.bind(tcName, demand)
		if err != nil {
			return nil, nil, err
		}
	}
	tools, err := demand.Resolve(r.session, tc, platform)
	return tc, tools, err
}

func (opts InspectOptions) probeInspectionTools(session *build.Session, tc *toolchain.Toolchain, platform api.Platform, demand build.ToolDemand) (*build.ResolvedTools, error) {
	if opts.deferHostCompiler || demand == build.NoCompilerTools {
		return demand.Resolve(session, tc, platform)
	}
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
	if opts.ConfigOnly || (opts.ReadOnly && demand != build.NoCompilerTools) {
		return tc, nil, nil
	}
	if !opts.deferHostCompiler && demand == build.HostCompilerOptional && len(toolchain.ValidateToolchain(tc)) != 0 {
		return tc, build.VoidHostTools(), nil
	}
	tools, err := opts.probeInspectionTools(session, tc, platform, demand)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve tools for %s: %w", name, err)
	}
	return tc, tools, nil
}

var errInspectHostBinding = errors.New("bind host compiler for inspection")

func (in *Inspection) declareWithHostLayout(name string, dirs *api.PkgDirs, declare func(*api.PkgDirs) (*api.BuildContext, error)) (*api.BuildContext, error) {
	if in == nil {
		return declare(dirs)
	}
	base, ok := in.hostLayoutInputs[name]
	if !ok {
		return declare(dirs)
	}
	bindLayout := func(ccKey string) error {
		if !base.Ready || ccKey == base.CCKey {
			return nil
		}
		base.CCKey = ccKey
		layout, err := layoutFor(base)
		if err != nil {
			return err
		}
		in.hostLayoutInputs[name] = base
		in.layouts[name] = &layout
		in.pkgDirs[name] = &layout.Dirs
		return nil
	}
	if err := bindLayout(build.VoidHostTools().CCKey()); err != nil {
		return nil, fmt.Errorf("%w: package %s: %w", errInspectHostBinding, name, err)
	}
	initial := in.pkgDirs[name]
	bc, err := declare(initial)
	if err != nil || bc == nil {
		return bc, err
	}
	demand := build.HostCompilerOptional.WithTargets(bc.GetTargets())
	if demand == build.HostCompilerOptional {
		return bc, nil
	}
	_, tools, err := (InspectOptions{}).inspectPackageTools(in.session, name, in.packageToolchains[name].Name, base.Platform, demand)
	if err == nil {
		err = bindLayout(tools.CCKey())
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errInspectHostBinding, err)
	}
	if *in.pkgDirs[name] == *initial {
		return bc, nil
	}
	return declare(in.pkgDirs[name])
}
