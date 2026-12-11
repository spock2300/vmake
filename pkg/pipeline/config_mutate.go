package pipeline

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

type ConfigMutation struct {
	Sets   []SetItem
	Unsets []UnsetItem
}

type SetItem struct {
	Unit string
	Pkg  string
	Opt  string
	Raw  string
}

type UnsetItem struct {
	Unit string
	Pkg  string
	Opt  string
}

type AppliedChange struct {
	Kind  string
	Unit  string
	Pkg   string
	Opt   string
	Raw   string
	Value any
}

func (c AppliedChange) Key() string {
	key := c.Opt
	if c.Pkg != "" {
		key = c.Pkg + ":" + c.Opt
	}
	if c.Unit != "" {
		return "@" + c.Unit + ":" + key
	}
	return key
}

func packageContainerID(ctx *RuntimeContext, pkgName string) string {
	if ctx != nil && ctx.DepGraph != nil {
		if node := ctx.DepGraph.Packages[pkgName]; node != nil && node.Container != "" {
			return node.Container
		}
	}
	if api.IsLocalPackageID(pkgName) {
		return api.LocalContainerID
	}
	return ""
}

func isExternalInternalOption(ctx *RuntimeContext, pkgName string, opt *api.Option) bool {
	if opt == nil || !opt.IsInternal() {
		return false
	}
	return packageContainerID(ctx, pkgName) != api.LocalContainerID
}

func ResolveSetPackageOption(ctx *RuntimeContext, pkgName, optName string) (string, *api.Option, error) {
	if pkgName == "" {
		var globals map[string]*api.Option
		if ctx != nil {
			globals = ctx.globalOptions
		}
		opt, ok := globals[optName]
		if !ok {
			available := sortedOptionNames(globals)
			return "", nil, fmt.Errorf("global option %q not found (available: %s)", optName, strings.Join(available, ", "))
		}
		return "", opt, nil
	}

	resolvedPkg := pkgName
	if err := checkPackageVisibility(ctx, "@local", resolvedPkg); err != nil {
		return "", nil, err
	}
	var pkgOpts map[string]*api.Option
	var hasOpts bool
	if ctx != nil {
		pkgOpts, hasOpts = ctx.allOptions[resolvedPkg]
	}
	inGraph := ctx != nil && ctx.DepGraph != nil && ctx.DepGraph.Packages[resolvedPkg] != nil
	if !hasOpts && !inGraph {
		var allOpts map[string]map[string]*api.Option
		if ctx != nil {
			allOpts = ctx.allOptions
		}
		available := sortedVisiblePackageNames(ctx, allOpts)
		if len(available) == 0 {
			return "", nil, fmt.Errorf("package %q not found", pkgName)
		}
		return "", nil, fmt.Errorf("package %q not found (available: %s)", pkgName, strings.Join(available, ", "))
	}

	if isHostPackage(ctx, resolvedPkg) && (optName == api.TargetOSOptionName || optName == api.TargetTripleOptionName) {
		return "", nil, validateHostPackageOption(ctx, resolvedPkg, optName, nil)
	}

	opt, ok := pkgOpts[optName]
	if !ok {
		available := sortedVisibleOptionNames(ctx, resolvedPkg, pkgOpts)
		return "", nil, fmt.Errorf("option %q not found in package %q (available: %s)", optName, resolvedPkg, strings.Join(available, ", "))
	}
	if opt.IsGlobal() {
		return "", nil, fmt.Errorf("option %q in package %q is global; set it without a package prefix: %s=...", optName, resolvedPkg, optName)
	}
	if isExternalInternalOption(ctx, resolvedPkg, opt) {
		return "", nil, fmt.Errorf("option %q in package %q is internal to container %q and cannot be set externally", optName, resolvedPkg, packageContainerID(ctx, resolvedPkg))
	}
	return resolvedPkg, opt, nil
}

func hasExplicitConfigKey(ctx *RuntimeContext, pkgName, optName string) (string, bool) {
	if ctx == nil || ctx.Config == nil {
		return pkgName, false
	}
	if pkgName == "" {
		return "", ctx.Config.HasExplicitOption("", optName)
	}
	if ctx.Config.HasExplicitOption(pkgName, optName) {
		return pkgName, true
	}
	return pkgName, false
}

func newConfigSessionForContext(ctx *RuntimeContext) *config.ConfigSession {
	isMulti := ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit
	resolved := ctx.ResolvedConfig
	if isMulti {
		scopes := make([]config.WorkbenchScope, 0, len(resolved.Units))
		for _, u := range resolved.Units {
			scopes = append(scopes, config.WorkbenchScope{
				Name:       u.Name,
				Install:    u.Install,
				Roots:      u.Roots,
				Extends:    u.Extends,
				Inherited:  u.Inherited,
				LeafConfig: u.Leaf,
			})
		}
		return config.NewSession(config.SessionInput{
			MultiUnit:     true,
			Resolved:      resolved,
			BaseLeaf:      resolved.Leaf,
			Description:   resolved.Leaf.Description,
			Options:       ctx.allOptions,
			GlobalOptions: ctx.globalOptions,
			ChipProfiles:  ctx.chipProfiles,
			Scopes:        scopes,
		})
	}
	var scope config.WorkbenchScope
	var baseLeaf *config.ConfigFile
	if resolved != nil && len(resolved.Units) > 0 {
		u := resolved.Units[0]
		baseLeaf = resolved.Leaf
		scope = config.WorkbenchScope{
			Name:       config.DefaultUnitName,
			Install:    true,
			Roots:      u.Roots,
			Extends:    u.Extends,
			Inherited:  u.Inherited,
			LeafConfig: u.Leaf,
		}
	} else {
		baseLeaf = ctx.Config
		scope = config.WorkbenchScope{
			Name:       config.DefaultUnitName,
			Install:    true,
			LeafConfig: ctx.Config,
		}
	}
	desc := ""
	if baseLeaf != nil {
		desc = baseLeaf.Description
	}
	return config.NewSession(config.SessionInput{
		MultiUnit:     false,
		Resolved:      resolved,
		BaseLeaf:      baseLeaf,
		Description:   desc,
		Options:       ctx.allOptions,
		GlobalOptions: ctx.globalOptions,
		ChipProfiles:  ctx.chipProfiles,
		Scopes:        []config.WorkbenchScope{scope},
	})
}

func MutateConfig(ctx *RuntimeContext, req ConfigMutation) ([]AppliedChange, error) {
	if ctx == nil || ctx.Config == nil {
		return nil, fmt.Errorf("project configuration is not initialized")
	}
	isMulti := ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit
	resolved := ctx.ResolvedConfig
	leaf := ctx.Config
	if resolved != nil && resolved.Leaf != nil {
		leaf = resolved.Leaf
	}
	var session *config.ConfigSession
	if ctx.ws == nil || ctx.ws.root == ctx {
		session = ctx.Workspace().ConfigSession()
	} else {
		session = newConfigSessionForContext(ctx)
	}

	validateUnit := func(unit string) (*config.UnitSession, error) {
		if unit == "" {
			if isMulti {
				return nil, fmt.Errorf("multi-unit configuration requires an explicit @unit: prefix (available: %s)", strings.Join(resolved.UnitOrder, ", "))
			}
			return session.Active(), nil
		}
		if !isMulti {
			return nil, fmt.Errorf("unit prefix @%s: is not valid in a single-unit configuration", unit)
		}
		u := session.Scope(unit)
		if u == nil {
			return nil, fmt.Errorf("unknown build unit %q (available: %s)", unit, strings.Join(resolved.UnitOrder, ", "))
		}
		return u, nil
	}

	changes := make([]AppliedChange, 0, len(req.Unsets)+len(req.Sets))

	for _, u := range req.Unsets {
		unitSess, err := validateUnit(u.Unit)
		if err != nil {
			return nil, err
		}
		resolvedPkg, _, err := ResolveSetPackageOption(ctx, u.Pkg, u.Opt)
		if err != nil {
			if existingPkg, ok := hasExplicitConfigKey(ctx, u.Pkg, u.Opt); !isMulti && ok {
				resolvedPkg = existingPkg
			} else if leaf.HasUnitExplicitOption(u.Unit, u.Pkg, u.Opt) {
				resolvedPkg = u.Pkg
			} else if unitSess.State(u.Pkg, u.Opt).HasInherited {
				resolvedPkg = u.Pkg
			} else {
				return nil, err
			}
		}
		unitSess.Clear(resolvedPkg, u.Opt)
		changes = append(changes, AppliedChange{
			Kind: "unset",
			Unit: u.Unit,
			Pkg:  resolvedPkg,
			Opt:  u.Opt,
		})
	}

	for _, s := range req.Sets {
		unitSess, err := validateUnit(s.Unit)
		if err != nil {
			return nil, err
		}
		if s.Pkg != "" && s.Opt == api.ToolchainOptionName && isHostPackage(ctx, s.Pkg) {
			if err := validateHostPackageOption(ctx, s.Pkg, s.Opt, s.Raw); err != nil {
				return nil, err
			}
		}
		resolvedPkg, opt, err := ResolveSetPackageOption(ctx, s.Pkg, s.Opt)
		if err != nil {
			return nil, err
		}
		prefix := s.Opt
		if resolvedPkg != "" {
			prefix = resolvedPkg + ":" + s.Opt
		}
		if s.Unit != "" {
			prefix = "@" + s.Unit + ":" + prefix
		}
		value, err := config.CoerceOptionValue(opt, s.Raw, prefix)
		if err != nil {
			return nil, err
		}
		if resolvedPkg != "" {
			if err := validateHostPackageOption(ctx, resolvedPkg, s.Opt, value); err != nil {
				return nil, err
			}
		}
		unitSess.Set(resolvedPkg, s.Opt, value)
		changes = append(changes, AppliedChange{
			Kind:  "set",
			Unit:  s.Unit,
			Pkg:   resolvedPkg,
			Opt:   s.Opt,
			Raw:   s.Raw,
			Value: value,
		})
	}

	committed, err := session.Commit(nil)
	if err != nil {
		return nil, err
	}
	*leaf = *committed
	ctx.invalidateConfigValues()
	if !isMulti {
		merged := session.Active().MergedDraftConfig()
		if leaf != ctx.Config {
			*ctx.Config = *merged
		}
		if resolved != nil && len(resolved.Units) == 1 {
			resolved.Units[0].Leaf = committed.Clone()
			resolved.Units[0].Config = merged.Clone()
		}
	} else if resolved != nil {
		for _, uSpec := range resolved.Units {
			if uSess := session.Scope(uSpec.Name); uSess != nil {
				uSpec.Config = uSess.MergedDraftConfig()
			}
		}
	}

	return changes, nil
}

func sortedOptionNames(opts map[string]*api.Option) []string {
	return slices.Sorted(maps.Keys(opts))
}

func sortedVisibleOptionNames(ctx *RuntimeContext, pkgName string, opts map[string]*api.Option) []string {
	keys := make([]string, 0, len(opts))
	for k, opt := range opts {
		if opt != nil && !opt.IsGlobal() && !isExternalInternalOption(ctx, pkgName, opt) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

func sortedVisiblePackageNames(ctx *RuntimeContext, pkgs map[string]map[string]*api.Option) []string {
	keys := make([]string, 0, len(pkgs))
	for pkgName := range pkgs {
		if checkPackageVisibility(ctx, "@local", pkgName) == nil {
			keys = append(keys, pkgName)
		}
	}
	slices.Sort(keys)
	return keys
}
