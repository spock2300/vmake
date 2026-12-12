package config

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
)

const GlobalScope = "__global__"

// ClearPolicy decides what clearing an option writes: an explicit null mask that
// keeps an inherited value cleared, or a plain removal that lets it resurface.
type ClearPolicy uint8

const (
	ClearMasksInherited ClearPolicy = iota
	ClearDeletes
)

// ScopeInput is the leaf-side projection an evaluator receives: the scope name,
// the draft leaf, its inherited tiers, and the session state that participates
// in evaluation.
type ScopeInput struct {
	Name             string
	Leaf             *ConfigFile
	Inherited        []ConfigTier
	Derived          map[string]map[string]any
	DerivedOwners    map[string]map[string]string
	ActiveChip       ActiveChipState
	Options          map[string]map[string]*api.Option
	GlobalOptions    map[string]*api.Option
	ChipProfiles     map[string]api.ChipProfile
	DisplayDefaults  func(toolchain string) map[string]any
	CurrentToolchain string
}

// EvalFunc turns a draft leaf into its effective configuration. The built-in
// evaluation is the default adapter; a host may inject its own.
type EvalFunc func(leaf *ConfigFile, scope ScopeInput) (*EffectiveConfig, error)

type OptionDiff struct {
	Unit          string
	Package       string
	Option        string
	Old           any
	New           any
	OldExplicit   bool
	NewExplicit   bool
	OldCleared    bool
	NewCleared    bool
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
	ValidateEdit     func(string, string, any) error
	PublicDiagnostic func(string) string
	Check            DraftChecker
	Dependencies     func() *DependencyIndex
	MultiUnit        bool
	Resolved         *ResolvedProjectConfig
	BaseLeaf         *ConfigFile
	Description      string
	Options          map[string]map[string]*api.Option
	GlobalOptions    map[string]*api.Option
	ChipProfiles     map[string]api.ChipProfile
	KConfigs         map[string][]*api.KConfigEntry
	DisplayDefaults  func(toolchain string) map[string]any
	Eval             EvalFunc
	Clear            ClearPolicy
	Scopes           []WorkbenchScope
}

type ConfigSession struct {
	validateEdit     func(string, string, any) error
	publicDiagnostic func(string) string
	check            DraftChecker
	revision         *byte
	undo             *guidedEdit
	dependencies     func() *DependencyIndex
	multiUnit        bool
	resolved         *ResolvedProjectConfig
	baseLeaf         *ConfigFile
	desc             string
	origDesc         string
	options          map[string]map[string]*api.Option
	globalOptions    map[string]*api.Option
	chipProfiles     map[string]api.ChipProfile
	kconfigs         map[string][]*api.KConfigEntry
	displayDefaults  func(toolchain string) map[string]any
	evalFn           EvalFunc
	clearPolicy      ClearPolicy

	scopes    []*ScopeSession
	scopeMap  map[string]*ScopeSession
	activeIdx int
}

type ScopeSession struct {
	parent          *ConfigSession
	Options         map[string]map[string]*api.Option
	GlobalOptions   map[string]*api.Option
	ChipProfiles    map[string]api.ChipProfile
	KConfigs        map[string][]*api.KConfigEntry
	DisplayDefaults func(toolchain string) map[string]any

	name           string
	disabledReason string
	install        bool
	roots          []string
	extends        string
	consumers      []string
	focusActive    bool
	preview        Preview
	previewFn      func(cfg *ConfigFile) (Preview, bool)
	previewFailure error

	inheritedTiers []ConfigTier
	inheritedCfg   *ConfigFile
	inheritedProv  tierSourceMap

	origLeaf         *ConfigFile
	draftLeaf        *ConfigFile
	origPreview      Preview
	previewEC        *EffectiveConfig
	origEC           *EffectiveConfig
	curEC            *EffectiveConfig
	derived          map[string]map[string]any
	derivedOwners    map[string]map[string]string
	activeChip       ActiveChipState
	clearPolicy      ClearPolicy
	lastPreviewInput *ConfigFile
	lastEvalKey      string
	currentTC        string

	initialPresets     map[string]string
	initialKConfigText map[string]string
	kconfigDraft       map[string]kconfigValue
	changes            []Change
	captureErrors      map[string]error
}

// SessionInput projects the workbench onto the constructor input: preview
// derived values win over the stored ones.
func (wb *Workbench) SessionInput() SessionInput {
	if wb == nil {
		return SessionInput{}
	}
	scopes := make([]WorkbenchScope, 0, max(1, len(wb.Scopes)))
	for _, sc := range wb.Scopes {
		if sc.InitialPreview.DerivedOptions != nil {
			sc.DerivedOptions = sc.InitialPreview.DerivedOptions
		}
		if sc.InitialPreview.DerivedOwners != nil {
			sc.DerivedOwners = sc.InitialPreview.DerivedOwners
		}
		scopes = append(scopes, sc)
	}
	baseLeaf := wb.LeafConfig
	if baseLeaf == nil && wb.Resolved != nil {
		baseLeaf = wb.Resolved.Leaf
	}
	return SessionInput{
		ValidateEdit: wb.ValidateEdit, PublicDiagnostic: wb.PublicDiagnostic,
		Check:           wb.Check,
		Dependencies:    wb.Dependencies,
		MultiUnit:       wb.MultiUnit,
		Resolved:        wb.Resolved,
		BaseLeaf:        baseLeaf,
		Description:     wb.Description,
		Options:         wb.Options,
		GlobalOptions:   wb.GlobalOptions,
		ChipProfiles:    wb.ChipProfiles,
		KConfigs:        wb.KConfigs,
		DisplayDefaults: wb.DisplayDefaults,
		Eval:            wb.Eval,
		Scopes:          scopes,
	}
}

func NewSession(in SessionInput) *ConfigSession {
	if in.Eval == nil {
		in.Eval = func(leaf *ConfigFile, scope ScopeInput) (*EffectiveConfig, error) {
			return scope.Evaluate(leaf, EvalInput{})
		}
	}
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
		validateEdit: in.ValidateEdit, publicDiagnostic: in.PublicDiagnostic,
		check:           in.Check,
		revision:        new(byte),
		dependencies:    in.Dependencies,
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
		evalFn:          in.Eval,
		clearPolicy:     in.Clear,
		scopeMap:        make(map[string]*ScopeSession, max(1, len(in.Scopes))),
	}

	scopeInputs := in.Scopes
	if len(scopeInputs) == 0 && !in.MultiUnit {
		scopeInputs = []WorkbenchScope{{
			Name:       DefaultUnitName,
			Install:    true,
			LeafConfig: baseLeaf,
		}}
	}
	for _, scIn := range scopeInputs {
		if in.MultiUnit && (scIn.Name == "" || scIn.Name == DefaultUnitName) {
			continue
		}
		u := s.newScopeSession(scIn)
		s.scopes = append(s.scopes, u)
		s.scopeMap[u.name] = u
	}
	return s
}

func (s *ConfigSession) newScopeSession(in WorkbenchScope) *ScopeSession {
	name := in.Name
	if name == "" {
		name = DefaultUnitName
	}
	clearPolicy := s.clearPolicy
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

	u := &ScopeSession{
		parent:             s,
		Options:            s.options,
		GlobalOptions:      s.globalOptions,
		ChipProfiles:       s.chipProfiles,
		KConfigs:           s.kconfigs,
		DisplayDefaults:    s.displayDefaults,
		name:               name,
		disabledReason:     in.DisabledReason,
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
		draftLeaf:          leaf,
		derived:            cloneNestedAny(in.DerivedOptions),
		derivedOwners:      cloneNestedString(in.DerivedOwners),
		activeChip:         in.InitialPreview.ActiveChip,
		clearPolicy:        clearPolicy,
		currentTC:          in.CurrentToolchain,
		initialPresets:     initPresets,
		initialKConfigText: initKCText,
		kconfigDraft:       make(map[string]kconfigValue),
		captureErrors:      make(map[string]error),
	}
	u.expandDraftMasks()
	u.origLeaf = leaf.Clone()
	u.reeval()
	u.origEC = u.curEC
	u.origPreview = u.preview
	u.previewEC = u.curEC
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
func (s *ConfigSession) Scopes() []*ScopeSession          { return s.scopes }
func (s *ConfigSession) ActiveIndex() int                 { return s.activeIdx }
func (s *ConfigSession) Description() string              { return s.desc }
func (s *ConfigSession) OrigDescription() string          { return s.origDesc }

func (u *ScopeSession) DisabledReason() string {
	if u == nil {
		return "no configuration scopes"
	}
	return u.disabledReason
}

func (s *ConfigSession) CanEdit() bool {
	return slices.ContainsFunc(s.scopes, func(u *ScopeSession) bool { return u.DisabledReason() == "" })
}

func (s *ConfigSession) SetDescription(desc string) {
	if s == nil || !s.CanEdit() {
		return
	}
	if s.desc != desc {
		s.revision = new(byte)
	}
	s.desc = desc
}

func (s *ConfigSession) Scope(unit string) *ScopeSession {
	if s == nil {
		return nil
	}
	if unit == "" && !s.multiUnit && len(s.scopes) > 0 {
		return s.scopes[0]
	}
	return s.scopeMap[unit]
}

func (s *ConfigSession) Active() *ScopeSession {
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
		delete(cfg.ClearedFields, "entries")
		SetEntry(cfg, pkg, entry)
		return
	}
	ensureUnitEntries(cfg, unitName)[pkg] = entry
	delete(cfg.Units[unitName].ClearedFields, "entries")
}

func (u *ScopeSession) Name() string        { return u.name }
func (u *ScopeSession) Install() bool       { return u.install }
func (u *ScopeSession) Roots() []string     { return u.roots }
func (u *ScopeSession) Extends() string     { return u.extends }
func (u *ScopeSession) Consumers() []string { return u.consumers }
func (u *ScopeSession) FocusActive() bool   { return u.focusActive }
func (u *ScopeSession) Preview() Preview    { return u.preview }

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

func (u *ScopeSession) inheritedValue(cfgPkg, name string) (any, bool, Provenance) {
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

func leafTiers(inherited []ConfigTier, leafCfg *ConfigFile) []ConfigTier {
	tiers := make([]ConfigTier, 0, len(inherited)+1)
	tiers = append(tiers, inherited...)
	if leafCfg != nil {
		tiers = append(tiers, ConfigTier{Source: ProvenanceUnit, Config: leafCfg})
	}
	return tiers
}

func (s ScopeInput) Evaluate(leaf *ConfigFile, in EvalInput) (*EffectiveConfig, error) {
	in.Tiers = leafTiers(s.Inherited, leaf)
	in.GlobalOptions, in.ChipProfiles = s.GlobalOptions, s.ChipProfiles
	in.DerivedOptions, in.DerivedOwners = s.Derived, s.DerivedOwners
	if in.Packages == nil {
		in.Packages = make(map[string]PackageSchema, len(s.Options))
		for name, opts := range s.Options {
			in.Packages[name] = PackageSchema{Name: name, Options: opts}
		}
	}
	if s.ActiveChip.Known {
		in.ActiveChip = &s.ActiveChip
		if s.ActiveChip.Conflict == "" && in.DefaultToolchain == "" {
			in.DefaultToolchain = "host"
		}
	} else {
		folded, _ := foldEvalTiers(in.Tiers, nil)
		profile := s.ChipProfiles[s.chipForConfig(folded)]
		if profile.PreferredToolchain == "" && s.CurrentToolchain != "" {
			in.DefaultToolchain = s.CurrentToolchain
		}
		if in.DefaultToolchain == "" {
			if opt := s.GlobalOptions[api.ToolchainOptionName]; opt != nil {
				in.DefaultToolchain, _ = opt.Default().(string)
			}
		}
	}
	if in.LookupToolchain == nil && s.DisplayDefaults != nil {
		in.LookupToolchain = func(tcName string) ToolchainInfo {
			if tcName == "" {
				tcName = "host"
			}
			m := s.DisplayDefaults(tcName)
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
	return NewConfigEngine().Eval(in)
}

func (u *ScopeSession) reeval() {
	key := u.evalDigest()
	if u.curEC != nil && key == u.lastEvalKey {
		return
	}
	if u.curEC != nil {
		u.refreshChanges()
	}
	u.lastEvalKey = key
	ec, err := u.parent.evalFn(u.draftLeaf, ScopeInput{
		Name: u.name, Leaf: u.draftLeaf, Inherited: u.inheritedTiers,
		Derived: u.derived, DerivedOwners: u.derivedOwners, ActiveChip: u.activeChip,
		Options: u.Options, GlobalOptions: u.GlobalOptions, ChipProfiles: u.ChipProfiles,
		DisplayDefaults: u.DisplayDefaults, CurrentToolchain: u.currentTC,
	})
	if ec == nil {
		ec = &EffectiveConfig{}
	}
	ec.RecordEvalError(err)
	u.curEC = ec
}

// evalDigest identifies the inputs of one evaluation, so a mutation that leaves
// the draft leaf, derived values and active chip unchanged does not re-run it.
func (u *ScopeSession) evalDigest() string {
	h := sha256.New()
	leaf, _ := json.Marshal(u.draftLeaf)
	h.Write(leaf)
	derived, _ := json.Marshal(u.derived)
	h.Write(derived)
	owners, _ := json.Marshal(u.derivedOwners)
	h.Write(owners)
	fmt.Fprintf(h, "%+v", u.activeChip)
	return string(h.Sum(nil))
}

func (u ScopeInput) chipForConfig(cfg *ConfigFile) string {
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

func (u *ScopeSession) Baseline() *EffectiveConfig { return u.origEC }

func (u *ScopeSession) Value(ref Ref) ResolvedOption {
	if u == nil {
		return ResolvedOption{}
	}
	return u.curEC.Value(ref)
}

func (u *ScopeSession) Resolved(pkg, name string) (ResolvedOption, bool) {
	res := u.Value(Ref{Pkg: normalizeScopePkg(pkg), Option: name})
	if res.Value == nil && res.Provenance == "" {
		return res, false
	}
	return res, true
}

func (u *ScopeSession) State(pkg, name string) OptionState {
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

func (u *ScopeSession) Get(pkg, name string) any {
	return u.valueFrom(u.curEC, pkg, name)
}

func (u *ScopeSession) Orig(pkg, name string) any {
	return u.valueFrom(u.origEC, pkg, name)
}

func (u *ScopeSession) valueFrom(ec *EffectiveConfig, pkg, name string) any {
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

func (u *ScopeSession) Default(pkg, name string) any {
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

func (u *ScopeSession) DeclaredDefault(pkg, name string) any {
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

func (u *ScopeSession) ChipTargetsApply(profile api.ChipProfile, toolchainName string) bool {
	return ChipTargetsApply(profile, toolchainName, func(name string) string {
		if u.DisplayDefaults == nil {
			return ""
		}
		triple, _ := u.DisplayDefaults(name)[api.TargetTripleOptionName].(string)
		return triple
	})
}

func (u *ScopeSession) DisplayFallback(name string) any {
	return u.displayFallbackFor(u.curEC, name)
}

func (u *ScopeSession) displayFallbackFor(ec *EffectiveConfig, name string) any {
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

func (u *ScopeSession) Set(pkg, name string, val any) {
	if u.DisabledReason() != "" {
		return
	}
	cfgPkg := normalizeScopePkg(pkg)
	u.invalidateUndo(cfgPkg, name)
	u.draftLeaf.SetOption(cfgPkg, name, val)
	u.reeval()
}

func (u *ScopeSession) Revert(pkg, name string) {
	u.Clear(pkg, name)
}

func (u *ScopeSession) Clear(pkg, name string) {
	if u.DisabledReason() != "" {
		return
	}
	u.invalidateUndo(normalizeScopePkg(pkg), name)
	u.unsetKey(normalizeScopePkg(pkg), name)
	u.reeval()
}

// unsetKey is the single rule for removing a local edit, shared by `--unset`
// (Clear) and the TUI revert: a value an inherited or global layer would
// supply is cleared with an explicit null mask, unless the session asked for
// plain deletion.
func (u *ScopeSession) unsetKey(cfgPkg, name string) {
	_, hasInh, _ := u.inheritedValue(cfgPkg, name)
	mask := hasInh && u.clearPolicy != ClearDeletes
	u.draftLeaf.UnsetUnitOption("", cfgPkg, name, mask)
}

func (u *ScopeSession) Reset(pkg, name string) {
	if u.DisabledReason() != "" {
		return
	}
	cfgPkg := normalizeScopePkg(pkg)
	if !u.IsModified(pkg, name) {
		return
	}
	u.invalidateUndo(cfgPkg, name)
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

func (u *ScopeSession) CurrentChipProfile() (api.ChipProfile, bool) {
	profile := u.curEC.ActiveChipProfile()
	if profile.Name == "" || u.curEC.ChipConflict() != "" {
		return api.ChipProfile{}, false
	}
	return profile, true
}

func (u *ScopeSession) ActiveChipName() string {
	profile, ok := u.CurrentChipProfile()
	if !ok {
		return ""
	}
	return profile.Name
}

func (u *ScopeSession) Diagnostics() []Diagnostic {
	out := u.curEC.Diagnostics()
	for _, d := range u.preview.Diagnostics {
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

func (u *ScopeSession) ChipConflict() string {
	return u.curEC.ChipConflict()
}

// ApplyChipProfile re-derives the chip-owned globals (toolchain, target OS and
// triple) unless the user set them explicitly.
func (u *ScopeSession) ApplyChipProfile(chip string) {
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

func (u *ScopeSession) Visible(pkg string, opt *api.Option) bool {
	visible, err := u.visibility(pkg, opt)
	return err != nil || visible
}
func (u *ScopeSession) visibility(pkg string, opt *api.Option) (bool, error) {
	if opt == nil {
		return false, nil
	}
	if opt.ShowIf() == nil {
		return true, nil
	}
	if isGlobalScope(pkg) {
		vals := make(map[string]any, len(u.GlobalOptions))
		for name := range u.GlobalOptions {
			if v := u.Get("", name); v != nil {
				vals[name] = v
			}
		}
		return api.BindEvalShowIf(GlobalScope, opt, vals, u.GlobalOptions)
	}
	opts := u.Options[pkg]
	vals := make(map[string]any, len(opts))
	for name := range opts {
		if v := u.Get(pkg, name); v != nil {
			vals[name] = v
		}
	}
	return api.BindEvalShowIf(pkg, opt, vals, opts)
}

func (u *ScopeSession) IsExplicit(pkg, name string) bool {
	if !isGlobalScope(pkg) {
		if opt := u.Options[pkg][name]; opt != nil && opt.IsGlobal() {
			return false
		}
	}
	res, ok := u.Resolved(pkg, name)
	return ok && res.Explicit
}

func (u *ScopeSession) IsDerivedGlobal(name string) bool {
	return isChipGlobal(name) && !u.IsExplicit("", name)
}

func (u *ScopeSession) DerivedGlobalsMap() map[string]bool {
	out := make(map[string]bool, 3)
	for _, name := range []string{api.ToolchainOptionName, api.TargetOSOptionName, api.TargetTripleOptionName} {
		if !u.IsExplicit("", name) {
			out[name] = true
		}
	}
	return out
}

func (u *ScopeSession) HasDerivedDefault(pkg, name string) bool {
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

func (u *ScopeSession) DerivedOwner(pkg, name string) string {
	if isGlobalScope(pkg) || u.IsExplicit(pkg, name) {
		return ""
	}
	if u.derivedOwners == nil || u.derivedOwners[pkg] == nil {
		return ""
	}
	return u.derivedOwners[pkg][name]
}

func (u *ScopeSession) IsModified(pkg, name string) bool {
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

func (u *ScopeSession) allLeafGlobalKeys() []string {
	keys := make(map[string]bool)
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

func (u *ScopeSession) allLeafPackages() []string {
	pkgs := make(map[string]bool, len(u.kconfigDraft))
	for pkg := range u.kconfigDraft {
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

func (u *ScopeSession) allLeafPkgKeys(pkg string) []string {
	keys := make(map[string]bool)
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

func (u *ScopeSession) baselinePreset(pkg string) string {
	if v, ok := u.initialPresets[pkg]; ok && v != "" {
		return v
	}
	if entries := u.KConfigs[pkg]; len(entries) > 0 {
		return entries[0].SelectedPreset()
	}
	return ""
}

func (u *ScopeSession) SelectedToolchain() string {
	if u.ChipConflict() != "" {
		return ""
	}
	if v, ok := u.Get("", api.ToolchainOptionName).(string); ok && v != "" {
		return v
	}
	return "host"
}

func (u *ScopeSession) SparseValues() map[string]map[string]any {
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

func (u *ScopeSession) SparseGlobalValues() map[string]any {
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

func (u *ScopeSession) MergedDraftConfig() *ConfigFile {
	merged, _ := foldEvalTiers(leafTiers(u.inheritedTiers, u.draftLeaf), nil)
	if u.parent != nil {
		merged.Description = u.parent.desc
	}
	for pkg, value := range u.kconfigDraft {
		entry := GetEntry(merged, pkg)
		entry.SelectedPreset, entry.KConfig = value.preset, value.text
		SetEntry(merged, pkg, entry)
	}
	PruneEmptyEntries(merged)
	return merged
}

func (u *ScopeSession) ApplyDerivedOptions(derived map[string]map[string]any) {
	u.ApplyDerived(derived, nil)
}

func (u *ScopeSession) setDerivedState(derived map[string]map[string]any, owners map[string]map[string]string, replaceOwners bool) {
	u.lastPreviewInput = nil
	u.derived = cloneNestedAny(derived)
	if owners != nil {
		u.derivedOwners = cloneNestedString(owners)
	} else if replaceOwners {
		u.derivedOwners = make(map[string]map[string]string)
	}
}

func (u *ScopeSession) ApplyDerived(derived map[string]map[string]any, owners map[string]map[string]string) {
	if u == nil {
		return
	}
	u.setDerivedState(derived, owners, false)
	u.reeval()
}

func (u *ScopeSession) invalidateUndo(pkg, name string) {
	if undo := u.parent.undo; undo != nil && undo.unit == u.name && slices.ContainsFunc(undo.edits, func(e Edit) bool { return e.Package == pkg && e.Option == name }) {
		u.parent.undo = nil
	}
}

func (u *ScopeSession) ApplyPreview(p Preview) {
	if u == nil {
		return
	}
	u.previewFailure = nil
	u.preview = p
	u.setDerivedState(p.DerivedOptions, p.DerivedOwners, true)
	u.activeChip = p.ActiveChip
	u.reeval()
	u.previewEC = u.curEC
}

func (u *ScopeSession) RefreshPreview() (Preview, bool) {
	if u == nil || u.previewFn == nil {
		return Preview{}, false
	}
	draft := u.MergedDraftConfig()
	if reflect.DeepEqual(u.lastPreviewInput, draft) {
		u.previewFailure = nil
		u.previewEC = u.curEC
		return u.preview, true
	}
	prev, ok := u.previewFn(draft)
	if !ok {
		u.previewEC = nil
		u.previewFailure = prev.Err
		if u.previewFailure == nil {
			u.previewFailure = fmt.Errorf("configuration preview unavailable")
		}
		return prev, false
	}
	u.ApplyPreview(prev)
	u.lastPreviewInput = draft
	return prev, true
}

func isChipGlobal(name string) bool {
	return name == api.ToolchainOptionName ||
		name == api.TargetOSOptionName ||
		name == api.TargetTripleOptionName
}

func SameValue(a, b any) bool {
	if reflect.DeepEqual(a, b) {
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
