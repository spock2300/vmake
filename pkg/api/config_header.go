package api

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

var macroNameReplacer = strings.NewReplacer("-", "_", "+", "_")
var choiceMacroReplacer = strings.NewReplacer("-", "_", "+", "_", "/", "_")

func configMacroName(optName string) string {
	return "CONFIG_" + strings.ToUpper(macroNameReplacer.Replace(optName))
}

type configEntryKind int

const (
	ceBoolTrue configEntryKind = iota
	ceBoolFalse
	ceInt
	ceString
)

type configEntry struct {
	macro string
	val   string
	kind  configEntryKind
}

func validMacroName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		switch {
		case r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z'):
		case r >= '0' && r <= '9':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func validOptionName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c == '_' || c == '-' || c == '+' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9'):
		default:
			return false
		}
	}
	return validMacroName(configMacroName(name))
}

func validMacroTemplate(tmpl string) bool {
	if tmpl == "" {
		return false
	}
	idx := strings.IndexByte(tmpl, '%')
	if idx < 0 {
		return validMacroName(tmpl)
	}
	if !validMacroName(tmpl[:idx]) {
		return false
	}
	rest := tmpl[idx+1:]
	if len(rest) == 0 || (rest[0] != 's' && rest[0] != 'v') {
		return false
	}
	for i := 1; i < len(rest); i++ {
		c := rest[i]
		switch {
		case c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9'):
		default:
			return false
		}
	}
	return true
}

func macroNameError(format string, args ...any) error {
	return fmt.Errorf("invalid C macro name: "+format, args...)
}

func validateOptionMacroTemplate(opt *Option) error {
	if opt == nil {
		return nil
	}
	custom := opt.MacroName()
	if custom == "" {
		return nil
	}
	if strings.Contains(custom, "%") {
		if !validMacroTemplate(custom) {
			return macroNameError("option %q: SetMacroName template %q must start with an identifier and contain at most one %%s or %%v verb with identifier characters only", opt.name, custom)
		}
		return nil
	}
	if !validMacroName(custom) {
		return macroNameError("option %q: SetMacroName %q is not a valid C identifier", opt.name, custom)
	}
	return nil
}

func validateOptionMacroName(opt *Option, rendered string) error {
	if !validMacroName(rendered) {
		if opt != nil && opt.name != "" {
			return macroNameError("option %q", opt.name)
		}
		return macroNameError("rendered name is not a valid C identifier")
	}
	if opt == nil {
		return nil
	}
	if opt.name != "" && !validOptionName(opt.name) {
		return macroNameError("option %q has an invalid option name", opt.name)
	}
	return validateOptionMacroTemplate(opt)
}

func renderOptionMacroTemplate(tmpl string, val any) string {
	return fmt.Sprintf(tmpl, fmt.Sprintf("%v", val))
}

func choiceMacroName(base, value string) string {
	return base + "_" + strings.ToUpper(choiceMacroReplacer.Replace(value))
}

func validateOptionMacroValue(opt *Option, name string, val any) error {
	if opt == nil {
		return macroNameError("option is nil")
	}
	if name == "" {
		name = opt.name
	}
	if name != "" && !validOptionName(name) {
		return macroNameError("option %q has an invalid option name", name)
	}
	custom := opt.MacroName()
	if custom != "" {
		if strings.Contains(custom, "%") {
			if !validMacroTemplate(custom) {
				return macroNameError("option %q: SetMacroName template %q must start with an identifier and contain at most one %%s or %%v verb with identifier characters only", name, custom)
			}
			if !validMacroName(renderOptionMacroTemplate(custom, val)) {
				return macroNameError("option %q", name)
			}
			return nil
		}
		if !validMacroName(custom) {
			return macroNameError("option %q: SetMacroName %q is not a valid C identifier", name, custom)
		}
		if opt.Type() == OptionChoice {
			if s, ok := val.(string); ok && !validMacroName(choiceMacroName(custom, s)) {
				return macroNameError("option %q", name)
			}
		}
		return nil
	}
	if name == "" {
		return nil
	}
	base := configMacroName(name)
	if !validMacroName(base) {
		return macroNameError("option %q", name)
	}
	if opt.Type() == OptionChoice {
		if s, ok := val.(string); ok && !validMacroName(choiceMacroName(base, s)) {
			return macroNameError("option %q", name)
		}
	}
	return nil
}

func validateOptionValueType(opt *Option, val any) error {
	switch opt.Type() {
	case OptionBool:
		if _, ok := val.(bool); !ok {
			return fmt.Errorf("option %q is bool, got %T value %v", opt.Name(), val, val)
		}
	case OptionInt:
		n, ok := exactIntValue(val)
		if !ok {
			return fmt.Errorf("option %q is int, got %T value %v", opt.Name(), val, val)
		}
		if min, max, hasRange := opt.Range(); hasRange && (n < int64(min) || n > int64(max)) {
			return fmt.Errorf("out of range [%d, %d]", min, max)
		}
	case OptionString, OptionChoice:
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("option %q is %s, got %T value %v", opt.Name(), opt.Type(), val, val)
		}
		if opt.Type() == OptionChoice && len(opt.Values()) > 0 && !slices.Contains(opt.Values(), s) {
			return fmt.Errorf("option %q value %q is not in SetValues(%v)", opt.Name(), s, opt.Values())
		}
	default:
		return fmt.Errorf("option %q has invalid type %v", opt.Name(), opt.Type())
	}
	return nil
}

func formatCStringLiteral(s string) string {
	var sb strings.Builder
	sb.Grow(len(s) + 2)
	sb.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			sb.WriteString(`\\`)
		case '"':
			sb.WriteString(`\"`)
		case '\n':
			sb.WriteString(`\n`)
		case '\r':
			sb.WriteString(`\r`)
		case '\t':
			sb.WriteString(`\t`)
		case '?':
			if i > 0 && s[i-1] == '?' && i+1 < len(s) && strings.ContainsRune("=/'()!<>-", rune(s[i+1])) {
				sb.WriteString(`\?`)
			} else {
				sb.WriteByte(c)
			}
		default:
			if c < 0x20 || c == 0x7f {
				fmt.Fprintf(&sb, "\\%03o", c)
			} else {
				sb.WriteByte(c)
			}
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

func macroEntriesChecked(macro string, typ OptionType, val any) ([]configEntry, error) {
	switch typ {
	case OptionBool:
		v, ok := val.(bool)
		if !ok {
			return nil, fmt.Errorf("expected bool value, got %T", val)
		}
		if v {
			return []configEntry{{macro: macro, val: "1", kind: ceBoolTrue}}, nil
		}
		return []configEntry{{macro: macro, kind: ceBoolFalse}}, nil
	case OptionInt:
		n, ok := exactIntValue(val)
		if !ok {
			return nil, fmt.Errorf("expected int value, got %T", val)
		}
		return []configEntry{{macro: macro, val: strconv.FormatInt(n, 10), kind: ceInt}}, nil
	case OptionString, OptionChoice:
		s, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("expected %s value, got %T", typ, val)
		}
		entries := []configEntry{{macro: macro, val: s, kind: ceString}}
		if typ == OptionChoice {
			choiceMacro := choiceMacroName(macro, s)
			if !validMacroName(choiceMacro) {
				return nil, macroNameError("choice value produces an invalid C identifier")
			}
			entries = append(entries, configEntry{macro: choiceMacro, val: "1", kind: ceBoolTrue})
		}
		return entries, nil
	}
	return nil, fmt.Errorf("invalid option type %v", typ)
}

func macroEntries(macro string, typ OptionType, val any) []configEntry {
	entries, err := macroEntriesChecked(macro, typ, val)
	if err != nil {
		return nil
	}
	return entries
}

func optionMacroEntries(opt *Option, name string, val any) ([]configEntry, error) {
	if opt == nil {
		return nil, fmt.Errorf("option %q is nil", name)
	}
	if name == "" {
		name = opt.name
	}
	switch opt.Type() {
	case OptionBool:
		if _, ok := val.(bool); !ok {
			return nil, fmt.Errorf("option %q: expected bool value, got %T", name, val)
		}
	case OptionInt:
		if _, ok := exactIntValue(val); !ok {
			return nil, fmt.Errorf("option %q: expected int value, got %T", name, val)
		}
	case OptionString, OptionChoice:
		if _, ok := val.(string); !ok {
			return nil, fmt.Errorf("option %q: expected %s value, got %T", name, opt.Type(), val)
		}
	default:
		return nil, fmt.Errorf("option %q has invalid type %v", name, opt.Type())
	}
	if err := validateOptionMacroValue(opt, name, val); err != nil {
		return nil, err
	}
	custom := opt.MacroName()
	if custom != "" && strings.Contains(custom, "%") {
		switch v := val.(type) {
		case bool:
			if !v {
				return nil, nil
			}
		case string:
			if v == "" {
				return nil, nil
			}
		}
		rendered := renderOptionMacroTemplate(custom, val)
		if err := validateOptionMacroName(opt, rendered); err != nil {
			return nil, err
		}
		return []configEntry{{macro: rendered, val: "1", kind: ceBoolTrue}}, nil
	}
	macro := configMacroName(name)
	if custom != "" {
		macro = custom
	}
	if err := validateOptionMacroName(opt, macro); err != nil {
		return nil, err
	}
	entries, err := macroEntriesChecked(macro, opt.Type(), val)
	if err != nil {
		return nil, fmt.Errorf("option %q: %w", name, err)
	}
	for _, entry := range entries {
		if !validMacroName(entry.macro) {
			return nil, macroNameError("option %q", name)
		}
	}
	return entries, nil
}

func collectConfigEntriesWithError(opts map[string]*Option, cfgVals map[string]any) ([]configEntry, error) {
	names := slices.Sorted(maps.Keys(opts))
	var entries []configEntry
	for _, name := range names {
		opt := opts[name]
		if opt == nil {
			return nil, fmt.Errorf("option %q is nil", name)
		}
		if opt.IsGlobal() {
			continue
		}
		val, ok := cfgVals[name]
		if !ok {
			val = opt.Default()
		}
		if val == nil {
			continue
		}
		optionEntries, err := optionMacroEntries(opt, name, val)
		if err != nil {
			return nil, err
		}
		entries = append(entries, optionEntries...)
	}
	return entries, nil
}

func collectConfigEntries(opts map[string]*Option, cfgVals map[string]any) []configEntry {
	entries, err := collectConfigEntriesWithError(opts, cfgVals)
	if err != nil {
		fatalScript("", "ConfigToDefines", "%v", err)
	}
	return entries
}

func formatDefine(e configEntry) (string, bool) {
	if !validMacroName(e.macro) {
		return "", false
	}
	switch e.kind {
	case ceBoolTrue, ceInt:
		return e.macro + "=" + e.val, true
	case ceString:
		return e.macro + "=" + formatCStringLiteral(e.val), true
	default:
		return "", false
	}
}

func (o *Option) MacroDefines(val any) ([]string, error) {
	if o == nil {
		return nil, fmt.Errorf("option is nil")
	}
	entries, err := optionMacroEntries(o, o.name, val)
	if err != nil {
		return nil, err
	}
	var defines []string
	for _, entry := range entries {
		if define, ok := formatDefine(entry); ok {
			defines = append(defines, define)
		}
	}
	return defines, nil
}

func configDefinesWithError(opts map[string]*Option, cfgVals map[string]any) ([]string, error) {
	entries, err := collectConfigEntriesWithError(opts, cfgVals)
	if err != nil {
		return nil, err
	}
	var defines []string
	for _, entry := range entries {
		if !validMacroName(entry.macro) {
			return nil, macroNameError("generated macro name is not a valid C identifier")
		}
		if define, ok := formatDefine(entry); ok {
			defines = append(defines, define)
		}
	}
	return defines, nil
}

func configHeaderWithError(opts map[string]*Option, cfgVals map[string]any) (string, error) {
	entries, err := collectConfigEntriesWithError(opts, cfgVals)
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	sb.WriteString("#ifndef VMAKE_AUTOCONF_H\n")
	sb.WriteString("#define VMAKE_AUTOCONF_H\n\n")
	for _, entry := range entries {
		if !validMacroName(entry.macro) {
			return "", macroNameError("generated macro name is not a valid C identifier")
		}
		switch entry.kind {
		case ceBoolTrue:
			sb.WriteString(fmt.Sprintf("#define %s 1\n", entry.macro))
		case ceBoolFalse:
			sb.WriteString(fmt.Sprintf("/* #undef %s */\n", entry.macro))
		case ceInt:
			sb.WriteString(fmt.Sprintf("#define %s %s\n", entry.macro, entry.val))
		case ceString:
			sb.WriteString(fmt.Sprintf("#define %s %s\n", entry.macro, formatCStringLiteral(entry.val)))
		}
	}
	sb.WriteString("\n#endif\n")
	return sb.String(), nil
}

func BindConfigDefines(opts map[string]*Option, cfgVals map[string]any) ([]string, error) {
	return configDefinesWithError(opts, cfgVals)
}

func BindConfigHeader(opts map[string]*Option, cfgVals map[string]any) (string, error) {
	return configHeaderWithError(opts, cfgVals)
}

func ConfigToDefines(opts map[string]*Option, cfgVals map[string]any) []string {
	defines, err := configDefinesWithError(opts, cfgVals)
	if err != nil {
		fatalScript("", "ConfigToDefines", "%v", err)
	}
	return defines
}

func ConfigToHeader(opts map[string]*Option, cfgVals map[string]any) string {
	content, err := configHeaderWithError(opts, cfgVals)
	if err != nil {
		fatalScript("", "ConfigToHeader", "%v", err)
	}
	return content
}

func WriteConfigHeader(dir string, content string) error {
	return writeFileIfChanged(filepath.Join(dir, "autoconf.h"), []byte(content), nil)
}

// mergeMapNoOverwrite copies entries from src into dst, without overwriting existing keys.
func mergeMapNoOverwrite[K comparable, V any](dst, src map[K]V) {
	for k, v := range src {
		if _, exists := dst[k]; !exists {
			dst[k] = v
		}
	}
}
