package pipeline

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
)

type ConfigMutation struct {
	Publish   func(*config.ResolvedProjectConfig) error
	Ephemeral bool
	Sets      []SetItem
	Unsets    []UnsetItem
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
			globals = ctx.facts().globalOptions
		}
		opt, ok := globals[optName]
		if !ok {
			available := slices.Sorted(maps.Keys(globals))
			return "", nil, fmt.Errorf("global option %q not found (available: %s)", optName, strings.Join(available, ", "))
		}
		return "", api.BindCloneOption(opt), nil
	}

	resolvedPkg := pkgName
	if err := checkPackageVisibility(ctx, "@local", resolvedPkg); err != nil {
		return "", nil, err
	}
	var pkgOpts map[string]*api.Option
	var hasOpts bool
	if ctx != nil {
		pkgOpts, hasOpts = ctx.facts().options[resolvedPkg]
	}
	inGraph := ctx != nil && ctx.DepGraph != nil && ctx.DepGraph.Packages[resolvedPkg] != nil
	if !hasOpts && !inGraph {
		var allOpts map[string]map[string]*api.Option
		if ctx != nil {
			allOpts = ctx.facts().options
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
	return resolvedPkg, api.BindCloneOption(opt), nil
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
	session := ctx.editSession()
	changes, err := editConfig(ctx, session, req)
	if err != nil {
		return nil, err
	}
	if err := CommitConfig(ctx, session, req.Publish); err != nil {
		return nil, err
	}
	if req.Ephemeral && req.Publish == nil && !session.MultiUnit() {
		ctx.appendCLIOverrideTier(changes)
	}
	return changes, nil
}

func editConfig(ctx *RuntimeContext, session *config.ConfigSession, req ConfigMutation) ([]AppliedChange, error) {
	isMulti := ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit
	resolved := ctx.ResolvedConfig
	leaf := ctx.Config
	if resolved != nil && resolved.Leaf != nil {
		leaf = resolved.Leaf
	}

	availableScopes := func() string {
		if resolved == nil {
			return config.SharedScopeName
		}
		names := append(slices.Clone(resolved.UnitOrder), config.SharedScopeName)
		return strings.Join(names, ", ")
	}

	validateUnit := func(unit string) (*config.ScopeSession, error) {
		if unit == "" {
			if isMulti {
				return nil, fmt.Errorf("multi-unit configuration requires an explicit @unit: prefix (available: %s)", availableScopes())
			}
			return session.Active(), nil
		}
		if !isMulti {
			return nil, fmt.Errorf("unit prefix @%s: is not valid in a single-unit configuration", unit)
		}
		u := session.Scope(unit)
		if u == nil {
			return nil, fmt.Errorf("unknown build unit %q (available: %s)", unit, availableScopes())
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
		if isMulti && s.Unit != "" && s.Unit != config.SharedScopeName && resolvedPkg != "" && !unitSess.AllowsPackage(resolvedPkg) {
			return nil, fmt.Errorf("package %q is not reachable in build unit %q", resolvedPkg, s.Unit)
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

	return changes, nil
}

func CommitConfig(ctx *RuntimeContext, session *config.ConfigSession, publish func(*config.ResolvedProjectConfig) error) error {
	if publish != nil {
		if err := kconfig.CheckRecovery(ctx.WorkDir); err != nil {
			return err
		}
	}
	if publish != nil {
		write := publish
		publish = func(next *config.ResolvedProjectConfig) error {
			if len(ctx.facts().kconfigs) != 0 {
				if err := checkDraftKConfigs(ctx, session, next); err != nil {
					return err
				}
			}
			if ctx.Resolver != nil && ctx.DepGraph != nil {
				checkCtx := ctx.Context
				if checkCtx == nil {
					checkCtx = context.Background()
				}
				sanitize := publicDiagnosticForContext(ctx)
				issues, err := draftChecker(ctx, false)(checkCtx, next)
				if err != nil {
					return errors.New(sanitize(err.Error()))
				}
				if len(issues) > 0 {
					for i, msg := range issues {
						issues[i] = sanitize(msg)
					}
					return errors.New(strings.Join(issues, "\n"))
				}
			}
			return write(next)
		}
	}
	leaf, err := session.Commit(publish)
	if err != nil {
		return err
	}
	ctx.ResolvedConfig = session.Resolved()
	ctx.Config = leaf
	if r := ctx.ResolvedConfig; r != nil {
		if !r.MultiUnit {
			ctx.Config = r.Units[0].Config
		}
		if publish != nil {
			ctx.ConfigDigest = r.Digest()
		}
	}
	ctx.invalidateConfigValues()
	if !session.MultiUnit() && ctx.Workspace().staticCollected {
		resolvePreviewDerivedOptions(ctx)
		computeUnitKConfigPresets(ctx)
	}
	return nil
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
