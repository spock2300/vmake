package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
)

const (
	DefaultUnitName = "default"
	SharedScopeName = "shared"
	MaxExtendsDepth = 8
)

var (
	unitNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	reservedUnits   = map[string]bool{
		"default": true,
		"all":     true,
		"host":    true,
		"global":  true,
		"shared":  true,
	}
)

type SharedConfig struct {
	Global        *GlobalConfig           `json:"global,omitempty"`
	Entries       map[string]*EntryConfig `json:"entries,omitempty"`
	ClearedFields map[string]bool         `json:"-"`
}

func (s *SharedConfig) Clone() *SharedConfig {
	if s == nil {
		return nil
	}
	out := *s
	out.Global = s.Global.Clone()
	out.Entries = cloneEntries(s.Entries, false)
	out.ClearedFields = maps.Clone(s.ClearedFields)
	return &out
}

func (s *SharedConfig) IsEmpty() bool {
	if s == nil {
		return true
	}
	return (s.Global == nil || s.Global.IsEmpty()) && len(s.Entries) == 0 && len(s.ClearedFields) == 0
}

func (s *SharedConfig) UnmarshalJSON(data []byte) error {
	rawMap, err := unmarshalRawObject(data)
	if err != nil || rawMap == nil {
		return err
	}
	if err := rejectUnknownFields(rawMap, "unknown field %q in shared configuration", "global", "entries"); err != nil {
		return err
	}
	*s = SharedConfig{Entries: make(map[string]*EntryConfig)}
	if err := unmarshalClearable(rawMap, &s.ClearedFields, "global", "shared global", &s.Global); err != nil {
		return err
	}
	return unmarshalClearableEntries(rawMap, &s.ClearedFields, "shared entries", &s.Entries)
}

func (s *SharedConfig) MarshalJSON() ([]byte, error) {
	m := make(map[string]any)
	putClearable(m, s.ClearedFields, "global", s.Global != nil && !s.Global.IsEmpty(), s.Global)
	putClearable(m, s.ClearedFields, "entries", len(s.Entries) > 0, s.Entries)
	return json.Marshal(m)
}

func ValidateUnitName(name string) error {
	if reservedUnits[name] {
		return fmt.Errorf("unit name %q is reserved (cannot use default, all, host, global, or shared)", name)
	}
	if !unitNamePattern.MatchString(name) {
		return fmt.Errorf("invalid unit name %q (must match ^[a-z][a-z0-9_-]{0,31}$)", name)
	}
	return nil
}

type UnitConfig struct {
	Extends       string                  `json:"extends,omitempty"`
	Root          string                  `json:"root,omitempty"`
	Roots         []string                `json:"roots,omitempty"`
	Install       *bool                   `json:"install,omitempty"`
	Global        *GlobalConfig           `json:"global,omitempty"`
	Entries       map[string]*EntryConfig `json:"entries,omitempty"`
	ClearedFields map[string]bool         `json:"-"`
}

func (u *UnitConfig) RootOverrides() []string {
	if u == nil {
		return nil
	}
	return collectRootOverrides(u.Root, u.Roots)
}

func (u *UnitConfig) Clone() *UnitConfig {
	if u == nil {
		return nil
	}
	out := *u
	out.Roots = slices.Clone(u.Roots)
	if u.Install != nil {
		v := *u.Install
		out.Install = &v
	}
	out.Global = u.Global.Clone()
	out.Entries = cloneEntries(u.Entries, false)
	out.ClearedFields = maps.Clone(u.ClearedFields)
	return &out
}

func (u *UnitConfig) UnmarshalJSON(data []byte) error {
	rawMap, err := unmarshalRawObject(data)
	if err != nil || rawMap == nil {
		return err
	}
	if err := rejectUnknownFields(rawMap, "unknown field %q in unit configuration",
		"extends", "root", "roots", "install", "global", "entries"); err != nil {
		return err
	}

	*u = UnitConfig{Entries: make(map[string]*EntryConfig)}
	if err := unmarshalClearable(rawMap, &u.ClearedFields, "extends", "unit extends", &u.Extends); err != nil {
		return err
	}
	if err := unmarshalClearable(rawMap, &u.ClearedFields, "root", "unit root", &u.Root); err != nil {
		return err
	}
	if err := unmarshalClearable(rawMap, &u.ClearedFields, "roots", "unit roots", &u.Roots); err != nil {
		return err
	}
	if err := unmarshalClearable(rawMap, &u.ClearedFields, "install", "unit install", &u.Install); err != nil {
		return err
	}
	if err := unmarshalClearable(rawMap, &u.ClearedFields, "global", "unit global", &u.Global); err != nil {
		return err
	}
	return unmarshalClearableEntries(rawMap, &u.ClearedFields, "unit entries", &u.Entries)
}

func (u *UnitConfig) MarshalJSON() ([]byte, error) {
	m := make(map[string]any)
	putClearable(m, u.ClearedFields, "extends", u.Extends != "", u.Extends)
	putClearable(m, u.ClearedFields, "root", u.Root != "", u.Root)
	putClearable(m, u.ClearedFields, "roots", len(u.Roots) > 0, u.Roots)
	var installVal bool
	if u.Install != nil {
		installVal = *u.Install
	}
	putClearable(m, u.ClearedFields, "install", u.Install != nil, installVal)
	putClearable(m, u.ClearedFields, "global", u.Global != nil && !u.Global.IsEmpty(), u.Global)
	putClearable(m, u.ClearedFields, "entries", len(u.Entries) > 0, u.Entries)
	return json.Marshal(m)
}

func isJSONNull(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "null"
}

func unmarshalEntriesMap(raw json.RawMessage) (map[string]*EntryConfig, error) {
	rawEntries, err := unmarshalRawObject(raw)
	if err != nil {
		return nil, err
	}
	entries := make(map[string]*EntryConfig, len(rawEntries))
	for _, name := range slices.Sorted(maps.Keys(rawEntries)) {
		rawEntry := rawEntries[name]
		if isJSONNull(rawEntry) {
			entries[name] = nil
			continue
		}
		var entry EntryConfig
		if err := json.Unmarshal(rawEntry, &entry); err != nil {
			return nil, fmt.Errorf("entry %q: %w", name, err)
		}
		entries[name] = &entry
	}
	return entries, nil
}

type tierSourceMap struct {
	global   map[string]Provenance
	entryOpt map[string]map[string]Provenance
}

func newTierSourceMap() tierSourceMap {
	return tierSourceMap{
		global:   make(map[string]Provenance),
		entryOpt: make(map[string]map[string]Provenance),
	}
}

func (p *tierSourceMap) recordEntryOpt(pkg, opt string, src Provenance) {
	if p == nil {
		return
	}
	if p.entryOpt[pkg] == nil {
		p.entryOpt[pkg] = make(map[string]Provenance)
	}
	p.entryOpt[pkg][opt] = src
}

type ResolvedUnit struct {
	Name      string
	Roots     []string
	Install   bool
	Config    *ConfigFile
	Inherited []ConfigTier
	Leaf      *ConfigFile
	Tiers     []ConfigTier
	Extends   string
}

func (u *ResolvedUnit) EntryOnlyFromShared(pkgName string) bool {
	if u == nil {
		return false
	}
	hasShared := false
	for _, tier := range u.Tiers {
		if tier.Config == nil {
			continue
		}
		if e := tier.Config.Entries[pkgName]; e != nil && len(e.Options) > 0 {
			if tier.Source == ProvenanceShared {
				hasShared = true
			} else {
				return false
			}
		}
	}
	return hasShared
}

func (u *ResolvedUnit) GlobalOptionOnlyFromShared(name string) bool {
	if u == nil {
		return false
	}
	for _, tier := range slices.Backward(u.Tiers) {
		if tier.Config == nil || tier.Config.Global == nil {
			continue
		}
		if _, ok := tier.Config.Global.Options[name]; ok {
			return tier.Source == ProvenanceShared
		}
	}
	return false
}

type ResolvedProjectConfig struct {
	basis     *configBasis
	MultiUnit bool
	Path      string
	Selector  string
	Leaf      *ConfigFile
	Shared    *ResolvedUnit
	Units     []*ResolvedUnit
	UnitMap   map[string]*ResolvedUnit
	UnitOrder []string
}

func (r *ResolvedProjectConfig) UnitNames() []string {
	if r == nil {
		return nil
	}
	return append([]string(nil), r.UnitOrder...)
}

type loadedChainFile struct {
	selector string
	cfg      *ConfigFile
}

type multiChain struct {
	files []loadedChainFile
}

func ResolveProjectConfig(projectDir, configPath string, leaf *ConfigFile) (*ResolvedProjectConfig, error) {
	return (&configBasis{root: projectDir}).resolve(configPath, leaf)
}

func (b *configBasis) resolve(configPath string, leaf *ConfigFile) (*ResolvedProjectConfig, error) {
	if leaf == nil {
		leaf = newConfigFile()
	}
	sel := selectorFromPath(b.root, configPath)
	isMulti, err := detectConfigKind(sel, leaf)
	if err != nil {
		return nil, err
	}

	if !isMulti {
		unit, err := b.resolveSingleUnit(sel, leaf)
		if err != nil {
			return nil, err
		}
		return &ResolvedProjectConfig{
			basis:     b,
			MultiUnit: false,
			Path:      configPath,
			Selector:  sel,
			Leaf:      leaf,
			Units:     []*ResolvedUnit{unit},
			UnitMap:   map[string]*ResolvedUnit{DefaultUnitName: unit},
			UnitOrder: []string{DefaultUnitName},
		}, nil
	}

	chain, err := b.loadMultiChain(sel, leaf, 0, map[string]bool{})
	if err != nil {
		return nil, err
	}

	activeUnits := make(map[string]bool)
	for _, f := range chain.files {
		for name, u := range f.cfg.Units {
			if err := ValidateUnitName(name); err != nil {
				return nil, fmt.Errorf("config %s: %w", f.selector, err)
			}
			if u == nil {
				delete(activeUnits, name)
			} else {
				activeUnits[name] = true
			}
		}
	}
	if len(activeUnits) == 0 {
		return nil, fmt.Errorf("config %s: multi-unit configuration has no active units", sel)
	}

	unitNames := slices.Sorted(maps.Keys(activeUnits))

	res := &ResolvedProjectConfig{
		basis:     b,
		MultiUnit: true,
		Path:      configPath,
		Selector:  sel,
		Leaf:      leaf,
		Shared:    b.resolveSharedScope(chain),
		Units:     make([]*ResolvedUnit, 0, len(unitNames)),
		UnitMap:   make(map[string]*ResolvedUnit, len(unitNames)),
		UnitOrder: unitNames,
	}

	for _, name := range unitNames {
		unit, err := b.resolveOneUnit(chain, name)
		if err != nil {
			return nil, err
		}
		res.Units = append(res.Units, unit)
		res.UnitMap[name] = unit
	}

	return res, nil
}

func selectorFromPath(projectDir, configPath string) string {
	if projectDir == "" || configPath == "" {
		return configPath
	}
	rel, err := filepath.Rel(projectDir, configPath)
	if err != nil {
		return filepath.ToSlash(configPath)
	}
	return filepath.ToSlash(rel)
}

func validateMultiUnitTopLevel(sel string, cfg *ConfigFile) error {
	if cfg.Root != "" || len(cfg.Roots) > 0 || cfg.ClearedFields["root"] || cfg.ClearedFields["roots"] {
		return fmt.Errorf("config %s: multi-unit configuration must not declare top-level root or roots", sel)
	}
	if (cfg.Global != nil && !cfg.Global.IsEmpty()) || cfg.ClearedFields["global"] {
		return fmt.Errorf("config %s: multi-unit configuration must not declare top-level global; declare it inside each unit or use extends", sel)
	}
	if len(cfg.Entries) > 0 || cfg.ClearedFields["entries"] {
		return fmt.Errorf("config %s: multi-unit configuration must not declare top-level entries; declare them inside each unit or use extends", sel)
	}
	return nil
}

func detectConfigKind(sel string, leaf *ConfigFile) (bool, error) {
	if leaf.HasUnitsField {
		if len(leaf.Units) == 0 {
			return false, fmt.Errorf("config %s: units map must not be empty", sel)
		}
		if err := validateMultiUnitTopLevel(sel, leaf); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func (b *configBasis) resolveSingleUnit(sel string, leaf *ConfigFile) (*ResolvedUnit, error) {
	var inheritedTiers []ConfigTier
	if leaf.Extends != "" {
		visited := map[string]bool{sel: true}
		parent, err := b.resolveSingleFileChain(leaf.Extends, 1, visited)
		if err != nil {
			return nil, err
		}
		inheritedTiers = append(inheritedTiers, ConfigTier{
			Source: ProvenanceExtends,
			Config: parent,
		})
	}
	leafCopy := leaf.Clone()
	tiers := leafTiers(inheritedTiers, leafCopy)
	eff, _ := foldEvalTiers(tiers, nil)
	eff.Description = leaf.Description
	return &ResolvedUnit{
		Name:      DefaultUnitName,
		Roots:     eff.RootOverrides(),
		Install:   true,
		Config:    eff,
		Inherited: inheritedTiers,
		Leaf:      leafCopy,
		Tiers:     tiers,
		Extends:   leaf.Extends,
	}, nil
}

func (b *configBasis) resolveSingleFileChain(ref string, depth int, visited map[string]bool) (*ConfigFile, error) {
	sel, cfg, err := b.parent(ref, depth, visited)
	if err != nil {
		return nil, err
	}
	if cfg.HasUnitsField {
		return nil, fmt.Errorf("extends %q: single-unit configuration cannot extend multi-unit configuration %s", ref, sel)
	}
	nextVisited := maps.Clone(visited)
	nextVisited[sel] = true
	if cfg.Extends == "" {
		eff := newConfigFile()
		applyLayerData(eff, configLayerData(cfg), ProvenanceExtends, nil)
		return eff, nil
	}
	parent, err := b.resolveSingleFileChain(cfg.Extends, depth+1, nextVisited)
	if err != nil {
		return nil, err
	}
	eff := parent.Clone()
	applyLayerData(eff, configLayerData(cfg), ProvenanceExtends, nil)
	return eff, nil
}

func (b *configBasis) resolveMultiFileChain(ref string, depth int, visited map[string]bool) (*multiChain, error) {
	sel, cfg, err := b.parent(ref, depth, visited)
	if err != nil {
		return nil, err
	}
	if !cfg.HasUnitsField {
		return nil, fmt.Errorf("extends %q: multi-unit configuration cannot extend single-unit configuration %s", ref, sel)
	}
	if err := validateMultiUnitTopLevel(sel, cfg); err != nil {
		return nil, err
	}
	return b.loadMultiChain(sel, cfg, depth, visited)
}

func (b *configBasis) loadMultiChain(sel string, leaf *ConfigFile, depth int, visited map[string]bool) (*multiChain, error) {
	if depth > MaxExtendsDepth {
		return nil, fmt.Errorf("config extends chain exceeds maximum depth of %d", MaxExtendsDepth)
	}
	if visited[sel] {
		return nil, fmt.Errorf("circular config extends detected involving %s", sel)
	}
	nextVisited := maps.Clone(visited)
	nextVisited[sel] = true

	var files []loadedChainFile
	if leaf.Extends != "" {
		parent, err := b.resolveMultiFileChain(leaf.Extends, depth+1, nextVisited)
		if err != nil {
			return nil, err
		}
		files = append(files, parent.files...)
	}
	files = append(files, loadedChainFile{
		selector: sel,
		cfg:      leaf,
	})

	return &multiChain{
		files: files,
	}, nil
}

func sharedToConfigFile(cfg *ConfigFile) *ConfigFile {
	cf := newConfigFile()
	if cfg == nil {
		return cf
	}
	if cfg.ClearedFields["shared"] {
		cf.ClearedFields = map[string]bool{"global": true, "entries": true}
		return cf
	}
	if cfg.Shared != nil {
		if cfg.Shared.Global != nil {
			cf.Global = cfg.Shared.Global.Clone()
		}
		if cfg.Shared.Entries != nil {
			cf.Entries = cloneEntries(cfg.Shared.Entries, true)
		}
		cf.ClearedFields = maps.Clone(cfg.Shared.ClearedFields)
	}
	return cf
}

func (b *configBasis) resolveSharedScope(chain *multiChain) *ResolvedUnit {
	var inheritedTiers []ConfigTier
	if chain != nil && len(chain.files) > 1 {
		parentEff := newConfigFile()
		applyChainShared(parentEff, &multiChain{files: chain.files[:len(chain.files)-1]})
		if (parentEff.Global != nil && !parentEff.Global.IsEmpty()) || len(parentEff.Entries) > 0 {
			inheritedTiers = append(inheritedTiers, ConfigTier{
				Source: ProvenanceExtends,
				Config: parentEff,
			})
		}
	}
	var leafCfg *ConfigFile
	if chain != nil && len(chain.files) > 0 {
		leafCfg = sharedToConfigFile(chain.files[len(chain.files)-1].cfg)
	} else {
		leafCfg = newConfigFile()
	}
	tiers := leafTiersForScope(SharedScopeName, inheritedTiers, leafCfg)
	eff, _ := foldEvalTiers(tiers, nil)
	return &ResolvedUnit{
		Name:      SharedScopeName,
		Config:    eff,
		Inherited: inheritedTiers,
		Leaf:      leafCfg,
		Tiers:     tiers,
	}
}

func unitToConfigFile(u *UnitConfig) *ConfigFile {
	if u == nil {
		return nil
	}
	cf := newConfigFile()
	cf.Root = u.Root
	cf.Roots = slices.Clone(u.Roots)
	if u.Global != nil {
		cf.Global = u.Global.Clone()
	}
	if u.Entries != nil {
		cf.Entries = cloneEntries(u.Entries, false)
	}
	cf.ClearedFields = maps.Clone(u.ClearedFields)
	return cf
}

func (b *configBasis) resolveOneUnit(chain *multiChain, unitName string) (*ResolvedUnit, error) {
	var inheritedTiers []ConfigTier

	sharedEff := newConfigFile()
	applyChainShared(sharedEff, chain)
	if (sharedEff.Global != nil && !sharedEff.Global.IsEmpty()) || len(sharedEff.Entries) > 0 {
		inheritedTiers = append(inheritedTiers, ConfigTier{
			Source: ProvenanceShared,
			Config: sharedEff,
		})
	}

	unitExtends := ""
	unitExtendsFromSelector := ""
	for _, f := range chain.files {
		u, ok := f.cfg.Units[unitName]
		if !ok {
			continue
		}
		if u == nil {
			unitExtends = ""
			unitExtendsFromSelector = ""
			continue
		}
		if u.ClearedFields["extends"] {
			unitExtends = ""
			unitExtendsFromSelector = ""
		} else if u.Extends != "" {
			unitExtends = u.Extends
			unitExtendsFromSelector = f.selector
		}
	}

	if unitExtends != "" {
		visited := map[string]bool{}
		for _, f := range chain.files {
			visited[f.selector] = true
		}
		extCfg, err := b.resolveSingleFileChain(unitExtends, 1, visited)
		if err != nil {
			return nil, fmt.Errorf("config %s: unit %q: %w", unitExtendsFromSelector, unitName, err)
		}
		inheritedTiers = append(inheritedTiers, ConfigTier{
			Source: ProvenanceExtends,
			Config: extCfg,
		})
	}

	install := true
	leafIdx := len(chain.files) - 1
	startIdx := 0
	for i, f := range chain.files {
		if u, ok := f.cfg.Units[unitName]; ok && u == nil {
			startIdx = i + 1
		}
	}

	var leafTier ConfigTier
	for i := startIdx; i < len(chain.files); i++ {
		f := chain.files[i]
		u, ok := f.cfg.Units[unitName]
		if !ok || u == nil {
			continue
		}
		if u.ClearedFields["install"] {
			install = true
		} else if u.Install != nil {
			install = *u.Install
		}
		if i == leafIdx {
			leafTier = ConfigTier{
				Source: ProvenanceUnit,
				Config: unitToConfigFile(u),
			}
		} else {
			inheritedTiers = append(inheritedTiers, ConfigTier{
				Source: ProvenanceExtends,
				Config: unitToConfigFile(u),
			})
		}
	}

	tiers := inheritedTiers
	if leafTier.Config != nil {
		tiers = leafTiers(inheritedTiers, leafTier.Config)
	}
	eff, _ := foldEvalTiers(tiers, nil)

	roots := eff.RootOverrides()
	if len(roots) == 0 {
		leafSel := chain.files[leafIdx].selector
		return nil, fmt.Errorf("config %s: unit %q has no root or roots configured", leafSel, unitName)
	}

	return &ResolvedUnit{
		Name:      unitName,
		Roots:     roots,
		Install:   install,
		Config:    eff,
		Inherited: inheritedTiers,
		Leaf:      leafTier.Config,
		Tiers:     tiers,
		Extends:   unitExtends,
	}, nil
}

type layerFields struct {
	root    string
	roots   []string
	global  *GlobalConfig
	entries map[string]*EntryConfig
	cleared map[string]bool
}

func configLayerData(c *ConfigFile) layerFields {
	if c == nil {
		return layerFields{}
	}
	return layerFields{
		root:    c.Root,
		roots:   c.Roots,
		global:  c.Global,
		entries: c.Entries,
		cleared: c.ClearedFields,
	}
}

func sharedLayerData(s *SharedConfig) layerFields {
	if s == nil {
		return layerFields{}
	}
	return layerFields{
		global:  s.Global,
		entries: s.Entries,
		cleared: s.ClearedFields,
	}
}

func applyChainShared(dst *ConfigFile, chain *multiChain) {
	if chain == nil {
		return
	}
	for _, f := range chain.files {
		if f.cfg == nil {
			continue
		}
		if f.cfg.ClearedFields["shared"] {
			dst.Global = &GlobalConfig{Options: make(map[string]any)}
			dst.Entries = make(map[string]*EntryConfig)
			continue
		}
		if f.cfg.Shared != nil {
			applyLayerData(dst, sharedLayerData(f.cfg.Shared), ProvenanceShared, nil)
		}
	}
}

func applyLayerData(dst *ConfigFile, layer layerFields, src Provenance, prov *tierSourceMap) {
	if layer.cleared["root"] {
		dst.Root = ""
	}
	if layer.cleared["roots"] {
		dst.Roots = nil
	}
	if layer.root != "" {
		dst.Root = layer.root
		dst.Roots = nil
	}
	if len(layer.roots) > 0 {
		dst.Roots = append([]string(nil), layer.roots...)
		dst.Root = ""
	}
	if layer.cleared["global"] {
		dst.Global = &GlobalConfig{Options: make(map[string]any)}
		if prov != nil {
			for k := range prov.global {
				prov.global[k] = ProvenanceCleared
			}
		}
	} else if layer.global != nil {
		applyGlobalLayer(dst, layer.global, src, prov)
	}
	if layer.cleared["entries"] {
		dst.Entries = make(map[string]*EntryConfig)
		if prov != nil {
			for pkg := range prov.entryOpt {
				for opt := range prov.entryOpt[pkg] {
					prov.entryOpt[pkg][opt] = ProvenanceCleared
				}
			}
		}
	} else {
		applyEntriesLayer(dst, layer.entries, src, prov)
	}
}

func applyOptionsLayer(dst, srcOpts map[string]any, clearAll bool, src Provenance, record func(string, Provenance)) {
	if clearAll {
		for k := range dst {
			delete(dst, k)
			record(k, ProvenanceCleared)
		}
	}
	for k, v := range srcOpts {
		if v == nil {
			delete(dst, k)
			record(k, ProvenanceCleared)
			continue
		}
		dst[k] = v
		record(k, src)
	}
}

func applyGlobalLayer(dst *ConfigFile, g *GlobalConfig, src Provenance, prov *tierSourceMap) {
	if dst.Global == nil {
		dst.Global = &GlobalConfig{Options: make(map[string]any)}
	}
	if dst.Global.Options == nil {
		dst.Global.Options = make(map[string]any)
	}
	record := func(k string, p Provenance) {
		if prov != nil {
			prov.global[k] = p
		}
	}
	if g.ClearedFields["toolchain"] {
		dst.Global.Toolchain = ""
		record(api.ToolchainOptionName, ProvenanceCleared)
	} else if g.Toolchain != "" {
		dst.Global.Toolchain = g.Toolchain
		record(api.ToolchainOptionName, src)
	}
	applyOptionsLayer(dst.Global.Options, g.Options, g.ClearedFields["options"], src, record)
}

func applyEntriesLayer(dst *ConfigFile, entries map[string]*EntryConfig, src Provenance, prov *tierSourceMap) {
	if dst.Entries == nil {
		dst.Entries = make(map[string]*EntryConfig)
	}
	for pkg, entry := range entries {
		if entry == nil {
			delete(dst.Entries, pkg)
			if prov != nil {
				for opt := range prov.entryOpt[pkg] {
					prov.entryOpt[pkg][opt] = ProvenanceCleared
				}
			}
			continue
		}
		dstEntry := dst.Entries[pkg]
		if dstEntry == nil {
			dstEntry = newEntryConfig()
			dst.Entries[pkg] = dstEntry
		}
		if dstEntry.Options == nil {
			dstEntry.Options = make(map[string]any)
		}
		if entry.ClearedFields["kconfig"] {
			dstEntry.KConfig = ""
		} else if entry.KConfig != "" {
			dstEntry.KConfig = entry.KConfig
		}
		if entry.ClearedFields["selected_preset"] {
			dstEntry.SelectedPreset = ""
		} else if entry.SelectedPreset != "" {
			dstEntry.SelectedPreset = entry.SelectedPreset
		}
		applyOptionsLayer(dstEntry.Options, entry.Options, entry.ClearedFields["options"], src, func(k string, p Provenance) {
			prov.recordEntryOpt(pkg, k, p)
		})
	}
}

func parseUnitQualifiedKey(keyPart, flagKind, fullFlag, expected string) (unitName, pkgName, optName string, err error) {
	if rest, ok := strings.CutPrefix(keyPart, "@"); ok {
		uName, remainder, hasColon := strings.Cut(rest, ":")
		if !hasColon || uName == "" || remainder == "" {
			return "", "", "", fmt.Errorf("invalid unit-qualified %s flag %q (expected %s)", flagKind, fullFlag, expected)
		}
		unitName = uName
		keyPart = remainder
	}
	pkgName, optName, err = parsePkgOptKey(keyPart, flagKind, fullFlag)
	if err != nil {
		return "", "", "", err
	}
	return unitName, pkgName, optName, nil
}

func ParseUnitSetFlag(flag string) (unitName, pkgName, optName, rawVal string, err error) {
	keyPart, rawVal, ok := strings.Cut(flag, "=")
	if !ok {
		return "", "", "", "", fmt.Errorf("missing '=' in --set flag: %s", flag)
	}
	if keyPart == "" {
		return "", "", "", "", fmt.Errorf("empty option name in --set flag: %s", flag)
	}
	unitName, pkgName, optName, err = parseUnitQualifiedKey(keyPart, "--set", flag, "@<unit>:<opt>=<val> or @<unit>:<pkg>:<opt>=<val>")
	if err != nil {
		return "", "", "", "", err
	}
	return unitName, pkgName, optName, rawVal, nil
}

func ParseUnitUnsetFlag(flag string) (unitName, pkgName, optName string, err error) {
	trimmed := strings.TrimSpace(flag)
	if trimmed == "" {
		return "", "", "", fmt.Errorf("empty option name in --unset flag")
	}
	if strings.Contains(trimmed, "=") {
		return "", "", "", fmt.Errorf("unexpected '=' in --unset flag: %s (expected [@unit:][pkg:]option)", flag)
	}
	return parseUnitQualifiedKey(trimmed, "--unset", flag, "@<unit>:<opt> or @<unit>:<pkg>:<opt>")
}

func parsePkgOptKey(keyPart, flagKind, fullFlag string) (pkgName, optName string, err error) {
	pkgName, optName, hasColon := strings.Cut(keyPart, ":")
	if !hasColon {
		if strings.Contains(keyPart, "/") {
			return "", "", fmt.Errorf("invalid format in %s flag: %s (use '<pkg>:<option>')", flagKind, fullFlag)
		}
		return "", keyPart, nil
	}
	if pkgName == "" || optName == "" || strings.Contains(optName, ":") {
		return "", "", fmt.Errorf("invalid format in %s flag: %s (expected <pkg>:<option>)", flagKind, fullFlag)
	}
	if err := api.ValidatePackageRef(pkgName); err != nil {
		return "", "", fmt.Errorf("invalid package in %s flag %q: %w", flagKind, fullFlag, err)
	}
	return pkgName, optName, nil
}

func LoadResolvedProjectWithOverride(projectDir, overrideRef string) (*ResolvedProjectConfig, string, error) {
	cfg, b, err := loadConfigBasis(projectDir, overrideRef)
	path := b.selection.path
	if err != nil {
		return nil, path, err
	}
	resolved, err := b.resolve(path, cfg)
	if err != nil {
		return nil, path, err
	}
	return resolved, path, nil
}

func ValidateProjectConfigFiles(projectDir string) []ProjectConfigInfo {
	configs, err := ListProjectConfigs(projectDir)
	if err != nil {
		return []ProjectConfigInfo{{Name: ConfigsDirName, Error: err}}
	}
	for i := range configs {
		if configs[i].Error != nil || configs[i].Unsaved {
			continue
		}
		cfg, _, readErr := readProjectConfig(projectDir, configs[i].Path, false)
		if readErr != nil {
			configs[i].Error = readErr
			continue
		}
		resolved, resErr := ResolveProjectConfig(projectDir, configs[i].Path, cfg)
		if resErr != nil {
			configs[i].Error = resErr
			continue
		}
		var allRoots []string
		for _, u := range resolved.Units {
			for _, r := range u.Roots {
				if !slices.Contains(allRoots, r) {
					allRoots = append(allRoots, r)
				}
			}
		}
		configs[i].Roots = allRoots
	}
	return configs
}

func CollectAllConfigRoots(projectDir string) []string {
	infos := ValidateProjectConfigFiles(projectDir)
	var roots []string
	for _, info := range infos {
		if info.Error != nil {
			continue
		}
		for _, r := range info.Roots {
			if r != "" && !slices.Contains(roots, r) {
				roots = append(roots, r)
			}
		}
	}
	return roots
}

func (c *ConfigFile) SetUnitOption(unitName, pkg, name string, val any) {
	if s, ok := c.optionScope(unitName, true); ok {
		s.set(pkg, name, val)
	}
}

func (c *ConfigFile) UnsetUnitOption(unitName, pkg, name string, writeNullMask bool) {
	if c == nil {
		return
	}
	if unitName != "" && unitName != SharedScopeName && !writeNullMask {
		if c.Units == nil {
			c.Units = make(map[string]*UnitConfig)
		}
		c.HasUnitsField = true
	}
	if s, ok := c.optionScope(unitName, writeNullMask); ok {
		s.unset(pkg, name, writeNullMask)
	}
}

func (c *ConfigFile) HasUnitExplicitOption(unitName, pkg, name string) bool {
	if unitName == "" {
		return c.HasExplicitOption(pkg, name)
	}
	s, ok := c.optionScope(unitName, false)
	if !ok {
		return false
	}
	_, explicit, cleared := s.keyState(pkg, name)
	return explicit || cleared
}

func (c *ConfigFile) IsMultiUnit() bool {
	return c != nil && (c.HasUnitsField || len(c.Units) > 0)
}
