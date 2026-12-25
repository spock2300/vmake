package config

import (
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
)

func FormatOptionKey(unit, pkg, opt string) string {
	key := opt
	if pkg != "" {
		key = pkg + ":" + opt
	}
	if unit != "" {
		return "@" + unit + ":" + key
	}
	return key
}

type SetEdit struct {
	Unit string
	Pkg  string
	Opt  string
	Raw  string
}

func (e SetEdit) Key() string {
	return FormatOptionKey(e.Unit, e.Pkg, e.Opt)
}

type UnsetEdit struct {
	Unit string
	Pkg  string
	Opt  string
}

func (e UnsetEdit) Key() string {
	return FormatOptionKey(e.Unit, e.Pkg, e.Opt)
}

type BatchEdit struct {
	Sets   []SetEdit
	Unsets []UnsetEdit
}

type AppliedEdit struct {
	Kind  string
	Unit  string
	Pkg   string
	Opt   string
	Raw   string
	Value any
}

func (e AppliedEdit) Key() string {
	return FormatOptionKey(e.Unit, e.Pkg, e.Opt)
}

func (s *ConfigSession) ValidateHostOption(pkgName, optName string, val any) error {
	if s == nil || pkgName == "" || !s.catalog.HostPackages[pkgName] {
		return nil
	}
	switch optName {
	case api.TargetOSOptionName, api.TargetTripleOptionName:
		return fmt.Errorf("host package %s cannot override %s (fixed to host platform %s)", pkgName, optName, runtime.GOOS)
	case api.ToolchainOptionName:
		tcName, ok := val.(string)
		if !ok || tcName == "" || tcName == "host" {
			return nil
		}
		if s.ports.LookupToolchain == nil {
			return nil
		}
		info := s.ports.LookupToolchain(tcName)
		if info.Err != nil {
			return fmt.Errorf("host package %s toolchain %q: %w", pkgName, tcName, info.Err)
		}
		if !info.HostCompatible {
			return fmt.Errorf(
				"host package %s requires a host-compatible toolchain, got %q (target_os=%q, target_triple=%q)",
				pkgName, tcName, info.TargetOS, info.TargetTriple,
			)
		}
	}
	return nil
}

type OptionLookup struct {
	GlobalOptions     map[string]*api.Option
	AllOptions        map[string]map[string]*api.Option
	InGraph           func(pkg string) bool
	IsHost            func(pkg string) bool
	VisibilityError   func(pkg string) error
	InternalContainer func(pkg string, opt *api.Option) string
	ValidateHost      func(pkg, opt string, val any) error
}

func ResolveOptionWith(in OptionLookup, pkgName, optName string) (string, *api.Option, error) {
	if pkgName == "" {
		opt, ok := in.GlobalOptions[optName]
		if !ok {
			available := slices.Sorted(maps.Keys(in.GlobalOptions))
			return "", nil, fmt.Errorf("global option %q not found (available: %s)", optName, strings.Join(available, ", "))
		}
		return "", api.BindCloneOption(opt), nil
	}

	if in.VisibilityError != nil {
		if visErr := in.VisibilityError(pkgName); visErr != nil {
			return "", nil, visErr
		}
	}

	pkgOpts, hasOpts := in.AllOptions[pkgName]
	inGraph := in.InGraph != nil && in.InGraph(pkgName)
	if !hasOpts && !inGraph {
		var available []string
		for candidate := range in.AllOptions {
			if in.VisibilityError == nil || in.VisibilityError(candidate) == nil {
				available = append(available, candidate)
			}
		}
		slices.Sort(available)
		if len(available) == 0 {
			return "", nil, fmt.Errorf("package %q not found", pkgName)
		}
		return "", nil, fmt.Errorf("package %q not found (available: %s)", pkgName, strings.Join(available, ", "))
	}

	if in.IsHost != nil && in.IsHost(pkgName) && (optName == api.TargetOSOptionName || optName == api.TargetTripleOptionName) {
		if in.ValidateHost != nil {
			return "", nil, in.ValidateHost(pkgName, optName, nil)
		}
	}

	opt, ok := pkgOpts[optName]
	if !ok {
		var available []string
		for k, candidate := range pkgOpts {
			if candidate == nil || candidate.IsGlobal() {
				continue
			}
			if in.InternalContainer != nil && in.InternalContainer(pkgName, candidate) != "" {
				continue
			}
			available = append(available, k)
		}
		slices.Sort(available)
		return "", nil, fmt.Errorf("option %q not found in package %q (available: %s)", optName, pkgName, strings.Join(available, ", "))
	}
	if opt.IsGlobal() {
		return "", nil, fmt.Errorf("option %q in package %q is global; set it without a package prefix: %s=...", optName, pkgName, optName)
	}
	if in.InternalContainer != nil {
		if containerID := in.InternalContainer(pkgName, opt); containerID != "" {
			return "", nil, fmt.Errorf("option %q in package %q is internal to container %q and cannot be set externally", optName, pkgName, containerID)
		}
	}
	return pkgName, api.BindCloneOption(opt), nil
}

func (s *ConfigSession) ResolveOption(pkgName, optName string) (string, *api.Option, error) {
	cat := s.Catalog()
	return ResolveOptionWith(OptionLookup{
		GlobalOptions:   cat.GlobalOptions,
		AllOptions:      cat.AllOptions,
		InGraph:         func(pkg string) bool { return cat.InGraph[pkg] },
		IsHost:          func(pkg string) bool { return cat.HostPackages[pkg] },
		VisibilityError: func(pkg string) error { return cat.VisibilityErrors[pkg] },
		InternalContainer: func(pkg string, opt *api.Option) string {
			if opt == nil {
				return ""
			}
			return cat.InternalOptions[pkg][opt.Name()]
		},
		ValidateHost: s.ValidateHostOption,
	}, pkgName, optName)
}

func (s *ConfigSession) availableScopeList() string {
	if s == nil {
		return ""
	}
	if s.resolved != nil && len(s.resolved.UnitOrder) > 0 {
		return strings.Join(s.resolved.UnitOrder, ", ")
	}
	names := make([]string, 0, len(s.scopes))
	for _, sc := range s.scopes {
		names = append(names, sc.Name())
	}
	return strings.Join(names, ", ")
}

func (s *ConfigSession) resolveTargetScope(unit string) (*ScopeSession, error) {
	if unit == "" {
		if s.multiUnit {
			return nil, fmt.Errorf("multi-unit configuration requires an explicit @unit: prefix (available: %s)", s.availableScopeList())
		}
		return s.Active(), nil
	}
	if !s.multiUnit {
		return nil, fmt.Errorf("unit prefix @%s: is not valid in a single-unit configuration", unit)
	}
	sc := s.Scope(unit)
	if sc == nil {
		return nil, fmt.Errorf("unknown build unit %q (available: %s)", unit, s.availableScopeList())
	}
	return sc, nil
}

func (s *ConfigSession) ApplyBatch(req BatchEdit) ([]AppliedEdit, error) {
	if s == nil {
		return nil, fmt.Errorf("configuration session is not initialized")
	}
	changes := make([]AppliedEdit, 0, len(req.Unsets)+len(req.Sets))

	for _, u := range req.Unsets {
		unitSess, err := s.resolveTargetScope(u.Unit)
		if err != nil {
			return nil, err
		}
		resolvedPkg, _, err := s.ResolveOption(u.Pkg, u.Opt)
		if err != nil {
			hasLeaf := unitSess.draftLeaf != nil && unitSess.draftLeaf.HasExplicitOption(u.Pkg, u.Opt)
			hasBase := s.baseLeaf != nil && s.baseLeaf.HasUnitExplicitOption(u.Unit, u.Pkg, u.Opt)
			if hasLeaf || hasBase || unitSess.State(u.Pkg, u.Opt).HasInherited {
				resolvedPkg = u.Pkg
			} else {
				return nil, err
			}
		}
		unitSess.Clear(resolvedPkg, u.Opt)
		changes = append(changes, AppliedEdit{
			Kind: "unset",
			Unit: u.Unit,
			Pkg:  resolvedPkg,
			Opt:  u.Opt,
		})
	}

	for _, item := range req.Sets {
		unitSess, err := s.resolveTargetScope(item.Unit)
		if err != nil {
			return nil, err
		}
		if item.Pkg != "" && item.Opt == api.ToolchainOptionName && s.catalog.HostPackages[item.Pkg] {
			if err := s.ValidateHostOption(item.Pkg, item.Opt, item.Raw); err != nil {
				return nil, err
			}
		}
		resolvedPkg, opt, err := s.ResolveOption(item.Pkg, item.Opt)
		if err != nil {
			return nil, err
		}
		if s.multiUnit && item.Unit != "" && resolvedPkg != "" && !unitSess.AllowsPackage(resolvedPkg) {
			return nil, fmt.Errorf("package %q is not reachable in build unit %q", resolvedPkg, item.Unit)
		}
		prefix := AppliedEdit{Unit: item.Unit, Pkg: resolvedPkg, Opt: item.Opt}.Key()
		value, err := CoerceOptionValue(opt, item.Raw, prefix)
		if err != nil {
			return nil, err
		}
		if resolvedPkg != "" {
			if err := s.ValidateHostOption(resolvedPkg, item.Opt, value); err != nil {
				return nil, err
			}
		}
		unitSess.Set(resolvedPkg, item.Opt, value)
		changes = append(changes, AppliedEdit{
			Kind:  "set",
			Unit:  item.Unit,
			Pkg:   resolvedPkg,
			Opt:   item.Opt,
			Raw:   item.Raw,
			Value: value,
		})
	}

	return changes, nil
}

func (u *ScopeSession) ApplyEdit(pkg, name string, val any) {
	if u == nil {
		return
	}
	st := u.State(pkg, name)
	chipGlobal := isGlobalScope(pkg) && isChipGlobal(name)
	if !st.HasInherited && !chipGlobal && !st.BaselineExplicit && SameValue(val, st.Baseline) {
		u.Reset(pkg, name)
	} else {
		u.Set(pkg, name, val)
	}
}
