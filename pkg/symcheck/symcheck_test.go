package symcheck

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestAuditDetectsAllFiveCategoriesCrossPlatform(t *testing.T) {
	dir := t.TempDir()
	verScript := filepath.Join(dir, "exports.map")
	if err := os.WriteFile(verScript, []byte(`
LIB_1.0 {
  global:
    api_init;
    shared_conflict;
  local:
    *;
};
`), 0644); err != nil {
		t.Fatal(err)
	}

	artifacts := []Artifact{
		{
			Package:           "//liba",
			Target:            "a",
			Kind:              api.TargetShared,
			OutputPath:        filepath.Join(dir, "liba.so"),
			VersionScript:     "exports.map",
			VersionScriptPath: verScript,
		},
		{
			Package:    "//libb",
			Target:     "b",
			Kind:       api.TargetShared,
			OutputPath: filepath.Join(dir, "libb.so"),
		},
		{
			Unit:       "app",
			Package:    "//bin",
			Target:     "tool",
			Kind:       api.TargetBinary,
			OutputPath: filepath.Join(dir, "tool"),
		},
	}

	exportsBySubject := map[string][]string{
		"//liba:a":        {"api_init", "shared_conflict", "undeclared_fn"},
		"//libb:b":        {"shared_conflict", "_ZN3foo3barEv", "__libc_start_main"},
		"@app://bin:tool": {"main"},
	}
	reader := func(a Artifact) ([]string, error) {
		return exportsBySubject[a.Subject()], nil
	}

	findings := Audit(artifacts, reader)

	has := func(category, severity, subject, symbol, detailSub string) bool {
		for _, f := range findings {
			if f.Category == category && f.Severity == severity && f.Subject == subject && f.Symbol == symbol && strings.Contains(f.Detail, detailSub) {
				return true
			}
		}
		return false
	}

	if !has("mangled-leak", "warn", "//libb:b", "_ZN3foo3barEv", "C++ mangled") {
		t.Errorf("missing mangled-leak finding: %+v", findings)
	}
	if !has("reserved-prefix", "warn", "//libb:b", "__libc_start_main", `"__libc_"`) {
		t.Errorf("missing reserved-prefix finding: %+v", findings)
	}
	if !has("version-script-violation", "warn", "//liba:a", "undeclared_fn", "exports.map") {
		t.Errorf("missing version-script-violation finding: %+v", findings)
	}
	if !has("no-version-script", "info", "//libb:b", "", "TargetShared without version-script") {
		t.Errorf("missing no-version-script finding: %+v", findings)
	}
	if !has("duplicate-export", "warn", "", "shared_conflict", "//liba:a, //libb:b") {
		t.Errorf("missing duplicate-export finding: %+v", findings)
	}
	for _, f := range findings {
		if f.Category == "no-version-script" && f.Subject == "@app://bin:tool" {
			t.Errorf("TargetBinary must not trigger no-version-script: %+v", f)
		}
	}
	if !HasStrictFindings(findings) {
		t.Fatal("HasStrictFindings = false, want true")
	}
}

func TestAuditNoVersionScriptInfoDoesNotFailStrict(t *testing.T) {
	findings := Audit([]Artifact{{
		Package: "//lib",
		Target:  "lib",
		Kind:    api.TargetShared,
	}}, func(Artifact) ([]string, error) {
		return []string{"clean_api"}, nil
	})
	if len(findings) != 1 || findings[0].Category != "no-version-script" || findings[0].Severity != "info" {
		t.Fatalf("findings = %+v, want single info no-version-script", findings)
	}
	if HasStrictFindings(findings) {
		t.Fatal("info-only no-version-script must not fail strict mode")
	}
}

func TestAuditErrorClassificationAndUnreadableVersionScript(t *testing.T) {
	artifacts := []Artifact{
		{Package: "//p", Target: "missing", Kind: api.TargetShared, OutputPath: "/nonexistent/libm.so"},
		{Package: "//p", Target: "pe", Kind: api.TargetShared, OutputPath: "/tmp/a.dll"},
		{Package: "//p", Target: "static", Kind: api.TargetBinary, OutputPath: "/tmp/static_bin"},
		{Package: "//p", Target: "boom", Kind: api.TargetBinary, OutputPath: "/tmp/boom"},
		{Package: "//p", Target: "badmap", Kind: api.TargetShared, OutputPath: "/tmp/badmap.so", VersionScript: "missing.map", VersionScriptPath: filepath.Join(t.TempDir(), "missing.map")},
	}
	reader := func(a Artifact) ([]string, error) {
		switch a.Target {
		case "missing":
			return nil, ErrMissingArtifact
		case "pe":
			return nil, ErrNonELF
		case "static":
			return nil, ErrNoDynamicSymbols
		case "boom":
			return nil, errors.New("nm crashed")
		default:
			return []string{"ok_sym"}, nil
		}
	}

	findings := Audit(artifacts, reader)
	want := map[string]struct{ cat, sev string }{
		"//p:missing": {"missing-artifact", "error"},
		"//p:pe":      {"not-applicable", "info"},
		"//p:static":  {"not-applicable", "info"},
		"//p:boom":    {"tool-error", "error"},
		"//p:badmap":  {"version-script-violation", "warn"},
	}
	got := make(map[string]struct{ cat, sev string })
	for _, f := range findings {
		got[f.Subject] = struct{ cat, sev string }{f.Category, f.Severity}
	}
	for subj, w := range want {
		if got[subj] != w {
			t.Errorf("%s = %+v, want %+v (all: %+v)", subj, got[subj], w, findings)
		}
	}
}

func TestParseNMExportsFiltersAbsoluteVersionAndCRT(t *testing.T) {
	raw := strings.Join([]string{
		"0000000000000000 A LIB_1.0",
		"0000000000000000 a local_abs",
		"0000000000001000 T _init",
		"0000000000001020 T foo@@LIB_1.0",
		"0000000000001040 T foo@LIB_0.9",
		"0000000000001060 W bar",
		"short line",
	}, "\n")
	got := parseNMExports(raw)
	want := []string{"foo", "bar"}
	if !slices.Equal(got, want) {
		t.Fatalf("parseNMExports = %v, want %v", got, want)
	}
}

func TestReadELFExportsMissingAndNonELF(t *testing.T) {
	dir := t.TempDir()
	_, err := ReadELFExports(Artifact{OutputPath: filepath.Join(dir, "nope.so")})
	if !errors.Is(err, ErrMissingArtifact) {
		t.Fatalf("missing file err = %v, want ErrMissingArtifact", err)
	}
	peFile := filepath.Join(dir, "fake.dll")
	if err := os.WriteFile(peFile, []byte("MZ\x90\x00not-an-elf"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err = ReadELFExports(Artifact{OutputPath: peFile})
	if !errors.Is(err, ErrNonELF) {
		t.Fatalf("non-ELF err = %v, want ErrNonELF", err)
	}
}

func TestParseVersionScriptGlobalsCases(t *testing.T) {
	dir := t.TempDir()

	simple := filepath.Join(dir, "simple.map")
	if err := os.WriteFile(simple, []byte("{\n  global:\n    foo_api;\n    foo_init;\n    foo_shutdown;\n  local:\n    *;\n};"), 0644); err != nil {
		t.Fatal(err)
	}
	got, err := ParseVersionScriptGlobals(simple)
	if err != nil {
		t.Fatalf("ParseVersionScriptGlobals(simple): %v", err)
	}
	for _, want := range []string{"foo_api", "foo_init", "foo_shutdown"} {
		if !got[want] {
			t.Errorf("missing %q in %v", want, got)
		}
	}
	if len(got) != 3 {
		t.Errorf("len(got) = %d, want 3 (%v)", len(got), got)
	}

	versioned := filepath.Join(dir, "versioned.map")
	if err := os.WriteFile(versioned, []byte("V1_0 {\n  global:\n    api_one;\n    api_two;\n  local:\n    *;\n};\nV2_0 {\n  global:\n    api_three;\n} V1_0;"), 0644); err != nil {
		t.Fatal(err)
	}
	gotV, err := ParseVersionScriptGlobals(versioned)
	if err != nil {
		t.Fatalf("ParseVersionScriptGlobals(versioned): %v", err)
	}
	if !gotV["api_one"] || !gotV["api_two"] || !gotV["api_three"] || gotV["*"] {
		t.Errorf("unexpected versioned symbols: %v", gotV)
	}

	if _, err := ParseVersionScriptGlobals(filepath.Join(dir, "nonexistent.map")); err == nil {
		t.Error("missing version script should error")
	}
}

func TestCleanAuditAndStrictMode(t *testing.T) {
	dir := t.TempDir()
	mapPath := filepath.Join(dir, "ok.map")
	if err := os.WriteFile(mapPath, []byte("{global: foo_api; local: *;};"), 0644); err != nil {
		t.Fatal(err)
	}
	artifacts := []Artifact{
		{Package: "//a", Target: "a", Kind: api.TargetShared, VersionScript: mapPath, VersionScriptPath: mapPath},
		{Package: "//b", Target: "b", Kind: api.TargetBinary},
	}
	findings := Audit(artifacts, func(a Artifact) ([]string, error) {
		if a.Package == "//a" {
			return []string{"foo_api"}, nil
		}
		return []string{"main", "_underscore"}, nil
	})
	if len(findings) != 0 {
		t.Fatalf("clean audit produced findings: %+v", findings)
	}
	if HasStrictFindings(findings) {
		t.Fatal("HasStrictFindings(empty) = true")
	}
}

func TestCheckDynamicSymbolsRecognizesELFCapability(t *testing.T) {
	gcc, err := exec.LookPath("gcc")
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "symbols.c")
	if err := os.WriteFile(source, []byte("int public_api(void) { return 42; }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	object := filepath.Join(dir, "symbols.o")
	if out, err := exec.Command(gcc, "-c", source, "-o", object).CombinedOutput(); err != nil {
		t.Fatalf("compile object: %v\n%s", err, out)
	}
	if err := checkDynamicSymbols(object); errors.Is(err, ErrNonELF) {
		t.Skip("compiler produces non-ELF objects")
	} else if !errors.Is(err, ErrNoDynamicSymbols) {
		t.Fatalf("static object: %v", err)
	}
	shared := filepath.Join(dir, "symbols.so")
	if out, err := exec.Command(gcc, "-shared", "-fPIC", source, "-o", shared).CombinedOutput(); err != nil {
		t.Fatalf("compile shared library: %v\n%s", err, out)
	}
	if err := checkDynamicSymbols(shared); err != nil {
		t.Fatalf("shared ELF: %v", err)
	}
	pe := filepath.Join(dir, "windows.exe")
	if err := os.WriteFile(pe, append([]byte("MZ"), make([]byte, 128)...), 0644); err != nil {
		t.Fatal(err)
	}
	if err := checkDynamicSymbols(pe); !errors.Is(err, ErrNonELF) {
		t.Fatalf("PE artifact: %v", err)
	}
}

func TestReadNMExportsIncludesConfiguredToolFailure(t *testing.T) {
	program := filepath.Join(t.TempDir(), "missing arm nm")
	_, err := readNMExports(program, "test firmware.elf")
	if err == nil || !strings.Contains(err.Error(), "missing arm nm") || !strings.Contains(err.Error(), "-D") || !strings.Contains(err.Error(), "test firmware.elf") {
		t.Fatalf("error = %v", err)
	}
}
