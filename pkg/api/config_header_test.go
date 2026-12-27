package api

import (
	"reflect"
	"strings"
	"testing"
)

func TestConfigMacroName(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"feature", "CONFIG_FEATURE"},
		{"my-flag", "CONFIG_MY_FLAG"},
		{"Mixed-Case", "CONFIG_MIXED_CASE"},
	}
	for _, tt := range tests {
		if got := configMacroName(tt.in); got != tt.want {
			t.Errorf("configMacroName(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestConfigToDefinesBool(t *testing.T) {
	opts := map[string]*Option{
		"on":       {name: "on", optType: OptionBool, defaultVal: true},
		"off":      {name: "off", optType: OptionBool, defaultVal: false},
		"override": {name: "override", optType: OptionBool, defaultVal: false},
	}
	vals := map[string]any{"override": true}
	defs := configToDefines(opts, vals)

	if !contains(defs, "CONFIG_ON=1") {
		t.Errorf("expected CONFIG_ON=1 in %v", defs)
	}
	if contains(defs, "CONFIG_OFF=") {
		t.Errorf("CONFIG_OFF should not appear (false bool), got %v", defs)
	}
	if !contains(defs, "CONFIG_OVERRIDE=1") {
		t.Errorf("expected CONFIG_OVERRIDE=1 (overridden to true), got %v", defs)
	}
}

func TestConfigToDefinesInt(t *testing.T) {
	opts := map[string]*Option{
		"size": {name: "size", optType: OptionInt, defaultVal: 0},
	}
	vals := map[string]any{"size": float64(42)}
	defs := configToDefines(opts, vals)
	if !contains(defs, "CONFIG_SIZE=42") {
		t.Errorf("expected CONFIG_SIZE=42 in %v", defs)
	}
}

func TestConfigToDefinesString(t *testing.T) {
	opts := map[string]*Option{
		"name": {name: "name", optType: OptionString, defaultVal: ""},
	}
	vals := map[string]any{"name": "hello"}
	defs := configToDefines(opts, vals)
	if !contains(defs, `CONFIG_NAME="hello"`) {
		t.Errorf("expected CONFIG_NAME=\"hello\" in %v", defs)
	}
}

func TestConfigToDefinesChoiceEmitsExtraMacro(t *testing.T) {
	opts := map[string]*Option{
		"arch": {name: "arch", optType: OptionChoice, defaultVal: "arm"},
	}
	vals := map[string]any{"arch": "arm-cortex"}
	defs := configToDefines(opts, vals)
	if !contains(defs, `CONFIG_ARCH="arm-cortex"`) {
		t.Errorf("missing choice value define in %v", defs)
	}
	if !contains(defs, "CONFIG_ARCH_ARM_CORTEX=1") {
		t.Errorf("missing choice selection macro in %v", defs)
	}
}

func TestConfigToDefinesSkipsGlobal(t *testing.T) {
	opts := map[string]*Option{
		"global-opt": {name: "global-opt", optType: OptionBool, defaultVal: true, isGlobal: true},
		"local-opt":  {name: "local-opt", optType: OptionBool, defaultVal: true},
	}
	defs := configToDefines(opts, nil)
	if contains(defs, "CONFIG_GLOBAL_OPT") {
		t.Errorf("global option should be skipped, got %v", defs)
	}
	if !contains(defs, "CONFIG_LOCAL_OPT=1") {
		t.Errorf("local option should appear, got %v", defs)
	}
}

func TestConfigToHeaderStructure(t *testing.T) {
	opts := map[string]*Option{
		"on":  {name: "on", optType: OptionBool, defaultVal: true},
		"off": {name: "off", optType: OptionBool, defaultVal: false},
		"n":   {name: "n", optType: OptionInt, defaultVal: 5},
		"s":   {name: "s", optType: OptionString, defaultVal: "x"},
	}
	h := configToHeader(opts, nil)
	if !strings.HasPrefix(h, "#ifndef VMAKE_AUTOCONF_H\n") {
		t.Errorf("missing guard header: %q", h[:40])
	}
	if !strings.HasSuffix(h, "\n#endif\n") {
		t.Errorf("missing guard footer: ...%q", h[len(h)-20:])
	}
	if !strings.Contains(h, "#define CONFIG_ON 1\n") {
		t.Errorf("missing #define CONFIG_ON 1")
	}
	if !strings.Contains(h, "/* #undef CONFIG_OFF */\n") {
		t.Errorf("missing /* #undef CONFIG_OFF */")
	}
	if !strings.Contains(h, `#define CONFIG_N 5`+"\n") {
		t.Errorf("missing #define CONFIG_N 5")
	}
	if !strings.Contains(h, "#define CONFIG_S \"x\"\n") {
		t.Errorf(`missing #define CONFIG_S "x"`)
	}
}

func TestMergeImportedOptionsLocalWins(t *testing.T) {
	localOpt := &Option{name: "shared", defaultVal: "local"}
	importedOpt := &Option{name: "shared", defaultVal: "imported"}
	onlyImported := &Option{name: "only-imported", defaultVal: "from-dep"}

	localOpts := map[string]*Option{"shared": localOpt}
	localVals := map[string]any{"shared": "local-value", "only-local": "L"}

	mergedOpts, mergedVals := BindMergeImportedOptionSets(localOpts, localVals, []BindImportedOptionSet{
		{
			Options: map[string]*Option{"shared": importedOpt, "only-imported": onlyImported},
			Values:  map[string]any{"shared": "imported-value", "only-imported": "I"},
		},
	})

	if mergedOpts["shared"] != localOpt {
		t.Error("local option should win on collision")
	}
	if mergedOpts["only-imported"] != onlyImported {
		t.Error("imported-only option should be added")
	}
	if mergedVals["shared"] != "local-value" {
		t.Error("local value should win on collision")
	}
	if mergedVals["only-imported"] != "I" {
		t.Error("imported-only value should be added")
	}
	if mergedVals["only-local"] != "L" {
		t.Error("local-only value should be preserved")
	}
}

func TestMergeMapNoOverwrite(t *testing.T) {
	dst := map[string]int{"a": 1, "b": 2}
	src := map[string]int{"a": 99, "c": 3}
	mergeMapNoOverwrite(dst, src)

	want := map[string]int{"a": 1, "b": 2, "c": 3}
	if !reflect.DeepEqual(dst, want) {
		t.Errorf("got %v, want %v", dst, want)
	}
}

func TestOptionMacroDefinesDefaults(t *testing.T) {
	tests := []struct {
		name string
		opt  *Option
		val  any
		want []string
	}{
		{"bool true", &Option{name: "debug", optType: OptionBool}, true, []string{"CONFIG_DEBUG=1"}},
		{"bool false", &Option{name: "debug", optType: OptionBool}, false, nil},
		{"int", &Option{name: "size", optType: OptionInt}, float64(42), []string{"CONFIG_SIZE=42"}},
		{"string", &Option{name: "label", optType: OptionString}, "board-a", []string{`CONFIG_LABEL="board-a"`}},
		{"choice", &Option{name: "mcu", optType: OptionChoice}, "py32f539", []string{
			`CONFIG_MCU="py32f539"`, "CONFIG_MCU_PY32F539=1",
		}},
		{"dashes", &Option{name: "tick-hz", optType: OptionInt}, 1000, []string{"CONFIG_TICK_HZ=1000"}},
	}
	for _, tt := range tests {
		got, err := BindOptionMacroDefines(tt.opt, tt.val)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if len(got) != len(tt.want) || (len(tt.want) > 0 && !reflect.DeepEqual(got, tt.want)) {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestOptionMacroDefinesCustomName(t *testing.T) {
	opt := &Option{name: "wifi", optType: OptionBool, macroName: "CONFIG_FIRMWARE_RADIO"}
	got, err := BindOptionMacroDefines(opt, true)
	if err != nil || !reflect.DeepEqual(got, []string{"CONFIG_FIRMWARE_RADIO=1"}) {
		t.Errorf("enabled: got %v, %v", got, err)
	}
	got, err = BindOptionMacroDefines(opt, false)
	if err != nil || len(got) != 0 {
		t.Errorf("disabled: got %v, %v", got, err)
	}
}

func TestOptionMacroDefinesTemplate(t *testing.T) {
	opt := &Option{name: "variant", optType: OptionChoice, macroName: "PY32F539xx%s"}
	got, err := BindOptionMacroDefines(opt, "M")
	if err != nil || !reflect.DeepEqual(got, []string{"PY32F539xxM=1"}) {
		t.Errorf("got %v, %v", got, err)
	}
	if _, err := BindOptionMacroDefines(opt, "M-1"); err == nil {
		t.Error("expected invalid rendered macro name error")
	}
}

func TestValidateOptionMacroName(t *testing.T) {
	local := &Option{name: "flag", optType: OptionBool, macroName: "CONFIG_FLAG"}
	if err := ValidateOption(local); err != nil {
		t.Errorf("package option with SetMacroName should pass: %v", err)
	}
	global := &Option{name: "flag", optType: OptionBool, isGlobal: true, macroName: "CONFIG_FLAG"}
	if err := ValidateOption(global); err != nil {
		t.Errorf("global option: %v", err)
	}
	bad := &Option{name: "flag", optType: OptionBool, isGlobal: true, macroName: "CONFIG-FLAG"}
	if err := ValidateOption(bad); err == nil {
		t.Error("invalid C identifier should fail")
	}
	tmpl := &Option{
		name: "variant", optType: OptionChoice, isGlobal: true,
		macroName: "PY32F539xx%s", values: []string{"G", "L", "M"},
	}
	if err := ValidateOption(tmpl); err != nil {
		t.Errorf("choice template: %v", err)
	}
	broken := &Option{
		name: "variant", optType: OptionChoice, isGlobal: true,
		macroName: "PY32F539xx%s", values: []string{"M-1"},
	}
	if err := ValidateOption(broken); err == nil {
		t.Error("choice value rendering an invalid macro name should fail")
	}
}

func TestConfigToDefinesAndHeaderCustomMacroName(t *testing.T) {
	opts := map[string]*Option{
		"freq":    {name: "freq", optType: OptionInt, defaultVal: 8000000, macroName: "HSE_VALUE"},
		"variant": {name: "variant", optType: OptionChoice, defaultVal: "M", macroName: "PY32F539xx%s"},
	}
	defs := configToDefines(opts, nil)
	if !reflect.DeepEqual(defs, []string{"HSE_VALUE=8000000", "PY32F539xxM=1"}) {
		t.Fatalf("ConfigToDefines = %v", defs)
	}
	header := configToHeader(opts, nil)
	if !strings.Contains(header, "#define HSE_VALUE 8000000\n") || !strings.Contains(header, "#define PY32F539xxM 1\n") {
		t.Fatalf("ConfigToHeader = %s", header)
	}
}

func TestOptionMacroDefinesRejectsInvalidChoiceMacro(t *testing.T) {
	opt := &Option{name: "platform", optType: OptionChoice}
	if _, err := BindOptionMacroDefines(opt, "v1.2"); err == nil {
		t.Error("choice value producing an invalid derived macro name should fail")
	}
}

func contains(slice []string, want string) bool {
	for _, s := range slice {
		if s == want {
			return true
		}
	}
	return false
}

func TestFormatCStringLiteralEscapes(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"hello", `"hello"`},
		{`a"b`, `"a\"b"`},
		{`a\b`, `"a\\b"`},
		{"line1\nline2", `"line1\nline2"`},
		{"a\rb\tc", `"a\rb\tc"`},
		{"a\x00b", `"a\000b"`},
		{"a\x01b\x7f", `"a\001b\177"`},
		{"??/", `"?\?/"`},
	}
	for _, tt := range tests {
		if got := formatCStringLiteral(tt.in); got != tt.want {
			t.Errorf("formatCStringLiteral(%q) = %s, want %s", tt.in, got, tt.want)
		}
	}
}

func TestConfigToDefinesHeaderStringEscaping(t *testing.T) {
	tests := []struct {
		val string
		lit string
	}{
		{"hello", `"hello"`},
		{`a"b`, `"a\"b"`},
		{`a\b`, `"a\\b"`},
		{"line1\nline2", `"line1\nline2"`},
		{"#define EVIL 1", `"#define EVIL 1"`},
		{"a\x00b", `"a\000b"`},
		{"a\rb\tc", `"a\rb\tc"`},
	}
	for _, tt := range tests {
		opt := &Option{name: "s", optType: OptionString, defaultVal: tt.val}
		opts := map[string]*Option{"s": opt}
		defs := configToDefines(opts, nil)
		if len(defs) != 1 || defs[0] != "CONFIG_S="+tt.lit {
			t.Errorf("ConfigToDefines(%q) = %v, want [CONFIG_S=%s]", tt.val, defs, tt.lit)
		}
		for _, d := range defs {
			if strings.ContainsAny(d, "\n\r\x00") {
				t.Errorf("define contains raw control character: %q", d)
			}
		}
		header := configToHeader(opts, nil)
		if !strings.Contains(header, "#define CONFIG_S "+tt.lit+"\n") {
			t.Errorf("ConfigToHeader(%q) missing escaped literal %s:\n%s", tt.val, tt.lit, header)
		}
		if strings.Count(header, "#define CONFIG_S ") != 1 {
			t.Errorf("header did not generate one CONFIG_S define for %q:\n%s", tt.val, header)
		}
		for _, line := range strings.Split(header, "\n") {
			if strings.HasPrefix(line, "#define EVIL") || strings.ContainsAny(line, "\r\x00") {
				t.Errorf("header generated unsafe line %q for %q", line, tt.val)
			}
		}
		got, err := BindOptionMacroDefines(opt, tt.val)
		if err != nil || len(got) != 1 || got[0] != "CONFIG_S="+tt.lit {
			t.Errorf("MacroDefines(%q) = %v, %v", tt.val, got, err)
		}
	}
}

func TestConfigGenerationRejectsInvalidMacroNames(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts map[string]*Option
	}{
		{"bad option name", map[string]*Option{"bad name": {name: "bad name", optType: OptionInt, defaultVal: 1}}},
		{"bad custom macro", map[string]*Option{"x": {name: "x", optType: OptionInt, defaultVal: 1, macroName: "BAD-NAME"}}},
		{"bad template", map[string]*Option{"x": {name: "x", optType: OptionString, defaultVal: "A", macroName: "CONFIG_%s%s"}}},
		{"bad template value", map[string]*Option{"x": {name: "x", optType: OptionString, defaultVal: "a b", macroName: "PREFIX%s"}}},
		{"bad choice suffix", map[string]*Option{"x": {name: "x", optType: OptionChoice, defaultVal: "a b"}}},
		{"wrong value type", map[string]*Option{"x": {name: "x", optType: OptionInt, defaultVal: "not-int"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, op := range []struct {
				name string
				fn   func()
			}{
				{"ConfigToDefines", func() { _ = configToDefines(tc.opts, nil) }},
				{"ConfigToHeader", func() { _ = configToHeader(tc.opts, nil) }},
			} {
				func() {
					defer func() {
						r := recover()
						bse, ok := r.(*BuildScriptError)
						if !ok || bse.Op != op.name {
							t.Errorf("%s panic = %#v, want *BuildScriptError(%s)", op.name, r, op.name)
						}
					}()
					op.fn()
				}()
			}
		})
	}
	if _, err := BindOptionMacroDefines(&Option{name: "bad name", optType: OptionInt}, 1); err == nil {
		t.Error("MacroDefines accepted invalid option name")
	}
}

func TestValidateOptionRejectsUnsafeOptionNames(t *testing.T) {
	for _, name := range []string{"", "bad name", `bad"name`, "bad#name", "bad\nname", "bad;name", "bad(name)"} {
		a := newStrictAccessor()
		expectBuildScriptError(t, func() { declareOptionInMap(a.owner, a.options, name) }, "Option")
		ctx := NewConfigContext("strictpkg")
		expectBuildScriptError(t, func() { ctx.Option(name) }, "Option")
		if err := ValidateOption(&Option{name: name, optType: OptionBool}); err == nil {
			t.Errorf("ValidateOption accepted option name %q", name)
		}
	}
	for _, name := range []string{"tick-hz", "Mixed_Case", "x9", "c++standard"} {
		if err := ValidateOption(&Option{name: name, optType: OptionBool}); err != nil {
			t.Errorf("ValidateOption rejected valid option name %q: %v", name, err)
		}
		if got := configMacroName(name); !validMacroName(got) {
			t.Errorf("configMacroName(%q) = %q is not a valid macro", name, got)
		}
	}
	if got := configMacroName("tick-hz"); got != "CONFIG_TICK_HZ" {
		t.Errorf("configMacroName(tick-hz) = %q", got)
	}
}

func TestChoiceValuesRejectUnsafeMacroNames(t *testing.T) {
	good := &Option{name: "arch", optType: OptionChoice, defaultVal: "arm-cortex"}
	if err := ValidateOption(good); err != nil {
		t.Fatalf("valid choice rejected: %v", err)
	}
	got, err := BindOptionMacroDefines(good, "arm-cortex")
	if err != nil || !reflect.DeepEqual(got, []string{`CONFIG_ARCH="arm-cortex"`, "CONFIG_ARCH_ARM_CORTEX=1"}) {
		t.Fatalf("valid choice defines = %v, %v", got, err)
	}
	for _, value := range []string{"a b", "a\nb", `a"b`, "a#b", "v1.2"} {
		opt := &Option{name: "arch", optType: OptionChoice, values: []string{value}, defaultVal: value}
		if err := ValidateOption(opt); err == nil {
			t.Errorf("ValidateOption accepted choice value %q", value)
		}
		if err := ValidateOptionValue(&Option{name: "arch", optType: OptionChoice}, value); err == nil {
			t.Errorf("ValidateOptionValue accepted choice value %q", value)
		}
		if _, err := BindOptionMacroDefines(opt, value); err == nil {
			t.Errorf("MacroDefines accepted choice value %q", value)
		}
	}
	badOpts := map[string]*Option{"arch": {name: "arch", optType: OptionChoice, defaultVal: "a b"}}
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("ConfigToDefines did not reject invalid choice macro")
			}
		}()
		_ = configToDefines(badOpts, nil)
	}()
}

func TestMacroNameTemplateValidation(t *testing.T) {
	for _, tmpl := range []string{"CONFIG_%s", "CONFIG_%v", "PY32F539xx%s", "PREFIX%s_SUFFIX", "CONFIG_FIXED"} {
		opt := &Option{name: "variant", optType: OptionChoice, defaultVal: "A", values: []string{"A"}, macroName: tmpl}
		if err := ValidateOption(opt); err != nil {
			t.Errorf("ValidateOption rejected template %q: %v", tmpl, err)
		}
		if _, err := BindOptionMacroDefines(opt, "A"); err != nil && !strings.Contains(tmpl, "%") {
			t.Errorf("MacroDefines failed for fixed name %q: %v", tmpl, err)
		}
	}
	for _, tmpl := range []string{
		"CONFIG_%s\n", "CONFIG_#%s", "CONFIG_ %s", "CONFIG_%s%s", "CONFIG_%%s",
		"CONFIG_%", "%s", "9PREFIX%s", "CONFIG-%s", "CONFIG_%x", "CONFIG_%s;evil",
	} {
		opt := &Option{name: "variant", optType: OptionString, defaultVal: "A", macroName: tmpl}
		if err := ValidateOption(opt); err == nil {
			t.Errorf("ValidateOption accepted unsafe template %q", tmpl)
		}
		if _, err := BindOptionMacroDefines(opt, "A"); err == nil {
			t.Errorf("MacroDefines accepted unsafe template %q", tmpl)
		}
	}
	tmpl := &Option{name: "variant", optType: OptionString, defaultVal: "A", macroName: "CONFIG_%s"}
	if err := ValidateOption(tmpl); err != nil {
		t.Fatalf("valid template rejected: %v", err)
	}
	if err := ValidateOptionValue(tmpl, "A"); err != nil {
		t.Errorf("valid rendered value rejected: %v", err)
	}
	if err := ValidateOptionValue(tmpl, "a b"); err == nil || strings.Contains(err.Error(), "a b") {
		t.Errorf("invalid rendered value = %v, want safe invalid C macro name error", err)
	}
	if err := ValidateOptionValue(tmpl, "a\nb"); err == nil {
		t.Error("ValidateOptionValue accepted newline rendering invalid macro")
	}
	if _, err := BindOptionMacroDefines(tmpl, "a b"); err == nil {
		t.Error("MacroDefines accepted value rendering invalid macro")
	}
	badDefault := &Option{name: "variant", optType: OptionString, defaultVal: "a b", macroName: "PREFIX%s"}
	if err := ValidateOption(badDefault); err == nil {
		t.Error("ValidateOption accepted default rendering invalid macro")
	}
	badChoice := &Option{name: "variant", optType: OptionChoice, defaultVal: "M", values: []string{"M", "M-1"}, macroName: "PREFIX%s"}
	if err := ValidateOption(badChoice); err == nil {
		t.Error("ValidateOption accepted choice rendering invalid macro")
	}
	// fixed custom name still accepts choice suffix validation
	fixedChoice := &Option{name: "platform", optType: OptionChoice, defaultVal: "v1.2", values: []string{"v1.2"}}
	if err := ValidateOption(fixedChoice); err == nil {
		t.Error("ValidateOption accepted choice with invalid derived macro")
	}
}

func TestValidateOptionValueChecksCStringRepresentation(t *testing.T) {
	opt := &Option{name: "label", optType: OptionString}
	for _, val := range []string{"hello", "a\"b", "a\\b", "line1\nline2", "a\x00b", "a\rb\tc"} {
		if err := ValidateOptionValue(opt, val); err != nil {
			t.Errorf("ValidateOptionValue(%q) rejected safely escaped value: %v", val, err)
		}
	}
}

func TestChoiceValuesNormalizeLegacyPathSeparators(t *testing.T) {
	const board = "puya/py32f539/hl/hlt53-k137"
	opt := &Option{name: "board", optType: OptionChoice, values: []string{board}, defaultVal: board}
	if err := ValidateOption(opt); err != nil {
		t.Fatalf("slash-separated board choice rejected: %v", err)
	}
	want := []string{`CONFIG_BOARD="` + board + `"`, "CONFIG_BOARD_PUYA_PY32F539_HL_HLT53_K137=1"}
	if got, err := BindOptionMacroDefines(opt, board); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("MacroDefines(%q) = %v, %v; want %v", board, got, err, want)
	}
	opts := map[string]*Option{"board": opt}
	if defs := configToDefines(opts, nil); !reflect.DeepEqual(defs, want) {
		t.Fatalf("ConfigToDefines = %v, want %v", defs, want)
	}
	header := configToHeader(opts, nil)
	for _, line := range []string{
		"#define CONFIG_BOARD \"" + board + "\"\n",
		"#define CONFIG_BOARD_PUYA_PY32F539_HL_HLT53_K137 1\n",
	} {
		if !strings.Contains(header, line) {
			t.Errorf("ConfigToHeader missing %q:\n%s", line, header)
		}
	}
	custom := &Option{name: "board", optType: OptionChoice, values: []string{board}, defaultVal: board, macroName: "BOARD_SEL"}
	if got, err := BindOptionMacroDefines(custom, board); err != nil || !reflect.DeepEqual(got, []string{`BOARD_SEL="` + board + `"`, "BOARD_SEL_PUYA_PY32F539_HL_HLT53_K137=1"}) {
		t.Fatalf("custom choice defines = %v, %v", got, err)
	}
}

func TestTemplateAndControlChoiceValuesStillRejected(t *testing.T) {
	opt := &Option{name: "board", optType: OptionChoice, values: []string{"puya/py32f539"}, defaultVal: "puya/py32f539", macroName: "CONFIG_%s"}
	if err := ValidateOption(opt); err == nil {
		t.Error("ValidateOption accepted template rendering slash into an invalid C identifier")
	}
	if _, err := BindOptionMacroDefines(opt, "puya/py32f539"); err == nil {
		t.Error("MacroDefines accepted template rendering slash into an invalid C identifier")
	}
	if err := ValidateOption(&Option{name: "board/path", optType: OptionBool}); err == nil {
		t.Error("ValidateOption accepted option name containing '/'")
	}
	for _, value := range []string{"a\x00b", "a\x01b", "a\x7fb", "a/b c"} {
		choice := &Option{name: "board", optType: OptionChoice, values: []string{value}, defaultVal: value}
		if err := ValidateOption(choice); err == nil {
			t.Errorf("ValidateOption accepted unsafe choice value %q", value)
		}
		if _, err := BindOptionMacroDefines(choice, value); err == nil {
			t.Errorf("MacroDefines accepted unsafe choice value %q", value)
		}
	}
}
