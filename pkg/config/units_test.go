package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeJSON(t *testing.T, root, rel, body string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestValidateUnitName(t *testing.T) {
	valid := []string{"a", "boot", "bootloader", "app_1", "core-m33", "a0123456789012345678901234567890"}
	for _, n := range valid {
		if err := ValidateUnitName(n); err != nil {
			t.Errorf("ValidateUnitName(%q) unexpected error: %v", n, err)
		}
	}
	invalid := []string{"", "default", "all", "host", "global", "Boot", "1boot", "-boot", "a.b", "a/b", "a:b", "a01234567890123456789012345678901"}
	for _, n := range invalid {
		if err := ValidateUnitName(n); err == nil {
			t.Errorf("ValidateUnitName(%q) expected error, got nil", n)
		}
	}
}

func TestMultiUnitFourLayerExtendsAndNullClearing(t *testing.T) {
	root := t.TempDir()

	// Standalone single-unit bootloader config
	writeJSON(t, root, "configs/boot_base.json", `{
		"version": "1",
		"root": "//bootloader",
		"global": {
			"toolchain": "arm-gcc",
			"options": {
				"optimization": "s",
				"debug_info": false,
				"from_boot_ext": "ext-val"
			}
		},
		"entries": {
			"//sdk": {
				"options": {
					"rtos": false,
					"log": "error"
				}
			}
		}
	}`)

	writeJSON(t, root, "configs/sku_base.json", `{
		"version": "1",
		"description": "parent description should not inherit",
		"units": {
			"bootloader": {
				"extends": "boot_base",
				"install": false,
				"global": {
					"options": {
						"chip": "py32f5",
						"clear_me": "parent-val"
					}
				},
				"entries": {
					"//sdk": {
						"options": {
							"log": "warn"
						}
					}
				}
			},
			"app": {
				"root": "//app",
				"global": {
					"toolchain": "arm-gcc",
					"options": {
						"chip": "py32f5",
						"optimization": "2",
						"debug_info": true
					}
				},
				"entries": {
					"//board": {
						"options": {
							"board_rev": "v1"
						}
					},
					"//sdk": {
						"options": {
							"rtos": true
						}
					}
				}
			},
			"obsolete": {
				"root": "//obsolete"
			}
		}
	}`)

	childPath := writeJSON(t, root, "configs/sku_pro.json", `{
		"version": "1",
		"description": "pro sku",
		"extends": "sku_base",
		"units": {
			"bootloader": {
				"global": {
					"options": {
						"from_boot_ext": null,
						"clear_me": null
					}
				}
			},
			"app": {
				"entries": {
					"//board": {
						"options": {
							"board_rev": "v2"
						}
					}
				}
			},
			"obsolete": null
		}
	}`)

	leaf, err := Load(childPath)
	if err != nil {
		t.Fatalf("Load child: %v", err)
	}
	res, err := ResolveProjectConfig(root, childPath, leaf)
	if err != nil {
		t.Fatalf("ResolveProjectConfig: %v", err)
	}
	if !res.MultiUnit {
		t.Fatal("expected MultiUnit = true")
	}
	if _, ok := res.UnitMap["obsolete"]; ok {
		t.Fatal("obsolete unit should be removed by null")
	}
	if got := strings.Join(res.UnitOrder, ","); got != "app,bootloader" {
		t.Fatalf("UnitOrder = %s, want app,bootloader", got)
	}

	boot := res.UnitMap["bootloader"]
	if boot.Install {
		t.Fatal("bootloader.Install = true, want false (inherited from sku_base)")
	}
	if len(boot.Roots) != 1 || boot.Roots[0] != "//bootloader" {
		t.Fatalf("bootloader.Roots = %v, want [//bootloader]", boot.Roots)
	}
	if got := boot.Config.Global.Options["chip"]; got != "py32f5" {
		t.Fatalf("bootloader chip = %v, want py32f5", got)
	}
	if _, exists := boot.Config.Global.Options["clear_me"]; exists {
		t.Fatalf("bootloader clear_me should be cleared by child unit null")
	}
	if got := boot.Config.Global.Options["optimization"]; got != "s" {
		t.Fatalf("bootloader optimization = %v, want s", got)
	}
	if _, exists := boot.Config.Global.Options["from_boot_ext"]; exists {
		t.Fatalf("bootloader from_boot_ext should be cleared by child unit null")
	}
	if _, tp := foldEvalTiers(boot.Tiers, nil); tp.global["from_boot_ext"] != ProvenanceCleared {
		t.Fatalf("bootloader tier provenance[from_boot_ext] = %q, want cleared", tp.global["from_boot_ext"])
	}
	if got := boot.Config.Entries["//sdk"].Options["log"]; got != "warn" {
		t.Fatalf("bootloader //sdk:log = %v, want warn (parent unit local beats unit.extends)", got)
	}

	app := res.UnitMap["app"]
	if !app.Install {
		t.Fatal("app.Install = false, want default true")
	}
	if got := app.Config.Global.Options["optimization"]; got != "2" {
		t.Fatalf("app optimization = %v, want 2 (from parent unit)", got)
	}
	if got := app.Config.Entries["//board"].Options["board_rev"]; got != "v2" {
		t.Fatalf("app //board:board_rev = %v, want v2 (from child unit local)", got)
	}
	sess := NewSession(SessionInput{
		MultiUnit: true,
		Resolved:  res,
		BaseLeaf:  res.Leaf,
		Scopes: []WorkbenchScope{{
			Name:       app.Name,
			Install:    app.Install,
			Roots:      app.Roots,
			Extends:    app.Extends,
			Inherited:  app.Inherited,
			LeafConfig: app.Leaf,
		}},
	})
	st := sess.Scope("app").State("//board", "board_rev")
	if st.Provenance != ProvenanceUnit || !st.HasInherited {
		t.Fatalf("app //board:board_rev state = %+v, want unit with inherited", st)
	}
	if sess.Scope("app").State("//board", "nonexistent").HasInherited {
		t.Fatal("nonexistent option reported HasInherited=true")
	}
}

func TestGlobalOptionOnlyFromShared(t *testing.T) {
	shared := &ConfigFile{Global: &GlobalConfig{Options: map[string]any{"chip": "a", "override": "a"}}}
	unit := &ConfigFile{Global: &GlobalConfig{Options: map[string]any{"override": "b"}}}
	resolved := &ResolvedUnit{Tiers: []ConfigTier{
		{Source: ProvenanceShared, Config: shared},
		{Source: ProvenanceUnit, Config: unit},
	}}
	if !resolved.GlobalOptionOnlyFromShared("chip") {
		t.Fatal("shared-only option was not recognized")
	}
	if resolved.GlobalOptionOnlyFromShared("override") {
		t.Fatal("unit override was misclassified as shared-only")
	}
	if resolved.GlobalOptionOnlyFromShared("missing") {
		t.Fatal("missing option was misclassified as shared-only")
	}
}

func TestMultiUnitSchemaAndExtendsErrors(t *testing.T) {
	t.Run("rejects unknown top-level key", func(t *testing.T) {
		root := t.TempDir()
		p := writeJSON(t, root, "configs/bad.json", `{"version":"1","bogus":true,"units":{"app":{"root":"//app"}}}`)
		if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "unknown top-level field") {
			t.Fatalf("expected unknown top-level field error, got %v", err)
		}
	})

	t.Run("rejects top-level root with units", func(t *testing.T) {
		root := t.TempDir()
		p := writeJSON(t, root, "configs/bad.json", `{"version":"1","root":"//app","units":{"app":{"root":"//app"}}}`)
		if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "top-level root or roots") {
			t.Fatalf("expected top-level root error, got %v", err)
		}
	})

	t.Run("rejects top-level global with units", func(t *testing.T) {
		root := t.TempDir()
		p := writeJSON(t, root, "configs/bad.json", `{"version":"1","global":{"options":{"optimization":"2"}},"units":{"app":{"root":"//app"}}}`)
		if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "top-level global") {
			t.Fatalf("expected top-level global error, got %v", err)
		}
	})

	t.Run("rejects top-level entries with units", func(t *testing.T) {
		root := t.TempDir()
		p := writeJSON(t, root, "configs/bad.json", `{"version":"1","entries":{"//app":{"options":{"x":true}}},"units":{"app":{"root":"//app"}}}`)
		if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "top-level entries") {
			t.Fatalf("expected top-level entries error, got %v", err)
		}
	})

	t.Run("rejects empty units map", func(t *testing.T) {
		root := t.TempDir()
		p := writeJSON(t, root, "configs/bad.json", `{"version":"1","units":{}}`)
		if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "must not be empty") {
			t.Fatalf("expected empty units error, got %v", err)
		}
	})

	t.Run("rejects reserved unit name", func(t *testing.T) {
		root := t.TempDir()
		p := writeJSON(t, root, "configs/bad.json", `{"version":"1","units":{"default":{"root":"//app"}}}`)
		if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Fatalf("expected reserved unit name error, got %v", err)
		}
	})

	t.Run("rejects cross-kind file extends", func(t *testing.T) {
		root := t.TempDir()
		writeJSON(t, root, "configs/single.json", `{"version":"1","root":"//app","entries":{}}`)
		p := writeJSON(t, root, "configs/multi.json", `{"version":"1","extends":"single","units":{"app":{"root":"//app"}}}`)
		leaf, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ResolveProjectConfig(root, p, leaf); err == nil || !strings.Contains(err.Error(), "cannot extend single-unit") {
			t.Fatalf("expected cross-kind error, got %v", err)
		}
	})

	t.Run("rejects unit extends targeting multi-unit config", func(t *testing.T) {
		root := t.TempDir()
		writeJSON(t, root, "configs/other_multi.json", `{"version":"1","units":{"a":{"root":"//a"}}}`)
		p := writeJSON(t, root, "configs/multi.json", `{"version":"1","units":{"a":{"extends":"other_multi"}}}`)
		leaf, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ResolveProjectConfig(root, p, leaf); err == nil || !strings.Contains(err.Error(), "cannot extend multi-unit") {
			t.Fatalf("expected unit extends multi-unit error, got %v", err)
		}
	})

	t.Run("rejects extends cycle", func(t *testing.T) {
		root := t.TempDir()
		writeJSON(t, root, "configs/a.json", `{"version":"1","extends":"b","entries":{}}`)
		p := writeJSON(t, root, "configs/b.json", `{"version":"1","extends":"a","entries":{}}`)
		leaf, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ResolveProjectConfig(root, p, leaf); err == nil || !strings.Contains(err.Error(), "circular config extends") {
			t.Fatalf("expected cycle error, got %v", err)
		}
	})

	t.Run("rejects extends depth > 8", func(t *testing.T) {
		root := t.TempDir()
		writeJSON(t, root, "configs/c0.json", `{"version":"1","entries":{}}`)
		for i := 1; i <= 9; i++ {
			writeJSON(t, root, "configs/c"+string(rune('0'+i))+".json", `{"version":"1","extends":"c`+string(rune('0'+i-1))+`","entries":{}}`)
		}
		p := filepath.Join(root, "configs", "c9.json")
		leaf, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ResolveProjectConfig(root, p, leaf); err == nil || !strings.Contains(err.Error(), "maximum depth") {
			t.Fatalf("expected max depth error, got %v", err)
		}
	})

	t.Run("rejects missing unit root", func(t *testing.T) {
		root := t.TempDir()
		p := writeJSON(t, root, "configs/multi.json", `{"version":"1","units":{"app":{"global":{"options":{"optimization":"2"}}}}}`)
		leaf, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ResolveProjectConfig(root, p, leaf); err == nil || !strings.Contains(err.Error(), "no root or roots") {
			t.Fatalf("expected missing root error, got %v", err)
		}
	})

	t.Run("rejects malformed unit entry object", func(t *testing.T) {
		root := t.TempDir()
		p := writeJSON(t, root, "configs/bad_unit_entry.json", `{"version":"1","units":{"app":{"root":"//app","entries":{"//app":"not-an-object"}}}}`)
		if _, err := Load(p); err == nil {
			t.Fatal("expected error for malformed unit entry object, got nil")
		}
	})
}

func TestParseUnitSetAndUnsetFlags(t *testing.T) {
	u, p, o, v, err := ParseUnitSetFlag("@app://sdk:rtos=true")
	if err != nil || u != "app" || p != "//sdk" || o != "rtos" || v != "true" {
		t.Fatalf("got (%q,%q,%q,%q,%v)", u, p, o, v, err)
	}
	u, p, o, v, err = ParseUnitSetFlag("@boot:optimization=s")
	if err != nil || u != "boot" || p != "" || o != "optimization" || v != "s" {
		t.Fatalf("got (%q,%q,%q,%q,%v)", u, p, o, v, err)
	}
	u, p, o, err = ParseUnitUnsetFlag("@app://sdk:rtos")
	if err != nil || u != "app" || p != "//sdk" || o != "rtos" {
		t.Fatalf("got (%q,%q,%q,%v)", u, p, o, err)
	}
	// Single-unit wrappers must reject @unit:
	if _, _, _, err := ParseSetFlag("@default:optimization=2"); err == nil {
		t.Fatal("ParseSetFlag should reject @default:")
	}
	if _, _, err := ParseUnsetFlag("@default:optimization"); err == nil {
		t.Fatal("ParseUnsetFlag should reject @default:")
	}
}

func TestResolveMultiUnitSharedPrecedenceAndSingleUnitReject(t *testing.T) {
	root := t.TempDir()
	singleBad := writeJSON(t, root, "configs/single_bad.json", `{
  "version": "1",
  "shared": {"entries": {"//app": {"options": {"a": true}}}},
  "entries": {}
}`)
	if _, err := Load(singleBad); err == nil || !strings.Contains(err.Error(), "shared") {
		t.Fatalf("expected single-unit shared error, got %v", err)
	}

	writeJSON(t, root, "configs/base.json", `{
  "version": "1",
  "root": "//app",
  "global": {"toolchain": "gcc"},
  "entries": {
    "//app": {"options": {"from_ext": "ext", "from_unit": "ext"}}
  }
}`)
	prodPath := writeJSON(t, root, "configs/prod.json", `{
  "version": "1",
  "shared": {
    "global": {"options": {"optimization": "2"}},
    "entries": {
      "//app": {"options": {"from_shared": "shared", "from_ext": "shared", "from_unit": "shared"}},
      "//boot": {"options": {"boot_opt": 42}}
    }
  },
  "units": {
    "app": {
      "extends": "base",
      "entries": {
        "//app": {"options": {"from_unit": "unit"}}
      }
    },
    "boot": {
      "root": "//boot",
      "global": {"toolchain": "gcc"}
    }
  }
}`)

	cfg, err := Load(prodPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Shared == nil || len(cfg.Shared.Entries) != 2 {
		t.Fatalf("expected shared entries to load, got %+v", cfg.Shared)
	}
	res, err := ResolveProjectConfig(root, prodPath, cfg)
	if err != nil {
		t.Fatal(err)
	}
	app := res.UnitMap["app"]
	if v := app.Config.Entries["//app"].Options["from_shared"]; v != "shared" {
		t.Fatalf("expected from_shared=shared, got %v", v)
	}
	if v := app.Config.Entries["//app"].Options["from_ext"]; v != "ext" {
		t.Fatalf("expected from_ext=ext, got %v", v)
	}
	if v := app.Config.Entries["//app"].Options["from_unit"]; v != "unit" {
		t.Fatalf("expected from_unit=unit, got %v", v)
	}
	if app.Config.Global.Options["optimization"] != "2" {
		t.Fatalf("expected shared global optimization=2, got %v", app.Config.Global.Options["optimization"])
	}
	sess := NewSession(SessionInput{
		MultiUnit: true,
		Resolved:  res,
		BaseLeaf:  res.Leaf,
		Scopes: []WorkbenchScope{{
			Name:       app.Name,
			Install:    app.Install,
			Roots:      app.Roots,
			Extends:    app.Extends,
			Inherited:  app.Inherited,
			LeafConfig: app.Leaf,
		}},
	})
	uSess := sess.Scope("app")
	if st := uSess.State("//app", "from_shared"); st.Provenance != ProvenanceShared || !st.HasInherited {
		t.Fatalf("from_shared state = %+v, want shared+inherited", st)
	}
	if st := uSess.State("", "optimization"); st.Provenance != ProvenanceShared {
		t.Fatalf("optimization state = %+v, want shared", st)
	}

	roundTrip := filepath.Join(root, "configs", "roundtrip.json")
	if err := Save(roundTrip, cfg); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(roundTrip)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Shared == nil || reloaded.Shared.Entries["//boot"].Options["boot_opt"] != float64(42) {
		t.Fatalf("shared did not survive save/load round-trip: %+v", reloaded.Shared)
	}
}
