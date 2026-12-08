package config

import (
	"maps"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
)

const GlobalScope = "__global__"

// OptionDiff describes one changed option between a session's baseline and current state.
type OptionDiff struct {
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

type SessionInput struct {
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
}

// ConfigSession manages interactive and headless option editing backed by
// ConfigEngine and EffectiveConfig, tracking explicit overrides, provenance,
// diffs, and sparse commits without redundant mirror maps.
type ConfigSession struct {
	Options         map[string]map[string]*api.Option
	GlobalOptions   map[string]*api.Option
	ChipProfiles    map[string]api.ChipProfile
	DisplayDefaults func(toolchain string) map[string]any
	KConfigs        map[string][]*api.KConfigEntry

	// Draft & baseline sparse explicit configs plus EffectiveConfig snapshots.
	origCfg        *ConfigFile
	draftCfg       *ConfigFile
	origEC         *EffectiveConfig
	curEC          *EffectiveConfig
	derived        map[string]map[string]any
	derivedOwners  map[string]map[string]string
	origDerived    map[string]map[string]any
	origDerivedOwn map[string]map[string]string
	origActiveChip ActiveChipState
	activeChip     ActiveChipState
	currentTC      string

	Desc            string
	OrigDesc        string
	MenuconfigRan   map[string]bool
	PresetValues    map[string]string
	KConfigChanged  bool
	changesDetected bool
}

// EditorInput and Editor are retained as aliases to ConfigSession so existing
// callers migrate seamlessly while sharing the single ConfigEngine-backed state.
type EditorInput = SessionInput
type Editor = ConfigSession

func NewSession(in SessionInput) *ConfigSession {
	chipProfiles := in.ChipProfiles
	if chipProfiles == nil {
		chipProfiles = make(map[string]api.ChipProfile)
	}
	draft := buildSparseConfig(in.Options, in.Values, in.GlobalValues, in.Description)
	s := &ConfigSession{
		Options:         in.Options,
		GlobalOptions:   in.GlobalOptions,
		ChipProfiles:    chipProfiles,
		DisplayDefaults: in.DisplayDefaults,
		KConfigs:        in.KConfigs,
		origCfg:         draft.Clone(),
		draftCfg:        draft,
		derived:         cloneNestedAny(in.DerivedOptions),
		derivedOwners:   cloneNestedString(in.DerivedOwners),
		origDerived:     cloneNestedAny(in.DerivedOptions),
		origDerivedOwn:  cloneNestedString(in.DerivedOwners),
		origActiveChip:  in.ActiveChip,
		activeChip:      in.ActiveChip,
		currentTC:       in.CurrentToolchain,
		Desc:            in.Description,
		OrigDesc:        in.Description,
		MenuconfigRan:   make(map[string]bool),
		PresetValues:    make(map[string]string),
	}
	s.origEC = s.evalConfig(s.origCfg, s.origDerived, s.origDerivedOwn, s.origActiveChip)
	s.curEC = s.evalConfig(s.draftCfg, s.derived, s.derivedOwners, s.activeChip)
	return s
}

func NewEditor(in EditorInput) *Editor {
	return NewSession(in)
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

func (s *ConfigSession) ensureInit() {
	if s.origCfg == nil {
		s.origCfg = newConfigFile()
	}
	if s.draftCfg == nil {
		s.draftCfg = newConfigFile()
	}
	if s.ChipProfiles == nil {
		s.ChipProfiles = make(map[string]api.ChipProfile)
	}
	if s.MenuconfigRan == nil {
		s.MenuconfigRan = make(map[string]bool)
	}
	if s.PresetValues == nil {
		s.PresetValues = make(map[string]string)
	}
	if s.origEC == nil {
		s.origEC = s.evalConfig(s.origCfg, s.origDerived, s.origDerivedOwn, s.origActiveChip)
	}
	if s.curEC == nil {
		s.curEC = s.evalConfig(s.draftCfg, s.derived, s.derivedOwners, s.activeChip)
	}
}

func (s *ConfigSession) evalConfig(
	cfg *ConfigFile,
	derived map[string]map[string]any,
	derivedOwners map[string]map[string]string,
	chipState ActiveChipState,
) *EffectiveConfig {
	pkgs := make(map[string]PackageSchema, len(s.Options))
	for pkgName, opts := range s.Options {
		pkgs[pkgName] = PackageSchema{
			Name:    pkgName,
			Options: opts,
		}
	}
	var profile api.ChipProfile
	var chipOwner string
	var chipConflict string
	defaultTC := ""
	if chipState.Known {
		profile = chipState.Profile
		chipOwner = chipState.Owner
		chipConflict = chipState.Conflict
		if chipConflict == "" {
			defaultTC = "host"
		}
	} else {
		chipName := s.chipForConfig(cfg)
		profile = s.ChipProfiles[chipName]
		if profile.PreferredToolchain == "" && s.currentTC != "" {
			defaultTC = s.currentTC
		}
		if defaultTC == "" {
			if opt := s.GlobalOptions[api.ToolchainOptionName]; opt != nil {
				if def, ok := opt.Default().(string); ok {
					defaultTC = def
				}
			}
		}
	}
	preferredTC := profile.PreferredToolchain
	var tcDefaults func(string) (string, string)
	if s.DisplayDefaults != nil {
		tcDefaults = func(tcName string) (string, string) {
			if tcName == "" {
				tcName = "host"
			}
			m := s.DisplayDefaults(tcName)
			if m == nil {
				return "", ""
			}
			osVal, _ := m[api.TargetOSOptionName].(string)
			tripleVal, _ := m[api.TargetTripleOptionName].(string)
			return osVal, tripleVal
		}
	}
	ec, _ := NewConfigEngine().Eval(EvalInput{
		Config:                  cfg,
		Packages:                pkgs,
		GlobalOptions:           s.GlobalOptions,
		PreferredToolchain:      preferredTC,
		DefaultToolchain:        defaultTC,
		ChipProfile:             profile,
		ChipOwner:               chipOwner,
		ChipConflict:            chipConflict,
		ChipTargetsApply:        s.ChipTargetsApply,
		ToolchainTargetDefaults: tcDefaults,
		DerivedOptions:          derived,
		DerivedOwners:           derivedOwners,
	})
	return ec
}

func (s *ConfigSession) reeval() {
	s.ensureInit()
	s.curEC = s.evalConfig(s.draftCfg, s.derived, s.derivedOwners, s.activeChip)
	s.CheckChanges()
}

func (s *ConfigSession) chipForConfig(cfg *ConfigFile) string {
	if cfg != nil && cfg.Global != nil {
		if v, ok := cfg.Global.Options[api.ChipOptionName].(string); ok && v != "" {
			return v
		}
	}
	if opt, ok := s.GlobalOptions[api.ChipOptionName]; ok && opt != nil {
		if v, ok := opt.Default().(string); ok {
			return v
		}
	}
	return ""
}

func isGlobalScope(pkg string) bool {
	return pkg == "" || pkg == GlobalScope
}

func (s *ConfigSession) Effective() *EffectiveConfig {
	s.ensureInit()
	return s.curEC
}

func (s *ConfigSession) Baseline() *EffectiveConfig {
	s.ensureInit()
	return s.origEC
}

func (s *ConfigSession) Resolved(pkg, name string) (ResolvedOption, bool) {
	s.ensureInit()
	if isGlobalScope(pkg) {
		return s.curEC.GlobalOption(name)
	}
	return s.curEC.PackageOption(pkg, name)
}

func (s *ConfigSession) Get(pkg, name string) any {
	s.ensureInit()
	return s.valueFrom(s.curEC, s.draftCfg, pkg, name)
}

func (s *ConfigSession) Orig(pkg, name string) any {
	s.ensureInit()
	return s.valueFrom(s.origEC, s.origCfg, pkg, name)
}

func (s *ConfigSession) valueFrom(ec *EffectiveConfig, cfg *ConfigFile, pkg, name string) any {
	if isGlobalScope(pkg) {
		if res, ok := ec.GlobalOption(name); ok && res.Value != nil && res.Value != "" {
			return res.Value
		}
		return s.displayFallbackForConfig(cfg, ec, name)
	}
	if res, ok := ec.PackageOption(pkg, name); ok {
		return res.Value
	}
	return nil
}

func explicitGlobalValue(cfg *ConfigFile, name string) any {
	if cfg == nil || cfg.Global == nil {
		return nil
	}
	if name == api.ToolchainOptionName {
		if cfg.Global.Toolchain != "" {
			return cfg.Global.Toolchain
		}
		return nil
	}
	return cfg.Global.Options[name]
}

func (s *ConfigSession) Default(pkg, name string) any {
	if def := s.DeclaredDefault(pkg, name); def != nil && def != "" {
		return def
	}
	if isGlobalScope(pkg) {
		if def := s.DisplayFallback(name); def != nil {
			return def
		}
	}
	return s.DeclaredDefault(pkg, name)
}

func (s *ConfigSession) DeclaredDefault(pkg, name string) any {
	s.ensureInit()
	if !isGlobalScope(pkg) {
		if derivedPkg := s.derived[pkg]; derivedPkg != nil {
			if dv, ok := derivedPkg[name]; ok && dv != nil {
				return dv
			}
		}
		if opt, ok := s.Options[pkg][name]; ok && opt != nil {
			return opt.Default()
		}
		return nil
	}
	ec := s.curEC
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
			tcName, _ := s.Get("", api.ToolchainOptionName).(string)
			if s.ChipTargetsApply(profile, tcName) {
				if name == api.TargetOSOptionName && profile.TargetOS != "" {
					return profile.TargetOS
				}
				if name == api.TargetTripleOptionName && profile.TargetTriple != "" {
					return profile.TargetTriple
				}
			}
		}
	}
	if name == api.ToolchainOptionName && s.activeChip.Known {
		return "host"
	}
	if opt, ok := s.GlobalOptions[name]; ok && opt != nil {
		return opt.Default()
	}
	return nil
}

func (s *ConfigSession) ChipTargetsApply(profile api.ChipProfile, toolchainName string) bool {
	return api.BindChipTargetsApply(profile, toolchainName, func(name string) string {
		if s.DisplayDefaults == nil {
			return ""
		}
		triple, _ := s.DisplayDefaults(name)[api.TargetTripleOptionName].(string)
		return triple
	})
}

func (s *ConfigSession) DisplayFallback(name string) any {
	s.ensureInit()
	return s.displayFallbackForConfig(s.draftCfg, s.curEC, name)
}

func (s *ConfigSession) displayFallbackForConfig(cfg *ConfigFile, ec *EffectiveConfig, name string) any {
	if ec != nil && ec.ChipConflict() != "" {
		return nil
	}
	tcName := ""
	if cfg != nil && cfg.HasExplicitOption("", api.ToolchainOptionName) {
		tcName, _ = explicitGlobalValue(cfg, api.ToolchainOptionName).(string)
	}
	if tcName == "" && ec != nil {
		tcName = ec.Toolchain
	}
	if ec != nil && (name == api.TargetOSOptionName || name == api.TargetTripleOptionName) {
		if profile := ec.ActiveChipProfile(); profile.Name != "" && s.ChipTargetsApply(profile, tcName) {
			if name == api.TargetOSOptionName && profile.TargetOS != "" {
				return profile.TargetOS
			}
			if name == api.TargetTripleOptionName && profile.TargetTriple != "" {
				return profile.TargetTriple
			}
		}
	}
	if s.DisplayDefaults == nil {
		return nil
	}
	if tcName == "" {
		tcName = "host"
	}
	defaults := s.DisplayDefaults(tcName)
	if defaults == nil {
		return nil
	}
	return defaults[name]
}

func (s *ConfigSession) Set(pkg, name string, val any) {
	s.ensureInit()
	if isGlobalScope(pkg) {
		origVal := s.Orig("", name)
		origExp := s.origCfg.HasExplicitOption("", name)
		if origExp || !SameValue(val, origVal) || (isChipGlobal(name) && !origExp) {
			s.draftCfg.SetOption("", name, val)
		} else {
			s.draftCfg.UnsetOption("", name)
		}
		s.reeval()
		return
	}
	origExp := s.origCfg.HasExplicitOption(pkg, name)
	if origExp || !SameValue(val, s.DeclaredDefault(pkg, name)) {
		s.draftCfg.SetOption(pkg, name, val)
	} else {
		s.draftCfg.UnsetOption(pkg, name)
	}
	s.reeval()
}

func (s *ConfigSession) Unset(pkg, name string) {
	s.ensureInit()
	if isGlobalScope(pkg) {
		s.draftCfg.UnsetOption("", name)
	} else {
		s.draftCfg.UnsetOption(pkg, name)
	}
	s.reeval()
}

func (s *ConfigSession) Reset(pkg, name string) {
	s.ensureInit()
	if isGlobalScope(pkg) {
		if s.origCfg.HasExplicitOption("", name) {
			s.draftCfg.SetOption("", name, explicitGlobalValue(s.origCfg, name))
		} else {
			s.draftCfg.UnsetOption("", name)
		}
		s.reeval()
		return
	}
	if s.origCfg.HasExplicitOption(pkg, name) {
		s.draftCfg.SetOption(pkg, name, s.origCfg.Entries[pkg].Options[name])
	} else {
		s.draftCfg.UnsetOption(pkg, name)
	}
	s.reeval()
}

func (s *ConfigSession) ResetToDefault(pkg, name string) {
	s.Unset(pkg, name)
}

func (s *ConfigSession) ClearGlobalValue(name string) {
	s.Unset("", name)
}

func (s *ConfigSession) CurrentChipProfile() (api.ChipProfile, bool) {
	s.ensureInit()
	profile := s.curEC.ActiveChipProfile()
	if profile.Name == "" || s.curEC.ChipConflict() != "" {
		return api.ChipProfile{}, false
	}
	return profile, true
}

func (s *ConfigSession) ActiveChipName() string {
	profile, ok := s.CurrentChipProfile()
	if !ok {
		return ""
	}
	return profile.Name
}

func (s *ConfigSession) ChipConflict() string {
	s.ensureInit()
	return s.curEC.ChipConflict()
}

// ApplyChipProfile re-derives the chip-owned globals (toolchain, target OS and
// triple) unless the user set them explicitly.
func (s *ConfigSession) ApplyChipProfile(chip string) {
	s.ensureInit()
	derived := s.DerivedGlobalsMap()
	profile, ok := s.ChipProfiles[chip]
	if !ok {
		for _, name := range []string{api.ToolchainOptionName, api.TargetOSOptionName, api.TargetTripleOptionName} {
			if derived[name] {
				s.ClearGlobalValue(name)
			}
		}
		s.CheckChanges()
		return
	}
	if derived[api.ToolchainOptionName] {
		if profile.PreferredToolchain != "" {
			s.Set("", api.ToolchainOptionName, profile.PreferredToolchain)
		} else {
			s.ClearGlobalValue(api.ToolchainOptionName)
		}
	}
	for _, name := range []string{api.TargetOSOptionName, api.TargetTripleOptionName} {
		if derived[name] {
			s.ClearGlobalValue(name)
		}
	}
	s.CheckChanges()
}

func (s *ConfigSession) Visible(pkg string, opt *api.Option) bool {
	if opt == nil {
		return false
	}
	showIf := opt.ShowIf()
	if showIf == nil {
		return true
	}
	s.ensureInit()
	if isGlobalScope(pkg) {
		vals := make(map[string]any, len(s.GlobalOptions))
		for name := range s.GlobalOptions {
			if v := s.Get("", name); v != nil {
				vals[name] = v
			}
		}
		return showIf(buildShowIfContext(GlobalScope, vals, s.GlobalOptions))
	}
	opts := s.Options[pkg]
	vals := make(map[string]any, len(opts))
	for name := range opts {
		if v := s.Get(pkg, name); v != nil {
			vals[name] = v
		}
	}
	return showIf(buildShowIfContext(pkg, vals, opts))
}

func buildShowIfContext(pkgName string, values map[string]any, options map[string]*api.Option) *api.ConfigContext {
	cfgCtx := api.NewConfigContext(pkgName)
	api.BindSetLenient(cfgCtx)
	for name, val := range values {
		cfgCtx.SetConfigValue(name, val)
	}
	for name, o := range options {
		cfgCtx.Option(name).SetType(o.Type()).SetDefault(o.Default())
	}
	return cfgCtx
}

func (s *ConfigSession) IsExplicit(pkg, name string) bool {
	s.ensureInit()
	if isGlobalScope(pkg) {
		return s.draftCfg.HasExplicitOption("", name)
	}
	return s.draftCfg.HasExplicitOption(pkg, name)
}

func (s *ConfigSession) IsDerivedGlobal(name string) bool {
	s.ensureInit()
	return isChipGlobal(name) && !s.draftCfg.HasExplicitOption("", name)
}

func (s *ConfigSession) DerivedGlobalsMap() map[string]bool {
	s.ensureInit()
	out := make(map[string]bool, 3)
	for _, name := range []string{api.ToolchainOptionName, api.TargetOSOptionName, api.TargetTripleOptionName} {
		if !s.draftCfg.HasExplicitOption("", name) {
			out[name] = true
		}
	}
	return out
}

func (s *ConfigSession) HasDerivedDefault(pkg, name string) bool {
	s.ensureInit()
	if isGlobalScope(pkg) || s.draftCfg.HasExplicitOption(pkg, name) {
		return false
	}
	derivedPkg := s.derived[pkg]
	if derivedPkg == nil {
		return false
	}
	dv, ok := derivedPkg[name]
	return ok && dv != nil
}

func (s *ConfigSession) IsModified(pkg, name string) bool {
	if isGlobalScope(pkg) {
		return s.IsOptionModifiedGlobal(name)
	}
	return s.IsOptionModifiedPkg(pkg, name)
}

func (s *ConfigSession) IsOptionModifiedGlobal(name string) bool {
	s.ensureInit()
	curExp := s.draftCfg.HasExplicitOption("", name)
	origExp := s.origCfg.HasExplicitOption("", name)
	if curExp != origExp {
		return true
	}
	if !curExp {
		return false
	}
	return !SameValue(s.Get("", name), s.Orig("", name))
}

func (s *ConfigSession) IsOptionModifiedPkg(pkgName, name string) bool {
	s.ensureInit()
	curExp := s.draftCfg.HasExplicitOption(pkgName, name)
	origExp := s.origCfg.HasExplicitOption(pkgName, name)
	if curExp != origExp {
		return true
	}
	if !curExp {
		return false
	}
	return !SameValue(s.Get(pkgName, name), s.Orig(pkgName, name))
}

func (s *ConfigSession) Diff() []OptionDiff {
	s.ensureInit()
	var diffs []OptionDiff

	globalNames := make(map[string]bool, len(s.GlobalOptions))
	for name := range s.GlobalOptions {
		globalNames[name] = true
	}
	for name := range BuildGlobalValues(s.draftCfg) {
		globalNames[name] = true
	}
	for name := range BuildGlobalValues(s.origCfg) {
		globalNames[name] = true
	}
	for _, name := range slices.Sorted(maps.Keys(globalNames)) {
		if !s.IsOptionModifiedGlobal(name) {
			continue
		}
		oldRes, _ := s.origEC.GlobalOption(name)
		newRes, _ := s.curEC.GlobalOption(name)
		diffs = append(diffs, OptionDiff{
			Package:       "",
			Option:        name,
			Old:           s.Orig("", name),
			New:           s.Get("", name),
			OldExplicit:   s.origCfg.HasExplicitOption("", name),
			NewExplicit:   s.draftCfg.HasExplicitOption("", name),
			OldProvenance: oldRes.Provenance,
			NewProvenance: newRes.Provenance,
		})
	}

	pkgNames := make(map[string]bool, len(s.Options))
	for pkg := range s.Options {
		pkgNames[pkg] = true
	}
	for pkg := range s.draftCfg.Entries {
		pkgNames[pkg] = true
	}
	for pkg := range s.origCfg.Entries {
		pkgNames[pkg] = true
	}
	for _, pkg := range slices.Sorted(maps.Keys(pkgNames)) {
		optNames := make(map[string]bool)
		for name, opt := range s.Options[pkg] {
			if opt != nil && !opt.IsGlobal() {
				optNames[name] = true
			}
		}
		if e := s.draftCfg.Entries[pkg]; e != nil {
			for name := range e.Options {
				optNames[name] = true
			}
		}
		if e := s.origCfg.Entries[pkg]; e != nil {
			for name := range e.Options {
				optNames[name] = true
			}
		}
		for _, name := range slices.Sorted(maps.Keys(optNames)) {
			if !s.IsOptionModifiedPkg(pkg, name) {
				continue
			}
			oldRes, _ := s.origEC.PackageOption(pkg, name)
			newRes, _ := s.curEC.PackageOption(pkg, name)
			diffs = append(diffs, OptionDiff{
				Package:       pkg,
				Option:        name,
				Old:           s.Orig(pkg, name),
				New:           s.Get(pkg, name),
				OldExplicit:   s.origCfg.HasExplicitOption(pkg, name),
				NewExplicit:   s.draftCfg.HasExplicitOption(pkg, name),
				OldProvenance: oldRes.Provenance,
				NewProvenance: newRes.Provenance,
				DerivedOwner:  s.derivedOwners[pkg][name],
			})
		}
	}
	return diffs
}

func (s *ConfigSession) PkgHasModified(pkgName string) bool {
	s.ensureInit()
	if isGlobalScope(pkgName) {
		for name := range s.GlobalOptions {
			if s.IsOptionModifiedGlobal(name) {
				return true
			}
		}
		return false
	}
	for name, opt := range s.Options[pkgName] {
		if opt != nil && !opt.IsGlobal() && s.IsOptionModifiedPkg(pkgName, name) {
			return true
		}
	}
	if entries := s.KConfigs[pkgName]; len(entries) > 0 {
		if preset, ok := s.PresetValues[pkgName]; ok && preset != entries[0].SelectedPreset() {
			return true
		}
	}
	return s.MenuconfigRan[pkgName]
}

func (s *ConfigSession) PkgModifiedCount(pkgName string) int {
	s.ensureInit()
	n := 0
	if isGlobalScope(pkgName) {
		for name := range s.GlobalOptions {
			if s.IsOptionModifiedGlobal(name) {
				n++
			}
		}
		return n
	}
	for name, opt := range s.Options[pkgName] {
		if opt != nil && !opt.IsGlobal() && s.IsOptionModifiedPkg(pkgName, name) {
			n++
		}
	}
	return n
}

func (s *ConfigSession) CheckChanges() {
	s.ensureInit()
	s.changesDetected = len(s.Diff()) > 0 || s.ModifiedPresetCount() > 0 || s.Desc != s.OrigDesc || s.KConfigChanged
}

func (s *ConfigSession) HasChanges() bool {
	return s.changesDetected
}

func (s *ConfigSession) SetHasChanges(v bool) {
	s.changesDetected = v
}

func (s *ConfigSession) ModifiedCount() int {
	s.ensureInit()
	n := s.ModifiedPresetCount()
	if s.Desc != s.OrigDesc {
		n++
	}
	for name := range s.GlobalOptions {
		if s.IsOptionModifiedGlobal(name) {
			n++
		}
	}
	for pkgName, opts := range s.Options {
		for name, opt := range opts {
			if opt == nil || opt.IsGlobal() {
				continue
			}
			if s.IsOptionModifiedPkg(pkgName, name) {
				n++
			}
		}
	}
	return n
}

func (s *ConfigSession) CurrentPreset(pkg string) string {
	entries, ok := s.KConfigs[pkg]
	if !ok || len(entries) == 0 {
		return ""
	}
	if v, ok := s.PresetValues[pkg]; ok {
		return v
	}
	return entries[0].SelectedPreset()
}

func (s *ConfigSession) SelectPreset(pkg, name string) {
	if s.PresetValues == nil {
		s.PresetValues = make(map[string]string)
	}
	s.PresetValues[pkg] = name
	if entries := s.KConfigs[pkg]; len(entries) > 0 && name == entries[0].SelectedPreset() {
		delete(s.PresetValues, pkg)
	}
	s.CheckChanges()
}

func (s *ConfigSession) ModifiedPresetCount() int {
	n := 0
	for pkgName, preset := range s.PresetValues {
		if entries := s.KConfigs[pkgName]; len(entries) > 0 && preset != entries[0].SelectedPreset() {
			n++
		}
	}
	return n
}

func (s *ConfigSession) MarkMenuconfigRan(pkg string) {
	if s.MenuconfigRan == nil {
		s.MenuconfigRan = make(map[string]bool)
	}
	s.MenuconfigRan[pkg] = true
	s.changesDetected = true
}

func (s *ConfigSession) Description() string     { return s.Desc }
func (s *ConfigSession) OrigDescription() string { return s.OrigDesc }
func (s *ConfigSession) SetDescription(desc string) {
	s.Desc = desc
	if s.draftCfg != nil {
		s.draftCfg.Description = desc
	}
	s.CheckChanges()
}

func (s *ConfigSession) SelectedToolchain() string {
	s.ensureInit()
	if s.ChipConflict() != "" {
		return ""
	}
	if v, ok := s.Get("", api.ToolchainOptionName).(string); ok && v != "" {
		return v
	}
	return "host"
}

func (s *ConfigSession) SparseValues() map[string]map[string]any {
	s.ensureInit()
	out := make(map[string]map[string]any)
	for pkgName, entry := range s.draftCfg.Entries {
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

func (s *ConfigSession) SparseGlobalValues() map[string]any {
	s.ensureInit()
	out := make(map[string]any)
	if s.draftCfg.Global == nil {
		return out
	}
	if s.draftCfg.Global.Toolchain != "" {
		out[api.ToolchainOptionName] = s.draftCfg.Global.Toolchain
	}
	for name, val := range s.draftCfg.Global.Options {
		if val == nil {
			continue
		}
		out[name] = val
	}
	return out
}

func (s *ConfigSession) ApplyDerivedOptions(derived map[string]map[string]any) {
	s.ApplyDerived(derived, nil)
}

func (s *ConfigSession) setDerivedState(derived map[string]map[string]any, owners map[string]map[string]string, replaceOwners bool) {
	s.derived = cloneNestedAny(derived)
	if owners != nil {
		s.derivedOwners = cloneNestedString(owners)
	} else if replaceOwners {
		s.derivedOwners = make(map[string]map[string]string)
	}
}

func (s *ConfigSession) ApplyDerived(derived map[string]map[string]any, owners map[string]map[string]string) {
	if s == nil {
		return
	}
	s.ensureInit()
	s.setDerivedState(derived, owners, false)
	s.reeval()
}

func (s *ConfigSession) ApplyPreview(p Preview) {
	if s == nil {
		return
	}
	s.ensureInit()
	s.setDerivedState(p.DerivedOptions, p.DerivedOwners, true)
	s.activeChip = p.ActiveChip
	s.reeval()
}

// RefreshDisplayDefaults re-evaluates the session after DisplayDefaults changes.
func (s *ConfigSession) RefreshDisplayDefaults() {
	if s == nil {
		return
	}
	s.ensureInit()
	s.origEC = s.evalConfig(s.origCfg, s.origDerived, s.origDerivedOwn, s.origActiveChip)
	s.curEC = s.evalConfig(s.draftCfg, s.derived, s.derivedOwners, s.activeChip)
	s.CheckChanges()
}

type CommitSnapshotInput struct {
	Description    string
	Values         map[string]map[string]any
	Toolchain      string
	GlobalValues   map[string]any
	DerivedGlobals map[string]bool
	MenuconfigRan  map[string]bool
	PresetValues   map[string]string
	KConfigText    map[string]string
	KConfigs       map[string][]*api.KConfigEntry
}

func CommitSnapshot(base *ConfigFile, snap CommitSnapshotInput, readKConfig func(pkg string, entry *api.KConfigEntry) (string, error)) (*ConfigFile, error) {
	var cfg *ConfigFile
	if base != nil {
		cfg = base.Clone()
	} else {
		cfg = newConfigFile()
	}
	cfg.Description = snap.Description

	configured := make(map[string]bool)
	for pkgName := range cfg.Entries {
		configured[pkgName] = true
	}
	for pkgName := range snap.Values {
		configured[pkgName] = true
	}
	for pkgName := range snap.KConfigs {
		configured[pkgName] = true
	}
	for pkgName := range snap.KConfigText {
		configured[pkgName] = true
	}

	for pkgName := range configured {
		entry := GetEntry(cfg, pkgName)
		entry.Options = snap.Values[pkgName]

		if snap.PresetValues != nil {
			if preset, ok := snap.PresetValues[pkgName]; ok {
				entry.SelectedPreset = preset
			}
		}

		if snap.MenuconfigRan[pkgName] {
			if kconfigs, ok := snap.KConfigs[pkgName]; ok && len(kconfigs) > 0 && readKConfig != nil {
				content, err := readKConfig(pkgName, kconfigs[0])
				if err == nil {
					entry.KConfig = content
				}
			}
		} else if snap.PresetValues != nil {
			if _, presetChanged := snap.PresetValues[pkgName]; presetChanged {
				entry.KConfig = ""
			}
		}

		if text, ok := snap.KConfigText[pkgName]; ok {
			entry.KConfig = text
		}

		SetEntry(cfg, pkgName, entry)
	}

	cfg.Global = &GlobalConfig{Options: make(map[string]any)}
	if !snap.DerivedGlobals[api.ToolchainOptionName] {
		if snap.GlobalValues != nil {
			if tc, ok := snap.GlobalValues[api.ToolchainOptionName].(string); ok {
				cfg.Global.Toolchain = tc
			} else if snap.Toolchain != "" {
				cfg.Global.Toolchain = snap.Toolchain
			}
		} else if snap.Toolchain != "" {
			cfg.Global.Toolchain = snap.Toolchain
		}
	}

	for k, v := range snap.GlobalValues {
		if k == api.ToolchainOptionName || snap.DerivedGlobals[k] {
			continue
		}
		cfg.Global.Options[k] = v
	}

	PruneEmptyEntries(cfg)
	return cfg, nil
}

func (s *ConfigSession) Commit(base *ConfigFile, readKConfig func(pkg string, entry *api.KConfigEntry) (string, error)) (*ConfigFile, error) {
	s.ensureInit()
	return CommitSnapshot(base, CommitSnapshotInput{
		Description:    s.Desc,
		Values:         s.SparseValues(),
		Toolchain:      s.SelectedToolchain(),
		GlobalValues:   s.SparseGlobalValues(),
		DerivedGlobals: s.DerivedGlobalsMap(),
		MenuconfigRan:  s.MenuconfigRan,
		PresetValues:   s.PresetValues,
		KConfigs:       s.KConfigs,
	}, readKConfig)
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
