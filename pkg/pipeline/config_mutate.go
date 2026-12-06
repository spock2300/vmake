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
	if !hasOpts && inGraph {
		if node := ctx.DepGraph.Packages[resolvedPkg]; node != nil && node.Pkg != nil {
			pkgOpts = node.Pkg.GetOptions()
			hasOpts = len(pkgOpts) > 0
		}
	}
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
	projectDir := ""
	if ctx.Paths != nil {
		projectDir = ctx.Paths.ProjectDir
	}

	validateUnit := func(unit string) error {
		if unit == "" {
			if isMulti {
				return fmt.Errorf("multi-unit configuration requires an explicit @unit: prefix (available: %s)", strings.Join(resolved.UnitOrder, ", "))
			}
			return nil
		}
		if !isMulti {
			return fmt.Errorf("unit prefix @%s: is not valid in a single-unit configuration", unit)
		}
		if _, ok := resolved.UnitMap[unit]; !ok {
			return fmt.Errorf("unknown build unit %q (available: %s)", unit, strings.Join(resolved.UnitOrder, ", "))
		}
		return nil
	}

	changes := make([]AppliedChange, 0, len(req.Unsets)+len(req.Sets))

	for _, u := range req.Unsets {
		if err := validateUnit(u.Unit); err != nil {
			return nil, err
		}
		resolvedPkg, _, err := ResolveSetPackageOption(ctx, u.Pkg, u.Opt)
		if err != nil {
			if existingPkg, ok := hasExplicitConfigKey(ctx, u.Pkg, u.Opt); !isMulti && ok {
				resolvedPkg = existingPkg
			} else if leaf.HasUnitExplicitOption(u.Unit, u.Pkg, u.Opt) {
				resolvedPkg = u.Pkg
			} else if resolved != nil && projectDir != "" {
				if hasLower, _ := resolved.LowerLayerHasOption(projectDir, u.Unit, u.Pkg, u.Opt); hasLower {
					resolvedPkg = u.Pkg
				} else {
					return nil, err
				}
			} else {
				return nil, err
			}
		}
		writeNull := false
		if resolved != nil && projectDir != "" {
			hasLower, err := resolved.LowerLayerHasOption(projectDir, u.Unit, resolvedPkg, u.Opt)
			if err != nil {
				return nil, err
			}
			writeNull = hasLower
		}
		leaf.UnsetUnitOption(u.Unit, resolvedPkg, u.Opt, writeNull)
		if !isMulti && leaf != ctx.Config {
			ctx.Config.UnsetOption(resolvedPkg, u.Opt)
		}
		changes = append(changes, AppliedChange{
			Kind: "unset",
			Unit: u.Unit,
			Pkg:  resolvedPkg,
			Opt:  u.Opt,
		})
	}

	for _, s := range req.Sets {
		if err := validateUnit(s.Unit); err != nil {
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
		leaf.SetUnitOption(s.Unit, resolvedPkg, s.Opt, value)
		if !isMulti && leaf != ctx.Config {
			ctx.Config.SetOption(resolvedPkg, s.Opt, value)
		}
		changes = append(changes, AppliedChange{
			Kind:  "set",
			Unit:  s.Unit,
			Pkg:   resolvedPkg,
			Opt:   s.Opt,
			Raw:   s.Raw,
			Value: value,
		})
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
