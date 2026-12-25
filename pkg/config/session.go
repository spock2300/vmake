package config

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
)

const GlobalScope = "__global__"

type ClearPolicy uint8

const (
	ClearMasksInherited ClearPolicy = iota
	ClearDeletes
)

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

type ConfigSession struct {
	catalog           *Catalog
	ports             Ports
	revision          uint64
	multiUnit         bool
	resolved          *ResolvedProjectConfig
	baseLeaf          *ConfigFile
	desc              string
	origDesc          string
	lastDraftKey      string
	lastDraftValid    bool
	lastDraftActivity bool

	scopes    []*ScopeSession
	scopeMap  map[string]*ScopeSession
	activeIdx int
}

type ScopeSession struct {
	undo        *guidedEdit
	parent      *ConfigSession
	explainView ExplanationView

	name                string
	compilerIndependent bool
	inactiveUnit        bool
	disabledReason      string
	install             bool
	roots               []string
	extends             string
	consumers           []string
	allowedPackages     map[string]bool
	focusActive         bool
	preview             Preview
	previewFailure      error

	inheritedTiers []ConfigTier
	inheritedCfg   *ConfigFile
	inheritedProv  tierSourceMap

	origLeaf      *ConfigFile
	draftLeaf     *ConfigFile
	overrideCfg   *ConfigFile
	origPreview   Preview
	previewEC     *EffectiveConfig
	origEC        *EffectiveConfig
	curEC         *EffectiveConfig
	derived       map[string]map[string]any
	derivedOwners map[string]map[string]string
	activeChip    ActiveChipState
	clearPolicy   ClearPolicy
	lastEvalKey   string
	currentTC     string

	initialPresets      map[string]string
	initialKConfigText  map[string]string
	kconfigDraft        map[string]kconfigValue
	supersededOverrides map[string]bool
	changes             []Change
	captureErrors       map[string]error
}

func NewSession(spec SessionSpec) *ConfigSession {
	cat := NormalizeCatalog(spec.Catalog)
	multiUnit := spec.MultiUnit
	if !multiUnit && spec.Resolved != nil && spec.Resolved.MultiUnit {
		multiUnit = true
	}
	baseLeaf := spec.BaseLeaf.Clone()
	if baseLeaf == nil && spec.Resolved != nil && spec.Resolved.Leaf != nil {
		baseLeaf = spec.Resolved.Leaf.Clone()
	}
	desc := spec.Description
	if desc == "" && baseLeaf != nil {
		desc = baseLeaf.Description
	}
	s := &ConfigSession{
		catalog:   cat,
		ports:     spec.Ports,
		revision:  nextDraftRevision(),
		multiUnit: multiUnit,
		resolved:  spec.Resolved,
		baseLeaf:  baseLeaf,
		desc:      desc,
		origDesc:  desc,
		scopeMap:  make(map[string]*ScopeSession, max(1, len(spec.Scopes)+1)),
	}

	scopeInputs := slices.Clone(spec.Scopes)
	if len(scopeInputs) == 0 && spec.Resolved != nil && len(spec.Resolved.Units) > 0 {
		scopeInputs = make([]ScopeSpec, 0, len(spec.Resolved.Units))
		for _, u := range spec.Resolved.Units {
			scopeInputs = append(scopeInputs, ScopeSpec{
				Name:       u.Name,
				Install:    u.Install,
				Roots:      u.Roots,
				Extends:    u.Extends,
				Inherited:  u.Inherited,
				LeafConfig: u.Leaf,
			})
		}
	}
	if len(scopeInputs) == 0 && !multiUnit {
		scopeInputs = []ScopeSpec{{
			Name:       DefaultUnitName,
			Install:    true,
			LeafConfig: baseLeaf,
		}}
	}
	for _, scIn := range scopeInputs {
		if multiUnit && (scIn.Name == "" || scIn.Name == DefaultUnitName) {
			continue
		}
		if scIn.InitialPreview.DerivedOptions != nil {
			scIn.DerivedOptions = scIn.InitialPreview.DerivedOptions
		}
		if scIn.InitialPreview.DerivedOwners != nil {
			scIn.DerivedOwners = scIn.InitialPreview.DerivedOwners
		}
		u := s.newScopeSession(spec, scIn)
		s.scopes = append(s.scopes, u)
		s.scopeMap[u.name] = u
	}
	if multiUnit && len(s.scopes) > 0 {
		s.activeIdx = s.selectInitialScopeIndex()
	}
	for _, u := range s.scopes {
		u.explainView.Refresh(u)
	}
	return s
}

func (s *ConfigSession) Catalog() *Catalog {
	if s == nil || s.catalog == nil {
		return NormalizeCatalog(nil)
	}
	return s.catalog
}

func (s *ConfigSession) Ports() Ports {
	if s == nil {
		return Ports{}
	}
	return s.ports
}

func (s *ConfigSession) SetPorts(ports Ports) {
	if s == nil {
		return
	}
	s.ports = ports
	s.lastDraftValid = false
}

func (u *ScopeSession) Catalog() *Catalog {
	if u == nil || u.parent == nil {
		return NormalizeCatalog(nil)
	}
	return u.parent.Catalog()
}

func (u *ScopeSession) Options() map[string]map[string]*api.Option { return u.Catalog().Options }
func (u *ScopeSession) GlobalOptions() map[string]*api.Option      { return u.Catalog().GlobalOptions }
func (u *ScopeSession) ChipProfiles() map[string]api.ChipProfile   { return u.Catalog().ChipProfiles }
func (u *ScopeSession) KConfigs() map[string][]*api.KConfigEntry   { return u.Catalog().KConfigs }
func (u *ScopeSession) ExplanationView() *ExplanationView {
	if u == nil {
		return nil
	}
	u.explainView.Refresh(u)
	return &u.explainView
}

func (s *ConfigSession) selectInitialScopeIndex() int {
	if i := slices.IndexFunc(s.scopes, func(u *ScopeSession) bool { return u.disabledReason != "" }); i >= 0 {
		return i
	}
	for i, u := range s.scopes {
		if !u.inactiveUnit && u.hasConfigurablePackages() {
			return i
		}
	}
	for i, u := range s.scopes {
		if !u.inactiveUnit {
			return i
		}
	}
	return 0
}

func (u *ScopeSession) hasConfigurablePackages() bool {
	for pkg, opts := range u.Options() {
		if !u.AllowsPackage(pkg) {
			continue
		}
		for _, opt := range opts {
			if opt != nil && !opt.IsGlobal() {
				return true
			}
		}
	}
	for pkg, entries := range u.KConfigs() {
		if u.AllowsPackage(pkg) && len(entries) > 0 {
			return true
		}
	}
	return false
}

func (s *ConfigSession) newScopeSession(sess SessionSpec, in ScopeSpec) *ScopeSession {
	name := in.Name
	if name == "" {
		name = DefaultUnitName
	}
	clearPolicy := sess.Clear
	inheritedTiers := cloneConfigTiers(in.Inherited)
	inheritedCfg, inheritedProv := foldEvalTiers(inheritedTiers, nil)

	var leaf *ConfigFile
	if in.LeafConfig != nil {
		leaf = in.LeafConfig.Clone()
	} else {
		leaf = buildSparseConfig(s.catalog.Options, in.Values, in.GlobalValues, s.desc)
	}

	initPresets := maps.Clone(in.InitialPresets)
	if initPresets == nil {
		initPresets = make(map[string]string)
	}
	initKCText := maps.Clone(in.InitialKConfigText)
	if initKCText == nil {
		initKCText = make(map[string]string)
	}
	foldedInit, _ := foldEvalTiers(leafTiers(inheritedTiers, leaf), nil)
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

	var allowedPkgs map[string]bool
	if in.AllowedPackages != nil {
		allowedPkgs = maps.Clone(in.AllowedPackages)
	}
	u := &ScopeSession{
		parent:              s,
		name:                name,
		compilerIndependent: in.CompilerIndependent,
		inactiveUnit:        in.InactiveUnit,
		disabledReason:      in.DisabledReason,
		install:             in.Install,
		roots:               append([]string(nil), in.Roots...),
		extends:             in.Extends,
		consumers:           append([]string(nil), in.Consumers...),
		allowedPackages:     allowedPkgs,
		focusActive:         in.FocusActive,
		preview:             in.InitialPreview,
		inheritedTiers:      inheritedTiers,
		inheritedCfg:        inheritedCfg,
		inheritedProv:       inheritedProv,
		draftLeaf:           leaf,
		overrideCfg:         in.OverrideConfig.Clone(),
		derived:             CloneNestedMap(in.DerivedOptions),
		derivedOwners:       CloneNestedMap(in.DerivedOwners),
		activeChip:          in.InitialPreview.ActiveChip,
		clearPolicy:         clearPolicy,
		currentTC:           in.CurrentToolchain,
		initialPresets:      initPresets,
		initialKConfigText:  initKCText,
		kconfigDraft:        make(map[string]kconfigValue),
		captureErrors:       make(map[string]error),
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
		s.revision = nextDraftRevision()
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

func getOrCreateTargetEntry(cfg *ConfigFile, unitName, pkg string) *EntryConfig {
	if s, ok := cfg.optionScope(unitName, unitName != ""); ok {
		if e := s.ensureEntries()[pkg]; e != nil {
			return e.Clone()
		}
	}
	return newEntryConfig()
}

func setTargetEntry(cfg *ConfigFile, unitName, pkg string, entry *EntryConfig) {
	if s, ok := cfg.optionScope(unitName, true); ok {
		delete(s.cleared, "entries")
		s.ensureEntries()[pkg] = entry
	}
}

func (u *ScopeSession) Name() string       { return u.name }
func (u *ScopeSession) InactiveUnit() bool { return u != nil && u.inactiveUnit }
func (u *ScopeSession) Install() bool      { return u.install }
func (u *ScopeSession) CompilerIndependent() bool {
	if u == nil || !u.compilerIndependent {
		return false
	}
	if u.draftLeaf != nil && u.draftLeaf.Global != nil && !u.draftLeaf.Global.IsEmpty() {
		return false
	}
	for _, t := range u.inheritedTiers {
		if t.Config != nil && t.Config.Global != nil && !t.Config.Global.IsEmpty() {
			return false
		}
	}
	return true
}
func (u *ScopeSession) Roots() []string                  { return u.roots }
func (u *ScopeSession) Extends() string                  { return u.extends }
func (u *ScopeSession) Consumers() []string              { return u.consumers }
func (u *ScopeSession) FocusActive() bool                { return u.focusActive }
func (u *ScopeSession) Preview() Preview                 { return u.preview }
func (u *ScopeSession) AllowedPackages() map[string]bool { return u.allowedPackages }
func (u *ScopeSession) AllowsPackage(pkg string) bool {
	if u == nil || isGlobalScope(pkg) || u.allowedPackages == nil {
		return true
	}
	return u.allowedPackages[pkg]
}

func (s *ConfigSession) draftDigest() string {
	h := sha256.New()
	fmt.Fprintf(h, "desc=%s\x00", s.desc)
	for _, u := range s.scopes {
		fmt.Fprintf(h, "unit=%s\x00", u.name)
		leaf, _ := json.Marshal(u.draftLeaf)
		h.Write(leaf)
		if ov := u.activeOverrideConfig(); ov != nil {
			ovRaw, _ := json.Marshal(ov)
			h.Write(ovRaw)
		}
		kcRaw, _ := json.Marshal(u.kconfigDraft)
		h.Write(kcRaw)
	}
	return string(h.Sum(nil))
}

func (s *ConfigSession) RefreshDraft(includeActivity bool) error {
	if s == nil {
		return nil
	}
	if s.ports.EvaluateDraft == nil {
		for _, u := range s.scopes {
			if u.disabledReason == "" {
				u.reeval()
				u.previewEC = u.curEC
				u.explainView.Refresh(u)
			}
		}
		return nil
	}
	needActivity := includeActivity && s.multiUnit
	key := s.draftDigest()
	if s.lastDraftValid && s.lastDraftKey == key && (!needActivity || s.lastDraftActivity) {
		for _, u := range s.scopes {
			if u.disabledReason == "" {
				u.previewFailure = nil
				u.previewEC = u.curEC
				u.explainView.Refresh(u)
			}
		}
		return nil
	}
	next, err := s.draftResolved()
	if err != nil {
		s.lastDraftValid = false
		return err
	}
	snap, err := s.ports.EvaluateDraft(next, needActivity)
	if err != nil {
		s.lastDraftValid = false
		for _, u := range s.scopes {
			if u.disabledReason == "" {
				u.previewEC = nil
				u.previewFailure = err
				u.explainView.Refresh(u)
			}
		}
		return err
	}
	var firstErr error
	for _, u := range s.scopes {
		if u.disabledReason != "" {
			continue
		}
		us, ok := snap.Units[u.name]
		if !ok {
			u.explainView.Refresh(u)
			continue
		}
		if !us.HasPreview || us.Preview.Err != nil {
			pErr := us.Preview.Err
			if pErr == nil {
				pErr = fmt.Errorf("configuration preview unavailable")
			}
			u.previewEC = nil
			u.previewFailure = pErr
			if firstErr == nil {
				firstErr = pErr
			}
			u.explainView.Refresh(u)
			continue
		}
		u.ApplyPreview(us.Preview)
		if needActivity {
			u.inactiveUnit = us.InactiveUnit
			u.consumers = slices.Clone(us.Consumers)
		}
		u.explainView.Refresh(u)
	}
	if firstErr != nil {
		s.lastDraftValid = false
		return firstErr
	}
	s.lastDraftKey = key
	s.lastDraftValid = true
	s.lastDraftActivity = s.lastDraftActivity || needActivity
	return nil
}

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
	s, ok := cfg.optionScope("", false)
	if !ok {
		return nil, false, false
	}
	return s.keyState(cfgPkg, name)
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
	return leafTiersWithOverride(inherited, leafCfg, nil)
}

func leafTiersWithOverride(inherited []ConfigTier, leafCfg, overrideCfg *ConfigFile) []ConfigTier {
	tiers := make([]ConfigTier, 0, len(inherited)+2)
	tiers = append(tiers, inherited...)
	if leafCfg != nil {
		tiers = append(tiers, ConfigTier{Source: ProvenanceUnit, Config: leafCfg})
	}
	if overrideCfg != nil {
		tiers = append(tiers, ConfigTier{Source: ProvenanceOverride, Config: overrideCfg})
	}
	return tiers
}

func (u *ScopeSession) markOverrideSuperseded(cfgPkg, name string) {
	if u == nil || u.overrideCfg == nil {
		return
	}
	if u.supersededOverrides == nil {
		u.supersededOverrides = make(map[string]bool)
	}
	u.supersededOverrides[FormatOptionKey("", cfgPkg, name)] = true
}

func (u *ScopeSession) isOverrideSuperseded(cfgPkg, name string) bool {
	if u == nil || len(u.supersededOverrides) == 0 {
		return false
	}
	return u.supersededOverrides[FormatOptionKey("", cfgPkg, name)]
}

func (u *ScopeSession) setGuidedOption(pkg, name string, val any) {
	cfgPkg := normalizeScopePkg(pkg)
	u.markOverrideSuperseded(cfgPkg, name)
	u.draftLeaf.SetOption(cfgPkg, name, val)
}

func (u *ScopeSession) activeOverrideConfig() *ConfigFile {
	if u == nil || u.overrideCfg == nil {
		return nil
	}
	out := u.overrideCfg.Clone()
	if out.Global != nil {
		if u.IsModified("", api.ToolchainOptionName) || u.isOverrideSuperseded("", api.ToolchainOptionName) {
			out.Global.Toolchain = ""
		}
		for k := range out.Global.Options {
			if u.IsModified("", k) || u.isOverrideSuperseded("", k) {
				delete(out.Global.Options, k)
			}
		}
		if out.Global.IsEmpty() {
			out.Global = nil
		}
	}
	for pkg, entry := range out.Entries {
		if entry == nil {
			delete(out.Entries, pkg)
			continue
		}
		for k := range entry.Options {
			if u.IsModified(pkg, k) || u.isOverrideSuperseded(pkg, k) {
				delete(entry.Options, k)
			}
		}
		if entry.IsEmpty() {
			delete(out.Entries, pkg)
		}
	}
	if out.Global == nil && len(out.Entries) == 0 {
		return nil
	}
	return out
}

func (u *ScopeSession) evaluateEffectiveConfig(leaf *ConfigFile) (*EffectiveConfig, error) {
	cat := u.Catalog()
	tiers := leafTiersWithOverride(u.inheritedTiers, leaf, u.activeOverrideConfig())
	in := EvalInput{
		Tiers:             tiers,
		Packages:          cat.Schemas,
		GlobalOptions:     cat.GlobalOptions,
		ChipProfiles:      cat.ChipProfiles,
		DerivedOptions:    u.derived,
		DerivedOwners:     u.derivedOwners,
		LookupToolchain:   u.parent.ports.LookupToolchain,
		DefaultToolchain:  cat.DefaultToolchain,
		ToolchainOverride: cat.ToolchainOverride,
	}
	if u.activeChip.Known {
		chip := u.activeChip
		in.ActiveChip = &chip
		if u.activeChip.Conflict == "" && in.DefaultToolchain == "" {
			in.DefaultToolchain = "host"
		}
	} else {
		folded, _ := foldEvalTiers(tiers, nil)
		profile := cat.ChipProfiles[chipNameForConfig(folded, cat.GlobalOptions)]
		if profile.PreferredToolchain == "" && u.currentTC != "" {
			in.DefaultToolchain = u.currentTC
		}
		if in.DefaultToolchain == "" {
			if opt := cat.GlobalOptions[api.ToolchainOptionName]; opt != nil {
				in.DefaultToolchain, _ = opt.Default().(string)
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
	ec, err := u.evaluateEffectiveConfig(u.draftLeaf)
	if ec == nil {
		ec = &EffectiveConfig{}
	}
	if err != nil {
		failed := *ec
		failed.evalErr = err
		ec = &failed
	}
	u.curEC = ec
}

func (u *ScopeSession) evalDigest() string {
	h := sha256.New()
	leaf, _ := json.Marshal(u.draftLeaf)
	h.Write(leaf)
	if ov := u.activeOverrideConfig(); ov != nil {
		ovRaw, _ := json.Marshal(ov)
		h.Write(ovRaw)
	}
	derived, _ := json.Marshal(u.derived)
	h.Write(derived)
	owners, _ := json.Marshal(u.derivedOwners)
	h.Write(owners)
	fmt.Fprintf(h, "%+v", u.activeChip)
	return string(h.Sum(nil))
}

func chipNameForConfig(cfg *ConfigFile, globalOpts map[string]*api.Option) string {
	if cfg != nil && cfg.Global != nil {
		if v, ok := cfg.Global.Options[api.ChipOptionName].(string); ok && v != "" {
			return v
		}
	}
	if opt, ok := globalOpts[api.ChipOptionName]; ok && opt != nil {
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
	def := u.DeclaredDefault(pkg, name)
	if def != nil && def != "" {
		return def
	}
	if isGlobalScope(pkg) {
		if fb := u.DisplayFallback(name); fb != nil {
			return fb
		}
	}
	return def
}

func (u *ScopeSession) chipTargetDefault(ec *EffectiveConfig, tcName, name string) (string, bool) {
	if !isTargetOption(name) {
		return "", false
	}
	profile := ec.ActiveChipProfile()
	if profile.Name == "" || !u.ChipTargetsApply(profile, tcName) {
		return "", false
	}
	if name == api.TargetOSOptionName && profile.TargetOS != "" {
		return profile.TargetOS, true
	}
	if name == api.TargetTripleOptionName && profile.TargetTriple != "" {
		return profile.TargetTriple, true
	}
	return "", false
}

func (u *ScopeSession) DeclaredDefault(pkg, name string) any {
	if !isGlobalScope(pkg) {
		if derivedPkg := u.derived[pkg]; derivedPkg != nil {
			if dv, ok := derivedPkg[name]; ok && dv != nil {
				return dv
			}
		}
		if opt, ok := u.Options()[pkg][name]; ok && opt != nil {
			return opt.Default()
		}
		return nil
	}
	ec := u.curEC
	if ec.ChipConflict() != "" && isChipGlobal(name) {
		return ""
	}
	if name == api.ToolchainOptionName {
		if pref := ec.ActiveChipProfile().PreferredToolchain; pref != "" {
			return pref
		}
		if u.activeChip.Known {
			return "host"
		}
	} else {
		tcName, _ := u.Get("", api.ToolchainOptionName).(string)
		if val, ok := u.chipTargetDefault(ec, tcName, name); ok {
			return val
		}
	}
	if opt, ok := u.GlobalOptions()[name]; ok && opt != nil {
		return opt.Default()
	}
	return nil
}

func (u *ScopeSession) ChipTargetsApply(profile api.ChipProfile, toolchainName string) bool {
	return ChipTargetsApply(profile, toolchainName, func(name string) string {
		if u.parent == nil || u.parent.ports.LookupToolchain == nil {
			return ""
		}
		return u.parent.ports.LookupToolchain(name).TargetTriple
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
		tcName = ec.Toolchain()
		if val, ok := u.chipTargetDefault(ec, tcName, name); ok {
			return val
		}
	}
	if u.parent == nil || u.parent.ports.LookupToolchain == nil {
		return nil
	}
	if tcName == "" {
		tcName = "host"
	}
	info := u.parent.ports.LookupToolchain(tcName)
	switch name {
	case api.TargetOSOptionName:
		if info.TargetOS != "" {
			return info.TargetOS
		}
	case api.TargetTripleOptionName:
		if info.TargetTriple != "" {
			return info.TargetTriple
		}
	}
	return nil
}

func (u *ScopeSession) optionDef(pkg, name string) *api.Option {
	if u == nil {
		return nil
	}
	if isGlobalScope(pkg) {
		return u.GlobalOptions()[name]
	}
	if opts, ok := u.Options()[pkg]; ok {
		return opts[name]
	}
	return nil
}

func (u *ScopeSession) Set(pkg, name string, val any) {
	if u.DisabledReason() != "" {
		return
	}
	cfgPkg := normalizeScopePkg(pkg)
	u.invalidateUndo(cfgPkg, name)
	u.markOverrideSuperseded(cfgPkg, name)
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
	cfgPkg := normalizeScopePkg(pkg)
	u.invalidateUndo(cfgPkg, name)
	u.markOverrideSuperseded(cfgPkg, name)
	u.unsetKey(cfgPkg, name)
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
	if !u.IsModified(pkg, name) && !u.isOverrideSuperseded(cfgPkg, name) {
		return
	}
	u.invalidateUndo(cfgPkg, name)
	if len(u.supersededOverrides) > 0 {
		delete(u.supersededOverrides, FormatOptionKey("", cfgPkg, name))
	}
	applyDraftLeafKey(u.draftLeaf, "", u.origLeaf, cfgPkg, name)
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
	profile, ok := u.ChipProfiles()[chip]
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
	cond, ok := opt.ShowIf()
	if !ok {
		return true, nil
	}
	getPkg, opts := pkg, u.Options()[pkg]
	if isGlobalScope(pkg) {
		getPkg, opts = "", u.GlobalOptions()
	} else {
		opts = mergePackageAndGlobalOptions(api.BindCloneOptions(opts), u.GlobalOptions())
	}
	vals := make(map[string]any, len(opts))
	for name, def := range opts {
		keyPkg := getPkg
		if def != nil && def.IsGlobal() {
			keyPkg = ""
		}
		if v := u.Get(keyPkg, name); v != nil {
			vals[name] = v
		}
	}
	res, err := api.BindCondition(cond, vals, opts)
	return res.Matched, err
}

func (u *ScopeSession) IsExplicit(pkg, name string) bool {
	if !isGlobalScope(pkg) {
		if opt := u.Options()[pkg][name]; opt != nil && opt.IsGlobal() {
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
	dv, ok := u.derived[pkg][name]
	return ok && dv != nil
}

func (u *ScopeSession) DerivedOwner(pkg, name string) string {
	if isGlobalScope(pkg) || u.IsExplicit(pkg, name) {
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
	for _, cfg := range []*ConfigFile{u.origLeaf, u.draftLeaf} {
		if cfg != nil {
			for pkg := range cfg.Entries {
				pkgs[pkg] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(pkgs))
}

func (u *ScopeSession) allLeafPkgKeys(pkg string) []string {
	keys := make(map[string]bool)
	for _, cfg := range []*ConfigFile{u.origLeaf, u.draftLeaf} {
		if cfg != nil && cfg.Entries[pkg] != nil {
			for name := range cfg.Entries[pkg].Options {
				keys[name] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(keys))
}

func (u *ScopeSession) baselinePreset(pkg string) string {
	if v, ok := u.initialPresets[pkg]; ok && v != "" {
		return v
	}
	if entries := u.KConfigs()[pkg]; len(entries) > 0 {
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
	return BuildGlobalValues(u.draftLeaf)
}

func (u *ScopeSession) MergedDraftConfig() *ConfigFile {
	merged, _ := foldEvalTiers(leafTiersWithOverride(u.inheritedTiers, u.draftLeaf, u.activeOverrideConfig()), nil)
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
	u.derived = CloneNestedMap(derived)
	if owners != nil {
		u.derivedOwners = CloneNestedMap(owners)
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
	if undo := u.undo; undo != nil && slices.ContainsFunc(undo.edits, func(e Edit) bool { return e.Package == pkg && e.Option == name }) {
		u.undo = nil
	}
}

func (u *ScopeSession) ApplyPreview(p Preview) {
	if u == nil {
		return
	}
	u.previewFailure = nil
	u.preview = p
	u.focusActive = true
	u.setDerivedState(p.DerivedOptions, p.DerivedOwners, true)
	u.activeChip = p.ActiveChip
	u.reeval()
	u.previewEC = u.curEC
	u.explainView.Refresh(u)
}

func (u *ScopeSession) RefreshPreview() (Preview, bool) {
	if u == nil || u.parent == nil || u.parent.ports.EvaluateDraft == nil {
		return Preview{}, false
	}
	err := u.parent.RefreshDraft(false)
	if err != nil || u.previewFailure != nil {
		return Preview{Err: cmp.Or(u.previewFailure, err)}, false
	}
	return u.preview, true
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
