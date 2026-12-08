package config

import (
	"fmt"
	"maps"
	"runtime"
	"slices"
	"sort"

	"github.com/spock2300/vmake/pkg/api"
)

type Provenance string

const (
	ProvenanceDefault   Provenance = "default"
	ProvenanceDerived   Provenance = "derived"
	ProvenanceConfig    Provenance = "config"
	ProvenanceOverride  Provenance = "override"
	ProvenanceToolchain Provenance = "toolchain"
	ProvenanceChip      Provenance = "chip"
)

type ResolvedOption struct {
	Value      any
	Provenance Provenance
	Owner      string
	Explicit   bool
}

type PackageSchema struct {
	Name    string
	Local   bool
	Host    bool
	Deps    []string
	Options map[string]*api.Option
}

type DerivedWrite struct {
	TargetPkg string
	Option    string
	Value     any
}

type OptionProfile int

const (
	OptionProfileInspect OptionProfile = iota
	OptionProfileQuery
)

type OptionValue struct {
	Name     string
	Resolved bool
	Value    any
}

type EvalInput struct {
	Config           *ConfigFile
	GlobalOverrides  map[string]any
	PackageOverrides map[string]map[string]any

	Packages      map[string]PackageSchema
	GlobalOptions map[string]*api.Option
	Roots         []string
	Active        map[string]bool
	Order         []string

	ToolchainOverride       string
	PreferredToolchain      string
	DefaultToolchain        string
	ChipProfile             api.ChipProfile
	ChipOwner               string
	ChipConflict            string
	ChipTargetsApply        func(profile api.ChipProfile, tcName string) bool
	ToolchainTargetDefaults func(tcName string) (targetOS, targetTriple string)

	DerivedOptions map[string]map[string]any
	DerivedOwners  map[string]map[string]string

	FilterDeps    func(pkg string, values map[string]any, opts map[string]*api.Option) ([]string, error)
	ConfigureDeps func(pkg string, ec *EffectiveConfig, active map[string]bool) ([]DerivedWrite, error)
}

type ConfigEngine struct{}

func NewConfigEngine() *ConfigEngine {
	return &ConfigEngine{}
}

type EffectiveConfig struct {
	Toolchain string
	Globals   map[string]ResolvedOption
	Packages  map[string]map[string]ResolvedOption

	config                  *ConfigFile
	pkgOverrides            map[string]map[string]any
	schemas                 map[string]PackageSchema
	globalDefs              map[string]*api.Option
	order                   []string
	activeChip              ActiveChipState
	chipTargetsApply        func(api.ChipProfile, string) bool
	toolchainTargetDefaults func(string) (string, string)
	projectGlobals          map[string]any
	derived                 map[string]map[string]any
	derivedOwners           map[string]map[string]string
	active                  map[string]bool
	activeDeps              map[string][]string
	roots                   []string
}

func (e *ConfigEngine) Eval(in EvalInput) (*EffectiveConfig, error) {
	ec := &EffectiveConfig{
		Globals:                 make(map[string]ResolvedOption),
		Packages:                make(map[string]map[string]ResolvedOption),
		config:                  in.Config,
		pkgOverrides:            in.PackageOverrides,
		schemas:                 make(map[string]PackageSchema, len(in.Packages)),
		globalDefs:              maps.Clone(in.GlobalOptions),
		order:                   append([]string(nil), in.Order...),
		activeChip:              ActiveChipState{Profile: in.ChipProfile, Owner: in.ChipOwner},
		chipTargetsApply:        in.ChipTargetsApply,
		toolchainTargetDefaults: in.ToolchainTargetDefaults,
		derived:                 cloneNestedAny(in.DerivedOptions),
		derivedOwners:           cloneNestedString(in.DerivedOwners),
		activeDeps:              make(map[string][]string, len(in.Packages)),
		roots:                   append([]string(nil), in.Roots...),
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
		ec.schemas[name] = schema
		ec.activeDeps[name] = slices.Clone(schema.Deps)
	}

	ec.resolveGlobals(in)

	if in.FilterDeps != nil || in.ConfigureDeps != nil {
		if err := ec.runTopologicalPass(in); err != nil {
			return nil, err
		}
	} else if in.Active != nil {
		ec.active = maps.Clone(in.Active)
	} else if len(in.Roots) > 0 {
		ec.active = bfsReachable(in.Roots, ec.activeDeps)
	}

	pkgSet := make(map[string]bool, len(ec.schemas))
	for name := range ec.schemas {
		pkgSet[name] = true
	}
	if in.Config != nil {
		for name := range in.Config.Entries {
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
		ec.Packages[name] = ec.resolvePackageOptions(name, ec.projectGlobals)
	}

	return ec, nil
}

func (ec *EffectiveConfig) resolveGlobals(in EvalInput) {
	projectGlobals := make(map[string]any)
	for name, opt := range ec.globalDefs {
		if opt == nil {
			continue
		}
		def := opt.Default()
		projectGlobals[name] = def
		ec.Globals[name] = ResolvedOption{
			Value:      def,
			Provenance: ProvenanceDefault,
		}
	}
	for name, value := range BuildGlobalValues(in.Config) {
		if value == nil {
			continue
		}
		if value == "" && isTargetOption(name) {
			continue
		}
		projectGlobals[name] = value
		ec.Globals[name] = ResolvedOption{
			Value:      value,
			Provenance: ProvenanceConfig,
			Explicit:   true,
		}
	}
	for name, value := range in.GlobalOverrides {
		if value == nil {
			continue
		}
		if value == "" && isTargetOption(name) {
			continue
		}
		projectGlobals[name] = value
		ec.Globals[name] = ResolvedOption{
			Value:      value,
			Provenance: ProvenanceOverride,
			Explicit:   true,
		}
	}
	ec.projectGlobals = projectGlobals

	tcName, tcProv, tcExplicit := resolveToolchain(in)
	if !tcExplicit && in.ChipConflict != "" {
		ec.activeChip = ActiveChipState{Conflict: in.ChipConflict}
		ec.Toolchain = ""
		delete(ec.projectGlobals, api.ToolchainOptionName)
		ec.Globals[api.ToolchainOptionName] = ResolvedOption{
			Value:      "",
			Provenance: ProvenanceChip,
			Explicit:   false,
		}
		return
	}
	ec.Toolchain = tcName
	if tcName != "" {
		owner := ""
		if tcProv == ProvenanceChip {
			owner = in.ChipOwner
		}
		ec.Globals[api.ToolchainOptionName] = ResolvedOption{
			Value:      tcName,
			Provenance: tcProv,
			Owner:      owner,
			Explicit:   tcExplicit,
		}
	}

	if in.ChipProfile.Name != "" && ec.chipTargetsApplyFor(in.ChipProfile, tcName) {
		ec.fillGlobalTargetDefaults(in.ChipProfile.TargetOS, in.ChipProfile.TargetTriple, ProvenanceChip, in.ChipOwner)
	}
	if ec.toolchainTargetDefaults != nil && tcName != "" {
		os, triple := ec.toolchainTargetDefaults(tcName)
		ec.fillGlobalTargetDefaults(os, triple, ProvenanceToolchain, tcName)
	}
}

func resolveToolchain(in EvalInput) (string, Provenance, bool) {
	if in.ToolchainOverride != "" {
		return in.ToolchainOverride, ProvenanceOverride, true
	}
	if in.Config != nil && in.Config.Global != nil && in.Config.Global.Toolchain != "" {
		return in.Config.Global.Toolchain, ProvenanceConfig, true
	}
	if in.PreferredToolchain != "" {
		return in.PreferredToolchain, ProvenanceChip, false
	}
	return in.DefaultToolchain, ProvenanceDefault, false
}

func (ec *EffectiveConfig) fillGlobalTargetDefaults(os, triple string, prov Provenance, owner string) {
	for name, def := range map[string]string{
		api.TargetOSOptionName:     os,
		api.TargetTripleOptionName: triple,
	} {
		if def == "" {
			continue
		}
		if cur, ok := ec.Globals[name]; ok && cur.Value != nil && cur.Value != "" {
			continue
		}
		ec.Globals[name] = ResolvedOption{
			Value:      def,
			Provenance: prov,
			Owner:      owner,
		}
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
		ec.derived = make(map[string]map[string]any)
		ec.derivedOwners = make(map[string]map[string]string)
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
		sort.Strings(ready)

		for _, name := range ready {
			processed[name] = true
			oldDeps := slices.Clone(ec.activeDeps[name])

			if in.FilterDeps != nil {
				schema := ec.schemas[name]
				vals := ec.packageValuesWithBase(name, ec.projectGlobals)
				opts := mergePackageAndGlobalOptions(schema.Options, ec.VisibleGlobalOptions(name))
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
				writes, err := in.ConfigureDeps(name, ec, stillReachable)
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

func (ec *EffectiveConfig) resolvePackageOptions(pkg string, baseGlobals map[string]any) map[string]ResolvedOption {
	schema := ec.schemas[pkg]
	pkgOpts := schema.Options
	visGlobals := ec.visibleGlobalValuesFor(pkg, baseGlobals)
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
			if opt, declared := pkgOpts[k]; declared && opt != nil && opt.IsGlobal() {
				continue
			}
			resolved[k] = ResolvedOption{
				Value:      v,
				Provenance: ProvenanceDerived,
				Owner:      ec.derivedOwners[pkg][k],
			}
		}
	}

	if ec.config != nil {
		entryOpts := GetEntry(ec.config, pkg).Options
		for k, v := range entryOpts {
			if opt, declared := pkgOpts[k]; declared && opt != nil && opt.IsGlobal() {
				if _, hasGlobal := visGlobals[k]; hasGlobal && api.NormalizeOptionValue(opt, v) == api.NormalizeOptionValue(opt, opt.Default()) {
					continue
				}
			}
			resolved[k] = ResolvedOption{
				Value:      v,
				Provenance: ProvenanceConfig,
				Explicit:   true,
			}
		}
	}

	if overrides := ec.pkgOverrides[pkg]; overrides != nil {
		for k, v := range overrides {
			resolved[k] = ResolvedOption{
				Value:      v,
				Provenance: ProvenanceOverride,
				Explicit:   true,
			}
		}
	}

	for k, v := range visGlobals {
		if _, exists := resolved[k]; !exists {
			prov := ProvenanceDefault
			explicit := false
			if gRes, ok := ec.Globals[k]; ok {
				prov = gRes.Provenance
				explicit = gRes.Explicit
			}
			resolved[k] = ResolvedOption{
				Value:      v,
				Provenance: prov,
				Explicit:   explicit,
			}
		}
	}

	for k, res := range ec.resolvePackagePlatformOptions(pkg, baseGlobals) {
		resolved[k] = res
	}

	return resolved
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
	if ec.config != nil {
		entryOpts = GetEntry(ec.config, pkg).Options
	}
	pkgOverrides := ec.pkgOverrides[pkg]
	for _, key := range []string{api.TargetOSOptionName, api.TargetTripleOptionName} {
		if value := baseGlobals[key]; value != nil && value != "" {
			prov := ProvenanceDefault
			explicit := false
			if gRes, ok := ec.Globals[key]; ok {
				prov = gRes.Provenance
				explicit = gRes.Explicit
			}
			out[key] = ResolvedOption{Value: value, Provenance: prov, Explicit: explicit}
		}
		if opt := pkgOpts[key]; opt != nil && !opt.IsGlobal() {
			if def := opt.Default(); def != nil && def != "" {
				out[key] = ResolvedOption{Value: def, Provenance: ProvenanceDefault}
			}
		}
		if value := entryOpts[key]; value != nil && value != "" {
			out[key] = ResolvedOption{Value: value, Provenance: ProvenanceConfig, Explicit: true}
		}
		if value := pkgOverrides[key]; value != nil && value != "" {
			out[key] = ResolvedOption{Value: value, Provenance: ProvenanceOverride, Explicit: true}
		}
	}

	defaultTC := ec.Toolchain
	if tc, ok := baseGlobals[api.ToolchainOptionName].(string); ok && tc != "" {
		defaultTC = tc
	}
	pkgTC := ec.packageToolchainWithDefault(pkg, defaultTC)
	if ec.activeChip.Profile.Name != "" && ec.chipTargetsApplyFor(ec.activeChip.Profile, pkgTC) {
		fillResolvedTargetDefaults(out, ec.activeChip.Profile.TargetOS, ec.activeChip.Profile.TargetTriple, ProvenanceChip)
	}
	if ec.toolchainTargetDefaults != nil {
		os, triple := ec.toolchainTargetDefaults(pkgTC)
		fillResolvedTargetDefaults(out, os, triple, ProvenanceToolchain)
	}
	return out
}

func fillResolvedTargetDefaults(dst map[string]ResolvedOption, os, triple string, prov Provenance) {
	for name, def := range map[string]string{
		api.TargetOSOptionName:     os,
		api.TargetTripleOptionName: triple,
	} {
		if def == "" {
			continue
		}
		if cur, ok := dst[name]; ok && cur.Value != nil && cur.Value != "" {
			continue
		}
		dst[name] = ResolvedOption{Value: def, Provenance: prov}
	}
}

func (ec *EffectiveConfig) chipTargetsApplyFor(profile api.ChipProfile, tcName string) bool {
	if ec.chipTargetsApply != nil {
		return ec.chipTargetsApply(profile, tcName)
	}
	return api.BindChipTargetsApply(profile, tcName, func(name string) string {
		if ec.toolchainTargetDefaults == nil {
			return ""
		}
		_, triple := ec.toolchainTargetDefaults(name)
		return triple
	})
}

func (ec *EffectiveConfig) GlobalOption(name string) (ResolvedOption, bool) {
	if ec == nil {
		return ResolvedOption{}, false
	}
	res, ok := ec.Globals[name]
	return res, ok
}

func (ec *EffectiveConfig) ActiveChipProfile() api.ChipProfile {
	if ec == nil {
		return api.ChipProfile{}
	}
	return ec.activeChip.Profile
}

func (ec *EffectiveConfig) ActiveChipOwner() string {
	if ec == nil {
		return ""
	}
	return ec.activeChip.Owner
}

func (ec *EffectiveConfig) ChipConflict() string {
	if ec == nil {
		return ""
	}
	return ec.activeChip.Conflict
}

func (ec *EffectiveConfig) PackageOption(pkg, name string) (ResolvedOption, bool) {
	if ec == nil {
		return ResolvedOption{}, false
	}
	if opts := ec.Packages[pkg]; opts != nil {
		res, ok := opts[name]
		return res, ok
	}
	return ResolvedOption{}, false
}

func (ec *EffectiveConfig) IsPackageOptionExplicit(pkg, name string) bool {
	if ec == nil {
		return false
	}
	if opts := ec.Packages[pkg]; opts != nil {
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
	if ec != nil && ec.Toolchain != "" {
		vals[api.ToolchainOptionName] = ec.Toolchain
	}
	return vals
}

func (ec *EffectiveConfig) ApplyGlobalValues() map[string]any {
	vals := ec.BuildGlobalValues()
	if ec == nil {
		return vals
	}
	for _, key := range []string{api.TargetOSOptionName, api.TargetTripleOptionName} {
		if res, ok := ec.Globals[key]; ok && res.Value != nil && res.Value != "" {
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
	vals := make(map[string]any, 2)
	if ec != nil {
		for _, key := range []string{api.TargetOSOptionName, api.TargetTripleOptionName} {
			if res, ok := ec.Globals[key]; ok {
				vals[key] = res.Value
			}
		}
	}
	return checkedPlatform(vals, "project")
}

func (ec *EffectiveConfig) PackagePlatform(pkg string) (api.Platform, error) {
	if ec == nil {
		return api.Platform{OS: runtime.GOOS}, nil
	}
	base := ec.BuildGlobalValues()
	if _, err := checkedPlatform(base, "project"); err != nil {
		return api.Platform{}, err
	}
	return ec.PackagePlatformWithBase(pkg, base)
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
	return ec.packageToolchainWithDefault(pkg, ec.Toolchain)
}

func (ec *EffectiveConfig) packageToolchainWithDefault(pkg, defaultTC string) string {
	if overrides := ec.pkgOverrides[pkg]; overrides != nil {
		if v, ok := overrides[api.ToolchainOptionName].(string); ok && v != "" {
			return v
		}
	}
	if ec.config != nil {
		entry := GetEntry(ec.config, pkg)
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
	resolved := ec.resolvePackageOptions(pkg, base)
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

func (ec *EffectiveConfig) DisplayPackageValuesWithBase(pkg string, globalValues map[string]any) map[string]any {
	if ec == nil {
		return map[string]any{}
	}
	opts := ec.schemas[pkg].Options
	var values map[string]any
	if ec.config != nil {
		values = maps.Clone(GetEntry(ec.config, pkg).Options)
	}
	if values == nil {
		values = make(map[string]any)
	}
	if overrides := ec.pkgOverrides[pkg]; overrides != nil {
		for k, v := range overrides {
			values[k] = v
		}
	}
	for optName, value := range values {
		opt, declared := opts[optName]
		if !declared || opt == nil || !opt.IsGlobal() {
			continue
		}
		if _, resolved := globalValues[optName]; !resolved {
			continue
		}
		if api.NormalizeOptionValue(opt, value) == api.NormalizeOptionValue(opt, opt.Default()) {
			delete(values, optName)
		}
	}
	if ec.derived != nil {
		for optName, value := range ec.derived[pkg] {
			if _, exists := values[optName]; !exists && value != nil {
				values[optName] = value
			}
		}
	}
	for optName, opt := range opts {
		if opt == nil {
			continue
		}
		if _, resolved := globalValues[optName]; resolved && opt.IsGlobal() {
			continue
		}
		if _, exists := values[optName]; !exists && opt.Default() != nil {
			values[optName] = opt.Default()
		}
	}
	for optName, value := range globalValues {
		if _, exists := values[optName]; !exists {
			values[optName] = value
		}
	}
	for optName := range values {
		if _, declared := opts[optName]; !declared {
			delete(values, optName)
		}
	}
	return values
}

func (ec *EffectiveConfig) BuildKeyOptions(needed map[string]bool) map[string]map[string]any {
	if ec == nil {
		return map[string]map[string]any{}
	}
	globalVals := BuildGlobalValues(ec.config)
	names := ec.order
	if len(names) == 0 {
		seen := make(map[string]bool, len(ec.Packages))
		for name := range ec.Packages {
			seen[name] = true
		}
		names = slices.Sorted(maps.Keys(seen))
	}
	result := make(map[string]map[string]any)
	for _, name := range names {
		if needed != nil && !needed[name] {
			continue
		}
		opts := make(map[string]any)
		if ec.config != nil {
			entry := GetEntry(ec.config, name)
			for k, v := range entry.Options {
				opts[k] = v
			}
		}
		if overrides := ec.pkgOverrides[name]; overrides != nil {
			for k, v := range overrides {
				opts[k] = v
			}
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

func ProjectPackageOptions(values map[string]any, defs, globalDefs map[string]*api.Option, globalValues map[string]any, profile OptionProfile) []OptionValue {
	switch profile {
	case OptionProfileInspect, OptionProfileQuery:
	default:
		panic(fmt.Sprintf("config: unknown option profile %d", profile))
	}
	if len(defs) == 0 {
		return nil
	}
	query := profile == OptionProfileQuery
	useDefs, useValues := defs, values
	if query {
		useDefs = maps.Clone(defs)
		useValues = maps.Clone(values)
	}
	acc := api.NewConfigAccessor(useValues, useDefs)
	if query {
		acc.MergeGlobals(globalDefs, globalValues)
	}
	names := make([]string, 0, len(defs))
	for name := range defs {
		names = append(names, name)
	}
	slices.Sort(names)
	out := make([]OptionValue, 0, len(names))
	for _, name := range names {
		def := defs[name]
		if def == nil {
			continue
		}
		if query && def.IsGlobal() {
			continue
		}
		value := OptionValue{Name: name}
		if !query {
			raw, exists := values[name]
			if !exists || raw == nil {
				out = append(out, value)
				continue
			}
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
		if opt == nil {
			continue
		}
		if opt.ExportDefine() || schema.Local || (schema.Options[name] != nil && schema.Options[name].IsGlobal()) {
			visible[name] = opt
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
		if opt == nil || opt.ExportDefine() || schema.Local || (schema.Options[name] != nil && schema.Options[name].IsGlobal()) {
			visible[name] = val
		}
	}
	return visible
}

func (ec *EffectiveConfig) DerivedOptions() map[string]map[string]any {
	if ec == nil {
		return nil
	}
	return cloneNestedAny(ec.derived)
}

func (ec *EffectiveConfig) DerivedOwners() map[string]map[string]string {
	if ec == nil {
		return nil
	}
	return cloneNestedString(ec.derivedOwners)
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

func cloneNestedAny(in map[string]map[string]any) map[string]map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]map[string]any, len(in))
	for k, v := range in {
		out[k] = maps.Clone(v)
	}
	return out
}

func cloneNestedString(in map[string]map[string]string) map[string]map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]map[string]string, len(in))
	for k, v := range in {
		out[k] = maps.Clone(v)
	}
	return out
}
