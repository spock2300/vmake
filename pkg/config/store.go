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

func (cfg *ConfigFile) RootOverrides() []string {
	if cfg == nil {
		return nil
	}
	var out []string
	if r := strings.TrimSpace(cfg.Root); r != "" {
		out = append(out, r)
	}
	for _, raw := range cfg.Roots {
		if r := strings.TrimSpace(raw); r != "" && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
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
	if g.ClearedFields != nil {
		out.ClearedFields = maps.Clone(g.ClearedFields)
	}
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

func (g *GlobalConfig) UnmarshalJSON(data []byte) error {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		return err
	}
	if rawMap == nil {
		return nil
	}
	if rawMode, ok := rawMap[removedModeField]; ok && !isJSONNull(rawMode) {
		return fmt.Errorf("global.%s was removed; set global.options.%s (0-3, s), %s (on/off) and %s (on/off) instead",
			removedModeField, api.OptimizationOptionName, api.DebugInfoOptionName, api.AssertionsOptionName)
	}
	for k := range rawMap {
		if k != "toolchain" && k != "options" && k != removedModeField {
			return fmt.Errorf("unknown field %q in global configuration", k)
		}
	}

	*g = GlobalConfig{Options: make(map[string]any)}
	markCleared := func(field string) {
		if g.ClearedFields == nil {
			g.ClearedFields = make(map[string]bool)
		}
		g.ClearedFields[field] = true
	}

	if raw, ok := rawMap["toolchain"]; ok {
		if isJSONNull(raw) {
			markCleared("toolchain")
		} else if err := json.Unmarshal(raw, &g.Toolchain); err != nil {
			return fmt.Errorf("global.toolchain: %w", err)
		}
	}
	if raw, ok := rawMap["options"]; ok {
		if isJSONNull(raw) {
			markCleared("options")
		} else {
			var opts map[string]any
			if err := json.Unmarshal(raw, &opts); err != nil {
				return fmt.Errorf("global.options: %w", err)
			}
			if opts != nil {
				g.Options = opts
			}
		}
	}
	return nil
}

func (g *GlobalConfig) MarshalJSON() ([]byte, error) {
	m := make(map[string]any)
	if g.ClearedFields["toolchain"] {
		m["toolchain"] = nil
	} else if g.Toolchain != "" {
		m["toolchain"] = g.Toolchain
	}
	if g.ClearedFields["options"] {
		m["options"] = nil
	} else if len(g.Options) > 0 {
		m["options"] = g.Options
	}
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
	if e.ClearedFields != nil {
		out.ClearedFields = maps.Clone(e.ClearedFields)
	}
	return &out
}

func (e *EntryConfig) IsEmpty() bool {
	if e == nil {
		return true
	}
	return len(e.Options) == 0 && e.KConfig == "" && e.SelectedPreset == "" && len(e.ClearedFields) == 0
}

func (e *EntryConfig) UnmarshalJSON(data []byte) error {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		return err
	}
	if rawMap == nil {
		return nil
	}
	*e = EntryConfig{Options: make(map[string]any)}
	markCleared := func(field string) {
		if e.ClearedFields == nil {
			e.ClearedFields = make(map[string]bool)
		}
		e.ClearedFields[field] = true
	}
	if raw, ok := rawMap["options"]; ok {
		if isJSONNull(raw) {
			markCleared("options")
		} else {
			var opts map[string]any
			if err := json.Unmarshal(raw, &opts); err != nil {
				return fmt.Errorf("entry.options: %w", err)
			}
			if opts != nil {
				e.Options = opts
			}
		}
	}
	if raw, ok := rawMap["kconfig"]; ok {
		if isJSONNull(raw) {
			markCleared("kconfig")
		} else if err := json.Unmarshal(raw, &e.KConfig); err != nil {
			return fmt.Errorf("entry.kconfig: %w", err)
		}
	}
	if raw, ok := rawMap["selected_preset"]; ok {
		if isJSONNull(raw) {
			markCleared("selected_preset")
		} else if err := json.Unmarshal(raw, &e.SelectedPreset); err != nil {
			return fmt.Errorf("entry.selected_preset: %w", err)
		}
	}
	return nil
}

func (e *EntryConfig) MarshalJSON() ([]byte, error) {
	m := make(map[string]any)
	if e.ClearedFields["options"] {
		m["options"] = nil
	} else if len(e.Options) > 0 {
		m["options"] = e.Options
	}
	if e.ClearedFields["kconfig"] {
		m["kconfig"] = nil
	} else if e.KConfig != "" {
		m["kconfig"] = e.KConfig
	}
	if e.ClearedFields["selected_preset"] {
		m["selected_preset"] = nil
	} else if e.SelectedPreset != "" {
		m["selected_preset"] = e.SelectedPreset
	}
	return json.Marshal(m)
}

// Clone copies the configuration containers so a phase can mutate option
// values without changing the caller's snapshot until it commits.
func (c *ConfigFile) Clone() *ConfigFile {
	if c == nil {
		return nil
	}
	out := *c
	if c.Roots != nil {
		out.Roots = append([]string(nil), c.Roots...)
	}
	if c.Global != nil {
		out.Global = c.Global.Clone()
	}
	out.Entries = make(map[string]*EntryConfig, len(c.Entries))
	for name, entry := range c.Entries {
		out.Entries[name] = entry.Clone()
	}
	if c.Shared != nil {
		out.Shared = c.Shared.Clone()
	}
	if c.Units != nil {
		out.Units = make(map[string]*UnitConfig, len(c.Units))
		for name, u := range c.Units {
			out.Units[name] = u.Clone()
		}
	}
	if c.ClearedFields != nil {
		out.ClearedFields = maps.Clone(c.ClearedFields)
	}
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
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		return err
	}
	if rawMap == nil {
		return fmt.Errorf("invalid null config content")
	}

	allowed := map[string]bool{
		"version":     true,
		"description": true,
		"extends":     true,
		"root":        true,
		"roots":       true,
		"global":      true,
		"entries":     true,
		"shared":      true,
		"units":       true,
	}
	_, isMultiRaw := rawMap["units"]
	if isMultiRaw {
		for k := range rawMap {
			if !allowed[k] {
				return fmt.Errorf("unknown top-level field %q in multi-unit configuration", k)
			}
		}
	}

	*cfg = *newConfigFile()
	markCleared := func(field string) {
		if cfg.ClearedFields == nil {
			cfg.ClearedFields = make(map[string]bool)
		}
		cfg.ClearedFields[field] = true
	}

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
	if raw, ok := rawMap["description"]; ok && !isJSONNull(raw) {
		if err := json.Unmarshal(raw, &cfg.Description); err != nil {
			return fmt.Errorf("description: %w", err)
		}
	}
	if raw, ok := rawMap["extends"]; ok && !isJSONNull(raw) {
		if err := json.Unmarshal(raw, &cfg.Extends); err != nil {
			return fmt.Errorf("extends: %w", err)
		}
	}
	if raw, ok := rawMap["root"]; ok {
		if isJSONNull(raw) {
			markCleared("root")
		} else if err := json.Unmarshal(raw, &cfg.Root); err != nil {
			return fmt.Errorf("root: %w", err)
		}
	}
	if raw, ok := rawMap["roots"]; ok {
		if isJSONNull(raw) {
			markCleared("roots")
		} else if err := json.Unmarshal(raw, &cfg.Roots); err != nil {
			return fmt.Errorf("roots: %w", err)
		}
	}
	if raw, ok := rawMap["global"]; ok {
		if isJSONNull(raw) {
			cfg.Global = nil
			markCleared("global")
		} else {
			var g GlobalConfig
			if err := json.Unmarshal(raw, &g); err != nil {
				return err
			}
			cfg.Global = &g
		}
	}
	if raw, ok := rawMap["entries"]; ok {
		if isJSONNull(raw) {
			markCleared("entries")
		} else {
			entries, err := unmarshalEntriesMap(raw, isMultiRaw)
			if err != nil {
				return err
			}
			cfg.Entries = entries
		}
	}
	if raw, ok := rawMap["shared"]; ok {
		if !isMultiRaw {
			return fmt.Errorf("single-unit configuration must not declare top-level shared")
		}
		if isJSONNull(raw) {
			markCleared("shared")
		} else {
			var sh SharedConfig
			if err := json.Unmarshal(raw, &sh); err != nil {
				return fmt.Errorf("shared: %w", err)
			}
			cfg.Shared = &sh
		}
	}
	if raw, ok := rawMap["units"]; ok {
		cfg.HasUnitsField = true
		if isJSONNull(raw) {
			return fmt.Errorf("units must be a JSON object, not null")
		}
		var rawUnits map[string]json.RawMessage
		if err := json.Unmarshal(raw, &rawUnits); err != nil {
			return fmt.Errorf("units: %w", err)
		}
		cfg.Units = make(map[string]*UnitConfig, len(rawUnits))
		for name, rawUnit := range rawUnits {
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
	m := make(map[string]any)
	m["version"] = cfg.Version
	if cfg.Description != "" {
		m["description"] = cfg.Description
	}
	if cfg.Extends != "" {
		m["extends"] = cfg.Extends
	}
	if cfg.ClearedFields["root"] {
		m["root"] = nil
	} else if cfg.Root != "" {
		m["root"] = cfg.Root
	}
	if cfg.ClearedFields["roots"] {
		m["roots"] = nil
	} else if len(cfg.Roots) > 0 {
		m["roots"] = cfg.Roots
	}
	if cfg.ClearedFields["global"] {
		m["global"] = nil
	} else if cfg.Global != nil && !cfg.Global.IsEmpty() {
		m["global"] = cfg.Global
	}
	if cfg.ClearedFields["entries"] {
		m["entries"] = nil
	} else if len(cfg.Entries) > 0 || (!cfg.HasUnitsField && len(cfg.Units) == 0) {
		entries := cfg.Entries
		if entries == nil {
			entries = make(map[string]*EntryConfig)
		}
		m["entries"] = entries
	}
	if cfg.ClearedFields["shared"] {
		m["shared"] = nil
	} else if cfg.Shared != nil && !cfg.Shared.IsEmpty() {
		m["shared"] = cfg.Shared
	}
	if cfg.HasUnitsField || len(cfg.Units) > 0 {
		m["units"] = cfg.Units
	}
	return json.Marshal(m)
}

func PruneEmptyEntries(cfg *ConfigFile) {
	if cfg == nil {
		return
	}
	for name, entry := range cfg.Entries {
		if entry != nil && entry.IsEmpty() {
			delete(cfg.Entries, name)
		}
	}
	if cfg.Entries == nil {
		cfg.Entries = make(map[string]*EntryConfig)
	}
	if cfg.Global != nil && cfg.Global.IsEmpty() {
		cfg.Global = nil
	}
	if cfg.Shared != nil {
		for name, entry := range cfg.Shared.Entries {
			if entry != nil && entry.IsEmpty() {
				delete(cfg.Shared.Entries, name)
			}
		}
		if cfg.Shared.Global != nil && cfg.Shared.Global.IsEmpty() {
			cfg.Shared.Global = nil
		}
		if cfg.Shared.IsEmpty() {
			cfg.Shared = nil
		}
	}
	for _, u := range cfg.Units {
		if u == nil {
			continue
		}
		for name, entry := range u.Entries {
			if entry != nil && entry.IsEmpty() {
				delete(u.Entries, name)
			}
		}
		if u.Global != nil && u.Global.IsEmpty() {
			u.Global = nil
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

func (c *ConfigFile) SetOption(pkg, name string, val any) {
	if c == nil {
		return
	}
	if pkg == "" {
		if c.Global == nil {
			c.Global = &GlobalConfig{Options: make(map[string]any)}
		}
		if c.ClearedFields != nil {
			delete(c.ClearedFields, "global")
		}
		switch name {
		case api.ToolchainOptionName:
			if s, ok := val.(string); ok {
				c.Global.Toolchain = s
				if c.Global.ClearedFields != nil {
					delete(c.Global.ClearedFields, "toolchain")
				}
			}
		default:
			if c.Global.Options == nil {
				c.Global.Options = make(map[string]any)
			}
			delete(c.Global.ClearedFields, "options")
			c.Global.Options[name] = val
		}
		return
	}
	if c.ClearedFields != nil {
		delete(c.ClearedFields, "entries")
	}
	entry := GetEntry(c, pkg)
	delete(entry.ClearedFields, "options")
	entry.Options[name] = val
	SetEntry(c, pkg, entry)
}

func (c *ConfigFile) UnsetOption(pkg, name string) bool {
	if c == nil {
		return false
	}
	if pkg == "" {
		if c.Global == nil {
			return false
		}
		switch name {
		case api.ToolchainOptionName:
			had := c.Global.Toolchain != "" || c.Global.ClearedFields["toolchain"]
			c.Global.Toolchain = ""
			if c.Global.ClearedFields != nil {
				delete(c.Global.ClearedFields, "toolchain")
			}
			return had
		default:
			if c.Global.Options == nil {
				return false
			}
			_, had := c.Global.Options[name]
			delete(c.Global.Options, name)
			return had
		}
	}
	if c.Entries == nil {
		return false
	}
	entry, ok := c.Entries[pkg]
	if !ok || entry == nil || entry.Options == nil {
		return false
	}
	_, had := entry.Options[name]
	delete(entry.Options, name)
	return had
}

func (c *ConfigFile) HasExplicitOption(pkg, name string) bool {
	if c == nil {
		return false
	}
	if pkg == "" {
		if c.Global == nil {
			return false
		}
		switch name {
		case api.ToolchainOptionName:
			return c.Global.Toolchain != ""
		default:
			v, ok := c.Global.Options[name]
			return ok && v != nil
		}
	}
	if c.Entries == nil {
		return false
	}
	entry := c.Entries[pkg]
	if entry == nil || entry.Options == nil {
		return false
	}
	v, ok := entry.Options[name]
	return ok && v != nil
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
	val, err := CoerceValue(raw, opt.Type())
	if err != nil {
		if keyLabel != "" {
			return nil, fmt.Errorf("%s: %w", keyLabel, err)
		}
		return nil, err
	}
	if opt.Type() == api.OptionChoice {
		s, _ := val.(string)
		if !IsValidChoice(s, opt.Values()) {
			if keyLabel != "" {
				return nil, fmt.Errorf("%s: invalid choice %q (available: %s)", keyLabel, s, strings.Join(opt.Values(), ", "))
			}
			return nil, fmt.Errorf("invalid choice %q (available: %s)", s, strings.Join(opt.Values(), ", "))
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
			return nil, fmt.Errorf("invalid bool value: %q (use true/false, on/off, or 1/0)", raw)
		}
	case api.OptionInt:
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid int value: %q", raw)
		}
		if f != float64(int(f)) {
			return nil, fmt.Errorf("invalid int value: %q (must be an integer)", raw)
		}
		return f, nil
	case api.OptionString, api.OptionChoice:
		return raw, nil
	default:
		return nil, fmt.Errorf("unknown option type: %d", optType)
	}
}

func IsValidChoice(val string, choices []string) bool {
	if len(choices) == 0 {
		return true
	}
	for _, c := range choices {
		if c == val {
			return true
		}
	}
	return false
}
