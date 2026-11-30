package kconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// loadSynth resolves the synthetic tree with the given .config text.
func loadSynth(t *testing.T, seed string) *Model {
	t.Helper()
	m, err := Load(Inputs{Repo: filepath.Join("testdata", "synth"), Seed: []byte(seed)})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// lineOf returns the .config line for a symbol, or "" when it was not written.
func lineOf(t *testing.T, m *Model, name string) string {
	t.Helper()
	for _, line := range strings.Split(m.Config(), "\n") {
		if strings.HasPrefix(line, configPrefix+name+"=") || line == "# "+configPrefix+name+" is not set" {
			return line
		}
	}
	return ""
}

func TestNumericValues(t *testing.T) {
	cases := []struct {
		name string
		seed string
		want string
		warn string
	}{
		{"hex with prefix", "CONFIG_HEXY=0x2000\n", "CONFIG_HEXY=0x2000", ""},
		{"hex without prefix", "CONFIG_HEXY=2000\n", "CONFIG_HEXY=0x2000", ""},
		{"hex upper prefix", "CONFIG_HEXY=0X1F0\n", "CONFIG_HEXY=0x1f0", ""},
		{"hex below the range", "CONFIG_HEXY=0x50\n", "CONFIG_HEXY=0x100", "HEXY: user value 0x50 is outside the range [0x100, 0x2000]; using 0x100"},
		{"hex above the range", "CONFIG_HEXY=0xffff\n", "CONFIG_HEXY=0x2000", "HEXY: user value 0xffff is outside the range [0x100, 0x2000]; using 0x2000"},
		{"hex garbage falls back", "CONFIG_HEXY=zzz\n", "CONFIG_HEXY=0x1000", `HEXY: user value "zzz" is not a valid hex; ignoring it`},
		{"int in range", "CONFIG_NUM=7\n", "CONFIG_NUM=7", ""},
		{"int below the range", "CONFIG_NUM=0\n", "CONFIG_NUM=1", "NUM: user value 0 is outside the range [1, 31]; using 1"},
		{"int above the range", "CONFIG_NUM=99\n", "CONFIG_NUM=31", "NUM: user value 99 is outside the range [1, 31]; using 31"},
		{"int garbage falls back", "CONFIG_NUM=seven\n", "CONFIG_NUM=3", `NUM: user value "seven" is not a valid int; ignoring it`},
		{"no range", "CONFIG_NUM_NO_RANGE=-5\n", "CONFIG_NUM_NO_RANGE=-5", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := loadSynth(t, tc.seed)
			if got := lineOf(t, m, symbolOfLine(tc.want)); got != tc.want {
				t.Errorf("Config() line = %q, want %q", got, tc.want)
			}
			name := symbolOfLine(tc.want)
			if tc.warn != "" && countWarn(m, tc.warn) != 1 {
				t.Errorf("warnings %q mention %q %d times, want once", m.Warnings(), tc.warn, countWarn(m, tc.warn))
			}
			if tc.warn == "" {
				for _, w := range m.Warnings() {
					if strings.Contains(w, name+":") {
						t.Errorf("unexpected warning for %s: %q", name, w)
					}
				}
			}
		})
	}
}

func TestNumericDefaultClamps(t *testing.T) {
	m := loadSynth(t, "")
	if got := lineOf(t, m, "HEXY_DEFAULT_OUT"); got != "CONFIG_HEXY_DEFAULT_OUT=0x100" {
		t.Errorf("out-of-range default = %q, want it clamped to 0x100", got)
	}
	if countWarn(m, "default value 0x80 is outside the range [0x100, 0x2000]; using 0x100") != 1 {
		t.Errorf("warnings %q do not mention the clamped default", m.Warnings())
	}
	if got, want := m.Autoconf(), "#define CONFIG_HEXY 0x1000\n#define CONFIG_HEXY_DEFAULT_OUT 0x100\n"; !strings.HasPrefix(got, want) {
		t.Errorf("Autoconf() = %q, want it to start with %q", got, want)
	}
}

// symbolOfLine extracts the symbol name from a .config line.
func symbolOfLine(line string) string {
	line = strings.TrimPrefix(line, configPrefix)
	line = strings.TrimPrefix(line, "# ")
	if i := strings.IndexAny(line, "="); i >= 0 {
		return line[:i]
	}
	return strings.TrimSuffix(line, " is not set")
}

func countWarn(m *Model, sub string) int {
	n := 0
	for _, w := range m.Warnings() {
		if strings.Contains(w, sub) {
			n++
		}
	}
	return n
}

// TestParseNum pins the numeric reader directly, including the forms a
// hand-written .config can contain.
func TestParseNum(t *testing.T) {
	cases := []struct {
		text string
		typ  Type
		n    int64
		ok   bool
	}{
		{"0x1f", Hex, 31, true},
		{"0X1F", Hex, 31, true},
		{"1f", Hex, 31, true},
		{"-0x10", Hex, -16, true},
		{"", Hex, 0, false},
		{"0x", Hex, 0, false},
		{"12", Int, 12, true},
		{"-1", Int, -1, true},
		{"0x10", Int, 0, false},
		{"", Int, 0, false},
	}
	for _, tc := range cases {
		n, ok := parseNum(tc.text, tc.typ)
		if n != tc.n || ok != tc.ok {
			t.Errorf("parseNum(%q, %v) = %d/%v, want %d/%v", tc.text, tc.typ, n, ok, tc.n, tc.ok)
		}
	}
}

func TestSynthTreeLoads(t *testing.T) {
	// The fixture must stay parseable from a non-test path too.
	if _, err := os.Stat(filepath.Join("testdata", "synth", "Kconfig")); err != nil {
		t.Fatal(err)
	}
}

func TestExpressionDefaults(t *testing.T) {
	cases := []struct {
		name string
		seed string
		want map[string]string
	}{
		{
			name: "first operand wins",
			seed: "",
			want: map[string]string{"EXPR_DEFAULT": "y", "EXPR_NOT": "n"},
		},
		{
			name: "second operand",
			seed: "CONFIG_QUOTED_OTHER=y\n",
			want: map[string]string{"EXPR_DEFAULT": "y", "EXPR_NOT": "n"},
		},
		{
			name: "negation",
			seed: "CONFIG_QUOTED_BOOL=n\n",
			want: map[string]string{"EXPR_DEFAULT": "n", "EXPR_NOT": "y"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := loadSynth(t, tc.seed)
			for name, value := range tc.want {
				want := configPrefix + name + "=" + value
				if value == "n" {
					want = "# " + configPrefix + name + " is not set"
				}
				if got := lineOf(t, m, name); got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
		})
	}
}

func TestSingleQuotedStrings(t *testing.T) {
	m := loadSynth(t, "")
	if got, want := lineOf(t, m, "QUOTED_STR"), `CONFIG_QUOTED_STR="single \"quoted\" backslash \\ path"`; got != want {
		t.Errorf("quoted default = %q, want %q", got, want)
	}
	// The prompt of a single-quoted string reaches the editor without quotes.
	var found bool
	for _, item := range m.Items() {
		if item.Name == "QUOTED_BOOL" {
			found = true
			if item.Prompt != "single-quoted prompt" {
				t.Errorf("prompt = %q, want %q", item.Prompt, "single-quoted prompt")
			}
		}
	}
	if !found {
		t.Error("QUOTED_BOOL has no editor row")
	}
}

func TestSplitIf(t *testing.T) {
	cases := []struct{ in, value, cond string }{
		{"A && B if C", "A && B", "C"},
		{"A", "A", ""},
		{`"if" if X`, `"if"`, "X"},
		{"'if' if X", "'if'", "X"},
		{"!A", "!A", ""},
		{`"a if b"`, `"a if b"`, ""},
	}
	for _, tc := range cases {
		value, cond := splitIf(tc.in)
		if value != tc.value || cond != tc.cond {
			t.Errorf("splitIf(%q) = (%q, %q), want (%q, %q)", tc.in, value, cond, tc.value, tc.cond)
		}
	}
}

func TestQuotesInPromptsAndSources(t *testing.T) {
	m := &Model{byName: map[string]int{}}
	prompt, cond, err := m.parsePrompt(`'a # b' if X`)
	if err != nil {
		t.Fatal(err)
	}
	if prompt != "a # b" || cond == noExpr {
		t.Errorf("parsePrompt = %q/%d, want %q with a condition", prompt, cond, "a # b")
	}
	path, err := sourcePath("source", `'a b/Kconfig'`)
	if err != nil || path != "a b/Kconfig" {
		t.Errorf("sourcePath = %q, %v", path, err)
	}
	if got := stripComment(`'a # b' # tail`); got != `'a # b' ` {
		t.Errorf("stripComment = %q, want the quoted # kept", got)
	}
}

func TestRepeatedDefinitionsMerge(t *testing.T) {
	// The first definition's prompt and dependencies stay; the second
	// definition contributes its own default.
	m := loadSynth(t, "")
	if got := lineOf(t, m, "DUP"); got != "CONFIG_DUP=y" {
		t.Errorf("DUP = %q, want y from the second definition's default", got)
	}
	if !symOf(t, m, "DUP").visible {
		t.Error("DUP should stay visible through the first definition's prompt")
	}
	rows := 0
	for _, item := range m.Items() {
		if item.Name == "DUP" {
			rows++
		}
		if item.Name == "DUP" && item.Prompt != "duplicate definition" {
			t.Errorf("DUP prompt = %q, want the first definition's", item.Prompt)
		}
	}
	if rows != 1 {
		t.Errorf("DUP has %d editor rows, want 1", rows)
	}

	// The first definition's default is bounded by its own `depends on`:
	// with the condition true it wins over the second default.
	m = loadSynth(t, "CONFIG_QUOTED_OTHER=y\n")
	if got := lineOf(t, m, "DUP"); got != "# CONFIG_DUP is not set" {
		t.Errorf("DUP = %q, want the conditional default to win", got)
	}
}

func TestRepeatedDefinitionsWarn(t *testing.T) {
	m := loadSynth(t, "")
	if countWarn(m, "DUP_TYPE: defined with multiple types (int and bool); using bool") != 1 {
		t.Errorf("warnings %q do not report the type conflict", m.Warnings())
	}
	if symOf(t, m, "DUP_TYPE").Type != Bool {
		t.Error("the last type declaration should win, as kconfiglib does")
	}
	// Two prompts are not a conflict: the symbol is visible when any prompt
	// is, which is how kconfiglib resolves repeated definitions.
	if countWarn(m, "DUP_PROMPT") != 0 {
		t.Errorf("warnings %q should not complain about two prompts", m.Warnings())
	}
	if !symOf(t, m, "DUP_PROMPT").visible {
		t.Error("DUP_PROMPT should be visible through its second prompt")
	}
}

func TestImplyRaisesTheDefault(t *testing.T) {
	// A user value wins over imply.
	if got := lineOf(t, loadSynth(t, "CONFIG_IMPLIER=y\nCONFIG_IMPLIED=n\n"), "IMPLIED"); got != "# CONFIG_IMPLIED is not set" {
		t.Errorf("IMPLIED = %q, want the user value to win", got)
	}
	// Imply supplies the default when the user did not set the target.
	if got := lineOf(t, loadSynth(t, "CONFIG_IMPLIER=y\n"), "IMPLIED"); got != "CONFIG_IMPLIED=y" {
		t.Errorf("IMPLIED = %q, want imply to raise it", got)
	}
	// The implied symbol's own dependencies still gate it: with the
	// dependency false the symbol is invisible, so imply does not fire and no
	// line is written (kconfiglib behaves the same way).
	if got := lineOf(t, loadSynth(t, "CONFIG_IMPLIER_GATED=y\n"), "IMPLIED_GATED"); got != "" {
		t.Errorf("IMPLIED_GATED = %q, want it absent while its dependency is false", got)
	}
	if got := lineOf(t, loadSynth(t, "CONFIG_IMPLIER_GATED=y\nCONFIG_QUOTED_OTHER=y\n"), "IMPLIED_GATED"); got != "CONFIG_IMPLIED_GATED=y" {
		t.Errorf("IMPLIED_GATED = %q, want imply once the dependency holds", got)
	}
}

func TestOptionalChoice(t *testing.T) {
	m := loadSynth(t, "")
	for _, name := range []string{"OPT_A", "OPT_B"} {
		if got := lineOf(t, m, name); got != "" {
			t.Errorf("%s = %q, want an unselected optional choice to write nothing", name, got)
		}
	}
	// A user selection still selects.
	m = loadSynth(t, "CONFIG_OPT_A=y\n")
	if got := lineOf(t, m, "OPT_A"); got != "CONFIG_OPT_A=y" {
		t.Errorf("OPT_A = %q, want the user selection", got)
	}
	if got := lineOf(t, m, "OPT_B"); got != "# CONFIG_OPT_B is not set" {
		t.Errorf("OPT_B = %q, want it written as unselected", got)
	}
}

func TestVisibleIfHidesTheMenuOnly(t *testing.T) {
	m := loadSynth(t, "")
	row, ok := menuItem(m, "hidden menu")
	if !ok {
		t.Fatal("hidden menu is missing from Items()")
	}
	if row.Visible {
		t.Error("menu is visible although visible-if is false")
	}
	// visible if is display-only: the symbol still resolves and is written.
	if got := lineOf(t, m, "HIDDEN_VALUE"); got != "CONFIG_HIDDEN_VALUE=y" {
		t.Errorf("HIDDEN_VALUE = %q, want it written anyway", got)
	}
	if row := menuItemOrFail(t, loadSynth(t, "CONFIG_QUOTED_BOOL=n\n"), "hidden menu"); !row.Visible {
		t.Error("menu stayed hidden although visible-if became true")
	}
}

func menuItem(m *Model, prompt string) (Item, bool) {
	for _, item := range m.Items() {
		if item.Kind == ItemMenu && item.Prompt == prompt {
			return item, true
		}
	}
	return Item{}, false
}

func menuItemOrFail(t *testing.T, m *Model, prompt string) Item {
	t.Helper()
	item, ok := menuItem(m, prompt)
	if !ok {
		t.Fatalf("menu %q is missing from Items()", prompt)
	}
	return item
}

func TestOptionForms(t *testing.T) {
	m := loadSynth(t, "")
	if !symOf(t, m, "OPTION_LEGACY").allnoconfigY {
		t.Error("option allnoconfig_y was not recorded")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Kconfig"), []byte("config X\n\tbool \"x\"\n\toption nonsense\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := Load(Inputs{Repo: dir})
	if err != nil {
		t.Fatal(err)
	}
	if countWarn(m, "option nonsense is not modelled; ignoring it") != 1 {
		t.Errorf("warnings %q do not report the unknown option", m.Warnings())
	}
}

func TestModelledPropertiesRejectWrongBlocks(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) error {
		if err := os.WriteFile(filepath.Join(dir, "Kconfig"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := Load(Inputs{Repo: dir})
		return err
	}
	if err := write("config X\n\tbool \"x\"\n\tvisible if Y\n"); err == nil || !strings.Contains(err.Error(), "visible if is only valid for menus") {
		t.Errorf("visible if under config: err = %v", err)
	}
	if err := write("config X\n\tbool \"x\"\n\toptional\n"); err == nil || !strings.Contains(err.Error(), "optional is only valid for choices") {
		t.Errorf("optional under config: err = %v", err)
	}
}

func TestApplyIsDeterministic(t *testing.T) {
	values := map[string]string{"PICK_A": "y", "PICK_B": "y"}
	seen := map[string]int{}
	for i := 0; i < 100; i++ {
		m := loadSynth(t, "")
		m.Apply(values)
		seen[lineOf(t, m, "PICK_A")+"|"+lineOf(t, m, "PICK_B")]++
	}
	if len(seen) != 1 {
		t.Fatalf("Apply() outcome depends on map iteration: %v", seen)
	}
	// Apply walks the map in sorted order, so the alphabetically later member
	// is the last assignment; document it as the stable rule.
	m := loadSynth(t, "")
	m.Apply(values)
	if got := lineOf(t, m, "PICK_B"); got != "CONFIG_PICK_B=y" {
		t.Errorf("PICK_B = %q, want the last applied member", got)
	}
}

func TestForceBypassesVisibility(t *testing.T) {
	m := loadSynth(t, "")
	if got := lineOf(t, m, "HIDDEN_FORCE"); got != configPrefix+"HIDDEN_FORCE=y" {
		t.Fatalf("HIDDEN_FORCE = %q, want its default", got)
	}
	m.Force(map[string]string{"HIDDEN_FORCE": "n"})
	if got := lineOf(t, m, "HIDDEN_FORCE"); got != "# "+configPrefix+"HIDDEN_FORCE is not set" {
		t.Errorf("after Force, HIDDEN_FORCE = %q", got)
	}
	if got := symOf(t, m, "FORCED_DEP").tri; got != 0 {
		t.Errorf("FORCED_DEP = %d, want n after the forced dependency", got)
	}
	// A forced value is build policy, not a user value: Reset keeps it.
	m.Reset()
	if got := lineOf(t, m, "HIDDEN_FORCE"); got != "# "+configPrefix+"HIDDEN_FORCE is not set" {
		t.Errorf("Reset dropped the forced value: %q", got)
	}
}

func TestResetReturnsToTheDefaults(t *testing.T) {
	m := loadSynth(t, "CONFIG_NUM=9\nCONFIG_PICK_B=y\n")
	if got := lineOf(t, m, "NUM"); got != "CONFIG_NUM=9" {
		t.Fatalf("NUM = %q before Reset", got)
	}
	m.Reset()
	if got := lineOf(t, m, "NUM"); got != "CONFIG_NUM=3" {
		t.Errorf("NUM = %q after Reset, want the default 3", got)
	}
	if got := lineOf(t, m, "PICK_A"); got != "CONFIG_PICK_A=y" {
		t.Errorf("PICK_A = %q after Reset, want the choice default", got)
	}
	// The model is still usable: applying a new snapshot works.
	m.Apply(map[string]string{"NUM": "11"})
	if got := lineOf(t, m, "NUM"); got != "CONFIG_NUM=11" {
		t.Errorf("NUM = %q after Apply, want 11", got)
	}
}

func TestUnsetClearsAChoiceSelection(t *testing.T) {
	// A later "# X is not set" overrides an earlier "X=y" in the same text,
	// the way kconfiglib reads the file line by line.
	m := loadSynth(t, "CONFIG_PICK_B=y\n# CONFIG_PICK_B is not set\n")
	if got := lineOf(t, m, "PICK_A"); got != "CONFIG_PICK_A=y" {
		t.Errorf("PICK_A = %q, want the default after the selection was cleared", got)
	}
	// An optional choice has no default to fall back to.
	m = loadSynth(t, "CONFIG_OPT_A=y\n# CONFIG_OPT_A is not set\n")
	for _, name := range []string{"OPT_A", "OPT_B"} {
		if got := lineOf(t, m, name); got != "" {
			t.Errorf("%s = %q, want no selection", name, got)
		}
	}
}

func TestImplyOnAPromptlessSymbol(t *testing.T) {
	// The target has no prompt, so its visibility is not what gates imply;
	// its own definition's dependencies are.
	if got := lineOf(t, loadSynth(t, "CONFIG_IMPLIER_PLAIN=y\n"), "IMPLIED_PLAIN"); got != "" {
		t.Errorf("IMPLIED_PLAIN = %q, want no value while its dependency is false", got)
	}
	if got := lineOf(t, loadSynth(t, "CONFIG_IMPLIER_PLAIN=y\nCONFIG_QUOTED_OTHER=y\n"), "IMPLIED_PLAIN"); got != "CONFIG_IMPLIED_PLAIN=y" {
		t.Errorf("IMPLIED_PLAIN = %q, want imply to fire once the dependency holds", got)
	}
}

func TestChoiceWithAConditionalPrompt(t *testing.T) {
	// The prompt condition is false: kconfiglib hides every member and writes
	// no line for them.
	m := loadSynth(t, "")
	for _, name := range []string{"COND_A", "COND_B"} {
		if got := lineOf(t, m, name); got != "" {
			t.Errorf("%s = %q, want no line while the choice prompt is hidden", name, got)
		}
	}
	m = loadSynth(t, "CONFIG_COND=y\n")
	if got := lineOf(t, m, "COND_A"); got != "CONFIG_COND_A=y" {
		t.Errorf("COND_A = %q, want it selected once the prompt is shown", got)
	}
	if got := lineOf(t, m, "COND_B"); got != "# CONFIG_COND_B is not set" {
		t.Errorf("COND_B = %q, want it written as unselected", got)
	}
}

func TestStringComparisonsAreLexicographic(t *testing.T) {
	// "2" > "10" lexicographically, and n numerically.
	if got := lineOf(t, loadSynth(t, ""), "STR_CMP"); got != "CONFIG_STR_CMP=y" {
		t.Errorf("STR_CMP = %q, want the lexicographic comparison", got)
	}
}

func TestUnexpectedConfigDataWarns(t *testing.T) {
	m := loadSynth(t, "this is not a config line\n")
	if countWarn(m, `unexpected data in the config: "this is not a config line"`) != 1 {
		t.Errorf("warnings %q do not report the stray line", m.Warnings())
	}
}

func TestTristateAndModules(t *testing.T) {
	// Without MODULES, m is not a usable value: a default of m is promoted to
	// y because the symbol behaves as a bool, while m inside a condition is
	// rewritten to `m && MODULES` and therefore false.
	m := loadSynth(t, "")
	for name, want := range map[string]string{
		"TRI":     "CONFIG_TRI=y",
		"TRIBOOL": "CONFIG_TRIBOOL=y",
		"DEFBOOL": "CONFIG_DEFBOOL=y",
		"DEF_STR": `CONFIG_DEF_STR="from def_string"`,
		// def_tristate has no prompt, so nothing is written while its only
		// default's condition is false (kconfiglib does the same).
		"DEF_TRI": "",
	} {
		if got := lineOf(t, m, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	m = loadSynth(t, "CONFIG_TRI=m\n")
	if got := lineOf(t, m, "TRI"); got != "CONFIG_TRI=y" {
		t.Errorf("TRI = %q, want the user's m promoted to y without MODULES", got)
	}
	// A bool never takes m; the assignment is ignored and the default wins.
	m = loadSynth(t, "CONFIG_DEFBOOL=m\n")
	if got := lineOf(t, m, "DEFBOOL"); got != "CONFIG_DEFBOOL=y" {
		t.Errorf("DEFBOOL = %q, want the invalid assignment ignored", got)
	}

	// With MODULES on, m is real: the value is written as =m and the header
	// defines the _MODULE symbol.
	m = loadSynth(t, "CONFIG_MODULES=y\n")
	if got := lineOf(t, m, "TRI"); got != "CONFIG_TRI=m" {
		t.Errorf("TRI = %q, want m with modules enabled", got)
	}
	if got := lineOf(t, m, "DEF_TRI"); got != "CONFIG_DEF_TRI=m" {
		t.Errorf("DEF_TRI = %q, want m", got)
	}
	if got := lineOf(t, m, "TRIBOOL"); got != "CONFIG_TRIBOOL=y" {
		t.Errorf("TRIBOOL = %q, want the m default promoted for a bool", got)
	}
	if !strings.Contains(m.Autoconf(), "#define CONFIG_TRI_MODULE 1\n") {
		t.Errorf("Autoconf() = %q, want the _MODULE define", m.Autoconf())
	}
	// menuconfig shows a two-state row only while modules are disabled.
	for _, item := range loadSynth(t, "").Items() {
		if item.Name == "TRI" && item.Type != Bool {
			t.Errorf("TRI row type = %v without MODULES, want bool", item.Type)
		}
	}
	for _, item := range m.Items() {
		if item.Name == "TRI" && item.Type != Tristate {
			t.Errorf("TRI row type = %v with MODULES, want tristate", item.Type)
		}
	}
}
