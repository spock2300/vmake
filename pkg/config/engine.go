package config

import (
	"errors"
	"fmt"
	"iter"
	"maps"
	"runtime"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
)

type Provenance string

const (
	ProvenanceDefault   Provenance = "default"
	ProvenanceDerived   Provenance = "derived"
	ProvenanceChip      Provenance = "chip"
	ProvenanceToolchain Provenance = "toolchain"
	ProvenanceShared    Provenance = "shared"
	ProvenanceExtends   Provenance = "extends"
	ProvenanceUnit      Provenance = "unit"
	ProvenanceOverride  Provenance = "override"
	ProvenanceCleared   Provenance = "cleared"
)

func (p Provenance) IsExplicit() bool {
	return p == ProvenanceShared || p == ProvenanceExtends || p == ProvenanceUnit || p == ProvenanceOverride
}

type ConfigTier struct {
	Source Provenance
	Config *ConfigFile
}

type ToolchainInfo struct {
	Available      bool
	TargetOS       string
	TargetTriple   string
	HostCompatible bool
	Err            error
}

type DiagnosticKind int

const (
	DiagChipConflict DiagnosticKind = iota + 1
	DiagChipMismatch
	DiagChipInactive
	DiagChipUnknown
	DiagToolchainMissing
	DiagInvalidPlatform
	DiagConstraint
	DiagEvaluation
)

type Diagnostic struct {
	Kind      DiagnosticKind
	Blocking  bool
	Package   string
	Toolchain string
	Message   string
}

type ResolvedOption struct {
	Value      any
	Provenance Provenance
	Owner      string
	Explicit   bool
}

type PackageSchema struct {
	Name        string
	Local       bool
	Host        bool
	Deps        []string
	Options     map[string]*api.Option
	RejectRules []api.BindRejectRule
	ChipProfile api.ChipProfile
}

type DerivedWrite struct {
	TargetPkg string
	Option    string
	Value     any
}

type OptionProfile int

const (
	OptionProfileInspect OptionProfile = iota
)

type OptionValue struct {
	Name     string
	Resolved bool
	Value    any
}

type EvalInput struct {
	Tiers            []ConfigTier
	Config           *ConfigFile
	GlobalOverrides  map[string]any
	PackageOverrides map[string]map[string]any

	Packages      map[string]PackageSchema
	GlobalOptions map[string]*api.Option
	Roots         []string
	Active        map[string]bool
	Order         []string

	ToolchainOverride string
	DefaultToolchain  string
	LookupToolchain   func(name string) ToolchainInfo

	ChipProfiles map[string]api.ChipProfile
	ActiveChip   *ActiveChipState

	DerivedOptions     map[string]map[string]any
	DerivedOwners      map[string]map[string]string
	SeedDerivedOptions map[string]map[string]any
	SeedDerivedOwners  map[string]map[string]string

	Preview       *Preview
	FilterDeps    func(pkg string, values map[string]any, opts map[string]*api.Option) ([]string, error)
	ConfigureDeps func(pkg string, ec *EffectiveConfig, active map[string]bool) ([]DerivedWrite, error)
}

type ConfigEngine struct{}

func NewConfigEngine() *ConfigEngine {
	return &ConfigEngine{}
}

type EffectiveConfig struct {
	toolchain string
	globals   map[string]ResolvedOption
	packages  map[string]map[string]ResolvedOption

	foldedCfg       *ConfigFile
	tierProv        tierSourceMap
	pkgOverrides    map[string]map[string]any
	schemas         map[string]PackageSchema
	globalDefs      map[string]*api.Option
	order           []string
	activeChip      ActiveChipState
	lookupToolchain func(string) ToolchainInfo
	projectGlobals  map[string]any
	derived         map[string]map[string]any
	derivedOwners   map[string]map[string]string
	evalErr         error
	active          map[string]bool
	activeDeps      map[string][]string
	diagnostics     []Diagnostic
	platform        api.Platform
	platformErr     error
	axes            api.BuildAxes
}

func (e *ConfigEngine) Eval(in EvalInput) (*EffectiveConfig, error) {
	foldedCfg, tierProv := foldEvalTiers(in.Tiers, in.Config)
	ec := &EffectiveConfig{
		globals:         make(map[string]ResolvedOption),
		packages:        make(map[string]map[string]ResolvedOption),
		foldedCfg:       foldedCfg,
		tierProv:        tierProv,
		pkgOverrides:    CloneNestedMap(in.PackageOverrides),
		schemas:         make(map[string]PackageSchema, len(in.Packages)),
		globalDefs:      api.BindCloneOptions(in.GlobalOptions),
		order:           append([]string(nil), in.Order...),
		lookupToolchain: in.LookupToolchain,
		derived:         CloneNestedMap(in.DerivedOptions),
		derivedOwners:   CloneNestedMap(in.DerivedOwners),
		activeDeps:      make(map[string][]string, len(in.Packages)),
	}
	if ec.derived == nil {
		ec.derived = make(map[string]map[string]any)
	}
	if ec.derivedOwners == nil {
		ec.derivedOwners = make(map[string]map[string]string)
	}
	for name, schema := range in.Packages {
		schema.Name = name
		schema.Deps = slices.Clone(schema.Deps)
		schema.Options = api.BindCloneOptions(schema.Options)
		schema.RejectRules = api.BindCloneRejectRules(schema.RejectRules)
		ec.schemas[name] = schema
		ec.activeDeps[name] = slices.Clone(schema.Deps)
	}

	ec.resolveExplicitGlobals(in)

	if in.FilterDeps != nil || in.ConfigureDeps != nil {
		if err := ec.runTopologicalPass(in); err != nil {
			ec.evalErr = err
			return ec, err
		}
	} else if in.Active != nil {
		ec.active = maps.Clone(in.Active)
	} else if len(in.Roots) > 0 {
		ec.active = bfsReachable(in.Roots, ec.activeDeps)
	}

	if in.Preview != nil {
		filter := *ec
		filter.globals = maps.Clone(ec.globals)
		filter.projectGlobals = maps.Clone(ec.projectGlobals)
		in.Preview.filter = &filter
	}
	ec.resolveActiveChipAndToolchain(in)
	ec.computePlatformAndAxes()

	pkgSet := make(map[string]bool, len(ec.schemas))
	for name := range ec.schemas {
		pkgSet[name] = true
	}
	if ec.foldedCfg != nil {
		for name := range ec.foldedCfg.Entries {
			pkgSet[name] = true
		}
	}
	for name := range ec.derived {
		pkgSet[name] = true
	}
	for name := range in.PackageOverrides {
		pkgSet[name] = true
	}
	for _, name := range in.Order {
		pkgSet[name] = true
	}
	for name := range pkgSet {
		ec.packages[name] = ec.resolvePackageOptions(name, ec.projectGlobals)
	}
	ec.evaluateRejectRules()

	return ec, nil
}

func (ec *EffectiveConfig) PackageExplicitScopes(pkg string) map[string]string {
	if ec == nil {
		return nil
	}
	pkgOpts := ec.schemas[pkg].Options
	resolved := ec.packages[pkg]
	if len(pkgOpts) == 0 || len(resolved) == 0 {
		return nil
	}
	var out map[string]string
	for name, opt := range pkgOpts {
		if opt == nil || opt.IsGlobal() {
			continue
		}
		res, ok := resolved[name]
		if !ok || !res.Explicit {
			continue
		}
		var scope string
		switch res.Provenance {
		case ProvenanceShared:
			scope = "shared"
		case ProvenanceUnit, ProvenanceExtends:
			scope = "unit"
		case ProvenanceOverride:
			scope = "cli"
		default:
			continue
		}
		if out == nil {
			out = make(map[string]string)
		}
		out[name] = scope
	}
	return out
}

func foldEvalTiers(tiers []ConfigTier, cfg *ConfigFile) (*ConfigFile, tierSourceMap) {
	eff := newConfigFile()
	prov := newTierSourceMap()
	if len(tiers) == 0 && cfg != nil {
		tiers = []ConfigTier{{Source: ProvenanceUnit, Config: cfg}}
	}
	for _, tier := range tiers {
		if tier.Config == nil {
			continue
		}
		src := tier.Source
		if src == "" {
			src = ProvenanceUnit
		}
		applyLayerData(eff, configLayerData(tier.Config), src, &prov)
		if tier.Config.Description != "" {
			eff.Description = tier.Config.Description
		}
	}
	return eff, prov
}

func tierProvOrUnit(prov Provenance) Provenance {
	if prov == "" || prov == ProvenanceDefault || prov == ProvenanceCleared {
		return ProvenanceUnit
	}
	return prov
}

func (ec *EffectiveConfig) resolveExplicitGlobals(in EvalInput) {
	projectGlobals := make(map[string]any)
	for name, opt := range ec.globalDefs {
		if opt == nil {
			continue
		}
		def := opt.Default()
		projectGlobals[name] = def
		ec.globals[name] = ResolvedOption{
			Value:      def,
			Provenance: ProvenanceDefault,
		}
	}
	apply := func(vals map[string]any, provFor func(string) Provenance) {
		for name, value := range vals {
			if value == nil || (value == "" && isTargetOption(name)) {
				continue
			}
			projectGlobals[name] = value
			ec.globals[name] = ResolvedOption{
				Value:      value,
				Provenance: provFor(name),
				Explicit:   true,
			}
		}
	}
	apply(BuildGlobalValues(ec.foldedCfg), func(name string) Provenance {
		return tierProvOrUnit(ec.tierProv.global[name])
	})
	apply(in.GlobalOverrides, func(string) Provenance {
		return ProvenanceOverride
	})
	ec.projectGlobals = projectGlobals

	if tc, _, ok := ec.explicitToolchain(in); ok {
		ec.toolchain = tc
	} else {
		ec.toolchain = in.DefaultToolchain
	}
}

func (ec *EffectiveConfig) explicitToolchain(in EvalInput) (string, Provenance, bool) {
	if in.ToolchainOverride != "" {
		return in.ToolchainOverride, ProvenanceOverride, true
	}
	if v, ok := in.GlobalOverrides[api.ToolchainOptionName].(string); ok && v != "" {
		return v, ProvenanceOverride, true
	}
	if ec.foldedCfg != nil && ec.foldedCfg.Global != nil && ec.foldedCfg.Global.Toolchain != "" {
		return ec.foldedCfg.Global.Toolchain, tierProvOrUnit(ec.tierProv.global[api.ToolchainOptionName]), true
	}
	return "", "", false
}

func (ec *EffectiveConfig) packageOrder() []string {
	if len(ec.order) == 0 {
		return slices.Sorted(maps.Keys(ec.schemas))
	}
	seen := make(map[string]bool, len(ec.order))
	out := make([]string, 0, len(ec.schemas))
	for _, name := range ec.order {
		if _, ok := ec.schemas[name]; ok && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	if len(out) < len(ec.schemas) {
		extra := make([]string, 0, len(ec.schemas)-len(out))
		for name := range ec.schemas {
			if !seen[name] {
				extra = append(extra, name)
			}
		}
		slices.Sort(extra)
		out = append(out, extra...)
	}
	return out
}

func (ec *EffectiveConfig) resolveActiveChipAndToolchain(in EvalInput) {
	explicitTC, explicitTCProv, hasExplicitTC := ec.explicitToolchain(in)
	ec.resolveActiveChip(in, hasExplicitTC)

	if hasExplicitTC {
		ec.toolchain = explicitTC
		ec.globals[api.ToolchainOptionName] = ResolvedOption{
			Value:      explicitTC,
			Provenance: explicitTCProv,
			Explicit:   true,
		}
	} else if ec.activeChip.Conflict != "" {
		ec.toolchain = ""
		delete(ec.projectGlobals, api.ToolchainOptionName)
		ec.globals[api.ToolchainOptionName] = ResolvedOption{
			Value:      "",
			Provenance: ProvenanceChip,
			Explicit:   false,
		}
		return
	} else if ec.activeChip.Profile.PreferredToolchain != "" {
		pref := ec.activeChip.Profile.PreferredToolchain
		ec.toolchain = pref
		ec.globals[api.ToolchainOptionName] = ResolvedOption{
			Value:      pref,
			Provenance: ProvenanceChip,
			Owner:      ec.activeChip.Owner,
			Explicit:   false,
		}
		if ec.lookupToolchain != nil {
			if info := ec.lookupToolchain(pref); !info.Available {
				msg := fmt.Sprintf("chip package %s prefers toolchain %q, which is not available", ec.activeChip.Owner, pref)
				if info.Err != nil {
					msg += fmt.Sprintf(": %v", info.Err)
				}
				msg += "; install or trust the toolchain extension, or select a toolchain explicitly"
				ec.diagnostics = append(ec.diagnostics, Diagnostic{
					Kind:      DiagToolchainMissing,
					Blocking:  true,
					Package:   ec.activeChip.Owner,
					Toolchain: pref,
					Message:   msg,
				})
			}
		}
	} else {
		defTC := in.DefaultToolchain
		ec.toolchain = defTC
		if defTC != "" {
			ec.globals[api.ToolchainOptionName] = ResolvedOption{
				Value:      defTC,
				Provenance: ProvenanceDefault,
				Explicit:   false,
			}
		}
	}

	ec.fillTargetDefaults(ec.globals, ec.toolchain, true)
}

func (ec *EffectiveConfig) recordChipConflict(known bool, pkg, msg string, hasExplicitTC bool) {
	ec.diagnostics = append(ec.diagnostics, Diagnostic{
		Kind:     DiagChipConflict,
		Blocking: !hasExplicitTC,
		Package:  pkg,
		Message:  msg,
	})
	ec.activeChip = ActiveChipState{Known: known}
	if !hasExplicitTC {
		ec.activeChip.Conflict = msg
	}
}

func (ec *EffectiveConfig) scanUniqueChip(order []string, active map[string]bool) (profile api.ChipProfile, owner, conflictPkg, conflictMsg string) {
	for _, name := range order {
		if active != nil && !active[name] {
			continue
		}
		schema, ok := ec.schemas[name]
		if !ok || schema.Host || schema.ChipProfile.Name == "" {
			continue
		}
		if profile.Name == "" {
			profile, owner = schema.ChipProfile, name
			continue
		}
		if profile != schema.ChipProfile {
			msg := fmt.Sprintf("active chip profile conflict: %s declares %q, %s declares %q",
				owner, profile.Name, name, schema.ChipProfile.Name)
			return api.ChipProfile{}, "", name, msg
		}
	}
	return profile, owner, "", ""
}

func (ec *EffectiveConfig) resolveActiveChip(in EvalInput, hasExplicitTC bool) {
	if in.ActiveChip != nil {
		if in.ActiveChip.Conflict != "" {
			ec.recordChipConflict(in.ActiveChip.Known, "", in.ActiveChip.Conflict, hasExplicitTC)
			if !hasExplicitTC {
				ec.activeChip = *in.ActiveChip
			}
			return
		}
		ec.activeChip = *in.ActiveChip
		return
	}

	order := ec.packageOrder()
	knownChips := make(map[string]api.ChipProfile)
	for _, name := range order {
		schema := ec.schemas[name]
		if schema.ChipProfile.Name == "" {
			continue
		}
		if _, exists := knownChips[schema.ChipProfile.Name]; !exists {
			knownChips[schema.ChipProfile.Name] = schema.ChipProfile
		}
	}
	for chipName, profile := range in.ChipProfiles {
		if _, exists := knownChips[chipName]; !exists && profile.Name != "" {
			knownChips[chipName] = profile
		}
	}

	configuredChip := ""
	if res, ok := ec.globals[api.ChipOptionName]; ok && res.Explicit {
		configuredChip, _ = res.Value.(string)
	}

	if ec.active != nil {
		profile, owner, conflictPkg, conflictMsg := ec.scanUniqueChip(order, ec.active)
		if conflictMsg != "" {
			ec.recordChipConflict(true, conflictPkg, conflictMsg, hasExplicitTC)
			return
		}
		if len(knownChips) == 0 {
			ec.activeChip = ActiveChipState{Known: true}
			return
		}
		if profile.Name == "" {
			ec.activeChip = ActiveChipState{Known: true}
			if configuredChip != "" {
				if _, known := knownChips[configuredChip]; known {
					ec.diagnostics = append(ec.diagnostics, Diagnostic{
						Kind:     DiagChipInactive,
						Blocking: true,
						Message:  fmt.Sprintf("chip option selects %q, but the active build does not use that chip", configuredChip),
					})
				} else {
					ec.diagnostics = append(ec.diagnostics, Diagnostic{
						Kind:     DiagChipUnknown,
						Blocking: true,
						Message:  fmt.Sprintf("chip option selects %q, but no active package declares that chip profile", configuredChip),
					})
				}
			}
			return
		}
		if configuredChip != "" && configuredChip != profile.Name {
			ec.diagnostics = append(ec.diagnostics, Diagnostic{
				Kind:     DiagChipMismatch,
				Blocking: !hasExplicitTC,
				Package:  owner,
				Message:  fmt.Sprintf("chip option selects %q, but the active build uses chip profile %q from %s", configuredChip, profile.Name, owner),
			})
		}
		ec.activeChip = ActiveChipState{
			Known:   true,
			Profile: profile,
			Owner:   owner,
		}
		return
	}

	displayChip := configuredChip
	if displayChip == "" {
		if opt := ec.globalDefs[api.ChipOptionName]; opt != nil {
			displayChip, _ = opt.Default().(string)
		}
	}
	if displayChip != "" {
		if profile, ok := knownChips[displayChip]; ok {
			owner := ""
			for _, name := range order {
				schema := ec.schemas[name]
				if !schema.Host && schema.ChipProfile.Name == displayChip {
					owner = name
					break
				}
			}
			ec.activeChip = ActiveChipState{
				Known:   false,
				Profile: profile,
				Owner:   owner,
			}
			return
		}
	}

	if profile, owner, _, conflictMsg := ec.scanUniqueChip(order, nil); conflictMsg == "" && profile.Name != "" {
		ec.activeChip = ActiveChipState{
			Known:   false,
			Profile: profile,
			Owner:   owner,
		}
		return
	}
	ec.activeChip = ActiveChipState{Known: false}
}

func (ec *EffectiveConfig) computePlatformAndAxes() {
	vals := make(map[string]any, 2)
	for _, key := range []string{api.TargetOSOptionName, api.TargetTripleOptionName} {
		if res, ok := ec.globals[key]; ok {
			vals[key] = res.Value
		}
	}
	ec.platform, ec.platformErr = checkedPlatform(vals, "project")
	if ec.platformErr != nil {
		ec.diagnostics = append(ec.diagnostics, Diagnostic{
			Kind:     DiagInvalidPlatform,
			Blocking: true,
			Message:  ec.platformErr.Error(),
		})
	}
	ec.axes = api.ResolveBuildAxes(ec.BuildGlobalValues())
}

func (ec *EffectiveConfig) lookupTargetDefaults(tcName string) (string, string) {
	if ec.lookupToolchain == nil || tcName == "" || tcName == "host" {
		return "", ""
	}
	info := ec.lookupToolchain(tcName)
	return info.TargetOS, info.TargetTriple
}

func (ec *EffectiveConfig) fillTargetDefaults(dst map[string]ResolvedOption, tcName string, withOwner bool) {
	apply := func(osVal, tripleVal string, prov Provenance, owner string) {
		for _, kv := range [2][2]string{
			{api.TargetOSOptionName, osVal},
			{api.TargetTripleOptionName, tripleVal},
		} {
			if kv[1] == "" {
				continue
			}
			if cur, ok := dst[kv[0]]; ok && cur.Value != nil && cur.Value != "" {
				continue
			}
			res := ResolvedOption{Value: kv[1], Provenance: prov}
			if withOwner {
				res.Owner = owner
			}
			dst[kv[0]] = res
		}
	}
	if ec.activeChip.Profile.Name != "" && ec.chipTargetsApplyFor(ec.activeChip.Profile, tcName) {
		apply(ec.activeChip.Profile.TargetOS, ec.activeChip.Profile.TargetTriple, ProvenanceChip, ec.activeChip.Owner)
	}
	if tcName != "" {
		osVal, tripleVal := ec.lookupTargetDefaults(tcName)
		apply(osVal, tripleVal, ProvenanceToolchain, tcName)
	}
}

func (ec *EffectiveConfig) runTopologicalPass(in EvalInput) error {
	var reachable map[string]bool
	if len(in.Roots) > 0 {
		reachable = bfsReachable(in.Roots, ec.activeDeps)
	} else if in.Active != nil {
		reachable = maps.Clone(in.Active)
	} else {
		reachable = make(map[string]bool, len(ec.schemas))
		for name := range ec.schemas {
			reachable[name] = true
		}
	}
	if len(reachable) == 0 {
		ec.active = reachable
		return nil
	}

	if in.ConfigureDeps != nil {
		ec.derived = CloneNestedMap(in.SeedDerivedOptions)
		if ec.derived == nil {
			ec.derived = make(map[string]map[string]any)
		}
		ec.derivedOwners = CloneNestedMap(in.SeedDerivedOwners)
		if ec.derivedOwners == nil {
			ec.derivedOwners = make(map[string]map[string]string)
		}
	}

	inDegree := make(map[string]int, len(reachable))
	for name := range reachable {
		inDegree[name] = 0
	}
	for name := range reachable {
		for _, dep := range ec.activeDeps[name] {
			if reachable[dep] {
				inDegree[dep]++
			}
		}
	}

	processed := make(map[string]bool, len(reachable))
	for len(processed) < len(reachable) {
		var ready []string
		for name := range reachable {
			if !processed[name] && inDegree[name] == 0 {
				ready = append(ready, name)
			}
		}
		if len(ready) == 0 {
			break
		}
		slices.Sort(ready)

		for _, name := range ready {
			processed[name] = true
			oldDeps := slices.Clone(ec.activeDeps[name])

			if in.FilterDeps != nil {
				schema := ec.schemas[name]
				vals := ec.packageValuesWithBase(name, ec.projectGlobals)
				opts := mergePackageAndGlobalOptions(api.BindCloneOptions(schema.Options), ec.VisibleGlobalOptions(name))
				newDeps, err := in.FilterDeps(name, vals, opts)
				if err != nil {
					return err
				}
				ec.activeDeps[name] = slices.Clone(newDeps)
			}

			for _, oldDep := range oldDeps {
				if reachable[oldDep] {
					inDegree[oldDep]--
				}
			}

			stillReachable := reachable
			if len(in.Roots) > 0 && in.FilterDeps != nil {
				stillReachable = bfsReachable(in.Roots, ec.activeDeps)
				for cand := range reachable {
					if !stillReachable[cand] && !processed[cand] {
						delete(reachable, cand)
						delete(inDegree, cand)
						for _, cDep := range ec.activeDeps[cand] {
							if reachable[cDep] {
								inDegree[cDep]--
							}
						}
					}
				}
			}

			if in.ConfigureDeps != nil {
				writes, err := in.ConfigureDeps(name, ec, maps.Clone(stillReachable))
				if err != nil {
					return err
				}
				for _, w := range writes {
					if prevOwner, hasPrev := ec.derivedOwners[w.TargetPkg][w.Option]; hasPrev && prevOwner != name {
						prevVal := ec.derived[w.TargetPkg][w.Option]
						if !api.ValuesEqual(prevVal, w.Value) {
							return fmt.Errorf("conflicting OnConfigureDeps default for %s:%s: %s sets %v, %s sets %v",
								w.TargetPkg, w.Option, prevOwner, prevVal, name, w.Value)
						}
						continue
					}
					if ec.derived[w.TargetPkg] == nil {
						ec.derived[w.TargetPkg] = make(map[string]any)
						ec.derivedOwners[w.TargetPkg] = make(map[string]string)
					}
					ec.derived[w.TargetPkg][w.Option] = w.Value
					ec.derivedOwners[w.TargetPkg][w.Option] = name
				}
			}
		}
	}

	if len(in.Roots) > 0 {
		ec.active = bfsReachable(in.Roots, ec.activeDeps)
	} else {
		ec.active = reachable
	}
	return nil
}

func bfsReachable(roots []string, deps map[string][]string) map[string]bool {
	set := make(map[string]bool, len(roots))
	queue := make([]string, 0, len(roots))
	for _, r := range roots {
		if !set[r] {
			set[r] = true
			queue = append(queue, r)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, dep := range deps[cur] {
			if !set[dep] {
				set[dep] = true
				queue = append(queue, dep)
			}
		}
	}
	return set
}

func (ec *EffectiveConfig) explicitPackageOptions(pkg string) iter.Seq2[string, ResolvedOption] {
	return func(yield func(string, ResolvedOption) bool) {
		overrides := ec.pkgOverrides[pkg]
		if ec.foldedCfg != nil {
			for k, v := range GetEntry(ec.foldedCfg, pkg).Options {
				if _, overridden := overrides[k]; overridden {
					continue
				}
				if !yield(k, ResolvedOption{Value: v, Provenance: tierProvOrUnit(ec.tierProv.entryOpt[pkg][k]), Explicit: true}) {
					return
				}
			}
		}
		for k, v := range overrides {
			if !yield(k, ResolvedOption{Value: v, Provenance: ProvenanceOverride, Explicit: true}) {
				return
			}
		}
	}
}

func (ec *EffectiveConfig) resolvePackageOptions(pkg string, baseGlobals map[string]any) map[string]ResolvedOption {
	resolved := ec.declaredOptions(pkg, ec.visibleGlobalValuesFor(pkg, baseGlobals), false)
	maps.Copy(resolved, ec.resolvePackagePlatformOptions(pkg, baseGlobals))
	return resolved
}

func (ec *EffectiveConfig) declaredOptions(pkg string, visGlobals map[string]any, display bool) map[string]ResolvedOption {
	pkgOpts := ec.schemas[pkg].Options
	resolved := make(map[string]ResolvedOption)

	for optName, opt := range pkgOpts {
		if opt == nil {
			continue
		}
		if _, hasGlobal := visGlobals[optName]; hasGlobal && opt.IsGlobal() {
			continue
		}
		if opt.Default() != nil {
			resolved[optName] = ResolvedOption{
				Value:      opt.Default(),
				Provenance: ProvenanceDefault,
			}
		}
	}

	if derived := ec.derived[pkg]; derived != nil {
		for k, v := range derived {
			if opt := pkgOpts[k]; (!display && opt != nil && opt.IsGlobal()) || (display && v == nil) {
				continue
			}
			resolved[k] = ResolvedOption{
				Value:      v,
				Provenance: ProvenanceDerived,
				Owner:      ec.derivedOwners[pkg][k],
			}
		}
	}

	for k, v := range ec.explicitPackageOptions(pkg) {
		if opt := pkgOpts[k]; opt != nil && opt.IsGlobal() && (display || v.Provenance != ProvenanceOverride) {
			if _, hasGlobal := visGlobals[k]; hasGlobal && api.ValuesEqual(api.NormalizeOptionValue(opt, v.Value), api.NormalizeOptionValue(opt, opt.Default())) {
				continue
			}
		}
		resolved[k] = v
	}

	for k, v := range visGlobals {
		if _, exists := resolved[k]; !exists {
			resolved[k] = ec.resolvedGlobalFallback(k, v)
		}
	}

	return resolved
}

func (ec *EffectiveConfig) resolvedGlobalFallback(key string, value any) ResolvedOption {
	res := ResolvedOption{Value: value, Provenance: ProvenanceDefault}
	if gRes, ok := ec.globals[key]; ok {
		res.Provenance = gRes.Provenance
		res.Explicit = gRes.Explicit
	}
	return res
}

func (ec *EffectiveConfig) resolvePackagePlatformOptions(pkg string, baseGlobals map[string]any) map[string]ResolvedOption {
	schema := ec.schemas[pkg]
	if schema.Host {
		return map[string]ResolvedOption{
			api.TargetOSOptionName:     {Value: runtime.GOOS, Provenance: ProvenanceDefault},
			api.TargetTripleOptionName: {Value: "", Provenance: ProvenanceDefault},
		}
	}
	out := map[string]ResolvedOption{
		api.TargetOSOptionName:     {Value: "", Provenance: ProvenanceDefault},
		api.TargetTripleOptionName: {Value: "", Provenance: ProvenanceDefault},
	}
	pkgOpts := schema.Options
	var entryOpts map[string]any
	if ec.foldedCfg != nil {
		entryOpts = GetEntry(ec.foldedCfg, pkg).Options
	}
	optProv := ec.tierProv.entryOpt[pkg]
	pkgOverrides := ec.pkgOverrides[pkg]
	for _, key := range []string{api.TargetOSOptionName, api.TargetTripleOptionName} {
		if value := baseGlobals[key]; value != nil && value != "" {
			out[key] = ec.resolvedGlobalFallback(key, value)
		}
		if opt := pkgOpts[key]; opt != nil && !opt.IsGlobal() {
			if def := opt.Default(); def != nil && def != "" {
				out[key] = ResolvedOption{Value: def, Provenance: ProvenanceDefault}
			}
		}
		if value := entryOpts[key]; value != nil && value != "" {
			out[key] = ResolvedOption{Value: value, Provenance: tierProvOrUnit(optProv[key]), Explicit: true}
		}
		if value := pkgOverrides[key]; value != nil && value != "" {
			out[key] = ResolvedOption{Value: value, Provenance: ProvenanceOverride, Explicit: true}
		}
	}

	defaultTC := ec.toolchain
	if tc, ok := baseGlobals[api.ToolchainOptionName].(string); ok && tc != "" {
		defaultTC = tc
	}
	pkgTC := ec.PackageToolchainWithDefault(pkg, defaultTC)
	ec.fillTargetDefaults(out, pkgTC, false)
	return out
}

func (ec *EffectiveConfig) chipTargetsApplyFor(profile api.ChipProfile, tcName string) bool {
	return ChipTargetsApply(profile, tcName, func(name string) string {
		_, triple := ec.lookupTargetDefaults(name)
		return triple
	})
}

func (ec *EffectiveConfig) evaluateRejectRules() {
	if ec == nil {
		return
	}
	for _, name := range slices.Sorted(maps.Keys(ec.schemas)) {
		if ec.active != nil && !ec.active[name] {
			continue
		}
		schema := ec.schemas[name]
		if len(schema.RejectRules) == 0 {
			continue
		}
		vals := ec.packageValuesWithBase(name, ec.projectGlobals)
		opts := mergePackageAndGlobalOptions(api.BindCloneOptions(schema.Options), ec.VisibleGlobalOptions(name))
		for _, rule := range schema.RejectRules {
			res, err := api.BindCondition(rule.Condition, vals, opts)
			if err != nil {
				ec.diagnostics = append(ec.diagnostics, Diagnostic{
					Kind:     DiagConstraint,
					Blocking: true,
					Package:  name,
					Message:  fmt.Sprintf("%s: %v", name, err),
				})
				continue
			}
			if res.Matched {
				ec.diagnostics = append(ec.diagnostics, Diagnostic{
					Kind:     DiagConstraint,
					Blocking: true,
					Package:  name,
					Message:  fmt.Sprintf("%s: %s", name, rule.Reason),
				})
			}
		}
	}
}

func (ec *EffectiveConfig) Diagnostics() []Diagnostic {
	if ec == nil {
		return nil
	}
	out := slices.Clone(ec.diagnostics)
	if ec.evalErr != nil {
		out = append(out, Diagnostic{Kind: DiagEvaluation, Blocking: true, Message: ec.evalErr.Error()})
	}
	return out
}

func (ec *EffectiveConfig) BlockingError() error {
	if ec == nil {
		return nil
	}
	if ec.evalErr != nil {
		return ec.evalErr
	}
	for _, d := range ec.diagnostics {
		if d.Blocking {
			return errors.New(d.Message)
		}
	}
	return nil
}

func (ec *EffectiveConfig) Toolchain() string {
	return ec.toolchain
}

func (ec *EffectiveConfig) Globals() map[string]ResolvedOption {
	return maps.Clone(ec.globals)
}

func (ec *EffectiveConfig) Packages() map[string]map[string]ResolvedOption {
	return CloneNestedMap(ec.packages)
}

func (ec *EffectiveConfig) ActiveChipState() ActiveChipState {
	if ec == nil {
		return ActiveChipState{}
	}
	return ec.activeChip
}

func (ec *EffectiveConfig) BuildAxes() api.BuildAxes {
	if ec == nil {
		return api.ResolveBuildAxes(nil)
	}
	return ec.axes
}

func (ec *EffectiveConfig) Order() []string {
	if ec == nil {
		return nil
	}
	return ec.packageOrder()
}

func (ec *EffectiveConfig) GlobalOption(name string) (ResolvedOption, bool) {
	if ec == nil {
		return ResolvedOption{}, false
	}
	res, ok := ec.globals[name]
	return res, ok
}

func (ec *EffectiveConfig) ActiveChipProfile() api.ChipProfile {
	return ec.ActiveChipState().Profile
}

func (ec *EffectiveConfig) ActiveChipOwner() string {
	return ec.ActiveChipState().Owner
}

func (ec *EffectiveConfig) ChipConflict() string {
	return ec.ActiveChipState().Conflict
}

type Ref struct {
	Pkg    string
	Option string
}

func (ec *EffectiveConfig) Value(ref Ref) ResolvedOption {
	if ec == nil {
		return ResolvedOption{}
	}
	if ref.Pkg == "" {
		res, _ := ec.GlobalOption(ref.Option)
		return res
	}
	res, _ := ec.PackageOption(ref.Pkg, ref.Option)
	return res
}

func (ec *EffectiveConfig) PackageOption(pkg, name string) (ResolvedOption, bool) {
	if ec == nil {
		return ResolvedOption{}, false
	}
	if opts := ec.packages[pkg]; opts != nil {
		res, ok := opts[name]
		return res, ok
	}
	return ResolvedOption{}, false
}

func (ec *EffectiveConfig) IsPackageOptionExplicit(pkg, name string) bool {
	if ec == nil {
		return false
	}
	if opts := ec.packages[pkg]; opts != nil {
		return opts[name].Explicit
	}
	return ec.resolvePackageOptions(pkg, ec.projectGlobals)[name].Explicit
}

func (ec *EffectiveConfig) GlobalValues() map[string]any {
	if ec == nil {
		return map[string]any{}
	}
	return maps.Clone(ec.projectGlobals)
}

func (ec *EffectiveConfig) BuildGlobalValues() map[string]any {
	vals := ec.GlobalValues()
	if ec != nil && ec.toolchain != "" {
		vals[api.ToolchainOptionName] = ec.toolchain
	}
	return vals
}

func (ec *EffectiveConfig) ApplyGlobalValues() map[string]any {
	vals := ec.BuildGlobalValues()
	if ec == nil {
		return vals
	}
	for _, key := range []string{api.TargetOSOptionName, api.TargetTripleOptionName} {
		if res, ok := ec.globals[key]; ok && res.Value != nil && res.Value != "" {
			if cur, exists := vals[key]; !exists || cur == nil || cur == "" {
				vals[key] = res.Value
			}
		}
		if _, ok := vals[key]; !ok {
			vals[key] = ""
		}
	}
	return vals
}

func (ec *EffectiveConfig) ProjectPlatform() (api.Platform, error) {
	if ec == nil {
		return api.Platform{OS: runtime.GOOS}, nil
	}
	return ec.platform, ec.platformErr
}

func (ec *EffectiveConfig) PackagePlatform(pkg string) (api.Platform, error) {
	if ec == nil {
		return api.Platform{OS: runtime.GOOS}, nil
	}
	if ec.platformErr != nil {
		return api.Platform{}, ec.platformErr
	}
	return ec.PackagePlatformWithBase(pkg, ec.BuildGlobalValues())
}

func (ec *EffectiveConfig) PackagePlatformWithBase(pkg string, base map[string]any) (api.Platform, error) {
	if ec == nil {
		return api.Platform{OS: runtime.GOOS}, nil
	}
	platOpts := ec.resolvePackagePlatformOptions(pkg, base)
	vals := map[string]any{
		api.TargetOSOptionName:     platOpts[api.TargetOSOptionName].Value,
		api.TargetTripleOptionName: platOpts[api.TargetTripleOptionName].Value,
	}
	return checkedPlatform(vals, "package "+pkg)
}

func (ec *EffectiveConfig) PackageToolchain(pkg string) string {
	if ec == nil {
		return ""
	}
	return ec.PackageToolchainWithDefault(pkg, ec.toolchain)
}

func (ec *EffectiveConfig) PackageToolchainWithDefault(pkg, defaultTC string) string {
	if ec == nil {
		return defaultTC
	}
	if overrides := ec.pkgOverrides[pkg]; overrides != nil {
		if v, ok := overrides[api.ToolchainOptionName].(string); ok && v != "" {
			return v
		}
	}
	if ec.foldedCfg != nil {
		entry := GetEntry(ec.foldedCfg, pkg)
		if v, ok := entry.Options[api.ToolchainOptionName].(string); ok && v != "" {
			return v
		}
	}
	if ec.derived != nil {
		if v, ok := ec.derived[pkg][api.ToolchainOptionName].(string); ok && v != "" {
			return v
		}
	}
	schema := ec.schemas[pkg]
	if opt := schema.Options[api.ToolchainOptionName]; opt != nil && !opt.IsGlobal() {
		if v, ok := opt.Default().(string); ok && v != "" {
			return v
		}
	}
	if schema.Host {
		return "host"
	}
	return defaultTC
}

func (ec *EffectiveConfig) PackageValues(pkg string) (map[string]any, error) {
	if ec == nil {
		return map[string]any{}, nil
	}
	return ec.PackageValuesWithBase(pkg, ec.projectGlobals)
}

func (ec *EffectiveConfig) PackageValuesWithBase(pkg string, base map[string]any) (map[string]any, error) {
	if ec == nil {
		return map[string]any{}, nil
	}
	if _, err := checkedPlatform(base, "project"); err != nil {
		return nil, err
	}
	if _, err := ec.PackagePlatformWithBase(pkg, base); err != nil {
		return nil, err
	}
	return ec.packageValuesWithBase(pkg, base), nil
}

func (ec *EffectiveConfig) packageValuesWithBase(pkg string, base map[string]any) map[string]any {
	return optionValues(ec.resolvePackageOptions(pkg, base))
}
func optionValues(resolved map[string]ResolvedOption) map[string]any {
	out := make(map[string]any, len(resolved))
	for k, res := range resolved {
		out[k] = res.Value
	}
	return out
}

func (ec *EffectiveConfig) DisplayPackageValues(pkg string) map[string]any {
	if ec == nil {
		return map[string]any{}
	}
	return ec.DisplayPackageValuesWithBase(pkg, ec.BuildGlobalValues())
}

// Export projects one package's settled values with the global values that
// apply to it. Inspection and query read it; nothing else re-derives it.
func (ec *EffectiveConfig) Export(pkg string, globalValues map[string]any) map[string]any {
	values := make(map[string]any)
	if ec == nil {
		return values
	}
	opts := ec.schemas[pkg].Options
	for optName, res := range ec.declaredOptions(pkg, ec.visibleGlobalValuesFor(pkg, globalValues), true) {
		if opt, declared := opts[optName]; !declared || opt == nil {
			continue
		}
		values[optName] = res.Value
	}
	return values
}

func (ec *EffectiveConfig) DisplayPackageValuesWithBase(pkg string, globalValues map[string]any) map[string]any {
	return ec.Export(pkg, globalValues)
}

func (ec *EffectiveConfig) BuildKeyOptions(needed map[string]bool) map[string]map[string]any {
	if ec == nil {
		return map[string]map[string]any{}
	}
	globalVals := BuildGlobalValues(ec.foldedCfg)
	names := ec.order
	if len(names) == 0 {
		names = slices.Sorted(maps.Keys(ec.packages))
	}
	result := make(map[string]map[string]any)
	for _, name := range names {
		if needed != nil && !needed[name] {
			continue
		}
		opts := make(map[string]any)
		for k, v := range ec.explicitPackageOptions(name) {
			opts[k] = v.Value
		}
		pkgDefs := ec.schemas[name].Options
		if ec.derived != nil {
			for optName, val := range ec.derived[name] {
				if _, exists := opts[optName]; exists {
					continue
				}
				if opt := pkgDefs[optName]; opt != nil && api.ValuesEqual(val, opt.Default()) {
					continue
				}
				opts[optName] = val
			}
		}
		for optName, opt := range ec.VisibleGlobalOptions(name) {
			if opt == nil || opt.ExportDefine() {
				continue
			}
			if localOpt := pkgDefs[optName]; localOpt != nil && !localOpt.IsGlobal() {
				continue
			}
			if _, exists := opts[optName]; exists {
				continue
			}
			if val, ok := globalVals[optName]; ok && val != nil {
				opts[optName] = val
			} else if opt.Default() != nil {
				opts[optName] = opt.Default()
			}
		}
		result[name] = opts
	}
	return result
}

func (ec *EffectiveConfig) ProjectOptions(pkg string, profile OptionProfile) []OptionValue {
	if ec == nil {
		return nil
	}
	return ProjectPackageOptions(ec.DisplayPackageValues(pkg), ec.schemas[pkg].Options, ec.globalDefs, ec.BuildGlobalValues(), profile)
}

func ProjectPackageOptions(values map[string]any, defs, _ map[string]*api.Option, _ map[string]any, profile OptionProfile) []OptionValue {
	if profile != OptionProfileInspect {
		panic(fmt.Sprintf("config: unknown option profile %d", profile))
	}
	if len(defs) == 0 {
		return nil
	}
	acc := api.NewConfigAccessor(values, defs)
	names := slices.Sorted(maps.Keys(defs))
	out := make([]OptionValue, 0, len(names))
	for _, name := range names {
		def := defs[name]
		if def == nil {
			continue
		}
		value := OptionValue{Name: name}
		raw, exists := values[name]
		if !exists || raw == nil {
			out = append(out, value)
			continue
		}
		value.Resolved = true
		value.Value = typedOptionValue(&acc, def.Type(), name)
		out = append(out, value)
	}
	return out
}

func typedOptionValue(acc *api.ConfigAccessor, typ api.OptionType, name string) any {
	switch typ {
	case api.OptionBool:
		return acc.Bool(name)
	case api.OptionInt:
		return acc.Int(name)
	default:
		return acc.String(name)
	}
}

func GlobalVisibleToPackage(isLocal bool, pkgOpts map[string]*api.Option, name string, opt *api.Option) bool {
	return opt.ExportDefine() || isLocal || (pkgOpts[name] != nil && pkgOpts[name].IsGlobal())
}

func (ec *EffectiveConfig) VisibleGlobalOptions(pkg string) map[string]*api.Option {
	if ec == nil || len(ec.globalDefs) == 0 {
		return nil
	}
	schema := ec.schemas[pkg]
	if schema.Host {
		return nil
	}
	visible := make(map[string]*api.Option, len(ec.globalDefs))
	for name, opt := range ec.globalDefs {
		if opt != nil && GlobalVisibleToPackage(schema.Local, schema.Options, name, opt) {
			visible[name] = api.BindCloneOption(opt)
		}
	}
	return visible
}

func (ec *EffectiveConfig) VisibleGlobalValues(pkg string) map[string]any {
	if ec == nil {
		return nil
	}
	return ec.visibleGlobalValuesFor(pkg, ec.projectGlobals)
}

func (ec *EffectiveConfig) visibleGlobalValuesFor(pkg string, globalValues map[string]any) map[string]any {
	if len(globalValues) == 0 {
		return nil
	}
	schema := ec.schemas[pkg]
	if schema.Host {
		return nil
	}
	visible := make(map[string]any, len(globalValues))
	for name, val := range globalValues {
		opt := ec.globalDefs[name]
		if opt == nil || GlobalVisibleToPackage(schema.Local, schema.Options, name, opt) {
			visible[name] = val
		}
	}
	return visible
}

func (ec *EffectiveConfig) DerivedOptions() map[string]map[string]any {
	if ec == nil {
		return nil
	}
	return CloneNestedMap(ec.derived)
}

func (ec *EffectiveConfig) DerivedOwners() map[string]map[string]string {
	if ec == nil {
		return nil
	}
	return CloneNestedMap(ec.derivedOwners)
}

func (ec *EffectiveConfig) ActivePackages() map[string]bool {
	if ec == nil {
		return nil
	}
	return maps.Clone(ec.active)
}

func (ec *EffectiveConfig) ActiveDeps() map[string][]string {
	if ec == nil {
		return nil
	}
	out := make(map[string][]string, len(ec.activeDeps))
	for k, v := range ec.activeDeps {
		out[k] = slices.Clone(v)
	}
	return out
}

func mergePackageAndGlobalOptions(pkgOpts, globalOpts map[string]*api.Option) map[string]*api.Option {
	if len(globalOpts) == 0 {
		return pkgOpts
	}
	merged := make(map[string]*api.Option, len(globalOpts)+len(pkgOpts))
	maps.Copy(merged, globalOpts)
	for k, opt := range pkgOpts {
		if opt != nil && opt.IsGlobal() {
			if _, ok := globalOpts[k]; ok {
				continue
			}
		}
		merged[k] = opt
	}
	return merged
}

func isTargetOption(name string) bool {
	return name == api.TargetOSOptionName || name == api.TargetTripleOptionName
}

func checkedPlatform(values map[string]any, owner string) (api.Platform, error) {
	for _, name := range []string{api.TargetOSOptionName, api.TargetTripleOptionName} {
		if value := values[name]; value != nil {
			if _, ok := value.(string); !ok {
				return api.Platform{}, fmt.Errorf("%s option %s must be a string", owner, name)
			}
		}
	}
	os, _ := values[api.TargetOSOptionName].(string)
	triple, _ := values[api.TargetTripleOptionName].(string)
	if os == "" || os == "host" {
		os = runtime.GOOS
	}
	return api.Platform{OS: os, Triple: triple}, nil
}

func CloneNestedMap[V any](in map[string]map[string]V) map[string]map[string]V {
	if in == nil {
		return nil
	}
	out := make(map[string]map[string]V, len(in))
	for k, v := range in {
		out[k] = maps.Clone(v)
	}
	return out
}
