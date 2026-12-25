package pipeline

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func ValidateConfigValues(ctx *RuntimeContext, needed NeededSet) error {
	if err := validateConfigValueTypes(ctx, needed); err != nil {
		return err
	}
	return validateOptionKeys(ctx, needed)
}

func validateConfigValueTypes(ctx *RuntimeContext, needed NeededSet) error {
	return validateConfigValuesInternal(ctx, needed, false, true)
}

func validateConditionConfig(ctx *RuntimeContext, pkgName string) error {
	if err := validateConfigValueTypes(ctx, NeededSet{pkgName: true}); err != nil {
		return err
	}
	for _, key := range ordinaryEntryOptionKeys(ctx, pkgName) {
		if opt := ctx.facts().options[pkgName][key]; opt != nil && opt.IsGlobal() {
			return misplacedGlobalOption(pkgName, key)
		}
	}
	return nil
}

func ordinaryEntryOptionKeys(ctx *RuntimeContext, pkgName string) []string {
	if ctx.Config == nil || ctx.Config.Entries[pkgName] == nil {
		return nil
	}
	keys := slices.Sorted(maps.Keys(ctx.Config.Entries[pkgName].Options))
	return slices.DeleteFunc(keys, func(k string) bool {
		return k == api.ToolchainOptionName || k == api.TargetOSOptionName || k == api.TargetTripleOptionName
	})
}

func misplacedGlobalOption(pkgName, key string) error {
	return fmt.Errorf("entries.%s.options.%s: option is global; set it under global.options instead", pkgName, key)
}

func validateOptionKeys(ctx *RuntimeContext, needed NeededSet) error {
	if ctx == nil {
		return nil
	}
	if issues := configOptionIssues(ctx, nil, needed, false); len(issues) > 0 {
		return errors.New(issues[0])
	}
	return nil
}

func validateDeclaredOptionValue(opt *api.Option, val any) error {
	norm := api.NormalizeOptionValue(opt, val)
	err := api.ValidateOptionValue(opt, norm)
	if err == nil {
		return nil
	}
	if strings.HasPrefix(err.Error(), "invalid C macro name") || strings.HasPrefix(err.Error(), "out of range [") {
		return err
	}
	if opt.Type() == api.OptionChoice && len(opt.Values()) > 0 {
		return fmt.Errorf("invalid choice (available: %s)", strings.Join(opt.Values(), ", "))
	}
	return fmt.Errorf("expected %s value", opt.Type())
}

func checkEntryVisibility(ctx *RuntimeContext, pkgName string, entry *config.EntryConfig) error {
	if entry == nil {
		return nil
	}
	if err := checkPackageVisibility(ctx, "@local", pkgName); err != nil {
		return fmt.Errorf("entries.%s: %w", pkgName, err)
	}
	pkgOpts := ctx.facts().options[pkgName]
	if len(entry.Options) == 0 || len(pkgOpts) == 0 {
		return nil
	}
	for _, k := range slices.Sorted(maps.Keys(entry.Options)) {
		if opt := pkgOpts[k]; opt != nil && !opt.IsGlobal() && isExternalInternalOption(ctx, pkgName, opt) {
			return fmt.Errorf("entries.%s.options.%s: option is internal to container %q and cannot be set externally", pkgName, k, packageContainerID(ctx, pkgName))
		}
	}
	return nil
}

func validateConfigVisibility(ctx *RuntimeContext) error {
	if ctx == nil || ctx.Config == nil || len(ctx.Config.Entries) == 0 {
		return nil
	}
	for _, pkgName := range slices.Sorted(maps.Keys(ctx.Config.Entries)) {
		if err := checkEntryVisibility(ctx, pkgName, ctx.Config.Entries[pkgName]); err != nil {
			return err
		}
	}
	return nil
}

func validateHostPackageOption(ctx *RuntimeContext, pkgName, optName string, val any) error {
	if !isHostPackage(ctx, pkgName) {
		return nil
	}
	return checkHostOptionFor(ctx.toolchains(), pkgName, optName, val)
}

func checkHostOptionFor(mgr *toolchain.Manager, pkgName, optName string, val any) error {
	switch optName {
	case api.TargetOSOptionName, api.TargetTripleOptionName:
		return fmt.Errorf("host package %s cannot override %s (fixed to host platform %s)", pkgName, optName, runtime.GOOS)
	case api.ToolchainOptionName:
		if s, ok := val.(string); ok && s != "" {
			return validateHostToolchainFor(mgr, pkgName, s)
		}
	}
	return nil
}

func validateConfigValuesInternal(ctx *RuntimeContext, needed NeededSet, checkToolchain, checkVisibility bool) error {
	if ctx == nil || ctx.Config == nil {
		return nil
	}
	if checkVisibility {
		if err := validateConfigVisibility(ctx); err != nil {
			return err
		}
	}
	if rootOverrides := configRootOverrides(ctx); len(rootOverrides) > 0 && ctx.DepGraph != nil {
		if _, err := computeRootSeeds(ctx.DepGraph, rootOverrides); err != nil {
			return err
		}
	}
	if ctx.Config.Global != nil {
		if checkToolchain && ctx.Config.Global.Toolchain != "" {
			if _, err := ctx.toolchains().GetToolchain(ctx.Config.Global.Toolchain); err != nil {
				return fmt.Errorf("global.toolchain: %w", err)
			}
		}
		for _, k := range slices.Sorted(maps.Keys(ctx.Config.Global.Options)) {
			if k == api.ToolchainOptionName {
				continue
			}
			val := ctx.Config.Global.Options[k]
			if k == api.TargetOSOptionName || k == api.TargetTripleOptionName {
				if val != nil {
					if _, ok := val.(string); !ok {
						return fmt.Errorf("project option %s must be a string", k)
					}
				}
				continue
			}
			if opt := ctx.facts().globalOptions[k]; opt != nil {
				if err := validateDeclaredOptionValue(opt, val); err != nil {
					return fmt.Errorf("global.options.%s: %w", k, err)
				}
			}
		}
	}

	for _, pkgName := range slices.Sorted(maps.Keys(ctx.Config.Entries)) {
		if needed != nil && !needed.Has(pkgName) {
			continue
		}
		entry := ctx.Config.Entries[pkgName]
		if entry == nil {
			continue
		}
		isHost := isHostPackage(ctx, pkgName)
		pkgOpts := ctx.facts().options[pkgName]
		for _, k := range slices.Sorted(maps.Keys(entry.Options)) {
			val := entry.Options[k]
			switch k {
			case api.ToolchainOptionName:
				s, ok := val.(string)
				if !ok {
					return fmt.Errorf("entries.%s.options.toolchain: expected string, got %T", pkgName, val)
				}
				if checkToolchain && s != "" {
					if _, err := ctx.toolchains().GetToolchain(s); err != nil {
						return fmt.Errorf("entries.%s.options.toolchain: %w", pkgName, err)
					}
				}
				if isHost && s != "" {
					if err := validateHostPackageOption(ctx, pkgName, k, s); err != nil {
						return fmt.Errorf("entries.%s.options.toolchain: %w", pkgName, err)
					}
				}
				continue
			case api.TargetOSOptionName, api.TargetTripleOptionName:
				if isHost {
					return fmt.Errorf("entries.%s.options.%s: %w", pkgName, k, validateHostPackageOption(ctx, pkgName, k, val))
				}
				if val != nil {
					if _, ok := val.(string); !ok {
						return fmt.Errorf("package %s option %s must be a string", pkgName, k)
					}
				}
				continue
			}
			if opt := pkgOpts[k]; opt != nil && !opt.IsGlobal() {
				if err := validateDeclaredOptionValue(opt, val); err != nil {
					return fmt.Errorf("entries.%s.options.%s: %w", pkgName, k, err)
				}
			}
		}
	}
	if ctx.DepGraph != nil {
		var graphPkgs []string
		for pkgName := range ctx.DepGraph.Packages {
			if needed != nil && !needed.Has(pkgName) {
				continue
			}
			if isHostPackage(ctx, pkgName) {
				graphPkgs = append(graphPkgs, pkgName)
			}
		}
		slices.Sort(graphPkgs)
		hostEC := evaluateForPackages(ctx, needed)
		for _, pkgName := range graphPkgs {
			tcName := hostEC.PackageToolchain(pkgName)
			if err := validateHostToolchainFor(ctx.toolchains(), pkgName, tcName); err != nil {
				return err
			}
		}
		for _, d := range hostEC.Diagnostics() {
			if d.Kind == config.DiagConstraint && d.Blocking {
				return errors.New(d.Message)
			}
		}
	} else if len(ctx.facts().rejectRules) > 0 {
		checkEC := evaluateForPackages(ctx, needed)
		for _, d := range checkEC.Diagnostics() {
			if d.Kind == config.DiagConstraint && d.Blocking {
				return errors.New(d.Message)
			}
		}
	}
	return nil
}

func validateUnitOptionsStrict(ctx *RuntimeContext, spec *config.ResolvedUnit, needed NeededSet) []string {
	return validateUnitOptions(ctx, spec, needed, true)
}

func validateUnitOptions(ctx *RuntimeContext, spec *config.ResolvedUnit, needed NeededSet, strict bool) []string {
	var issues []string
	if valErr := validateConfigValuesInternal(ctx, needed, true, false); valErr != nil {
		issues = append(issues, valErr.Error())
	}
	return append(issues, configOptionIssues(ctx, spec, needed, strict)...)
}

func configOptionIssues(ctx *RuntimeContext, spec *config.ResolvedUnit, needed NeededSet, strict bool) []string {
	if ctx == nil || ctx.Config == nil {
		return nil
	}
	var issues []string
	if ctx.Config.Global != nil {
		for _, k := range slices.Sorted(maps.Keys(ctx.Config.Global.Options)) {
			if k == api.TargetOSOptionName || k == api.TargetTripleOptionName {
				continue
			}
			if k == api.ToolchainOptionName {
				issues = append(issues, fmt.Sprintf("global.options.%s: set global.%s at the global object level rather than inside global.options", k, k))
				continue
			}
			if ctx.facts().globalOptions[k] == nil {
				avail := slices.Sorted(maps.Keys(ctx.facts().globalOptions))
				avail = slices.DeleteFunc(avail, func(key string) bool { return key == api.ToolchainOptionName })
				issues = append(issues, fmt.Sprintf("global.options.%s: unknown global option (available: %s)", k, strings.Join(avail, ", ")))
			}
		}
	}

	unreachableLabel := "active root"
	if spec != nil {
		unreachableLabel = "unit root"
	}
	for _, pkgName := range slices.Sorted(maps.Keys(ctx.Config.Entries)) {
		entry := ctx.Config.Entries[pkgName]
		if entry == nil {
			continue
		}
		if ctx.DepGraph != nil && ctx.DepGraph.Packages[pkgName] == nil {
			if !strict {
				continue
			}
			if rel, ok := api.LocalRelPath(pkgName); ok && ctx.WorkDir != "" {
				dir := ctx.WorkDir
				if rel != "" {
					dir = filepath.Join(ctx.WorkDir, filepath.FromSlash(rel))
				}
				if _, err := os.Stat(filepath.Join(dir, "build.go")); err == nil {
					issues = append(issues, fmt.Sprintf("entries.%s: package is not reachable from %s", pkgName, unreachableLabel))
					continue
				}
			}
			issues = append(issues, fmt.Sprintf("entries.%s: package not found in workspace", pkgName))
			continue
		}
		if needed != nil && !needed.Has(pkgName) {
			if !strict || isEphemeralOverrideOnlyEntry(ctx, spec, pkgName) {
				continue
			}
			issues = append(issues, fmt.Sprintf("entries.%s: package is not reachable from %s", pkgName, unreachableLabel))
			continue
		}
		if err := checkPackageVisibility(ctx, "@local", pkgName); err != nil {
			issues = append(issues, fmt.Sprintf("entries.%s: %v", pkgName, err))
			continue
		}
		pkgOpts := ctx.facts().options[pkgName]
		for _, k := range ordinaryEntryOptionKeys(ctx, pkgName) {
			opt := pkgOpts[k]
			if (opt != nil && opt.IsGlobal()) || (opt == nil && ctx.facts().globalOptions[k] != nil) {
				issues = append(issues, misplacedGlobalOption(pkgName, k).Error())
				continue
			}
			if opt == nil {
				avail := sortedVisibleOptionNames(ctx, pkgName, pkgOpts)
				if len(avail) == 0 {
					issues = append(issues, fmt.Sprintf("entries.%s.options.%s: unknown option (package declares no options)", pkgName, k))
				} else {
					issues = append(issues, fmt.Sprintf("entries.%s.options.%s: unknown option (available: %s)", pkgName, k, strings.Join(avail, ", ")))
				}
				continue
			}
			if isExternalInternalOption(ctx, pkgName, opt) {
				issues = append(issues, fmt.Sprintf("entries.%s.options.%s: option is internal to container %q and cannot be set externally", pkgName, k, packageContainerID(ctx, pkgName)))
			}
		}
		if strict && (entry.KConfig != "" || entry.SelectedPreset != "") && len(ctx.facts().kconfigs[pkgName]) == 0 {
			issues = append(issues, fmt.Sprintf("entries.%s: kconfig/selected_preset configured, but package declares no KConfig", pkgName))
		}
	}
	return issues
}

func isEphemeralOverrideOnlyEntry(ctx *RuntimeContext, spec *config.ResolvedUnit, pkgName string) bool {
	var tiers []config.ConfigTier
	if spec != nil && len(spec.Tiers) > 0 {
		tiers = spec.Tiers
	} else if ctx != nil && len(ctx.evalTiers) > 0 {
		tiers = ctx.evalTiers
	}
	if len(tiers) == 0 {
		return false
	}
	hasOverride := false
	for _, t := range tiers {
		if t.Config == nil || t.Config.Entries[pkgName] == nil {
			continue
		}
		if t.Source == config.ProvenanceOverride {
			hasOverride = true
			continue
		}
		return false
	}
	return hasOverride
}

func ValidateConfigStrict(ctx *RuntimeContext) ([]string, error) {
	if ctx == nil || ctx.Config == nil || ctx.DepGraph == nil {
		return nil, fmt.Errorf("project context is not initialized")
	}
	return validateProjectConfig(ctx, installedTools, true, false)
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
