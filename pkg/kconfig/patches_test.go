package kconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyPatches(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".config")

	if err := ApplyPatches(filepath.Join(dir, "missing"), nil); err != nil {
		t.Fatalf("empty patches on missing file should be no-op, got %v", err)
	}

	if err := ApplyPatches(filepath.Join(dir, "missing"), map[string]string{"CONFIG_FOO": "y"}); err == nil {
		t.Fatal("ApplyPatches on missing file should fail")
	}

	initial := "CONFIG_FOO=n\nCONFIG_BAR=\"old\"\n"
	if err := os.WriteFile(cfgPath, []byte(initial), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPatches(cfgPath, map[string]string{
		"CONFIG_FOO=n": "CONFIG_FOO=y",
	}); err != nil {
		t.Fatalf("ApplyPatches: %v", err)
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if !strings.Contains(text, "CONFIG_FOO=y") || !strings.Contains(text, "CONFIG_BAR=\"old\"") {
		t.Fatalf("patched .config =\n%s", text)
	}
}
