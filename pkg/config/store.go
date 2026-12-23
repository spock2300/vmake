package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spock2300/vmake/internal/jsonio"
	"github.com/spock2300/vmake/pkg/api"
)

const ConfigVersion = "1"

type ConfigFile struct {
	Version       string                  `json:"version"`
	Description   string                  `json:"description,omitempty"`
	Extends       string                  `json:"extends,omitempty"`
	Root          string                  `json:"root,omitempty"`
	Roots         []string                `json:"roots,omitempty"`
	Global        *GlobalConfig           `json:"global,omitempty"`
	Entries       map[string]*EntryConfig `json:"entries"`
	Shared        *SharedConfig           `json:"shared,omitempty"`
	Units         map[string]*UnitConfig  `json:"units,omitempty"`
	HasUnitsField bool                    `json:"-"`
	ClearedFields map[string]bool         `json:"-"`
}

func collectRootOverrides(root string, roots []string) []string {
	var out []string
	if r := strings.TrimSpace(root); r != "" {
		out = append(out, r)
	}
	for _, raw := range roots {
		if r := strings.TrimSpace(raw); r != "" && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

func cloneEntries(in map[string]*EntryConfig, nonNil bool) map[string]*EntryConfig {
	if in == nil && !nonNil {
		return nil
	}
	out := make(map[string]*EntryConfig, len(in))
	for k, e := range in {
		out[k] = e.Clone()
	}
	return out
}

func (cfg *ConfigFile) RootOverrides() []string {
	if cfg == nil {
		return nil
	}
	return collectRootOverrides(cfg.Root, cfg.Roots)
}

type GlobalConfig struct {
	Toolchain     string          `json:"toolchain,omitempty"`
	Options       map[string]any  `json:"options,omitempty"`
	ClearedFields map[string]bool `json:"-"`
}

func (g *GlobalConfig) Clone() *GlobalConfig {
	if g == nil {
		return nil
	}
	out := *g
	out.Options = maps.Clone(g.Options)
	out.ClearedFields = maps.Clone(g.ClearedFields)
	return &out
}

func (g *GlobalConfig) IsEmpty() bool {
	if g == nil {
		return true
	}
	return g.Toolchain == "" && len(g.Options) == 0 && len(g.ClearedFields) == 0
}

// removedModeField is the removed global.mode key. Configuration files that still
// carry it fail to load with a migration hint instead of silently ignoring it.
const removedModeField = "mode"

func unmarshalRawObject(data []byte) (map[string]json.RawMessage, error) {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		if _, ok := err.(*json.UnmarshalTypeError); ok {
			return nil, fmt.Errorf("expected a JSON object")
		}
		return nil, err
	}
	return rawMap, nil
}

func rejectUnknownFields(rawMap map[string]json.RawMessage, errFmt string, allowed ...string) error {
	for _, k := range slices.Sorted(maps.Keys(rawMap)) {
		if !slices.Contains(allowed, k) {
			return fmt.Errorf(errFmt+" (allowed: %s)", k, strings.Join(allowed, ", "))
		}
	}
	return nil
}

func markCleared(cleared *map[string]bool, field string) {
	if *cleared == nil {
		*cleared = make(map[string]bool)
	}
	(*cleared)[field] = true
}

func unmarshalClearable[T any](rawMap map[string]json.RawMessage, cleared *map[string]bool, field, errPrefix string, dst *T) error {
	raw, ok := rawMap[field]
	if !ok {
		return nil
	}
	if isJSONNull(raw) {
		markCleared(cleared, field)
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		if field == "options" {
			if raw[0] != '{' {
				return fmt.Errorf("%s: expected a JSON object", errPrefix)
			}
			return fmt.Errorf("%s: invalid option value", errPrefix)
		}
		return fmt.Errorf("%s: %w", errPrefix, err)
	}
	return nil
}

func unmarshalClearableEntries(rawMap map[string]json.RawMessage, cleared *map[string]bool, errPrefix string, dst *map[string]*EntryConfig) error {
	raw, ok := rawMap["entries"]
	if !ok {
		return nil
	}
	if isJSONNull(raw) {
		markCleared(cleared, "entries")
		return nil
	}
	entries, err := unmarshalEntriesMap(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", errPrefix, err)
	}
	*dst = entries
	return nil
}

func putClearable(m map[string]any, cleared map[string]bool, key string, present bool, val any) {
	if cleared[key] {
		m[key] = nil
	} else if present {
		m[key] = val
	}
}

func (g *GlobalConfig) UnmarshalJSON(data []byte) error {
	rawMap, err := unmarshalRawObject(data)
	if err != nil || rawMap == nil {
		return err
	}
	if rawMode, ok := rawMap[removedModeField]; ok && !isJSONNull(rawMode) {
		return fmt.Errorf("global.%s was removed; set global.options.%s (0-3, s), %s (on/off) and %s (on/off) instead",
			removedModeField, api.OptimizationOptionName, api.DebugInfoOptionName, api.AssertionsOptionName)
	}
	delete(rawMap, removedModeField)
	if err := rejectUnknownFields(rawMap, "unknown field %q in global configuration", "toolchain", "options"); err != nil {
		return err
	}

	*g = GlobalConfig{Options: make(map[string]any)}
	if err := unmarshalClearable(rawMap, &g.ClearedFields, "toolchain", "global.toolchain", &g.Toolchain); err != nil {
		return err
	}
	return unmarshalClearable(rawMap, &g.ClearedFields, "options", "global.options", &g.Options)
}

func (g *GlobalConfig) MarshalJSON() ([]byte, error) {
	m := make(map[string]any)
	putClearable(m, g.ClearedFields, "toolchain", g.Toolchain != "", g.Toolchain)
	putClearable(m, g.ClearedFields, "options", len(g.Options) > 0, g.Options)
	return json.Marshal(m)
}

type EntryConfig struct {
	Options        map[string]any  `json:"options,omitempty"`
	KConfig        string          `json:"kconfig,omitempty"`
	SelectedPreset string          `json:"selected_preset,omitempty"`
	ClearedFields  map[string]bool `json:"-"`
}

func (e *EntryConfig) Clone() *EntryConfig {
	if e == nil {
		return nil
	}
	out := *e
	out.Options = maps.Clone(e.Options)
	out.ClearedFields = maps.Clone(e.ClearedFields)
	return &out
}

func (e *EntryConfig) IsEmpty() bool {
	if e == nil {
		return true
	}
	return len(e.Options) == 0 && e.KConfig == "" && e.SelectedPreset == "" && len(e.ClearedFields) == 0
}

func (e *EntryConfig) UnmarshalJSON(data []byte) error {
	rawMap, err := unmarshalRawObject(data)
	if err != nil || rawMap == nil {
		return err
	}
	if err := rejectUnknownFields(rawMap, "unknown field %q in package configuration", "options", "kconfig", "selected_preset"); err != nil {
		return err
	}
	*e = EntryConfig{Options: make(map[string]any)}
	if err := unmarshalClearable(rawMap, &e.ClearedFields, "options", "entry.options", &e.Options); err != nil {
		return err
	}
	if err := unmarshalClearable(rawMap, &e.ClearedFields, "kconfig", "entry.kconfig", &e.KConfig); err != nil {
		return err
	}
	return unmarshalClearable(rawMap, &e.ClearedFields, "selected_preset", "entry.selected_preset", &e.SelectedPreset)
}

func (e *EntryConfig) MarshalJSON() ([]byte, error) {
	m := make(map[string]any)
	putClearable(m, e.ClearedFields, "options", len(e.Options) > 0, e.Options)
	putClearable(m, e.ClearedFields, "kconfig", e.KConfig != "", e.KConfig)
	putClearable(m, e.ClearedFields, "selected_preset", e.SelectedPreset != "", e.SelectedPreset)
	return json.Marshal(m)
}

// Clone copies the configuration containers so a phase can mutate option
// values without changing the caller's snapshot until it commits.
func (c *ConfigFile) Clone() *ConfigFile {
	if c == nil {
		return nil
	}
	out := *c
	out.Roots = slices.Clone(c.Roots)
	out.Global = c.Global.Clone()
	out.Entries = cloneEntries(c.Entries, true)
	out.Shared = c.Shared.Clone()
	if c.Units != nil {
		out.Units = make(map[string]*UnitConfig, len(c.Units))
		for name, u := range c.Units {
			out.Units[name] = u.Clone()
		}
	}
	out.ClearedFields = maps.Clone(c.ClearedFields)
	return &out
}

func newConfigFile() *ConfigFile {
	return &ConfigFile{
		Version: ConfigVersion,
		Global:  &GlobalConfig{Options: make(map[string]any)},
		Entries: make(map[string]*EntryConfig),
	}
}

func (cfg *ConfigFile) UnmarshalJSON(data []byte) error {
	rawMap, err := unmarshalRawObject(data)
	if err != nil {
		return err
	}
	if rawMap == nil {
		return fmt.Errorf("invalid null config content")
	}

	fields := []string{"version", "description", "extends", "root", "roots", "global", "entries"}
	if _, multi := rawMap["units"]; multi {
		if err := rejectUnknownFields(rawMap, "unknown top-level field %q in multi-unit configuration", append(fields, "shared", "units")...); err != nil {
			return err
		}
	} else if _, shared := rawMap["shared"]; shared {
		return fmt.Errorf("single-unit configuration must not declare top-level shared (allowed: %s)", strings.Join(fields, ", "))
	} else if err := rejectUnknownFields(rawMap, "unknown top-level field %q in single-unit configuration", fields...); err != nil {
		return err
	}

	*cfg = *newConfigFile()
	if raw, ok := rawMap["version"]; ok && !isJSONNull(raw) {
		if err := json.Unmarshal(raw, &cfg.Version); err != nil {
			return fmt.Errorf("version: %w", err)
		}
	} else {
		cfg.Version = ""
	}
	if cfg.Version != "" && cfg.Version != ConfigVersion {
		return fmt.Errorf("unsupported config version %q (want %q)", cfg.Version, ConfigVersion)
	}
	for _, f := range []struct {
		key string
		dst *string
	}{
		{"description", &cfg.Description},
		{"extends", &cfg.Extends},
	} {
		if raw, ok := rawMap[f.key]; ok && !isJSONNull(raw) {
			if err := json.Unmarshal(raw, f.dst); err != nil {
				return fmt.Errorf("%s: %w", f.key, err)
			}
		}
	}
	if err := unmarshalClearable(rawMap, &cfg.ClearedFields, "root", "root", &cfg.Root); err != nil {
		return err
	}
	if err := unmarshalClearable(rawMap, &cfg.ClearedFields, "roots", "roots", &cfg.Roots); err != nil {
		return err
	}
	if err := unmarshalClearable(rawMap, &cfg.ClearedFields, "global", "global", &cfg.Global); err != nil {
		return err
	}
	if cfg.ClearedFields["global"] {
		cfg.Global = nil
	}
	if err := unmarshalClearableEntries(rawMap, &cfg.ClearedFields, "entries", &cfg.Entries); err != nil {
		return err
	}
	if err := unmarshalClearable(rawMap, &cfg.ClearedFields, "shared", "shared", &cfg.Shared); err != nil {
		return err
	}
	if raw, ok := rawMap["units"]; ok {
		cfg.HasUnitsField = true
		if isJSONNull(raw) {
			return fmt.Errorf("units must be a JSON object, not null")
		}
		rawUnits, err := unmarshalRawObject(raw)
		if err != nil {
			return fmt.Errorf("units: %w", err)
		}
		cfg.Units = make(map[string]*UnitConfig, len(rawUnits))
		for _, name := range slices.Sorted(maps.Keys(rawUnits)) {
			rawUnit := rawUnits[name]
			if err := ValidateUnitName(name); err != nil {
				return err
			}
			if isJSONNull(rawUnit) {
				cfg.Units[name] = nil
				continue
			}
			var u UnitConfig
			if err := json.Unmarshal(rawUnit, &u); err != nil {
				return fmt.Errorf("unit %q: %w", name, err)
			}
			cfg.Units[name] = &u
		}
		if cfg.Root != "" || len(cfg.Roots) > 0 || cfg.ClearedFields["root"] || cfg.ClearedFields["roots"] {
			return fmt.Errorf("multi-unit configuration must not declare top-level root or roots")
		}
		if _, hasGlobal := rawMap["global"]; hasGlobal {
			return fmt.Errorf("multi-unit configuration must not declare top-level global; declare it inside each unit or use extends")
		}
		if _, hasEntries := rawMap["entries"]; hasEntries {
			return fmt.Errorf("multi-unit configuration must not declare top-level entries; declare them inside each unit or use extends")
		}
		if len(cfg.Units) == 0 {
			return fmt.Errorf("units map must not be empty")
		}
	}

	return nil
}

func (cfg *ConfigFile) MarshalJSON() ([]byte, error) {
	if len(cfg.ClearedFields) == 0 && !cfg.HasUnitsField && len(cfg.Units) == 0 {
		type plain struct {
			Version     string                  `json:"version"`
			Description string                  `json:"description,omitempty"`
			Extends     string                  `json:"extends,omitempty"`
			Root        string                  `json:"root,omitempty"`
			Roots       []string                `json:"roots,omitempty"`
			Global      *GlobalConfig           `json:"global,omitempty"`
			Entries     map[string]*EntryConfig `json:"entries"`
		}
		p := plain{
			Version:     cfg.Version,
			Description: cfg.Description,
			Extends:     cfg.Extends,
			Root:        cfg.Root,
			Roots:       cfg.Roots,
			Global:      cfg.Global,
			Entries:     cfg.Entries,
		}
		if p.Entries == nil {
			p.Entries = make(map[string]*EntryConfig)
		}
		return json.Marshal(p)
	}
	m := map[string]any{"version": cfg.Version}
	if cfg.Description != "" {
		m["description"] = cfg.Description
	}
	if cfg.Extends != "" {
		m["extends"] = cfg.Extends
	}
	putClearable(m, cfg.ClearedFields, "root", cfg.Root != "", cfg.Root)
	putClearable(m, cfg.ClearedFields, "roots", len(cfg.Roots) > 0, cfg.Roots)
	putClearable(m, cfg.ClearedFields, "global", cfg.Global != nil && !cfg.Global.IsEmpty(), cfg.Global)
	entries := cfg.Entries
	if entries == nil {
		entries = make(map[string]*EntryConfig)
	}
	putClearable(m, cfg.ClearedFields, "entries", len(cfg.Entries) > 0 || (!cfg.HasUnitsField && len(cfg.Units) == 0), entries)
	putClearable(m, cfg.ClearedFields, "shared", cfg.Shared != nil && !cfg.Shared.IsEmpty(), cfg.Shared)
	if cfg.HasUnitsField || len(cfg.Units) > 0 {
		m["units"] = cfg.Units
	}
	return json.Marshal(m)
}

func pruneScope(global **GlobalConfig, entries map[string]*EntryConfig) {
	for name, entry := range entries {
		if entry != nil && entry.IsEmpty() {
			delete(entries, name)
		}
	}
	if *global != nil && (*global).IsEmpty() {
		*global = nil
	}
}

func PruneEmptyEntries(cfg *ConfigFile) {
	if cfg == nil {
		return
	}
	pruneScope(&cfg.Global, cfg.Entries)
	if cfg.Entries == nil {
		cfg.Entries = make(map[string]*EntryConfig)
	}
	if cfg.Shared != nil {
		pruneScope(&cfg.Shared.Global, cfg.Shared.Entries)
		if cfg.Shared.IsEmpty() {
			cfg.Shared = nil
		}
	}
	for _, u := range cfg.Units {
		if u != nil {
			pruneScope(&u.Global, u.Entries)
		}
	}
}

func Load(path string) (*ConfigFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return newConfigFile(), nil
		}
		return nil, err
	}

	var cfg ConfigFile
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}

func Save(path string, cfg *ConfigFile) error {
	return jsonio.Save(path, cfg)
}

func GetEntry(cfg *ConfigFile, name string) *EntryConfig {
	if cfg.Entries == nil {
		return newEntryConfig()
	}
	entry, ok := cfg.Entries[name]
	if !ok || entry == nil {
		return newEntryConfig()
	}
	if entry.Options == nil {
		entry.Options = make(map[string]any)
	}
	return entry
}

func SetEntry(cfg *ConfigFile, name string, entry *EntryConfig) {
	if cfg.Entries == nil {
		cfg.Entries = make(map[string]*EntryConfig)
	}
	cfg.Entries[name] = entry
}

func BuildGlobalValues(cfg *ConfigFile) map[string]any {
	vals := make(map[string]any)
	if cfg != nil && cfg.Global != nil {
		if cfg.Global.Toolchain != "" {
			vals["toolchain"] = cfg.Global.Toolchain
		}
		for k, v := range cfg.Global.Options {
			if v != nil {
				vals[k] = v
			}
		}
	}
	return vals
}

func newEntryConfig() *EntryConfig {
	return &EntryConfig{Options: make(map[string]any)}
}

type optionScope struct {
	global  **GlobalConfig
	entries *map[string]*EntryConfig
	cleared map[string]bool
}

func (c *ConfigFile) optionScope(unitName string, create bool) (optionScope, bool) {
	if c == nil {
		return optionScope{}, false
	}
	if unitName == "" {
		return optionScope{global: &c.Global, entries: &c.Entries, cleared: c.ClearedFields}, true
	}
	if unitName == SharedScopeName {
		if c.Shared == nil {
			if !create {
				return optionScope{}, false
			}
			c.Shared = &SharedConfig{Entries: make(map[string]*EntryConfig)}
		}
		return optionScope{global: &c.Shared.Global, entries: &c.Shared.Entries, cleared: c.Shared.ClearedFields}, true
	}
	if create {
		if c.Units == nil {
			c.Units = make(map[string]*UnitConfig)
		}
		c.HasUnitsField = true
	}
	u := c.Units[unitName]
	if u == nil {
		if !create {
			return optionScope{}, false
		}
		u = &UnitConfig{Entries: make(map[string]*EntryConfig)}
		c.Units[unitName] = u
	}
	return optionScope{global: &u.Global, entries: &u.Entries, cleared: u.ClearedFields}, true
}

func (s optionScope) ensureEntries() map[string]*EntryConfig {
	if *s.entries == nil {
		*s.entries = make(map[string]*EntryConfig)
	}
	return *s.entries
}

func (s optionScope) ensureEntry(pkg string) *EntryConfig {
	entries := s.ensureEntries()
	entry := entries[pkg]
	if entry == nil {
		entry = newEntryConfig()
		entries[pkg] = entry
	}
	if entry.Options == nil {
		entry.Options = make(map[string]any)
	}
	return entry
}

func (s optionScope) set(pkg, name string, val any) {
	if pkg == "" {
		if *s.global == nil {
			*s.global = &GlobalConfig{Options: make(map[string]any)}
		}
		delete(s.cleared, "global")
		g := *s.global
		if name == api.ToolchainOptionName {
			if str, ok := val.(string); ok {
				g.Toolchain = str
				delete(g.ClearedFields, "toolchain")
			}
			return
		}
		if g.Options == nil {
			g.Options = make(map[string]any)
		}
		delete(g.ClearedFields, "options")
		g.Options[name] = val
		return
	}
	delete(s.cleared, "entries")
	entry := s.ensureEntry(pkg)
	delete(entry.ClearedFields, "options")
	entry.Options[name] = val
}

func (s optionScope) unset(pkg, name string, writeNullMask bool) bool {
	if pkg == "" {
		g := *s.global
		if g == nil {
			if !writeNullMask {
				return false
			}
			g = &GlobalConfig{Options: make(map[string]any)}
			*s.global = g
		}
		if name == api.ToolchainOptionName {
			had := g.Toolchain != "" || g.ClearedFields["toolchain"]
			g.Toolchain = ""
			if writeNullMask {
				markCleared(&g.ClearedFields, "toolchain")
			} else {
				delete(g.ClearedFields, "toolchain")
			}
			return had
		}
		if writeNullMask {
			if g.Options == nil {
				g.Options = make(map[string]any)
			}
			g.Options[name] = nil
			return false
		}
		_, had := g.Options[name]
		delete(g.Options, name)
		return had
	}
	if writeNullMask {
		s.ensureEntry(pkg).Options[name] = nil
		return false
	}
	entry := (*s.entries)[pkg]
	if entry == nil {
		return false
	}
	_, had := entry.Options[name]
	delete(entry.Options, name)
	return had
}

func (s optionScope) keyState(pkg, name string) (val any, explicit, cleared bool) {
	if pkg == "" {
		g := *s.global
		if g == nil {
			return nil, false, false
		}
		if name == api.ToolchainOptionName {
			if g.Toolchain != "" {
				return g.Toolchain, true, false
			}
			return nil, false, g.ClearedFields["toolchain"]
		}
		v, ok := g.Options[name]
		if !ok {
			return nil, false, false
		}
		return v, v != nil, v == nil
	}
	entry := (*s.entries)[pkg]
	if entry == nil {
		return nil, false, false
	}
	v, ok := entry.Options[name]
	if !ok {
		return nil, false, false
	}
	return v, v != nil, v == nil
}

func (c *ConfigFile) SetOption(pkg, name string, val any) {
	c.SetUnitOption("", pkg, name, val)
}

func (c *ConfigFile) UnsetOption(pkg, name string) bool {
	s, ok := c.optionScope("", false)
	if !ok {
		return false
	}
	return s.unset(pkg, name, false)
}

func (c *ConfigFile) HasExplicitOption(pkg, name string) bool {
	s, ok := c.optionScope("", false)
	if !ok {
		return false
	}
	_, explicit, _ := s.keyState(pkg, name)
	return explicit
}

func ParseSetFlag(flag string) (pkgName, optName, rawVal string, err error) {
	unitName, pkg, opt, raw, err := ParseUnitSetFlag(flag)
	if err != nil {
		return "", "", "", err
	}
	if unitName != "" {
		return "", "", "", fmt.Errorf("unit prefix @%s: is not valid in a single-unit configuration", unitName)
	}
	return pkg, opt, raw, nil
}

func ParseUnsetFlag(flag string) (pkgName, optName string, err error) {
	unitName, pkg, opt, err := ParseUnitUnsetFlag(flag)
	if err != nil {
		return "", "", err
	}
	if unitName != "" {
		return "", "", fmt.Errorf("unit prefix @%s: is not valid in a single-unit configuration", unitName)
	}
	return pkg, opt, nil
}

func CoerceOptionValue(opt *api.Option, raw, keyLabel string) (any, error) {
	if opt == nil {
		return nil, fmt.Errorf("nil option definition for %s", keyLabel)
	}
	wrap := func(err error) error {
		if keyLabel != "" {
			return fmt.Errorf("%s: %w", keyLabel, err)
		}
		return err
	}
	val, err := CoerceValue(raw, opt.Type())
	if err != nil {
		return nil, wrap(err)
	}
	if opt.Type() == api.OptionChoice {
		s, _ := val.(string)
		if !IsValidChoice(s, opt.Values()) {
			return nil, wrap(fmt.Errorf("invalid choice (available: %s)", strings.Join(opt.Values(), ", ")))
		}
	}
	if opt.Type() == api.OptionInt {
		if err := api.ValidateOptionValue(opt, val); err != nil {
			return nil, wrap(err)
		}
	}
	return val, nil
}

func CoerceValue(raw string, optType api.OptionType) (any, error) {
	switch optType {
	case api.OptionBool:
		switch strings.ToLower(raw) {
		case "true", "on", "1":
			return true, nil
		case "false", "off", "0":
			return false, nil
		default:
			return nil, fmt.Errorf("invalid bool value (use true/false, on/off, or 1/0)")
		}
	case api.OptionInt:
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid int value")
		}
		if f != float64(int(f)) {
			return nil, fmt.Errorf("invalid int value (must be an integer)")
		}
		return f, nil
	case api.OptionString, api.OptionChoice:
		return raw, nil
	default:
		return nil, fmt.Errorf("unknown option type: %d", optType)
	}
}

func IsValidChoice(val string, choices []string) bool {
	return len(choices) == 0 || slices.Contains(choices, val)
}
