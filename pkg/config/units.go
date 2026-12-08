package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
)

const (
	DefaultUnitName = "default"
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
	if s.Global != nil {
		out.Global = s.Global.Clone()
	}
	if s.Entries != nil {
		out.Entries = make(map[string]*EntryConfig, len(s.Entries))
		for k, e := range s.Entries {
			out.Entries[k] = e.Clone()
		}
	}
	if s.ClearedFields != nil {
		out.ClearedFields = maps.Clone(s.ClearedFields)
	}
	return &out
}

func (s *SharedConfig) IsEmpty() bool {
	if s == nil {
		return true
	}
	return (s.Global == nil || s.Global.IsEmpty()) && len(s.Entries) == 0 && len(s.ClearedFields) == 0
}

func (s *SharedConfig) UnmarshalJSON(data []byte) error {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		return err
	}
	if rawMap == nil {
		return nil
	}
	for k := range rawMap {
		if k != "global" && k != "entries" {
			return fmt.Errorf("unknown field %q in shared configuration", k)
		}
	}
	*s = SharedConfig{Entries: make(map[string]*EntryConfig)}
	markCleared := func(field string) {
		if s.ClearedFields == nil {
			s.ClearedFields = make(map[string]bool)
		}
		s.ClearedFields[field] = true
	}
	if raw, ok := rawMap["global"]; ok {
		if isJSONNull(raw) {
			markCleared("global")
		} else {
			var g GlobalConfig
			if err := json.Unmarshal(raw, &g); err != nil {
				return fmt.Errorf("shared global: %w", err)
			}
			s.Global = &g
		}
	}
	if raw, ok := rawMap["entries"]; ok {
		if isJSONNull(raw) {
			markCleared("entries")
		} else {
			entries, err := unmarshalEntriesMap(raw, true)
			if err != nil {
				return fmt.Errorf("shared entries: %w", err)
			}
			s.Entries = entries
		}
	}
	return nil
}

func (s *SharedConfig) MarshalJSON() ([]byte, error) {
	m := make(map[string]any)
	if s.ClearedFields["global"] {
		m["global"] = nil
	} else if s.Global != nil && !s.Global.IsEmpty() {
		m["global"] = s.Global
	}
	if s.ClearedFields["entries"] {
		m["entries"] = nil
	} else if len(s.Entries) > 0 {
		m["entries"] = s.Entries
	}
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
	var out []string
	if r := strings.TrimSpace(u.Root); r != "" {
		out = append(out, r)
	}
	for _, raw := range u.Roots {
		if r := strings.TrimSpace(raw); r != "" && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

func (u *UnitConfig) Clone() *UnitConfig {
	if u == nil {
		return nil
	}
	out := *u
	if u.Roots != nil {
		out.Roots = append([]string(nil), u.Roots...)
	}
	if u.Install != nil {
		v := *u.Install
		out.Install = &v
	}
	if u.Global != nil {
		out.Global = u.Global.Clone()
	}
	if u.Entries != nil {
		out.Entries = make(map[string]*EntryConfig, len(u.Entries))
		for k, e := range u.Entries {
			out.Entries[k] = e.Clone()
		}
	}
	if u.ClearedFields != nil {
		out.ClearedFields = maps.Clone(u.ClearedFields)
	}
	return &out
}

func (u *UnitConfig) UnmarshalJSON(data []byte) error {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		return err
	}
	if rawMap == nil {
		return nil
	}
	allowed := map[string]bool{
		"extends": true,
		"root":    true,
		"roots":   true,
		"install": true,
		"global":  true,
		"entries": true,
	}
	for k := range rawMap {
		if !allowed[k] {
			return fmt.Errorf("unknown field %q in unit configuration", k)
		}
	}

	*u = UnitConfig{
		Entries: make(map[string]*EntryConfig),
	}
	markCleared := func(field string) {
		if u.ClearedFields == nil {
			u.ClearedFields = make(map[string]bool)
		}
		u.ClearedFields[field] = true
	}

	if raw, ok := rawMap["extends"]; ok {
		if isJSONNull(raw) {
			markCleared("extends")
		} else if err := json.Unmarshal(raw, &u.Extends); err != nil {
			return fmt.Errorf("unit extends: %w", err)
		}
	}
	if raw, ok := rawMap["root"]; ok {
		if isJSONNull(raw) {
			markCleared("root")
		} else if err := json.Unmarshal(raw, &u.Root); err != nil {
			return fmt.Errorf("unit root: %w", err)
		}
	}
	if raw, ok := rawMap["roots"]; ok {
		if isJSONNull(raw) {
			markCleared("roots")
		} else if err := json.Unmarshal(raw, &u.Roots); err != nil {
			return fmt.Errorf("unit roots: %w", err)
		}
	}
	if raw, ok := rawMap["install"]; ok {
		if isJSONNull(raw) {
			markCleared("install")
		} else {
			var v bool
			if err := json.Unmarshal(raw, &v); err != nil {
				return fmt.Errorf("unit install: %w", err)
			}
			u.Install = &v
		}
	}
	if raw, ok := rawMap["global"]; ok {
		if isJSONNull(raw) {
			markCleared("global")
		} else {
			var g GlobalConfig
			if err := json.Unmarshal(raw, &g); err != nil {
				return fmt.Errorf("unit global: %w", err)
			}
			u.Global = &g
		}
	}
	if raw, ok := rawMap["entries"]; ok {
		if isJSONNull(raw) {
			markCleared("entries")
		} else {
			entries, err := unmarshalEntriesMap(raw, true)
			if err != nil {
				return fmt.Errorf("unit entries: %w", err)
			}
			u.Entries = entries
		}
	}
	return nil
}

func (u *UnitConfig) MarshalJSON() ([]byte, error) {
	m := make(map[string]any)
	if u.ClearedFields["extends"] {
		m["extends"] = nil
	} else if u.Extends != "" {
		m["extends"] = u.Extends
	}
	if u.ClearedFields["root"] {
		m["root"] = nil
	} else if u.Root != "" {
		m["root"] = u.Root
	}
	if u.ClearedFields["roots"] {
		m["roots"] = nil
	} else if len(u.Roots) > 0 {
		m["roots"] = u.Roots
	}
	if u.ClearedFields["install"] {
		m["install"] = nil
	} else if u.Install != nil {
		m["install"] = *u.Install
	}
	if u.ClearedFields["global"] {
		m["global"] = nil
	} else if u.Global != nil && !u.Global.IsEmpty() {
		m["global"] = u.Global
	}
	if u.ClearedFields["entries"] {
		m["entries"] = nil
	} else if len(u.Entries) > 0 {
		m["entries"] = u.Entries
	}
	return json.Marshal(m)
}

func isJSONNull(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "null"
}

func unmarshalEntriesMap(raw json.RawMessage, strict bool) (map[string]*EntryConfig, error) {
	var rawEntries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawEntries); err != nil {
		return nil, err
	}
	entries := make(map[string]*EntryConfig, len(rawEntries))
	for name, rawEntry := range rawEntries {
		if isJSONNull(rawEntry) {
			entries[name] = nil
			continue
		}
		var entry EntryConfig
		if err := json.Unmarshal(rawEntry, &entry); err != nil {
			if strict {
				return nil, fmt.Errorf("entry %q: %w", name, err)
			}
			continue
		}
		entries[name] = &entry
	}
	return entries, nil
}

type ValueSource string

const (
	ValueSourceDefault ValueSource = "default"
	ValueSourceShared  ValueSource = "shared"
	ValueSourceExtends ValueSource = "extends"
	ValueSourceUnit    ValueSource = "unit"
	ValueSourceCleared ValueSource = "cleared"
)

type OptionProvenance struct {
	Global   map[string]ValueSource
	EntryOpt map[string]map[string]ValueSource
	Entry    map[string]ValueSource
}

func NewOptionProvenance() OptionProvenance {
	return OptionProvenance{
		Global:   make(map[string]ValueSource),
		EntryOpt: make(map[string]map[string]ValueSource),
		Entry:    make(map[string]ValueSource),
	}
}

func (p OptionProvenance) Clone() OptionProvenance {
	out := NewOptionProvenance()
	for k, v := range p.Global {
		out.Global[k] = v
	}
	for pkg, opts := range p.EntryOpt {
		cp := make(map[string]ValueSource, len(opts))
		for k, v := range opts {
			cp[k] = v
		}
		out.EntryOpt[pkg] = cp
	}
	for k, v := range p.Entry {
		out.Entry[k] = v
	}
	return out
}

type ResolvedUnit struct {
	Name                string
	Roots               []string
	Install             bool
	Config              *ConfigFile
	Inherited           *ConfigFile
	InheritedProvenance OptionProvenance
	Extends             string
	Provenance          OptionProvenance
}

type ResolvedProjectConfig struct {
	MultiUnit bool
	Path      string
	Selector  string
	Leaf      *ConfigFile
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

func (r *ResolvedProjectConfig) LowerLayerHasOption(projectDir, unitName, pkg, opt string) (bool, error) {
	if r == nil || r.Leaf == nil {
		return false, nil
	}
	if !r.MultiUnit {
		if r.Leaf.Extends == "" {
			return false, nil
		}
		parent, err := resolveSingleFileChain(projectDir, r.Leaf.Extends, 1, map[string]bool{r.Selector: true})
		if err != nil {
			return false, err
		}
		return parent.HasExplicitOption(pkg, opt), nil
	}

	if unitName == "" {
		return false, nil
	}

	lowerCfg, err := r.resolveUnitWithoutLeafLocal(projectDir, unitName)
	if err != nil {
		return false, err
	}
	return lowerCfg.HasExplicitOption(pkg, opt), nil
}

func (r *ResolvedProjectConfig) resolveUnitWithoutLeafLocal(projectDir, unitName string) (*ConfigFile, error) {
	chain, err := loadMultiChain(projectDir, r.Selector, r.Leaf, 0, map[string]bool{})
	if err != nil {
		return nil, err
	}
	eff := newConfigFile()
	prov := NewOptionProvenance()
	applyChainShared(eff, chain, &prov)

	unitExtends := ""
	for _, f := range chain.files {
		if u, ok := f.cfg.Units[unitName]; ok {
			if u == nil {
				unitExtends = ""
				continue
			}
			if u.ClearedFields["extends"] {
				unitExtends = ""
			} else if u.Extends != "" {
				unitExtends = u.Extends
			}
		}
	}
	if unitExtends != "" {
		extCfg, err := resolveSingleFileChain(projectDir, unitExtends, 1, map[string]bool{r.Selector: true})
		if err != nil {
			return nil, err
		}
		applyLayerData(eff, configLayerData(extCfg), ValueSourceExtends, &prov)
	}
	for i := 0; i < len(chain.files)-1; i++ {
		if u, ok := chain.files[i].cfg.Units[unitName]; ok && u != nil {
			applyLayerData(eff, unitLayerData(u), ValueSourceExtends, &prov)
		}
	}
	return eff, nil
}

type loadedChainFile struct {
	selector string
	path     string
	cfg      *ConfigFile
}

type multiChain struct {
	files []loadedChainFile
}

func ResolveProjectConfig(projectDir, configPath string, leaf *ConfigFile) (*ResolvedProjectConfig, error) {
	if leaf == nil {
		leaf = newConfigFile()
	}
	sel := selectorFromPath(projectDir, configPath)
	isMulti, err := detectConfigKind(sel, leaf)
	if err != nil {
		return nil, err
	}

	if !isMulti {
		if leaf.HasUnitsField {
			return nil, fmt.Errorf("config %s: units map must not be empty", sel)
		}
		resolvedCfg, err := resolveSingleFromLeaf(projectDir, sel, leaf)
		if err != nil {
			return nil, err
		}
		unit := &ResolvedUnit{
			Name:       DefaultUnitName,
			Roots:      resolvedCfg.RootOverrides(),
			Install:    true,
			Config:     resolvedCfg,
			Provenance: NewOptionProvenance(),
		}
		return &ResolvedProjectConfig{
			MultiUnit: false,
			Path:      configPath,
			Selector:  sel,
			Leaf:      leaf,
			Units:     []*ResolvedUnit{unit},
			UnitMap:   map[string]*ResolvedUnit{DefaultUnitName: unit},
			UnitOrder: []string{DefaultUnitName},
		}, nil
	}

	chain, err := loadMultiChain(projectDir, sel, leaf, 0, map[string]bool{})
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

	unitNames := make([]string, 0, len(activeUnits))
	for name := range activeUnits {
		unitNames = append(unitNames, name)
	}
	sort.Strings(unitNames)

	res := &ResolvedProjectConfig{
		MultiUnit: true,
		Path:      configPath,
		Selector:  sel,
		Leaf:      leaf,
		Units:     make([]*ResolvedUnit, 0, len(unitNames)),
		UnitMap:   make(map[string]*ResolvedUnit, len(unitNames)),
		UnitOrder: unitNames,
	}

	for _, name := range unitNames {
		unit, err := resolveOneUnit(projectDir, chain, name)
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

func resolveSingleFromLeaf(projectDir, sel string, leaf *ConfigFile) (*ConfigFile, error) {
	if leaf.Extends == "" {
		eff := newConfigFile()
		eff.Description = leaf.Description
		applyLayerData(eff, configLayerData(leaf), ValueSourceUnit, nil)
		return eff, nil
	}
	visited := map[string]bool{sel: true}
	parent, err := resolveSingleFileChain(projectDir, leaf.Extends, 1, visited)
	if err != nil {
		return nil, err
	}
	eff := parent.Clone()
	eff.Description = leaf.Description
	applyLayerData(eff, configLayerData(leaf), ValueSourceUnit, nil)
	return eff, nil
}

func resolveSingleFileChain(projectDir, ref string, depth int, visited map[string]bool) (*ConfigFile, error) {
	if depth > MaxExtendsDepth {
		return nil, fmt.Errorf("config extends chain exceeds maximum depth of %d", MaxExtendsDepth)
	}
	sel, path, err := ResolveConfigReference(projectDir, ref)
	if err != nil {
		return nil, fmt.Errorf("extends %q: %w", ref, err)
	}
	if visited[sel] {
		return nil, fmt.Errorf("circular config extends detected involving %s", sel)
	}
	cfg, _, err := readProjectConfig(projectDir, path, false)
	if err != nil {
		return nil, fmt.Errorf("extends %q: %w", ref, err)
	}
	if cfg.HasUnitsField {
		return nil, fmt.Errorf("extends %q: single-unit configuration cannot extend multi-unit configuration %s", ref, sel)
	}
	nextVisited := maps.Clone(visited)
	nextVisited[sel] = true
	if cfg.Extends == "" {
		eff := newConfigFile()
		applyLayerData(eff, configLayerData(cfg), ValueSourceExtends, nil)
		return eff, nil
	}
	parent, err := resolveSingleFileChain(projectDir, cfg.Extends, depth+1, nextVisited)
	if err != nil {
		return nil, err
	}
	eff := parent.Clone()
	applyLayerData(eff, configLayerData(cfg), ValueSourceExtends, nil)
	return eff, nil
}

func resolveMultiFileChain(projectDir, ref string, depth int, visited map[string]bool) (*multiChain, error) {
	if depth > MaxExtendsDepth {
		return nil, fmt.Errorf("config extends chain exceeds maximum depth of %d", MaxExtendsDepth)
	}
	sel, path, err := ResolveConfigReference(projectDir, ref)
	if err != nil {
		return nil, fmt.Errorf("extends %q: %w", ref, err)
	}
	if visited[sel] {
		return nil, fmt.Errorf("circular config extends detected involving %s", sel)
	}
	cfg, _, err := readProjectConfig(projectDir, path, false)
	if err != nil {
		return nil, fmt.Errorf("extends %q: %w", ref, err)
	}
	if !cfg.HasUnitsField {
		return nil, fmt.Errorf("extends %q: multi-unit configuration cannot extend single-unit configuration %s", ref, sel)
	}
	if err := validateMultiUnitTopLevel(sel, cfg); err != nil {
		return nil, err
	}
	return loadMultiChain(projectDir, sel, cfg, depth, visited)
}

func loadMultiChain(projectDir, sel string, leaf *ConfigFile, depth int, visited map[string]bool) (*multiChain, error) {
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
		parent, err := resolveMultiFileChain(projectDir, leaf.Extends, depth+1, nextVisited)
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

func resolveOneUnit(projectDir string, chain *multiChain, unitName string) (*ResolvedUnit, error) {
	eff := newConfigFile()
	prov := NewOptionProvenance()
	applyChainShared(eff, chain, &prov)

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
		extCfg, err := resolveSingleFileChain(projectDir, unitExtends, 1, visited)
		if err != nil {
			return nil, fmt.Errorf("config %s: unit %q: %w", unitExtendsFromSelector, unitName, err)
		}
		applyLayerData(eff, configLayerData(extCfg), ValueSourceExtends, &prov)
	}

	install := true
	leafIdx := len(chain.files) - 1
	startIdx := 0
	for i, f := range chain.files {
		if u, ok := f.cfg.Units[unitName]; ok && u == nil {
			startIdx = i + 1
		}
	}
	var inherited *ConfigFile
	var inheritedProv OptionProvenance
	for i := startIdx; i < len(chain.files); i++ {
		f := chain.files[i]
		u, ok := f.cfg.Units[unitName]
		if !ok || u == nil {
			continue
		}
		if i == leafIdx {
			inherited = eff.Clone()
			inheritedProv = prov.Clone()
		}
		src := ValueSourceExtends
		if i == leafIdx {
			src = ValueSourceUnit
		}
		if u.ClearedFields["install"] {
			install = true
		} else if u.Install != nil {
			install = *u.Install
		}
		applyLayerData(eff, unitLayerData(u), src, &prov)
	}
	if inherited == nil {
		inherited = eff.Clone()
		inheritedProv = prov.Clone()
	}

	roots := eff.RootOverrides()
	if len(roots) == 0 {
		leafSel := chain.files[leafIdx].selector
		return nil, fmt.Errorf("config %s: unit %q has no root or roots configured", leafSel, unitName)
	}

	return &ResolvedUnit{
		Name:                unitName,
		Roots:               roots,
		Install:             install,
		Config:              eff,
		Inherited:           inherited,
		InheritedProvenance: inheritedProv,
		Extends:             unitExtends,
		Provenance:          prov,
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

func applyChainShared(dst *ConfigFile, chain *multiChain, prov *OptionProvenance) {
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
			if prov != nil {
				*prov = NewOptionProvenance()
			}
			continue
		}
		if f.cfg.Shared != nil {
			applyLayerData(dst, sharedLayerData(f.cfg.Shared), ValueSourceShared, prov)
		}
	}
}

func unitLayerData(u *UnitConfig) layerFields {
	if u == nil {
		return layerFields{}
	}
	return layerFields{
		root:    u.Root,
		roots:   u.Roots,
		global:  u.Global,
		entries: u.Entries,
		cleared: u.ClearedFields,
	}
}

func applyLayerData(dst *ConfigFile, layer layerFields, src ValueSource, prov *OptionProvenance) {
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
			for k := range prov.Global {
				prov.Global[k] = ValueSourceCleared
			}
		}
	} else if layer.global != nil {
		applyGlobalLayer(dst, layer.global, src, prov)
	}
	if layer.cleared["entries"] {
		dst.Entries = make(map[string]*EntryConfig)
		if prov != nil {
			for pkg := range prov.Entry {
				prov.Entry[pkg] = ValueSourceCleared
			}
			for pkg := range prov.EntryOpt {
				for opt := range prov.EntryOpt[pkg] {
					prov.EntryOpt[pkg][opt] = ValueSourceCleared
				}
			}
		}
	} else {
		applyEntriesLayer(dst, layer.entries, src, prov)
	}
}

func applyGlobalLayer(dst *ConfigFile, g *GlobalConfig, src ValueSource, prov *OptionProvenance) {
	if dst.Global == nil {
		dst.Global = &GlobalConfig{Options: make(map[string]any)}
	}
	if dst.Global.Options == nil {
		dst.Global.Options = make(map[string]any)
	}
	if g.ClearedFields["toolchain"] {
		dst.Global.Toolchain = ""
		if prov != nil {
			prov.Global[api.ToolchainOptionName] = ValueSourceCleared
		}
	} else if g.Toolchain != "" {
		dst.Global.Toolchain = g.Toolchain
		if prov != nil {
			prov.Global[api.ToolchainOptionName] = src
		}
	}
	if g.ClearedFields["options"] {
		for k := range dst.Global.Options {
			delete(dst.Global.Options, k)
			if prov != nil {
				prov.Global[k] = ValueSourceCleared
			}
		}
	}
	for k, v := range g.Options {
		if v == nil {
			delete(dst.Global.Options, k)
			if prov != nil {
				prov.Global[k] = ValueSourceCleared
			}
			continue
		}
		dst.Global.Options[k] = v
		if prov != nil {
			prov.Global[k] = src
		}
	}
}

func applyEntriesLayer(dst *ConfigFile, entries map[string]*EntryConfig, src ValueSource, prov *OptionProvenance) {
	if dst.Entries == nil {
		dst.Entries = make(map[string]*EntryConfig)
	}
	for pkg, entry := range entries {
		if entry == nil {
			delete(dst.Entries, pkg)
			if prov != nil {
				prov.Entry[pkg] = ValueSourceCleared
				if prov.EntryOpt[pkg] != nil {
					for opt := range prov.EntryOpt[pkg] {
						prov.EntryOpt[pkg][opt] = ValueSourceCleared
					}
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
		if prov != nil {
			prov.Entry[pkg] = src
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
		if entry.ClearedFields["options"] {
			for k := range dstEntry.Options {
				delete(dstEntry.Options, k)
				if prov != nil {
					if prov.EntryOpt[pkg] == nil {
						prov.EntryOpt[pkg] = make(map[string]ValueSource)
					}
					prov.EntryOpt[pkg][k] = ValueSourceCleared
				}
			}
		}
		for k, v := range entry.Options {
			if v == nil {
				delete(dstEntry.Options, k)
				if prov != nil {
					if prov.EntryOpt[pkg] == nil {
						prov.EntryOpt[pkg] = make(map[string]ValueSource)
					}
					prov.EntryOpt[pkg][k] = ValueSourceCleared
				}
				continue
			}
			dstEntry.Options[k] = v
			if prov != nil {
				if prov.EntryOpt[pkg] == nil {
					prov.EntryOpt[pkg] = make(map[string]ValueSource)
				}
				prov.EntryOpt[pkg][k] = src
			}
		}
	}
}

func ParseUnitSetFlag(flag string) (unitName, pkgName, optName, rawVal string, err error) {
	eqIdx := strings.Index(flag, "=")
	if eqIdx < 0 {
		return "", "", "", "", fmt.Errorf("missing '=' in --set flag: %s", flag)
	}
	keyPart := flag[:eqIdx]
	rawVal = flag[eqIdx+1:]
	if keyPart == "" {
		return "", "", "", "", fmt.Errorf("empty option name in --set flag: %s", flag)
	}
	if strings.HasPrefix(keyPart, "@") {
		rest := keyPart[1:]
		uName, remainder, hasColon := strings.Cut(rest, ":")
		if !hasColon || uName == "" || remainder == "" {
			return "", "", "", "", fmt.Errorf("invalid unit-qualified --set flag %q (expected @<unit>:<opt>=<val> or @<unit>:<pkg>:<opt>=<val>)", flag)
		}
		unitName = uName
		keyPart = remainder
	}
	pkgName, optName, err = parsePkgOptKey(keyPart, "--set", flag)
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
	keyPart := trimmed
	if strings.HasPrefix(keyPart, "@") {
		rest := keyPart[1:]
		uName, remainder, hasColon := strings.Cut(rest, ":")
		if !hasColon || uName == "" || remainder == "" {
			return "", "", "", fmt.Errorf("invalid unit-qualified --unset flag %q (expected @<unit>:<opt> or @<unit>:<pkg>:<opt>)", flag)
		}
		unitName = uName
		keyPart = remainder
	}
	pkgName, optName, err = parsePkgOptKey(keyPart, "--unset", flag)
	if err != nil {
		return "", "", "", err
	}
	return unitName, pkgName, optName, nil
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
	cfg, path, _, err := LoadProjectSnapshotWithOverride(projectDir, overrideRef)
	if err != nil {
		return nil, path, err
	}
	resolved, err := ResolveProjectConfig(projectDir, path, cfg)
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
		if resolved.MultiUnit {
			var allRoots []string
			for _, u := range resolved.Units {
				for _, r := range u.Roots {
					if !slices.Contains(allRoots, r) {
						allRoots = append(allRoots, r)
					}
				}
			}
			configs[i].Roots = allRoots
		} else if len(resolved.Units) == 1 {
			configs[i].Roots = resolved.Units[0].Roots
		}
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
	if c == nil {
		return
	}
	if unitName == "" {
		c.SetOption(pkg, name, val)
		return
	}
	if c.Units == nil {
		c.Units = make(map[string]*UnitConfig)
	}
	c.HasUnitsField = true
	u := c.Units[unitName]
	if u == nil {
		u = &UnitConfig{Entries: make(map[string]*EntryConfig)}
		c.Units[unitName] = u
	}
	if pkg == "" {
		if u.Global == nil {
			u.Global = &GlobalConfig{Options: make(map[string]any)}
		}
		if u.ClearedFields != nil {
			delete(u.ClearedFields, "global")
		}
		if name == api.ToolchainOptionName {
			if s, ok := val.(string); ok {
				u.Global.Toolchain = s
				if u.Global.ClearedFields != nil {
					delete(u.Global.ClearedFields, "toolchain")
				}
			}
			return
		}
		if u.Global.Options == nil {
			u.Global.Options = make(map[string]any)
		}
		u.Global.Options[name] = val
		return
	}
	if u.Entries == nil {
		u.Entries = make(map[string]*EntryConfig)
	}
	if u.ClearedFields != nil {
		delete(u.ClearedFields, "entries")
	}
	entry := u.Entries[pkg]
	if entry == nil {
		entry = newEntryConfig()
		u.Entries[pkg] = entry
	}
	if entry.Options == nil {
		entry.Options = make(map[string]any)
	}
	entry.Options[name] = val
}

func (c *ConfigFile) UnsetUnitOption(unitName, pkg, name string, writeNullMask bool) {
	if c == nil {
		return
	}
	if unitName == "" {
		if !writeNullMask {
			c.UnsetOption(pkg, name)
			return
		}
		if pkg == "" {
			if c.Global == nil {
				c.Global = &GlobalConfig{Options: make(map[string]any)}
			}
			if name == api.ToolchainOptionName {
				c.Global.Toolchain = ""
				if c.Global.ClearedFields == nil {
					c.Global.ClearedFields = make(map[string]bool)
				}
				c.Global.ClearedFields["toolchain"] = true
				return
			}
			if c.Global.Options == nil {
				c.Global.Options = make(map[string]any)
			}
			c.Global.Options[name] = nil
			return
		}
		entry := GetEntry(c, pkg)
		entry.Options[name] = nil
		SetEntry(c, pkg, entry)
		return
	}

	if c.Units == nil {
		c.Units = make(map[string]*UnitConfig)
	}
	c.HasUnitsField = true
	u := c.Units[unitName]
	if u == nil {
		if !writeNullMask {
			return
		}
		u = &UnitConfig{Entries: make(map[string]*EntryConfig)}
		c.Units[unitName] = u
	}
	if pkg == "" {
		if !writeNullMask {
			if u.Global == nil {
				return
			}
			if name == api.ToolchainOptionName {
				u.Global.Toolchain = ""
				if u.Global.ClearedFields != nil {
					delete(u.Global.ClearedFields, "toolchain")
				}
				return
			}
			delete(u.Global.Options, name)
			return
		}
		if u.Global == nil {
			u.Global = &GlobalConfig{Options: make(map[string]any)}
		}
		if name == api.ToolchainOptionName {
			u.Global.Toolchain = ""
			if u.Global.ClearedFields == nil {
				u.Global.ClearedFields = make(map[string]bool)
			}
			u.Global.ClearedFields["toolchain"] = true
			return
		}
		if u.Global.Options == nil {
			u.Global.Options = make(map[string]any)
		}
		u.Global.Options[name] = nil
		return
	}

	if !writeNullMask {
		if u.Entries == nil || u.Entries[pkg] == nil {
			return
		}
		delete(u.Entries[pkg].Options, name)
		return
	}
	if u.Entries == nil {
		u.Entries = make(map[string]*EntryConfig)
	}
	entry := u.Entries[pkg]
	if entry == nil {
		entry = newEntryConfig()
		u.Entries[pkg] = entry
	}
	if entry.Options == nil {
		entry.Options = make(map[string]any)
	}
	entry.Options[name] = nil
}

func (c *ConfigFile) HasUnitExplicitOption(unitName, pkg, name string) bool {
	if c == nil {
		return false
	}
	if unitName == "" {
		return c.HasExplicitOption(pkg, name)
	}
	u := c.Units[unitName]
	if u == nil {
		return false
	}
	if pkg == "" {
		if u.Global == nil {
			return false
		}
		if name == api.ToolchainOptionName {
			return u.Global.Toolchain != "" || u.Global.ClearedFields["toolchain"]
		}
		_, ok := u.Global.Options[name]
		return ok
	}
	if u.Entries == nil || u.Entries[pkg] == nil {
		return false
	}
	_, ok := u.Entries[pkg].Options[name]
	return ok
}

func (c *ConfigFile) IsMultiUnit() bool {
	return c != nil && (c.HasUnitsField || len(c.Units) > 0)
}

type MultiUnitCommitScope struct {
	Name         string
	Editor       *Editor
	RevertGlobal map[string]bool
	RevertEntry  map[string]map[string]bool
}

func CommitMultiUnitLeaf(base *ConfigFile, resolved *ResolvedProjectConfig, scopes []MultiUnitCommitScope) (*ConfigFile, error) {
	if resolved == nil || resolved.Leaf == nil {
		return base.Clone(), nil
	}
	leaf := resolved.Leaf.Clone()
	if len(scopes) > 0 && scopes[0].Editor != nil {
		leaf.Description = scopes[0].Editor.Desc
	}

	for _, sc := range scopes {
		ed := sc.Editor
		if ed == nil || sc.Name == "" {
			continue
		}
		for k := range sc.RevertGlobal {
			leaf.UnsetUnitOption(sc.Name, "", k, false)
		}
		for _, d := range ed.Diff() {
			if d.Package == "" || d.Package == GlobalScope {
				if sc.RevertGlobal[d.Option] {
					continue
				}
				if !d.NewExplicit {
					leaf.UnsetUnitOption(sc.Name, "", d.Option, false)
					continue
				}
				leaf.SetUnitOption(sc.Name, "", d.Option, d.New)
				continue
			}
			if sc.RevertEntry[d.Package] != nil && sc.RevertEntry[d.Package][d.Option] {
				continue
			}
			if !d.NewExplicit {
				leaf.UnsetUnitOption(sc.Name, d.Package, d.Option, false)
				continue
			}
			leaf.SetUnitOption(sc.Name, d.Package, d.Option, d.New)
		}

		for pkg, opts := range sc.RevertEntry {
			for k := range opts {
				leaf.UnsetUnitOption(sc.Name, pkg, k, false)
			}
		}
	}

	PruneEmptyEntries(leaf)
	return leaf, nil
}
