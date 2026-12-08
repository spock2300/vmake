package config

import (
	"maps"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
)

const GlobalScope = "__global__"

type OptionDiff struct {
	Unit          string
	Package       string
	Option        string
	Old           any
	New           any
	OldExplicit   bool
	NewExplicit   bool
	OldProvenance Provenance
	NewProvenance Provenance
	DerivedOwner  string
}

type OptionState struct {
	Value               any
	Baseline            any
	Default             any
	Inherited           any
	HasInherited        bool
	InheritedProvenance Provenance
	Provenance          Provenance
	Explicit            bool
	BaselineExplicit    bool
	LeafExplicit        bool
	LeafCleared         bool
	Modified            bool
	DerivedOwner        string
	Conflict            string
}

type SessionInput struct {
	MultiUnit       bool
	Resolved        *ResolvedProjectConfig
	BaseLeaf        *ConfigFile
	Description     string
	Options         map[string]map[string]*api.Option
	GlobalOptions   map[string]*api.Option
	ChipProfiles    map[string]api.ChipProfile
	KConfigs        map[string][]*api.KConfigEntry
	DisplayDefaults func(toolchain string) map[string]any
	Scopes          []WorkbenchScope
}

type SingleSessionInput struct {
	Options          map[string]map[string]*api.Option
	Values           map[string]map[string]any
	DerivedOptions   map[string]map[string]any
	DerivedOwners    map[string]map[string]string
	CurrentToolchain string
	GlobalOptions    map[string]*api.Option
	GlobalValues     map[string]any
	ChipProfiles     map[string]api.ChipProfile
	ActiveChip       ActiveChipState
	KConfigs         map[string][]*api.KConfigEntry
	Description      string
	DisplayDefaults  func(toolchain string) map[string]any
	BaseLeaf         *ConfigFile
	Inherited        []ConfigTier
	InitialPreview   Preview
	FocusActive      bool
	Preview          func(cfg *ConfigFile) (Preview, bool)
}

type ConfigSession struct {
	multiUnit       bool
	resolved        *ResolvedProjectConfig
	baseLeaf        *ConfigFile
	desc            string
	origDesc        string
	options         map[string]map[string]*api.Option
	globalOptions   map[string]*api.Option
	chipProfiles    map[string]api.ChipProfile
	kconfigs        map[string][]*api.KConfigEntry
	displayDefaults func(toolchain string) map[string]any

	scopes    []*UnitSession
	scopeMap  map[string]*UnitSession
	activeIdx int
}

type UnitSession struct {
	parent          *ConfigSession
	Options         map[string]map[string]*api.Option
	GlobalOptions   map[string]*api.Option
	ChipProfiles    map[string]api.ChipProfile
	KConfigs        map[string][]*api.KConfigEntry
	DisplayDefaults func(toolchain string) map[string]any

	name        string
	install     bool
	roots       []string
	extends     string
	consumers   []string
	focusActive bool
	preview     Preview
	previewFn   func(cfg *ConfigFile) (Preview, bool)

	inheritedTiers []ConfigTier
	inheritedCfg   *ConfigFile
	inheritedProv  tierSourceMap

	origLeaf       *ConfigFile
	draftLeaf      *ConfigFile
	origEC         *EffectiveConfig
	curEC          *EffectiveConfig
	derived        map[string]map[string]any
	derivedOwners  map[string]map[string]string
	origDerived    map[string]map[string]any
	origDerivedOwn map[string]map[string]string
	origActiveChip ActiveChipState
	activeChip     ActiveChipState
	currentTC      string

	initialPresets     map[string]string
	initialKConfigText map[string]string
	MenuconfigRan      map[string]bool
	PresetValues       map[string]string
	KConfigText        map[string]string
	forceChanged       bool
}

func NewSingleSession(in SingleSessionInput) *ConfigSession {
	preview := in.InitialPreview
	if in.ActiveChip.Known && !preview.ActiveChip.Known {
		preview.ActiveChip = in.ActiveChip
	}
	scope := WorkbenchScope{
		Name:             DefaultUnitName,
		Install:          true,
		Inherited:        in.Inherited,
		LeafConfig:       in.BaseLeaf,
		Values:           in.Values,
		GlobalValues:     in.GlobalValues,
		DerivedOptions:   in.DerivedOptions,
		DerivedOwners:    in.DerivedOwners,
		CurrentToolchain: in.CurrentToolchain,
		InitialPreview:   preview,
		FocusActive:      in.FocusActive,
		Preview:          in.Preview,
	}
	return NewSession(SessionInput{
		MultiUnit:       false,
		BaseLeaf:        in.BaseLeaf,
		Description:     in.Description,
		Options:         in.Options,
		GlobalOptions:   in.GlobalOptions,
		ChipProfiles:    in.ChipProfiles,
		KConfigs:        in.KConfigs,
		DisplayDefaults: in.DisplayDefaults,
		Scopes:          []WorkbenchScope{scope},
	})
}

func NewSessionFromWorkbench(wb *Workbench) *ConfigSession {
	if wb == nil {
		return NewSession(SessionInput{})
	}
	scopes := make([]WorkbenchScope, 0, max(1, len(wb.Scopes)))
	if len(wb.Scopes) == 0 {
		scopes = append(scopes, WorkbenchScope{
			Name:       DefaultUnitName,
			Install:    true,
			LeafConfig: wb.LeafConfig,
		})
	} else {
		for _, sc := range wb.Scopes {
			if sc.InitialPreview.DerivedOptions != nil {
				sc.DerivedOptions = sc.InitialPreview.DerivedOptions
			}
			if sc.InitialPreview.DerivedOwners != nil {
				sc.DerivedOwners = sc.InitialPreview.DerivedOwners
			}
			scopes = append(scopes, sc)
		}
	}
	baseLeaf := wb.LeafConfig
	if baseLeaf == nil && wb.Resolved != nil {
		baseLeaf = wb.Resolved.Leaf
	}
	return NewSession(SessionInput{
		MultiUnit:       wb.MultiUnit,
		Resolved:        wb.Resolved,
		BaseLeaf:        baseLeaf,
		Description:     wb.Description,
		Options:         wb.Options,
		GlobalOptions:   wb.GlobalOptions,
		ChipProfiles:    wb.ChipProfiles,
		KConfigs:        wb.KConfigs,
		DisplayDefaults: wb.DisplayDefaults,
		Scopes:          scopes,
	})
}

func NewSession(in SessionInput) *ConfigSession {
	opts := in.Options
	if opts == nil {
		opts = make(map[string]map[string]*api.Option)
	}
	globalOpts := in.GlobalOptions
	if globalOpts == nil {
		globalOpts = make(map[string]*api.Option)
	}
	chipProfiles := in.ChipProfiles
	if chipProfiles == nil {
		chipProfiles = make(map[string]api.ChipProfile)
	}
	kconfigs := in.KConfigs
	if kconfigs == nil {
		kconfigs = make(map[string][]*api.KConfigEntry)
	}
	baseLeaf := in.BaseLeaf.Clone()
	if baseLeaf == nil && in.Resolved != nil && in.Resolved.Leaf != nil {
		baseLeaf = in.Resolved.Leaf.Clone()
	}
	desc := in.Description
	if desc == "" && baseLeaf != nil {
		desc = baseLeaf.Description
	}
	s := &ConfigSession{
		multiUnit:       in.MultiUnit,
		resolved:        in.Resolved,
		baseLeaf:        baseLeaf,
		desc:            desc,
		origDesc:        desc,
		options:         opts,
		globalOptions:   globalOpts,
		chipProfiles:    chipProfiles,
		kconfigs:        kconfigs,
		displayDefaults: in.DisplayDefaults,
		scopeMap:        make(map[string]*UnitSession, max(1, len(in.Scopes))),
	}

	scopeInputs := in.Scopes
	if len(scopeInputs) == 0 {
		scopeInputs = []WorkbenchScope{{
			Name:       DefaultUnitName,
			Install:    true,
			LeafConfig: baseLeaf,
		}}
	}
	for _, scIn := range scopeInputs {
		u := s.newUnitSession(scIn)
		s.scopes = append(s.scopes, u)
		s.scopeMap[u.name] = u
	}
	return s
}

func (s *ConfigSession) newUnitSession(in WorkbenchScope) *UnitSession {
	name := in.Name
	if name == "" {
		name = DefaultUnitName
	}
	inheritedTiers := cloneConfigTiers(in.Inherited)
	inheritedCfg, inheritedProv := foldEvalTiers(inheritedTiers, nil)

	var leaf *ConfigFile
	if in.LeafConfig != nil {
		leaf = in.LeafConfig.Clone()
		stripGlobalOptionsFromEntries(leaf, s.options)
	} else {
		leaf = buildSparseConfig(s.options, in.Values, in.GlobalValues, s.desc)
	}

	initPresets := maps.Clone(in.InitialPresets)
	if initPresets == nil {
		initPresets = make(map[string]string)
	}
	initKCText := maps.Clone(in.InitialKConfigText)
	if initKCText == nil {
		initKCText = make(map[string]string)
	}
	allTiers := make([]ConfigTier, 0, len(inheritedTiers)+1)
	allTiers = append(allTiers, inheritedTiers...)
	allTiers = append(allTiers, ConfigTier{Source: ProvenanceUnit, Config: leaf})
	foldedInit, _ := foldEvalTiers(allTiers, nil)
	for pkgName, entry := range foldedInit.Entries {
		if entry == nil {
			continue
		}
		if entry.SelectedPreset != "" {
			if _, ok := initPresets[pkgName]; !ok {
				initPresets[pkgName] = entry.SelectedPreset
			}
		}
		if entry.KConfig != "" {
			if _, ok := initKCText[pkgName]; !ok {
				initKCText[pkgName] = entry.KConfig
			}
		}
	}

	u := &UnitSession{
		parent:             s,
		Options:            s.options,
		GlobalOptions:      s.globalOptions,
		ChipProfiles:       s.chipProfiles,
		KConfigs:           s.kconfigs,
		DisplayDefaults:    s.displayDefaults,
		name:               name,
		install:            in.Install,
		roots:              append([]string(nil), in.Roots...),
		extends:            in.Extends,
		consumers:          append([]string(nil), in.Consumers...),
		focusActive:        in.FocusActive,
		preview:            in.InitialPreview,
		previewFn:          in.Preview,
		inheritedTiers:     inheritedTiers,
		inheritedCfg:       inheritedCfg,
		inheritedProv:      inheritedProv,
		origLeaf:           leaf.Clone(),
		draftLeaf:          leaf,
		derived:            cloneNestedAny(in.DerivedOptions),
		derivedOwners:      cloneNestedString(in.DerivedOwners),
		origDerived:        cloneNestedAny(in.DerivedOptions),
		origDerivedOwn:     cloneNestedString(in.DerivedOwners),
		origActiveChip:     in.InitialPreview.ActiveChip,
		activeChip:         in.InitialPreview.ActiveChip,
		currentTC:          in.CurrentToolchain,
		initialPresets:     initPresets,
		initialKConfigText: initKCText,
		MenuconfigRan:      make(map[string]bool),
		PresetValues:       make(map[string]string),
		KConfigText:        make(map[string]string),
	}
	u.origEC = u.evalConfig(u.origLeaf, u.origDerived, u.origDerivedOwn, u.origActiveChip)
	u.curEC = u.evalConfig(u.draftLeaf, u.derived, u.derivedOwners, u.activeChip)
	return u
}

func cloneConfigTiers(tiers []ConfigTier) []ConfigTier {
	if len(tiers) == 0 {
		return nil
	}
	out := make([]ConfigTier, len(tiers))
	for i, t := range tiers {
		out[i] = ConfigTier{Source: t.Source, Config: t.Config.Clone()}
	}
	return out
}

func stripGlobalOptionsFromEntries(cfg *ConfigFile, options map[string]map[string]*api.Option) {
	if cfg == nil || len(cfg.Entries) == 0 || len(options) == 0 {
		return
	}
	for pkgName, entry := range cfg.Entries {
		if entry == nil || len(entry.Options) == 0 {
			continue
		}
		pkgOpts := options[pkgName]
		if len(pkgOpts) == 0 {
			continue
		}
		for k := range entry.Options {
			if opt := pkgOpts[k]; opt != nil && opt.IsGlobal() {
				delete(entry.Options, k)
			}
		}
	}
}

func buildSparseConfig(
	options map[string]map[string]*api.Option,
	values map[string]map[string]any,
	globalValues map[string]any,
	desc string,
) *ConfigFile {
	cfg := newConfigFile()
	cfg.Description = desc
	for pkgName, pkgVals := range values {
		for k, v := range pkgVals {
			if v == nil {
				continue
			}
			if opt := options[pkgName][k]; opt != nil && opt.IsGlobal() {
				continue
			}
			cfg.SetOption(pkgName, k, v)
		}
	}
	for name, val := range globalValues {
		if val == nil {
			continue
		}
		if isChipGlobal(name) {
			if s, ok := val.(string); !ok || s == "" {
				continue
			}
		}
		cfg.SetOption("", name, val)
	}
	return cfg
}

func (s *ConfigSession) MultiUnit() bool                  { return s != nil && s.multiUnit }
func (s *ConfigSession) Resolved() *ResolvedProjectConfig { return s.resolved }
func (s *ConfigSession) Scopes() []*UnitSession           { return s.scopes }
func (s *ConfigSession) ActiveIndex() int                 { return s.activeIdx }
func (s *ConfigSession) Description() string              { return s.desc }
func (s *ConfigSession) OrigDescription() string          { return s.origDesc }

func (s *ConfigSession) SetDescription(desc string) {
	if s == nil {
		return
	}
	s.desc = desc
}

func (s *ConfigSession) Scope(unit string) *UnitSession {
	if s == nil {
		return nil
	}
	if unit == "" && !s.multiUnit && len(s.scopes) > 0 {
		return s.scopes[0]
	}
	return s.scopeMap[unit]
}

func (s *ConfigSession) Active() *UnitSession {
	if s == nil || len(s.scopes) == 0 {
		return nil
	}
	if s.activeIdx < 0 || s.activeIdx >= len(s.scopes) {
		return s.scopes[0]
	}
	return s.scopes[s.activeIdx]
}

func (s *ConfigSession) SelectScope(idx int) bool {
	if s == nil || len(s.scopes) == 0 {
		return false
	}
	if idx < 0 {
		idx = len(s.scopes) - 1
	} else if idx >= len(s.scopes) {
		idx = 0
	}
	s.activeIdx = idx
	return true
}

func (s *ConfigSession) HasChanges() bool {
	if s == nil {
		return false
	}
	if s.desc != s.origDesc {
		return true
	}
	for _, u := range s.scopes {
		if u.HasChanges() {
			return true
		}
	}
	return false
}

func (s *ConfigSession) TotalModifiedCount() int {
	if s == nil {
		return 0
	}
	total := 0
	if s.desc != s.origDesc {
		total++
	}
	for _, u := range s.scopes {
		total += u.ModifiedCount()
	}
	return total
}

func (s *ConfigSession) AllDiffs() []OptionDiff {
	if s == nil {
		return nil
	}
	var all []OptionDiff
	for _, u := range s.scopes {
		all = append(all, u.Diff()...)
	}
	return all
}

func (s *ConfigSession) Commit(readKConfig func(pkg string, entry *api.KConfigEntry) (string, error)) (*ConfigFile, error) {
	if s == nil {
		return newConfigFile(), nil
	}
	var out *ConfigFile
	switch {
	case s.baseLeaf != nil:
		out = s.baseLeaf.Clone()
	case s.resolved != nil && s.resolved.Leaf != nil:
		out = s.resolved.Leaf.Clone()
	case !s.multiUnit && len(s.scopes) == 1:
		out = s.scopes[0].origLeaf.Clone()
	default:
		out = newConfigFile()
	}
	if s.multiUnit {
		out.HasUnitsField = true
		if out.Units == nil {
			out.Units = make(map[string]*UnitConfig)
		}
	}
	out.Description = s.desc

	for _, u := range s.scopes {
		unitTarget := ""
		if s.multiUnit {
			unitTarget = u.name
		}

		for _, opt := range u.allLeafGlobalKeys() {
			if u.IsModified("", opt) {
				applyDraftLeafKey(out, unitTarget, u.draftLeaf, "", opt)
			}
		}

		for _, pkg := range u.allLeafPackages() {
			for _, opt := range u.allLeafPkgKeys(pkg) {
				if u.IsModified(pkg, opt) {
					applyDraftLeafKey(out, unitTarget, u.draftLeaf, pkg, opt)
				}
			}
		}

		kcPkgs := make(map[string]bool)
		for pkg := range u.PresetValues {
			kcPkgs[pkg] = true
		}
		for pkg, ran := range u.MenuconfigRan {
			if ran {
				kcPkgs[pkg] = true
			}
		}
		for pkg := range u.KConfigText {
			kcPkgs[pkg] = true
		}
		for _, pkg := range slices.Sorted(maps.Keys(kcPkgs)) {
			entry := getOrCreateTargetEntry(out, unitTarget, pkg)
			preset, presetChanged := u.PresetValues[pkg]
			if presetChanged {
				entry.SelectedPreset = preset
			}
			if u.MenuconfigRan[pkg] {
				if entries := u.KConfigs[pkg]; len(entries) > 0 && readKConfig != nil {
					if content, err := readKConfig(pkg, entries[0]); err == nil {
						entry.KConfig = content
					}
				}
			} else if presetChanged {
				entry.KConfig = ""
			}
			if text, ok := u.KConfigText[pkg]; ok {
				entry.KConfig = text
			}
			setTargetEntry(out, unitTarget, pkg, entry)
		}
	}

	PruneEmptyEntries(out)
	return out, nil
}

func applyDraftLeafKey(out *ConfigFile, unitTarget string, draftLeaf *ConfigFile, pkg, opt string) {
	val, exp, cleared := leafKeyState(draftLeaf, pkg, opt)
	switch {
	case exp:
		out.SetUnitOption(unitTarget, pkg, opt, val)
	case cleared:
		out.UnsetUnitOption(unitTarget, pkg, opt, true)
	default:
		out.UnsetUnitOption(unitTarget, pkg, opt, false)
	}
}

func ensureUnitEntries(cfg *ConfigFile, unitName string) map[string]*EntryConfig {
	if cfg.Units == nil {
		cfg.Units = make(map[string]*UnitConfig)
	}
	u := cfg.Units[unitName]
	if u == nil {
		u = &UnitConfig{Entries: make(map[string]*EntryConfig)}
		cfg.Units[unitName] = u
	}
	if u.Entries == nil {
		u.Entries = make(map[string]*EntryConfig)
	}
	return u.Entries
}

func getOrCreateTargetEntry(cfg *ConfigFile, unitName, pkg string) *EntryConfig {
	if unitName == "" {
		return GetEntry(cfg, pkg)
	}
	if e := ensureUnitEntries(cfg, unitName)[pkg]; e != nil {
		return e.Clone()
	}
	return newEntryConfig()
}

func setTargetEntry(cfg *ConfigFile, unitName, pkg string, entry *EntryConfig) {
	if unitName == "" {
		SetEntry(cfg, pkg, entry)
		return
	}
	ensureUnitEntries(cfg, unitName)[pkg] = entry
}

func (u *UnitSession) Name() string        { return u.name }
func (u *UnitSession) Install() bool       { return u.install }
func (u *UnitSession) Roots() []string     { return u.roots }
func (u *UnitSession) Extends() string     { return u.extends }
func (u *UnitSession) Consumers() []string { return u.consumers }
func (u *UnitSession) FocusActive() bool   { return u.focusActive }
func (u *UnitSession) Preview() Preview    { return u.preview }
func (u *UnitSession) HasPreview() bool    { return u.previewFn != nil }

func normalizeScopePkg(pkg string) string {
	if pkg == GlobalScope {
		return ""
	}
	return pkg
}

func isGlobalScope(pkg string) bool {
	return pkg == "" || pkg == GlobalScope
}

func leafKeyState(cfg *ConfigFile, cfgPkg, name string) (val any, explicit bool, cleared bool) {
	if cfg == nil {
		return nil, false, false
	}
	if cfgPkg == "" {
		if cfg.Global == nil {
			return nil, false, false
		}
		if name == api.ToolchainOptionName {
			if cfg.Global.Toolchain != "" {
				return cfg.Global.Toolchain, true, false
			}
			if cfg.Global.ClearedFields["toolchain"] {
				return nil, false, true
			}
			return nil, false, false
		}
		if v, ok := cfg.Global.Options[name]; ok {
			if v == nil {
				return nil, false, true
			}
			return v, true, false
		}
		return nil, false, false
	}
	if cfg.Entries == nil {
		return nil, false, false
	}
	entry := cfg.Entries[cfgPkg]
	if entry == nil || entry.Options == nil {
		return nil, false, false
	}
	if v, ok := entry.Options[name]; ok {
		if v == nil {
			return nil, false, true
		}
		return v, true, false
	}
	return nil, false, false
}

func (u *UnitSession) inheritedValue(cfgPkg, name string) (any, bool, Provenance) {
	if u.inheritedCfg == nil {
		return nil, false, ""
	}
	val, exp, _ := leafKeyState(u.inheritedCfg, cfgPkg, name)
	if !exp {
		return nil, false, ""
	}
	if cfgPkg == "" {
		if prov, ok := u.inheritedProv.global[name]; ok && prov != "" {
			return val, true, prov
		}
		return val, true, ProvenanceExtends
	}
	if u.inheritedProv.entryOpt != nil && u.inheritedProv.entryOpt[cfgPkg] != nil {
		if prov, ok := u.inheritedProv.entryOpt[cfgPkg][name]; ok && prov != "" {
			return val, true, prov
		}
	}
	return val, true, ProvenanceExtends
}

func (u *UnitSession) tiersFor(leafCfg *ConfigFile) []ConfigTier {
	tiers := make([]ConfigTier, 0, len(u.inheritedTiers)+1)
	tiers = append(tiers, u.inheritedTiers...)
	if leafCfg != nil {
		tiers = append(tiers, ConfigTier{Source: ProvenanceUnit, Config: leafCfg})
	}
	return tiers
}

func (u *UnitSession) evalConfig(
	leafCfg *ConfigFile,
	derived map[string]map[string]any,
	derivedOwners map[string]map[string]string,
	chipState ActiveChipState,
) *EffectiveConfig {
	pkgs := make(map[string]PackageSchema, len(u.Options))
	for pkgName, opts := range u.Options {
		pkgs[pkgName] = PackageSchema{
			Name:    pkgName,
			Options: opts,
		}
	}
	tiers := u.tiersFor(leafCfg)
	folded, _ := foldEvalTiers(tiers, nil)

	defaultTC := ""
	var activeChip *ActiveChipState
	if chipState.Known {
		cs := chipState
		activeChip = &cs
		if chipState.Conflict == "" {
			defaultTC = "host"
		}
	} else {
		chipName := u.chipForConfig(folded)
		profile := u.ChipProfiles[chipName]
		if profile.PreferredToolchain == "" && u.currentTC != "" {
			defaultTC = u.currentTC
		}
		if defaultTC == "" {
			if opt := u.GlobalOptions[api.ToolchainOptionName]; opt != nil {
				if def, ok := opt.Default().(string); ok {
					defaultTC = def
				}
			}
		}
	}
	var lookupTC func(string) ToolchainInfo
	if u.DisplayDefaults != nil {
		lookupTC = func(tcName string) ToolchainInfo {
			if tcName == "" {
				tcName = "host"
			}
			m := u.DisplayDefaults(tcName)
			if m == nil {
				return ToolchainInfo{Available: true}
			}
			osVal, _ := m[api.TargetOSOptionName].(string)
			tripleVal, _ := m[api.TargetTripleOptionName].(string)
			return ToolchainInfo{
				Available:    true,
				TargetOS:     osVal,
				TargetTriple: tripleVal,
			}
		}
	}
	ec, _ := NewConfigEngine().Eval(EvalInput{
		Tiers:            tiers,
		Packages:         pkgs,
		GlobalOptions:    u.GlobalOptions,
		DefaultToolchain: defaultTC,
		LookupToolchain:  lookupTC,
		ChipProfiles:     u.ChipProfiles,
		ActiveChip:       activeChip,
		DerivedOptions:   derived,
		DerivedOwners:    derivedOwners,
	})
	return ec
}

func (u *UnitSession) reeval() {
	u.curEC = u.evalConfig(u.draftLeaf, u.derived, u.derivedOwners, u.activeChip)
}

func (u *UnitSession) chipForConfig(cfg *ConfigFile) string {
	if cfg != nil && cfg.Global != nil {
		if v, ok := cfg.Global.Options[api.ChipOptionName].(string); ok && v != "" {
			return v
		}
	}
	if opt, ok := u.GlobalOptions[api.ChipOptionName]; ok && opt != nil {
		if v, ok := opt.Default().(string); ok {
			return v
		}
	}
	return ""
}

func (u *UnitSession) Effective() *EffectiveConfig { return u.curEC }
func (u *UnitSession) Baseline() *EffectiveConfig  { return u.origEC }

func (u *UnitSession) Resolved(pkg, name string) (ResolvedOption, bool) {
	if isGlobalScope(pkg) {
		return u.curEC.GlobalOption(name)
	}
	return u.curEC.PackageOption(pkg, name)
}

func (u *UnitSession) State(pkg, name string) OptionState {
	cfgPkg := normalizeScopePkg(pkg)
	inhVal, hasInh, inhProv := u.inheritedValue(cfgPkg, name)
	_, origExp, origCleared := leafKeyState(u.origLeaf, cfgPkg, name)
	_, leafExp, leafCleared := leafKeyState(u.draftLeaf, cfgPkg, name)
	res, ok := u.Resolved(pkg, name)
	prov := ProvenanceDefault
	explicit := false
	if ok {
		if res.Provenance != "" {
			prov = res.Provenance
		}
		explicit = res.Explicit
	}
	derivedOwner := ""
	if cfgPkg != "" && !explicit {
		derivedOwner = u.derivedOwners[cfgPkg][name]
	}
	conflict := ""
	if cfgPkg == "" && name == api.ToolchainOptionName {
		conflict = u.ChipConflict()
	}
	return OptionState{
		Value:               u.Get(pkg, name),
		Baseline:            u.Orig(pkg, name),
		Default:             u.Default(pkg, name),
		Inherited:           inhVal,
		HasInherited:        hasInh,
		InheritedProvenance: inhProv,
		Provenance:          prov,
		Explicit:            explicit,
		BaselineExplicit:    origExp || origCleared,
		LeafExplicit:        leafExp,
		LeafCleared:         leafCleared,
		Modified:            u.IsModified(pkg, name),
		DerivedOwner:        derivedOwner,
		Conflict:            conflict,
	}
}

func (u *UnitSession) Get(pkg, name string) any {
	return u.valueFrom(u.curEC, pkg, name)
}

func (u *UnitSession) Orig(pkg, name string) any {
	return u.valueFrom(u.origEC, pkg, name)
}

func (u *UnitSession) valueFrom(ec *EffectiveConfig, pkg, name string) any {
	if isGlobalScope(pkg) {
		if res, ok := ec.GlobalOption(name); ok && res.Value != nil && res.Value != "" {
			return res.Value
		}
		return u.displayFallbackFor(ec, name)
	}
	if res, ok := ec.PackageOption(pkg, name); ok {
		return res.Value
	}
	return nil
}

func (u *UnitSession) Default(pkg, name string) any {
	if def := u.DeclaredDefault(pkg, name); def != nil && def != "" {
		return def
	}
	if isGlobalScope(pkg) {
		if def := u.DisplayFallback(name); def != nil {
			return def
		}
	}
	return u.DeclaredDefault(pkg, name)
}

func (u *UnitSession) DeclaredDefault(pkg, name string) any {
	if !isGlobalScope(pkg) {
		if derivedPkg := u.derived[pkg]; derivedPkg != nil {
			if dv, ok := derivedPkg[name]; ok && dv != nil {
				return dv
			}
		}
		if opt, ok := u.Options[pkg][name]; ok && opt != nil {
			return opt.Default()
		}
		return nil
	}
	ec := u.curEC
	if ec.ChipConflict() != "" && isChipGlobal(name) {
		return ""
	}
	if profile := ec.ActiveChipProfile(); profile.Name != "" {
		switch name {
		case api.ToolchainOptionName:
			if profile.PreferredToolchain != "" {
				return profile.PreferredToolchain
			}
		case api.TargetOSOptionName, api.TargetTripleOptionName:
			tcName, _ := u.Get("", api.ToolchainOptionName).(string)
			if u.ChipTargetsApply(profile, tcName) {
				if name == api.TargetOSOptionName && profile.TargetOS != "" {
					return profile.TargetOS
				}
				if name == api.TargetTripleOptionName && profile.TargetTriple != "" {
					return profile.TargetTriple
				}
			}
		}
	}
	if name == api.ToolchainOptionName && u.activeChip.Known {
		return "host"
	}
	if opt, ok := u.GlobalOptions[name]; ok && opt != nil {
		return opt.Default()
	}
	return nil
}

func (u *UnitSession) ChipTargetsApply(profile api.ChipProfile, toolchainName string) bool {
	return ChipTargetsApply(profile, toolchainName, func(name string) string {
		if u.DisplayDefaults == nil {
			return ""
		}
		triple, _ := u.DisplayDefaults(name)[api.TargetTripleOptionName].(string)
		return triple
	})
}

func (u *UnitSession) DisplayFallback(name string) any {
	return u.displayFallbackFor(u.curEC, name)
}

func (u *UnitSession) displayFallbackFor(ec *EffectiveConfig, name string) any {
	if ec != nil && ec.ChipConflict() != "" {
		return nil
	}
	tcName := ""
	if ec != nil {
		tcName = ec.Toolchain
	}
	if ec != nil && (name == api.TargetOSOptionName || name == api.TargetTripleOptionName) {
		if profile := ec.ActiveChipProfile(); profile.Name != "" && u.ChipTargetsApply(profile, tcName) {
			if name == api.TargetOSOptionName && profile.TargetOS != "" {
				return profile.TargetOS
			}
			if name == api.TargetTripleOptionName && profile.TargetTriple != "" {
				return profile.TargetTriple
			}
		}
	}
	if u.DisplayDefaults == nil {
		return nil
	}
	if tcName == "" {
		tcName = "host"
	}
	defaults := u.DisplayDefaults(tcName)
	if defaults == nil {
		return nil
	}
	return defaults[name]
}

func (u *UnitSession) Set(pkg, name string, val any) {
	cfgPkg := normalizeScopePkg(pkg)
	u.draftLeaf.SetOption(cfgPkg, name, val)
	u.reeval()
}

func (u *UnitSession) Revert(pkg, name string) {
	cfgPkg := normalizeScopePkg(pkg)
	u.draftLeaf.UnsetUnitOption("", cfgPkg, name, false)
	u.reeval()
}

func (u *UnitSession) Clear(pkg, name string) {
	cfgPkg := normalizeScopePkg(pkg)
	_, hasInh, _ := u.inheritedValue(cfgPkg, name)
	u.draftLeaf.UnsetUnitOption("", cfgPkg, name, hasInh)
	u.reeval()
}

func (u *UnitSession) Reset(pkg, name string) {
	cfgPkg := normalizeScopePkg(pkg)
	origVal, origExp, origCleared := leafKeyState(u.origLeaf, cfgPkg, name)
	switch {
	case origExp:
		u.draftLeaf.SetOption(cfgPkg, name, origVal)
	case origCleared:
		u.draftLeaf.UnsetUnitOption("", cfgPkg, name, true)
	default:
		u.draftLeaf.UnsetUnitOption("", cfgPkg, name, false)
	}
	u.reeval()
}

func (u *UnitSession) CurrentChipProfile() (api.ChipProfile, bool) {
	profile := u.curEC.ActiveChipProfile()
	if profile.Name == "" || u.curEC.ChipConflict() != "" {
		return api.ChipProfile{}, false
	}
	return profile, true
}

func (u *UnitSession) ActiveChipName() string {
	profile, ok := u.CurrentChipProfile()
	if !ok {
		return ""
	}
	return profile.Name
}

func (u *UnitSession) ChipConflict() string {
	return u.curEC.ChipConflict()
}

// ApplyChipProfile re-derives the chip-owned globals (toolchain, target OS and
// triple) unless the user set them explicitly.
func (u *UnitSession) ApplyChipProfile(chip string) {
	derived := u.DerivedGlobalsMap()
	profile, ok := u.ChipProfiles[chip]
	if !ok {
		for _, name := range []string{api.ToolchainOptionName, api.TargetOSOptionName, api.TargetTripleOptionName} {
			if derived[name] {
				u.Revert("", name)
			}
		}
		return
	}
	if derived[api.ToolchainOptionName] {
		if profile.PreferredToolchain != "" {
			u.Set("", api.ToolchainOptionName, profile.PreferredToolchain)
		} else {
			u.Revert("", api.ToolchainOptionName)
		}
	}
	for _, name := range []string{api.TargetOSOptionName, api.TargetTripleOptionName} {
		if derived[name] {
			u.Revert("", name)
		}
	}
}

func (u *UnitSession) Visible(pkg string, opt *api.Option) bool {
	if opt == nil {
		return false
	}
	if opt.ShowIf() == nil {
		return true
	}
	if isGlobalScope(pkg) {
		vals := make(map[string]any, len(u.GlobalOptions))
		for name := range u.GlobalOptions {
			if v := u.Get("", name); v != nil {
				vals[name] = v
			}
		}
		visible, err := api.BindEvalShowIf(GlobalScope, opt, vals, u.GlobalOptions)
		return err != nil || visible
	}
	opts := u.Options[pkg]
	vals := make(map[string]any, len(opts))
	for name := range opts {
		if v := u.Get(pkg, name); v != nil {
			vals[name] = v
		}
	}
	visible, err := api.BindEvalShowIf(pkg, opt, vals, opts)
	return err != nil || visible
}

func (u *UnitSession) IsExplicit(pkg, name string) bool {
	if !isGlobalScope(pkg) {
		if opt := u.Options[pkg][name]; opt != nil && opt.IsGlobal() {
			return false
		}
	}
	res, ok := u.Resolved(pkg, name)
	return ok && res.Explicit
}

func (u *UnitSession) IsLeafExplicit(pkg, name string) bool {
	_, exp, _ := leafKeyState(u.draftLeaf, normalizeScopePkg(pkg), name)
	return exp
}

func (u *UnitSession) IsDerivedGlobal(name string) bool {
	return isChipGlobal(name) && !u.IsExplicit("", name)
}

func (u *UnitSession) DerivedGlobalsMap() map[string]bool {
	out := make(map[string]bool, 3)
	for _, name := range []string{api.ToolchainOptionName, api.TargetOSOptionName, api.TargetTripleOptionName} {
		if !u.IsExplicit("", name) {
			out[name] = true
		}
	}
	return out
}

func (u *UnitSession) HasDerivedDefault(pkg, name string) bool {
	if isGlobalScope(pkg) || u.IsExplicit(pkg, name) {
		return false
	}
	derivedPkg := u.derived[pkg]
	if derivedPkg == nil {
		return false
	}
	dv, ok := derivedPkg[name]
	return ok && dv != nil
}

func (u *UnitSession) DerivedOwner(pkg, name string) string {
	if isGlobalScope(pkg) || u.IsExplicit(pkg, name) {
		return ""
	}
	if u.derivedOwners == nil || u.derivedOwners[pkg] == nil {
		return ""
	}
	return u.derivedOwners[pkg][name]
}

func (u *UnitSession) IsModified(pkg, name string) bool {
	cfgPkg := normalizeScopePkg(pkg)
	origVal, origExp, origCleared := leafKeyState(u.origLeaf, cfgPkg, name)
	curVal, curExp, curCleared := leafKeyState(u.draftLeaf, cfgPkg, name)
	if curExp != origExp || curCleared != origCleared {
		return true
	}
	if curExp {
		return !SameValue(curVal, origVal)
	}
	return false
}

func (u *UnitSession) allLeafGlobalKeys() []string {
	keys := make(map[string]bool, len(u.GlobalOptions))
	for name := range u.GlobalOptions {
		keys[name] = true
	}
	addFrom := func(cfg *ConfigFile) {
		if cfg == nil || cfg.Global == nil {
			return
		}
		if cfg.Global.Toolchain != "" || cfg.Global.ClearedFields["toolchain"] {
			keys[api.ToolchainOptionName] = true
		}
		for name := range cfg.Global.Options {
			keys[name] = true
		}
	}
	addFrom(u.origLeaf)
	addFrom(u.draftLeaf)
	return slices.Sorted(maps.Keys(keys))
}

func (u *UnitSession) allLeafPackages() []string {
	pkgs := make(map[string]bool, len(u.Options))
	for pkg := range u.Options {
		pkgs[pkg] = true
	}
	if u.origLeaf != nil {
		for pkg := range u.origLeaf.Entries {
			pkgs[pkg] = true
		}
	}
	if u.draftLeaf != nil {
		for pkg := range u.draftLeaf.Entries {
			pkgs[pkg] = true
		}
	}
	return slices.Sorted(maps.Keys(pkgs))
}

func (u *UnitSession) allLeafPkgKeys(pkg string) []string {
	keys := make(map[string]bool)
	for name, opt := range u.Options[pkg] {
		if opt != nil && !opt.IsGlobal() {
			keys[name] = true
		}
	}
	if u.origLeaf != nil && u.origLeaf.Entries[pkg] != nil {
		for name := range u.origLeaf.Entries[pkg].Options {
			keys[name] = true
		}
	}
	if u.draftLeaf != nil && u.draftLeaf.Entries[pkg] != nil {
		for name := range u.draftLeaf.Entries[pkg].Options {
			keys[name] = true
		}
	}
	return slices.Sorted(maps.Keys(keys))
}

func (u *UnitSession) Diff() []OptionDiff {
	var diffs []OptionDiff
	unitName := ""
	if u.parent != nil && u.parent.multiUnit {
		unitName = u.name
	}
	for _, name := range u.allLeafGlobalKeys() {
		if !u.IsModified("", name) {
			continue
		}
		oldRes, _ := u.origEC.GlobalOption(name)
		newRes, _ := u.curEC.GlobalOption(name)
		_, oldLeafExp, _ := leafKeyState(u.origLeaf, "", name)
		_, newLeafExp, _ := leafKeyState(u.draftLeaf, "", name)
		diffs = append(diffs, OptionDiff{
			Unit:          unitName,
			Package:       "",
			Option:        name,
			Old:           u.Orig("", name),
			New:           u.Get("", name),
			OldExplicit:   oldLeafExp,
			NewExplicit:   newLeafExp,
			OldProvenance: oldRes.Provenance,
			NewProvenance: newRes.Provenance,
		})
	}
	for _, pkg := range u.allLeafPackages() {
		for _, name := range u.allLeafPkgKeys(pkg) {
			if !u.IsModified(pkg, name) {
				continue
			}
			oldRes, _ := u.origEC.PackageOption(pkg, name)
			newRes, _ := u.curEC.PackageOption(pkg, name)
			_, oldLeafExp, _ := leafKeyState(u.origLeaf, pkg, name)
			_, newLeafExp, _ := leafKeyState(u.draftLeaf, pkg, name)
			diffs = append(diffs, OptionDiff{
				Unit:          unitName,
				Package:       pkg,
				Option:        name,
				Old:           u.Orig(pkg, name),
				New:           u.Get(pkg, name),
				OldExplicit:   oldLeafExp,
				NewExplicit:   newLeafExp,
				OldProvenance: oldRes.Provenance,
				NewProvenance: newRes.Provenance,
				DerivedOwner:  u.derivedOwners[pkg][name],
			})
		}
	}
	return diffs
}

func (u *UnitSession) PkgHasModified(pkgName string) bool {
	if isGlobalScope(pkgName) {
		for _, name := range u.allLeafGlobalKeys() {
			if u.IsModified("", name) {
				return true
			}
		}
		return false
	}
	for _, name := range u.allLeafPkgKeys(pkgName) {
		if u.IsModified(pkgName, name) {
			return true
		}
	}
	if preset, ok := u.PresetValues[pkgName]; ok && preset != u.baselinePreset(pkgName) {
		return true
	}
	return u.MenuconfigRan[pkgName] || u.KConfigModified(pkgName)
}

func (u *UnitSession) PkgModifiedCount(pkgName string) int {
	n := 0
	if isGlobalScope(pkgName) {
		for _, name := range u.allLeafGlobalKeys() {
			if u.IsModified("", name) {
				n++
			}
		}
		return n
	}
	for _, name := range u.allLeafPkgKeys(pkgName) {
		if u.IsModified(pkgName, name) {
			n++
		}
	}
	return n
}

func (u *UnitSession) HasChanges() bool {
	if u.forceChanged || len(u.Diff()) > 0 || u.ModifiedPresetCount() > 0 {
		return true
	}
	for _, ran := range u.MenuconfigRan {
		if ran {
			return true
		}
	}
	for pkg := range u.KConfigText {
		if u.KConfigModified(pkg) {
			return true
		}
	}
	return false
}

func (u *UnitSession) SetHasChanges(v bool) {
	u.forceChanged = v
}

func (u *UnitSession) ModifiedCount() int {
	n := len(u.Diff()) + u.ModifiedPresetCount()
	kcSeen := make(map[string]bool)
	for pkg, ran := range u.MenuconfigRan {
		if ran {
			kcSeen[pkg] = true
		}
	}
	for pkg := range u.KConfigText {
		if u.KConfigModified(pkg) {
			kcSeen[pkg] = true
		}
	}
	n += len(kcSeen)
	return n
}

func (u *UnitSession) baselinePreset(pkg string) string {
	if v, ok := u.initialPresets[pkg]; ok && v != "" {
		return v
	}
	if entries := u.KConfigs[pkg]; len(entries) > 0 {
		return entries[0].SelectedPreset()
	}
	return ""
}

func (u *UnitSession) CurrentPreset(pkg string) string {
	if v, ok := u.PresetValues[pkg]; ok {
		return v
	}
	return u.baselinePreset(pkg)
}

func (u *UnitSession) SelectPreset(pkg, name string) {
	if u.PresetValues == nil {
		u.PresetValues = make(map[string]string)
	}
	if name == u.baselinePreset(pkg) {
		delete(u.PresetValues, pkg)
	} else {
		u.PresetValues[pkg] = name
	}
	delete(u.KConfigText, pkg)
}

func (u *UnitSession) ModifiedPresetCount() int {
	n := 0
	for pkg, preset := range u.PresetValues {
		if preset != u.baselinePreset(pkg) {
			n++
		}
	}
	return n
}

func (u *UnitSession) KConfigTextFor(pkg string) string {
	if text, ok := u.KConfigText[pkg]; ok {
		return text
	}
	return u.initialKConfigText[pkg]
}

func (u *UnitSession) SetKConfigText(pkg, text string) {
	if u.KConfigText == nil {
		u.KConfigText = make(map[string]string)
	}
	u.KConfigText[pkg] = text
}

func (u *UnitSession) KConfigModified(pkg string) bool {
	text, ok := u.KConfigText[pkg]
	if !ok {
		return false
	}
	return text != u.initialKConfigText[pkg]
}

func (u *UnitSession) MarkMenuconfigRan(pkg string) {
	if u.MenuconfigRan == nil {
		u.MenuconfigRan = make(map[string]bool)
	}
	u.MenuconfigRan[pkg] = true
}

func (u *UnitSession) SelectedToolchain() string {
	if u.ChipConflict() != "" {
		return ""
	}
	if v, ok := u.Get("", api.ToolchainOptionName).(string); ok && v != "" {
		return v
	}
	return "host"
}

func (u *UnitSession) SparseValues() map[string]map[string]any {
	out := make(map[string]map[string]any)
	if u.draftLeaf == nil {
		return out
	}
	for pkgName, entry := range u.draftLeaf.Entries {
		if entry == nil || len(entry.Options) == 0 {
			continue
		}
		for name, val := range entry.Options {
			if val == nil {
				continue
			}
			if out[pkgName] == nil {
				out[pkgName] = make(map[string]any)
			}
			out[pkgName][name] = val
		}
	}
	return out
}

func (u *UnitSession) SparseGlobalValues() map[string]any {
	out := make(map[string]any)
	if u.draftLeaf == nil || u.draftLeaf.Global == nil {
		return out
	}
	if u.draftLeaf.Global.Toolchain != "" {
		out[api.ToolchainOptionName] = u.draftLeaf.Global.Toolchain
	}
	for name, val := range u.draftLeaf.Global.Options {
		if val == nil {
			continue
		}
		out[name] = val
	}
	return out
}

func (u *UnitSession) MergedDraftConfig() *ConfigFile {
	merged, _ := foldEvalTiers(u.tiersFor(u.draftLeaf), nil)
	if u.parent != nil {
		merged.Description = u.parent.desc
	}
	for pkg, preset := range u.PresetValues {
		entry := GetEntry(merged, pkg)
		entry.SelectedPreset = preset
		if !u.MenuconfigRan[pkg] {
			entry.KConfig = ""
		}
		SetEntry(merged, pkg, entry)
	}
	for pkg, text := range u.KConfigText {
		entry := GetEntry(merged, pkg)
		entry.KConfig = text
		SetEntry(merged, pkg, entry)
	}
	PruneEmptyEntries(merged)
	return merged
}

func (u *UnitSession) ApplyDerivedOptions(derived map[string]map[string]any) {
	u.ApplyDerived(derived, nil)
}

func (u *UnitSession) setDerivedState(derived map[string]map[string]any, owners map[string]map[string]string, replaceOwners bool) {
	u.derived = cloneNestedAny(derived)
	if owners != nil {
		u.derivedOwners = cloneNestedString(owners)
	} else if replaceOwners {
		u.derivedOwners = make(map[string]map[string]string)
	}
}

func (u *UnitSession) ApplyDerived(derived map[string]map[string]any, owners map[string]map[string]string) {
	if u == nil {
		return
	}
	u.setDerivedState(derived, owners, false)
	u.reeval()
}

func (u *UnitSession) ApplyPreview(p Preview) {
	if u == nil {
		return
	}
	u.preview = p
	u.setDerivedState(p.DerivedOptions, p.DerivedOwners, true)
	u.activeChip = p.ActiveChip
	u.reeval()
}

func (u *UnitSession) RefreshPreview() (Preview, bool) {
	if u == nil || u.previewFn == nil {
		return Preview{}, false
	}
	prev, ok := u.previewFn(u.MergedDraftConfig())
	if !ok {
		return Preview{}, false
	}
	u.ApplyPreview(prev)
	return prev, true
}

func (u *UnitSession) RefreshDisplayDefaults() {
	if u == nil {
		return
	}
	u.origEC = u.evalConfig(u.origLeaf, u.origDerived, u.origDerivedOwn, u.origActiveChip)
	u.curEC = u.evalConfig(u.draftLeaf, u.derived, u.derivedOwners, u.activeChip)
}

func isChipGlobal(name string) bool {
	return name == api.ToolchainOptionName ||
		name == api.TargetOSOptionName ||
		name == api.TargetTripleOptionName
}

func SameValue(a, b any) bool {
	if a == b {
		return true
	}
	if af, ok := toFloat(a); ok {
		if bf, ok2 := toFloat(b); ok2 {
			return af == bf
		}
	}
	return false
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case float32:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}
