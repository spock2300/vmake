package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const formatSkuBase = `{
  "version": "1",
  "roots": ["//app"],
  "entries": {
    "//app": {
      "options": {
        "demo": true,
        "legacy_opt": "keep"
      }
    }
  }
}
`

const formatFactoryTest = `{
  "version": "1",
  "description": "HLT53-K137 工厂功能测试固件（HLT-S71 V11 7 寸 MIPI JD9165T 触控屏 + 背光 PWM 调光 + 全项功能自检）",
  "units": {
    "app": {
      "extends": "skus/factory-test",
      "entries": {
        "//app": {
          "options": {
            "board": "puya/py32f539/hl/hlt53-k137"
          }
        }
      },
      "install": false
    },
    "firmware": {
      "roots": ["//firmware"]
    }
  }
}
`

const formatFactoryAfterAdd = `{
  "version": "1",
  "description": "HLT53-K137 工厂功能测试固件（HLT-S71 V11 7 寸 MIPI JD9165T 触控屏 + 背光 PWM 调光 + 全项功能自检）",
  "units": {
    "app": {
      "extends": "skus/factory-test",
      "entries": {
        "//app": {
          "options": {
            "board": "puya/py32f539/hl/hlt53-k137",
            "debug_symbols": true
          }
        }
      },
      "install": false
    },
    "firmware": {
      "roots": ["//firmware"]
    }
  }
}
`

func writeFormatFixture(t *testing.T, leaf string) (string, string) {
	t.Helper()
	root := t.TempDir()
	base := filepath.Join(root, "configs", "skus", "factory-test.json")
	path := filepath.Join(root, "configs", "factory-test.json")
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(base, []byte(formatSkuBase), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(leaf), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, path
}

func publishFormatEdit(t *testing.T, root, override string, edit func(*ConfigFile)) {
	t.Helper()
	r, _, err := LoadResolvedProjectWithOverride(root, override)
	if err != nil {
		t.Fatal(err)
	}
	edit(r.Leaf)
	PruneEmptyEntries(r.Leaf)
	if err := PublishFile(r); err != nil {
		t.Fatal(err)
	}
}

func TestPublishFilePreservesOrderTrailingNewlineAndMinimalDiff(t *testing.T) {
	root, path := writeFormatFixture(t, formatFactoryTest)
	publishFormatEdit(t, root, "configs/factory-test.json", func(cfg *ConfigFile) {
		cfg.Units["app"].Entries["//app"].Options["debug_symbols"] = true
	})
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != formatFactoryAfterAdd {
		t.Fatalf("factory-test save changed unrelated formatting/order:\n%s", got)
	}
	if !strings.HasSuffix(string(got), "}\n") {
		t.Fatal("factory-test save dropped the trailing newline")
	}
	// Removing the added option must restore the byte-exact original file.
	publishFormatEdit(t, root, "configs/factory-test.json", func(cfg *ConfigFile) {
		delete(cfg.Units["app"].Entries["//app"].Options, "debug_symbols")
	})
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != formatFactoryTest {
		t.Fatalf("deleting added option did not restore original bytes:\n%s", got)
	}
}

func TestPublishFilePreservesNoTrailingNewlineAndUntouchedOptions(t *testing.T) {
	leaf := strings.TrimSuffix(formatFactoryTest, "\n")
	root, path := writeFormatFixture(t, leaf)
	// Add another option alongside existing unknown/untouched option names.
	publishFormatEdit(t, root, "configs/factory-test.json", func(cfg *ConfigFile) {
		opts := cfg.Units["app"].Entries["//app"].Options
		opts["board"] = "puya/py32f539/puya/evb"
		opts["debug_symbols"] = true
	})
	want := strings.Replace(formatFactoryAfterAdd, `"board": "puya/py32f539/hl/hlt53-k137"`, `"board": "puya/py32f539/puya/evb"`, 1)
	want = strings.TrimSuffix(want, "\n")
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("no-newline save diff:\ngot:\n%s\nwant:\n%s", got, want)
	}
	if strings.HasSuffix(string(got), "\n") {
		t.Fatal("save added a trailing newline to a file without one")
	}
}

func TestPublishFilePreservesUnchangedFieldsAndUnknownOptionKeys(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "configs", "preserve.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	original := `{
  "version": "1",
  "description": "保持顺序",
  "extends": "base",
  "entries": {
    "//app": {
      "options": {
        "legacy_opt": "keep",
        "board": "old"
      },
      "kconfig": "CONFIG_X=y\n",
      "selected_preset": "board"
    }
  }
}
`
	base := filepath.Join(root, "configs", "base.json")
	if err := os.WriteFile(base, []byte(`{"version":"1","entries":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	publishFormatEdit(t, root, "configs/preserve.json", func(cfg *ConfigFile) {
		cfg.Entries["//app"].Options["board"] = "new"
	})
	want := strings.Replace(original, `"board": "old"`, `"board": "new"`, 1)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("single option value change rewrote unrelated fields:\ngot:\n%s\nwant:\n%s", got, want)
	}
	if !strings.Contains(string(got), `"legacy_opt": "keep"`) {
		t.Fatal("untouched option key was lost")
	}
}

func TestPublishFileNewFileUsesCanonicalFormat(t *testing.T) {
	root := t.TempDir()
	r, path, err := LoadResolvedProjectWithOverride(root, "")
	if err != nil {
		t.Fatal(err)
	}
	r.Leaf.SetOption("//app", "board", "evb")
	r.Leaf.Description = "new config"
	if err := PublishFile(r); err != nil {
		t.Fatal(err)
	}
	want, err := json.MarshalIndent(r.Leaf, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("new file not canonical:\ngot:\n%s\nwant:\n%s", got, want)
	}
	reloaded, err := Load(path)
	if err != nil || reloaded.Description != "new config" || reloaded.Entries["//app"].Options["board"] != "evb" {
		t.Fatalf("new config reload: %+v, %v", reloaded, err)
	}
}

func TestPublishFileRepeatedUpdatesKeepOriginalOrder(t *testing.T) {
	root, path := writeFormatFixture(t, formatFactoryTest)
	r, _, err := LoadResolvedProjectWithOverride(root, "configs/factory-test.json")
	if err != nil {
		t.Fatal(err)
	}
	r.Leaf.Units["app"].Entries["//app"].Options["debug_symbols"] = true
	if err := PublishFile(r); err != nil {
		t.Fatal(err)
	}
	r.Leaf.Units["app"].Entries["//app"].Options["extra_option"] = "yes"
	if err := PublishFile(r); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(formatFactoryAfterAdd, `"debug_symbols": true`, `"debug_symbols": true,
            "extra_option": "yes"`, 1)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want || !strings.HasSuffix(string(got), "}\n") {
		t.Fatalf("repeated save lost original order or newline:\n%s", got)
	}
}

func writeSingleFormatConfig(t *testing.T, content string) (string, string) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "configs", "default.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, path
}

func TestPublishFileHandlesDuplicateKeys(t *testing.T) {
	t.Run("add", func(t *testing.T) {
		root, path := writeSingleFormatConfig(t, `{
  "version": "1",
  "entries": {
    "//app": {
      "options": {
        "a": true,
        "a": true
      }
    }
  }
}
`)
		publishFormatEdit(t, root, "", func(cfg *ConfigFile) {
			cfg.Entries["//app"].Options["newopt"] = true
		})
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(got), `"a"`) != 1 || !strings.Contains(string(got), `"newopt": true`) {
			t.Fatalf("duplicate key add did not write unique updated options:\n%s", got)
		}
		cfg, err := Load(path)
		if err != nil || cfg.Entries["//app"].Options["a"] != true || cfg.Entries["//app"].Options["newopt"] != true {
			t.Fatalf("reloaded options: %+v, %v", cfg, err)
		}
	})

	t.Run("update", func(t *testing.T) {
		root, path := writeSingleFormatConfig(t, `{
  "version": "1",
  "entries": {
    "//app": {
      "options": {
        "a": false,
        "a": true,
        "b": 1
      }
    }
  }
}
`)
		publishFormatEdit(t, root, "", func(cfg *ConfigFile) {
			cfg.Entries["//app"].Options["a"] = false
		})
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(got), `"a"`) != 1 || !strings.Contains(string(got), `"a": false`) {
			t.Fatalf("duplicate key update kept or lost duplicates:\n%s", got)
		}
		cfg, err := Load(path)
		if err != nil || cfg.Entries["//app"].Options["a"] != false || cfg.Entries["//app"].Options["b"] != float64(1) {
			t.Fatalf("reloaded options: %+v, %v", cfg, err)
		}
	})

	t.Run("delete", func(t *testing.T) {
		root, path := writeSingleFormatConfig(t, `{
  "version": "1",
  "entries": {
    "//app": {
      "options": {
        "a": true,
        "a": true,
        "b": 2
      }
    }
  }
}
`)
		publishFormatEdit(t, root, "", func(cfg *ConfigFile) {
			delete(cfg.Entries["//app"].Options, "a")
		})
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(got), `"a"`) != 0 || !strings.Contains(string(got), `"b": 2`) {
			t.Fatalf("duplicate key delete failed:\n%s", got)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("reload after delete: %v", err)
		}
		if _, ok := cfg.Entries["//app"].Options["a"]; ok {
			t.Fatal("deleted duplicate key remains")
		}
	})
}

func TestPublishFileUpdatesLargeIntegerBeyondFloatPrecision(t *testing.T) {
	root, path := writeSingleFormatConfig(t, `{
  "version": "1",
  "entries": {
    "//app": {
      "options": {
        "big": 9007199254740992
      }
    }
  }
}
`)
	publishFormatEdit(t, root, "", func(cfg *ConfigFile) {
		cfg.Entries["//app"].Options["big"] = int64(9007199254740993)
	})
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `"big": 9007199254740993`) {
		t.Fatalf("large integer update was dropped or rounded:\n%s", got)
	}
}

func TestPublishFilePreservesCRLFWhenAddingKey(t *testing.T) {
	lf := `{
  "version": "1",
  "entries": {
    "//app": {
      "options": {
        "board": "old"
      }
    }
  }
}
`
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	root, path := writeSingleFormatConfig(t, crlf)
	publishFormatEdit(t, root, "", func(cfg *ConfigFile) {
		cfg.Entries["//app"].Options["debug_symbols"] = true
	})
	wantLF := strings.Replace(lf, `"board": "old"`, `"board": "old",
        "debug_symbols": true`, 1)
	want := strings.ReplaceAll(wantLF, "\n", "\r\n")
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("CRLF file got mixed line endings:\n%q\nwant:\n%q", got, want)
	}
}
