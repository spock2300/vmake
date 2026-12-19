package kconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMacroExpansionAndDiagnostics(t *testing.T) {
	dir := t.TempDir()
	pos := sourcePos{file: filepath.Join(dir, "Kconfig"), line: 12}
	m := &Model{
		in:         Inputs{Repo: dir, Env: map[string]string{"EXPLICIT": "envval"}, AllowShell: true},
		vars:       map[string]variable{"A": {value: "$(1)-$(filename)-$(lineno)"}, "CHAIN": {value: "$(B)"}, "B": {value: "leaf"}},
		shellCache: map[string]string{},
	}
	t.Setenv("KCONFIG_TEST_HOST_VALUE", "hostvalue")

	if got, err := m.expandText("$(filename):$(lineno)", pos); err != nil || got != pos.file+":12" {
		t.Fatalf("filename/lineno = %q, %v", got, err)
	}
	if got, err := m.expandText("$(EXPLICIT)|$(KCONFIG_TEST_HOST_VALUE)|$(UNKNOWN_MACRO)", pos); err != nil || got != "envval|hostvalue|" {
		t.Fatalf("explicit/host/unknown env = %q, %v", got, err)
	}
	if got, err := m.expandText("$(A,arg)", pos); err != nil || got != "arg-"+pos.file+"-12" {
		t.Fatalf("recursive named macro with args = %q, %v", got, err)
	}
	if got, err := m.expandText("$(CHAIN)", pos); err != nil || got != "leaf" {
		t.Fatalf("chained macro = %q, %v", got, err)
	}
	if got, err := m.expandAt("$(9)", nil, pos, 0); err != nil || got != "" {
		t.Fatalf("out-of-range positional macro = %q, %v", got, err)
	}
	if got, err := m.expandText("$(warning-if,y,careful)", pos); err != nil || got != "" {
		t.Fatalf("warning-if = %q, %v", got, err)
	}
	if len(m.Warnings()) != 1 || !strings.Contains(m.Warnings()[0], "Kconfig:12: careful") {
		t.Fatalf("warnings = %v", m.Warnings())
	}
	if _, err := m.expandText("$(warning-if,n,ignored)", pos); err != nil || len(m.Warnings()) != 1 {
		t.Fatalf("warning-if false changed warnings: %v, %v", m.Warnings(), err)
	}
	if _, err := m.expandText("$(error-if,y)", pos); err != nil {
		t.Fatalf("error-if wrong arity = %v", err)
	}
	if _, err := m.expandText("$(error-if,n,ignored)", pos); err != nil {
		t.Fatalf("error-if false = %v", err)
	}
	if _, err := m.expandText("$(error-if,y,stop)", pos); err == nil || !strings.Contains(err.Error(), "Kconfig:12: stop") {
		t.Fatalf("error-if true = %v", err)
	}
	if got, err := m.expandText("$(info)", pos); err != nil || got != "" {
		t.Fatalf("info without args = %q, %v", got, err)
	}
	if _, err := m.expandText("$(missing-paren", pos); err == nil || !strings.Contains(err.Error(), "missing end parenthesis") {
		t.Fatalf("unterminated macro = %v", err)
	}
	if _, err := m.expandText("$(shell)", pos); err == nil || !strings.Contains(err.Error(), "expects one argument") {
		t.Fatalf("shell without args = %v", err)
	}
	if _, err := m.expandText("$(shell,echo,extra)", pos); err == nil || !strings.Contains(err.Error(), "expects one argument, got 2") {
		t.Fatalf("shell extra args = %v", err)
	}
	if runtime.GOOS != "windows" {
		out, err := m.shell([]string{"echo warn >&2; printf ok"}, pos)
		if err != nil || out != "ok" {
			t.Fatalf("shell with stderr = %q, %v", out, err)
		}
		found := false
		for _, w := range m.Warnings() {
			if strings.Contains(w, "wrote to stderr: warn") {
				found = true
			}
		}
		if !found {
			t.Fatalf("shell stderr warning missing: %v", m.Warnings())
		}
	}

	deep := &Model{in: Inputs{Repo: dir}, vars: map[string]variable{}, shellCache: map[string]string{}}
	for i := range 105 {
		deep.vars[fmt.Sprintf("V%d", i)] = variable{value: fmt.Sprintf("$(V%d)", i+1)}
	}
	if _, err := deep.expandText("$(V0)", pos); err == nil || !strings.Contains(err.Error(), "too deep") {
		t.Fatalf("deep expansion = %v", err)
	}
}

func TestSplitCallAndAssignmentTable(t *testing.T) {
	name, args := splitCall("func, one, (a,b)")
	if name != "func" || len(args) != 2 || args[0] != " one" || args[1] != " (a,b)" {
		t.Fatalf("splitCall = %q %#v", name, args)
	}
	cases := []struct {
		line, name, op, value string
		ok                    bool
	}{
		{"FOO = bar", "FOO", "=", "bar", true},
		{"FOO:=bar", "FOO", ":=", "bar", true},
		{"FOO += bar baz", "FOO", "+=", "bar baz", true},
		{"FOO.BAR-1 := x", "FOO.BAR-1", ":=", "x", true},
		{"=bad", "", "", "", false},
		{"FOO == bar", "", "", "", false},
		{"FOO bar", "", "", "", false},
		{"   =x", "", "", "", false},
	}
	for _, tc := range cases {
		name, op, value, ok := splitAssignment(tc.line)
		if name != tc.name || op != tc.op || value != tc.value || ok != tc.ok {
			t.Errorf("splitAssignment(%q) = %q %q %q %v, want %q %q %q %v", tc.line, name, op, value, ok, tc.name, tc.op, tc.value, tc.ok)
		}
	}
}

func TestShellLookupAndErrorSummary(t *testing.T) {
	if runtime.GOOS != "windows" {
		bin := t.TempDir()
		good := filepath.Join(bin, "sh")
		if err := os.WriteFile(good, []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
		if got, err := lookPathIn(bin, "sh"); err != nil || got != good {
			t.Fatalf("lookPathIn bin = %q, %v", got, err)
		}
		if got, err := resolveShellPath(map[string]string{"PATH": bin}); err != nil || got != good {
			t.Fatalf("resolveShellPath explicit = %q, %v", got, err)
		}
		if _, err := resolveShellPath(map[string]string{"PATH": ""}); err == nil {
			t.Fatal("empty explicit PATH resolved a shell")
		}
		if _, err := lookPathIn("", "sh"); err == nil {
			t.Fatal("lookPathIn empty PATH succeeded")
		}
		nonExecDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(nonExecDir, "sh"), []byte("#!/bin/sh\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := lookPathIn(nonExecDir, "sh"); err == nil {
			t.Fatal("lookPathIn accepted a non-executable file")
		}
		dirSh := t.TempDir()
		if err := os.Mkdir(filepath.Join(dirSh, "sh"), 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := lookPathIn(dirSh, "sh"); err == nil {
			t.Fatal("lookPathIn accepted a directory")
		}
	}
	long := strings.Repeat("x", 600)
	got := shellStderrSummary("  " + long + "  ")
	if len(got) != 515 || !strings.HasSuffix(got, "...") {
		t.Fatalf("shellStderrSummary length=%d suffix=%q", len(got), got[len(got)-4:])
	}
}

func TestVariableAssignmentsRecursiveAndSimple(t *testing.T) {
	dir := t.TempDir()
	writeKConfigFile(t, dir, `REC = hello
REC += world
SIMPLE := $(REC)-fixed
SIMPLE += tail
config A
	string "a"
	default "$(REC)|$(SIMPLE)"
`)
	m, err := Load(Inputs{Repo: dir})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Resolved()["A"]; got != "hello world|hello world-fixed tail" {
		t.Fatalf("resolved A = %q", got)
	}
}

func TestParseRejectsMalformedStatements(t *testing.T) {
	cases := []struct {
		name, text, want string
	}{
		{"config without name", "config\n", "config without a name"},
		{"unexpected keyword", "bogus\n", "unexpected"},
		{"unexpected endmenu", "endmenu\n", "unexpected block end"},
		{"unexpected endchoice", "endchoice\n", "unexpected block end"},
		{"unexpected endif", "endif\n", "unexpected block end"},
		{"unclosed menu", "menu \"m\"\n", "unclosed"},
		{"unclosed choice", "choice\n", "unclosed"},
		{"unclosed if", "if y\n", "unclosed"},
		{"depends without on", "config X\n\tdepends foo\n", "expected `depends on`"},
		{"visible on config", "config X\n\tvisible if y\n", "visible if is only valid for menus"},
		{"visible without if", "menu \"m\"\n\tvisible foo\n", "expected `visible if`"},
		{"optional on config", "config X\n\toptional\n", "optional is only valid for choices"},
		{"default missing value", "config X\n\tdefault\n", "missing value"},
		{"default outside config", "menu \"m\"\n\tdefault y\n", "default outside a config block"},
		{"range outside config", "menu \"m\"\n\trange 1 2\n", "range outside a config block"},
		{"select outside config", "menu \"m\"\n\tselect Y\n", "select outside a config block"},
		{"modules outside config", "menu \"m\"\n\toption modules\n", "modules outside a config block"},
		{"type outside block", "mainmenu \"m\"\n\tbool \"x\"\n", "unexpected"},
		{"unterminated prompt", "config X\n\tprompt \"unterminated\n", "unterminated prompt string"},
		{"trailing prompt text", "config X\n\tbool \"x\" trailing\n", "unexpected"},
		{"option env unquoted", "config X\n\toption env=BAD\n", "option env expects a quoted variable name"},
		{"option env unterminated", "config X\n\toption env=\"bad\n", "unterminated option env name"},
		{"unknown property", "config X\n\tbogus \"x\"\n", "unknown property"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeKConfigFile(t, dir, tc.text)
			if _, err := Load(Inputs{Repo: dir}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestParseBlocksContinuationsAndWarnings(t *testing.T) {
	dir := t.TempDir()
	writeKConfigFile(t, dir, `mainmenu "Main"
comment "Note"
menu "Menu"
	visible if y
config MODULES
	bool "Modules"
	option modules
config OTHER
	bool "Other"
	option modules
config STR
	string "String"
	default "a\
b"
	help
	  Helpful text.
	option unknown_opt
	option env="MISSING_ENV"
	option defconfig_list
	option allnoconfig_y
config TYPED
	bool "Typed"
	string "Again"
config DUP
	def_bool y
	def_string "x"
endmenu
choice
	prompt "Pick"
	optional
config A
	bool "A"
config B
	bool "B"
endchoice
if y
config DEFAULTED
	bool "defaulted"
	default y
endif
menu "Nested"
endmenu
`)
	m, err := Load(Inputs{Repo: dir})
	if err != nil {
		t.Fatal(err)
	}
	resolved := m.Resolved()
	if resolved["STR"] != "ab" || resolved["TYPED"] != "" || resolved["DEFAULTED"] != "y" {
		t.Fatalf("resolved = %v", resolved)
	}
	warnings := strings.Join(m.Warnings(), "\n")
	for _, want := range []string{"OTHER carries `modules`", "not modelled", "MISSING_ENV", "multiple types"} {
		if !strings.Contains(warnings, want) {
			t.Errorf("warnings missing %q: %s", want, warnings)
		}
	}
	var kinds []ItemKind
	for _, item := range m.Items() {
		kinds = append(kinds, item.Kind)
	}
	for _, want := range []ItemKind{ItemMenu, ItemComment, ItemChoice, ItemConfig} {
		found := false
		for _, got := range kinds {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Errorf("Items missing kind %v: %v", want, kinds)
		}
	}
}

func TestExpressionErrorsAndComparisons(t *testing.T) {
	m := &Model{byName: map[string]int{}}
	for _, tc := range []struct {
		sym  symbol
		name string
	}{
		{symbol{name: "A", typ: Bool, tri: triY, str: "y", defined: true, choice: -1}, "A"},
		{symbol{name: "INT", typ: Int, tri: triN, str: "10", defined: true, choice: -1}, "INT"},
		{symbol{name: "HEX", typ: Hex, tri: triN, str: "0x10", defined: true, choice: -1}, "HEX"},
		{symbol{name: "STR", typ: String, tri: triN, str: "10", defined: true, choice: -1}, "STR"},
	} {
		m.byName[tc.name] = len(m.syms)
		m.syms = append(m.syms, tc.sym)
	}
	for _, text := range []string{
		"A =", "A &&", "! ", "(A", "A <", "'unterminated", "A @ B", "A B", "A == y",
	} {
		if _, err := m.parseExpr(text); err == nil {
			t.Errorf("parseExpr(%q) succeeded, want error", text)
		}
	}
	if got, err := m.parseExprMode("  ", false); err != nil || got != noExpr {
		t.Fatalf("empty expression = %d, %v", got, err)
	}
	for _, tc := range []struct {
		expr string
		want tristate
	}{
		{"INT = 10", triY},
		{"INT < 20", triY},
		{"INT <= 10", triY},
		{"INT > 20", triN},
		{"INT >= 10", triY},
		{"HEX = 0x10", triY},
		{"STR != y", triY},
		{"STR < \"20\"", triY},
		{"\"abc\" = \"abc\"", triY},
		{"\"a\\nb\" = \"anb\"", triY},
		{"m", triM},
	} {
		idx, err := m.parseExpr(tc.expr)
		if err != nil {
			t.Fatalf("parseExpr(%q): %v", tc.expr, err)
		}
		if got := m.evalTri(idx); got != tc.want {
			t.Errorf("evalTri(%q) = %v, want %v", tc.expr, got, tc.want)
		}
	}
	refIdx, _ := m.parseExpr("INT")
	if got := m.evalStr(refIdx); got != "10" {
		t.Errorf("evalStr(INT) = %q", got)
	}
	if _, ok := m.nameOfExpr(refIdx); !ok {
		t.Error("nameOfExpr(INT) not ok")
	}
	litIdx, _ := m.parseExpr("10")
	if _, ok := m.nameOfExpr(litIdx); ok {
		t.Error("nameOfExpr(literal) unexpectedly ok")
	}
	if got := unquote("plain"); got != "plain" {
		t.Errorf("unquote plain = %q", got)
	}
}
