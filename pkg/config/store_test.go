package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad_NewFormat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	data := `{
		"version": "1",
		"global": {
			"toolchain": "clang",
			"options": {"opt1": "val1"}
		},
		"entries": {
			"mypkg": {
				"options": {"key": "value"}
			}
		}
	}`
	os.WriteFile(path, []byte(data), 0644)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.Version != "1" {
		t.Errorf("Version = %q, want %q", cfg.Version, "1")
	}
	if cfg.Global.Toolchain != "clang" {
		t.Errorf("Global.Toolchain = %q, want %q", cfg.Global.Toolchain, "clang")
	}
	if cfg.Global.Options["opt1"] != "val1" {
		t.Errorf("Global.Options[opt1] = %v, want %q", cfg.Global.Options["opt1"], "val1")
	}

	entry := GetEntry(cfg, "mypkg")
	if entry.Options["key"] != "value" {
		t.Errorf("mypkg.Options[key] = %v, want %q", entry.Options["key"], "value")
	}
}

func TestLoad_RootsAndPrune(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	data := `{
		"version": "1",
		"roots": ["//target-app"],
		"global": {
			"toolchain": "gcc"
		},
		"entries": {
			"empty_pkg": {},
			"active_pkg": {"options": {"a": true}}
		}
	}`
	if err := os.WriteFile(path, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if len(cfg.Roots) != 1 || cfg.Roots[0] != "//target-app" {
		t.Errorf("Roots = %v, want [//target-app]", cfg.Roots)
	}
	PruneEmptyEntries(cfg)
	if _, ok := cfg.Entries["empty_pkg"]; ok {
		t.Errorf("expected empty_pkg pruned")
	}
	if _, ok := cfg.Entries["active_pkg"]; !ok {
		t.Errorf("expected active_pkg kept")
	}
}

func TestLoad_NonExistent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nonexistent.json")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.Version != ConfigVersion {
		t.Errorf("Version = %q, want %q", cfg.Version, ConfigVersion)
	}
	if cfg.Global == nil {
		t.Error("Global should not be nil")
	}
	if cfg.Entries == nil {
		t.Error("Entries should not be nil")
	}
}

func TestGetEntry_Missing(t *testing.T) {
	cfg := newConfigFile()
	entry := GetEntry(cfg, "nonexistent")

	if entry.Options == nil {
		t.Error("entry.Options should not be nil")
	}
}

func TestGetEntry_NilEntries(t *testing.T) {
	cfg := &ConfigFile{Version: "1"}
	entry := GetEntry(cfg, "test")

	if entry.Options == nil {
		t.Error("entry.Options should not be nil")
	}
}

func TestSetEntry(t *testing.T) {
	cfg := newConfigFile()
	entry := &EntryConfig{Options: map[string]any{"x": 1}}
	SetEntry(cfg, "pkg", entry)

	got := GetEntry(cfg, "pkg")
	if got.Options["x"] != 1 {
		t.Errorf("Options[x] = %v, want 1", got.Options["x"])
	}
}

func TestBuildGlobalValues(t *testing.T) {
	cfg := &ConfigFile{
		Version: "1",
		Global: &GlobalConfig{
			Toolchain: "clang",
			Options:   map[string]any{"extra": "val"},
		},
	}

	vals := BuildGlobalValues(cfg)
	if vals["toolchain"] != "clang" {
		t.Errorf("toolchain = %v, want clang", vals["toolchain"])
	}
	if vals["extra"] != "val" {
		t.Errorf("extra = %v, want val", vals["extra"])
	}
}

func TestSaveAndLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	original := newConfigFile()
	original.Global.Toolchain = "gcc"
	SetEntry(original, "pkg1", &EntryConfig{Options: map[string]any{"flag": true}})

	if err := Save(path, original); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if loaded.Global.Toolchain != "gcc" {
		t.Errorf("Toolchain = %q, want %q", loaded.Global.Toolchain, "gcc")
	}
}

func TestParseUnitSetAndUnsetFlagsSingleUnitKeys(t *testing.T) {
	cases := []struct {
		raw     string
		wantPkg string
		wantOpt string
		wantVal string
	}{
		{"optimization=2", "", "optimization", "2"},
		{"//:debug=true", "//", "debug", "true"},
		{"//firmware:wifi=true", "//firmware", "wifi", "true"},
		{"hl/hl-mcu-sdk/system/freertos/lvgl:perf_monitor=true", "hl/hl-mcu-sdk/system/freertos/lvgl", "perf_monitor", "true"},
	}
	for _, tc := range cases {
		unit, pkg, opt, val, err := ParseUnitSetFlag(tc.raw)
		if err != nil || unit != "" || pkg != tc.wantPkg || opt != tc.wantOpt || val != tc.wantVal {
			t.Errorf("ParseUnitSetFlag(%q) = (%q, %q, %q, %q, %v), want (\"\", %q, %q, %q, nil)",
				tc.raw, unit, pkg, opt, val, err, tc.wantPkg, tc.wantOpt, tc.wantVal)
		}
		unsetRaw := tc.raw[:len(tc.raw)-len(tc.wantVal)-1]
		uUnit, uPkg, uOpt, err := ParseUnitUnsetFlag(unsetRaw)
		if err != nil || uUnit != "" || uPkg != tc.wantPkg || uOpt != tc.wantOpt {
			t.Errorf("ParseUnitUnsetFlag(%q) = (%q, %q, %q, %v), want (\"\", %q, %q, nil)",
				unsetRaw, uUnit, uPkg, uOpt, err, tc.wantPkg, tc.wantOpt)
		}
	}

	for _, bad := range []string{"firmware/wifi=true", "bare:wifi=true", "//firmware:=true", ":wifi=true", "//firmware:a:b=1"} {
		if _, _, _, _, err := ParseUnitSetFlag(bad); err == nil {
			t.Errorf("ParseUnitSetFlag(%q) = nil error, want error", bad)
		}
	}
}

func TestLoadRejectsUnknownConfigFields(t *testing.T) {
	for _, tc := range []struct {
		name, data, where, allowed string
	}{
		{"single", `{"bogus":"private-value"}`, `unknown top-level field "bogus"`, "version, description, extends, roots, global, entries"},
		{"single legacy root", `{"root":"//app"}`, `unknown top-level field "root"`, "version, description, extends, roots, global, entries"},
		{"entries typo", `{"entires":{}}`, `unknown top-level field "entires"`, "entries"},
		{"units typo", `{"untis":{"fw":{"roots":["//"]}}}`, `unknown top-level field "untis"`, "entries"},
		{"multi", `{"units":{"fw":{"roots":["//"]}},"bogus":true}`, `unknown top-level field "bogus" in multi-unit`, "entries, units"},
		{"multi shared retired", `{"units":{"fw":{"roots":["//"]}},"shared":{}}`, `unknown top-level field "shared" in multi-unit`, "entries, units"},
		{"single shared retired", `{"shared":{"entries":{}}}`, `unknown top-level field "shared" in single-unit`, "entries"},
		{"global", `{"global":{"option":{}}}`, `unknown field "option" in global configuration`, "toolchain, options"},
		{"global mode", `{"global":{"mode":"release"}}`, `unknown field "mode" in global configuration`, "toolchain, options"},
		{"global mode null", `{"global":{"mode":null}}`, `unknown field "mode" in global configuration`, "toolchain, options"},
		{"entry", `{"entries":{"//app":{"option":{"x":"private-value"}}}}`, `entry "//app": unknown field "option" in package configuration`, "options, kconfig, selected_preset"},
		{"obsolete version", `{"entries":{"//app":{"version":"private-value"}}}`, `entry "//app": unknown field "version"`, "options, kconfig, selected_preset"},
		{"unit", `{"units":{"fw":{"globals":{}}}}`, `unit "fw": unknown field "globals" in unit configuration`, "extends, roots, install, global, entries"},
		{"unit legacy root", `{"units":{"fw":{"root":"//"}}}`, `unit "fw": unknown field "root" in unit configuration`, "extends, roots, install, global, entries"},
		{"unit entry", `{"units":{"fw":{"entries":{"//app":{"preset":"private-value"}}}}}`, `unit "fw": unit entries: entry "//app": unknown field "preset"`, "selected_preset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeJSON(t, t.TempDir(), "config.json", tc.data))
			if err == nil || !strings.Contains(err.Error(), tc.where) || !strings.Contains(err.Error(), "allowed: ") || !strings.Contains(err.Error(), tc.allowed+")") || strings.Contains(err.Error(), "private-value") {
				t.Fatalf("expected %q and allowed fields ending in %q, got %v", tc.where, tc.allowed, err)
			}
		})
	}
}

func TestLoadReportsMalformedConfigObjects(t *testing.T) {
	for _, tc := range []struct{ data, where string }{
		{`[]`, "expected a JSON object"},
		{`{"global":"private-value"}`, "global: expected a JSON object"},
		{`{"entries":[]}`, "entries: expected a JSON object"},
		{`{"global":{"options":false}}`, "global.options: expected a JSON object"},
		{`{"entries":{"//app":{"options":"private-value"}}}`, `entry "//app": entry.options: expected a JSON object`},
		{`{"entries":{"//app":{"kconfig":false}}}`, `entry "//app": entry.kconfig`},
		{`{"entries":{"//app":{"selected_preset":[]}}}`, `entry "//app": entry.selected_preset`},
		{`{"units":[]}`, "units: expected a JSON object"},
		{`{"units":{"fw":true}}`, `unit "fw": expected a JSON object`},
	} {
		_, err := Load(writeJSON(t, t.TempDir(), "config.json", tc.data))
		if err == nil || !strings.Contains(err.Error(), tc.where) || strings.Contains(err.Error(), "private-value") {
			t.Errorf("expected %q without the value, got %v", tc.where, err)
		}
	}
}

func TestLoadRejectsUnsupportedVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	data := `{"version":"2","entries":{}}`
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil {
		t.Fatal("loading a config with version 2 should fail")
	}
	if !strings.Contains(err.Error(), "unsupported config version") {
		t.Errorf("error = %v, want unsupported config version", err)
	}
}
