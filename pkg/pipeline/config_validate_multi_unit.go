package pipeline

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/config"
)

func validateMultiUnitConfigStrict(ctx *RuntimeContext) ([]string, error) {
	resolved := ctx.ResolvedConfig
	var issues []string

	plan, err := BuildMultiUnitPlan(ctx, BuildOptions{})
	if err != nil {
		return []string{err.Error()}, nil
	}

	usedSharedGlobal := make(map[string]bool)
	usedSharedPkg := make(map[string]bool)
	usedSharedPkgOpt := make(map[string]map[string]bool)

	for _, uName := range resolved.UnitOrder {
		u := plan.Units[uName]
		uCtx := u.Ctx
		for k := range uCtx.globalOptions {
			usedSharedGlobal[k] = true
		}
		for pkg := range u.Conf.needed {
			usedSharedPkg[pkg] = true
			if usedSharedPkgOpt[pkg] == nil {
				usedSharedPkgOpt[pkg] = make(map[string]bool)
			}
			for optName := range uCtx.allOptions[pkg] {
				usedSharedPkgOpt[pkg][optName] = true
			}
		}

		for _, iss := range validateSingleUnitOptionsStrict(u) {
			issues = append(issues, fmt.Sprintf("unit %s: %s", uName, iss))
		}
	}

	if shared := resolved.SharedBase; shared != nil {
		if shared.Global != nil {
			for _, k := range sortedAnyMapKeys(shared.Global.Options) {
				if k == api.TargetOSOptionName || k == api.TargetTripleOptionName {
					continue
				}
				if k == api.ToolchainOptionName {
					issues = append(issues, fmt.Sprintf("global.options.%s: set global.%s at the global object level rather than inside global.options", k, k))
					continue
				}
				if !usedSharedGlobal[k] {
					issues = append(issues, fmt.Sprintf("shared global.options.%s: not declared by any active build unit", k))
				}
			}
		}
		for _, pkg := range sortedEntryMapKeys(shared.Entries) {
			entry := shared.Entries[pkg]
			if entry == nil {
				continue
			}
			if !usedSharedPkg[pkg] {
				issues = append(issues, fmt.Sprintf("shared entries.%s: package is not reachable in any active build unit", pkg))
				continue
			}
			for _, k := range sortedAnyMapKeys(entry.Options) {
				if k == api.ToolchainOptionName || k == api.TargetOSOptionName || k == api.TargetTripleOptionName {
					continue
				}
				if !usedSharedPkgOpt[pkg][k] {
					issues = append(issues, fmt.Sprintf("shared entries.%s.options.%s: not declared by package in any active build unit", pkg, k))
				}
			}
		}
	}

	if err := plan.checkSharedSourceConsistency(); err != nil {
		issues = append(issues, err.Error())
	}

	if dryIssues := validateMultiUnitDryRun(plan); len(dryIssues) > 0 {
		issues = append(issues, dryIssues...)
	}

	return issues, nil
}

func validateSingleUnitOptionsStrict(u *BuildUnitState) []string {
	ctx := u.Ctx
	needed := u.Conf.needed
	var issues []string
	if valErr := validateConfigValuesInternal(ctx, needed, true, false); valErr != nil {
		issues = append(issues, valErr.Error())
	}
	if ctx.Config != nil && ctx.Config.Global != nil {
		for _, k := range sortedAnyMapKeys(ctx.Config.Global.Options) {
			if k == api.TargetOSOptionName || k == api.TargetTripleOptionName {
				continue
			}
			if k == api.ToolchainOptionName {
				issues = append(issues, fmt.Sprintf("global.options.%s: set global.%s at the global object level", k, k))
				continue
			}
			if u.Spec != nil && u.Spec.Provenance.Global[k] == config.ValueSourceShared {
				continue
			}
			if ctx.globalOptions[k] == nil {
				avail := sortedOptMapKeys(ctx.globalOptions)
				issues = append(issues, fmt.Sprintf("global.options.%s: unknown global option (available: %s)", k, strings.Join(avail, ", ")))
			}
		}
	}
	if ctx.Config != nil {
		for _, pkgName := range sortedEntryMapKeys(ctx.Config.Entries) {
			entry := ctx.Config.Entries[pkgName]
			if entry == nil {
				continue
			}
			if !needed[pkgName] {
				entryFromShared := u.Spec != nil && u.Spec.Provenance.Entry[pkgName] == config.ValueSourceShared
				if entryFromShared {
					continue
				}
				issues = append(issues, fmt.Sprintf("entries.%s: package is not reachable from unit root", pkgName))
				continue
			}
			if err := checkPackageVisibility(ctx, "@local", pkgName); err != nil {
				issues = append(issues, fmt.Sprintf("entries.%s: %v", pkgName, err))
				continue
			}
			pkgOpts := ctx.allOptions[pkgName]
			for _, k := range sortedAnyMapKeys(entry.Options) {
				if k == api.ToolchainOptionName || k == api.TargetOSOptionName || k == api.TargetTripleOptionName {
					continue
				}
				opt := pkgOpts[k]
				if opt == nil {
					issues = append(issues, fmt.Sprintf("entries.%s.options.%s: unknown option", pkgName, k))
					continue
				}
				if opt.IsGlobal() {
					issues = append(issues, fmt.Sprintf("entries.%s.options.%s: option is global; set it under global instead", pkgName, k))
				} else if isExternalInternalOption(ctx, pkgName, opt) {
					issues = append(issues, fmt.Sprintf("entries.%s.options.%s: option is internal to container %q and cannot be set externally", pkgName, k, packageContainerID(ctx, pkgName)))
				}
			}
			if (entry.KConfig != "" || entry.SelectedPreset != "") && len(ctx.allKConfigs[pkgName]) == 0 {
				issues = append(issues, fmt.Sprintf("entries.%s: kconfig/selected_preset configured, but package declares no KConfig", pkgName))
			}
		}
	}
	return issues
}

func validateMultiUnitDryRun(plan *MultiUnitPlan) []string {
	var issues []string
	declaredTargets := make(map[string]map[string]map[string]*api.Target, len(plan.Active))
	unitDeps := make(map[string][]string, len(plan.Active))

	for _, uName := range plan.Active {
		u := plan.Units[uName]
		knownTargets, pkgMeta, deps, errs := plan.declareUnitDryRun(u, true)
		for _, err := range errs {
			issues = append(issues, err.Error())
		}
		declaredTargets[uName] = knownTargets
		unitDeps[uName] = deps
		bg := build.AuditBuildGraph(knownTargets, pkgMeta, build.GraphAuditOptions{
			Needed:   u.Conf.needed,
			Included: u.Conf.needed,
		})
		for _, iss := range bg.Issues {
			if iss.Kind == build.IssueKindHostDependency {
				issues = append(issues, fmt.Sprintf("unit %s: %s", uName, iss.Message))
			}
		}
	}

	if _, err := topoSortUnits(plan.Active, unitDeps); err != nil {
		issues = append(issues, err.Error())
	}

	for _, uName := range plan.Active {
		u := plan.Units[uName]
		for pkgName, targets := range declaredTargets[uName] {
			for _, t := range targets {
				for _, edge := range api.BindTargetUnitDeps(t) {
					targetUnit := plan.Units[edge.Unit]
					if targetUnit == nil {
						issues = append(issues, fmt.Sprintf("unit %s %s:%s: unknown build unit %q", uName, pkgName, t.Name(), edge.Unit))
						continue
					}
					if !targetUnit.Conf.needed[edge.Package] {
						issues = append(issues, fmt.Sprintf("unit %s %s:%s: package %q is not active in unit %q", uName, pkgName, t.Name(), edge.Package, edge.Unit))
						continue
					}
					if err := checkPackageVisibility(targetUnit.Ctx, pkgName, edge.Package); err != nil {
						issues = append(issues, fmt.Sprintf("unit %s %s:%s: %v", uName, pkgName, t.Name(), err))
					}
					if isHostPackage(u.Ctx, pkgName) && !isHostPackage(targetUnit.Ctx, edge.Package) {
						issues = append(issues, fmt.Sprintf("unit %s %s:%s: host package cannot depend on non-host target %s:%s in unit %q",
							uName, pkgName, t.Name(), edge.Package, edge.Target, edge.Unit))
					}
					if upstreamPkgTargets := declaredTargets[edge.Unit][edge.Package]; upstreamPkgTargets != nil {
						upstreamTarget := upstreamPkgTargets[edge.Target]
						if upstreamTarget == nil {
							issues = append(issues, fmt.Sprintf("unit %s %s:%s: target %q not found in package %q of unit %q",
								uName, pkgName, t.Name(), edge.Target, edge.Package, edge.Unit))
						} else {
							if upstreamTarget.IsTest() && !t.IsTest() {
								issues = append(issues, fmt.Sprintf("unit %s %s:%s: non-test target cannot reference test target %s:%s in unit %q",
									uName, pkgName, t.Name(), edge.Package, edge.Target, edge.Unit))
							}
							if err := validateTargetOutputSelection(upstreamTarget, edge.OutputName); err != nil {
								issues = append(issues, fmt.Sprintf("unit %s %s:%s: %v", uName, pkgName, t.Name(), err))
							}
						}
					}
				}
			}
		}
	}

	return issues
}

func sortedAnyMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedEntryMapKeys(m map[string]*config.EntryConfig) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
